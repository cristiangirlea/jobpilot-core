package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"jobpilot/core/api/internal/models"
)

func (f *outboxFixture) timeline(t *testing.T, application string) models.Timeline {
	t.Helper()
	out, err := f.st.ApplicationTimeline(f.ctx, f.user, application, MaxTimeline)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// told is a timeline in short: each event's kind and what it proves.
func told(x models.Timeline) string {
	out := []string{}
	for _, e := range x.Events {
		out = append(out, e.Kind+":"+e.Certainty)
	}
	return strings.Join(out, " ")
}

// claimed is an approved application, taken for sending.
func (f *outboxFixture) claimed(t *testing.T) OutboxClaim {
	t.Helper()
	entry := f.approved(t)
	claim, ok, err := f.st.ClaimOutboxEntry(f.ctx, 0, false, f.user)
	if err != nil || !ok || claim.Entry.ID != entry.ID || claim.Refused != "" {
		t.Fatalf("the approved application was not taken: %+v %v %v", claim, ok, err)
	}
	claim.CV = &models.SentCV{DocumentID: f.cv, Filename: "jane.pdf", Fingerprint: "invented-fingerprint"}
	return claim
}

// onBoard gives an entry's job an address on an invented employer board, and
// returns that address without its last part: only it tells which imports are
// of the same posting.
func (f *outboxFixture) onBoard(t *testing.T, entry models.OutboxEntry) string {
	t.Helper()
	board := fmt.Sprint("greenhouse.io/timeline", time.Now().UnixNano(), "/jobs/")
	if _, err := f.pool.Exec(f.ctx, `UPDATE jobs SET apply_url=$2 WHERE id=$1`, entry.JobID, "https://boards."+board+"1"); err != nil {
		t.Fatal(err)
	}
	return board
}

func (f *outboxFixture) imported(t *testing.T, record models.ExternalApplicationInput) string {
	t.Helper()
	in := models.HistoryImport{Mode: "preview", Record: record, AllowPossibleDuplicates: true}
	p, err := f.st.ImportExternalHistory(f.ctx, f.user, in, outcomeKey)
	if err == nil {
		in.Mode, in.PreviewToken = "commit", p.PreviewToken
		p, err = f.st.ImportExternalHistory(f.ctx, f.user, in, outcomeKey)
	}
	if err != nil {
		t.Fatalf("%v: %+v", err, p)
	}
	return p.Record.ID
}

func (f *outboxFixture) outcome(t *testing.T, record string, x models.ExternalOutcomeInput) {
	t.Helper()
	in := models.OutcomeImport{Outcome: x, Mode: "preview"}
	p, err := f.st.AddExternalOutcome(f.ctx, f.user, record, in, outcomeKey)
	if err == nil {
		in.Mode, in.PreviewToken, in.Reviewed = "commit", p.PreviewToken, true
		_, err = f.st.AddExternalOutcome(f.ctx, f.user, record, in, outcomeKey)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Every step until the approval is told as it happened, a withdrawn approval
// with its reason.
func TestTheTimelineTellsThePreparationPostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-steps")
	entry := f.composed(t)
	other, err := f.st.SaveCV(f.ctx, f.user, models.CVDocument{Kind: "base", Filename: "other.pdf", Format: "pdf", Approved: true, Fingerprint: f.name + "-other"}, []byte("%PDF-1.4 other"))
	if err != nil {
		t.Fatal(err)
	}
	approve := func() {
		t.Helper()
		if entry, err = f.st.ApproveOutboxEntry(f.ctx, f.user, entry.ID, f.status(t, entry.ID).Version); err != nil {
			t.Fatal(err)
		}
	}
	approve()
	if _, err = f.st.ChooseOutboxCV(f.ctx, f.user, entry.ID, other.ID, entry.Version); err != nil {
		t.Fatal(err)
	}
	approve()
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = holdBackCorrected(f.ctx, tx, f.user, []string{"years_experience"}); err == nil {
		err = tx.Commit(f.ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = f.st.CancelOutboxEntry(f.ctx, f.user, entry.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Preparing again finds the application there.
	if _, err = f.st.CreateApplication(f.ctx, f.user, entry.JobID); err != nil {
		t.Fatal(err)
	}

	got := f.timeline(t, entry.ApplicationID)
	want := []string{"created", "prepared", "approved", "approval_withdrawn", "cv_chosen", "approved", "approval_withdrawn", "facts_corrected", "cancelled"}
	kinds := []string{}
	for i, e := range got.Events {
		kinds = append(kinds, e.Kind)
		if e.Certainty != "recorded" || e.OccurredAt == "" || i > 0 && e.RecordedAt.Before(got.Events[i-1].RecordedAt) {
			t.Errorf("%+v", e)
		}
	}
	// The correction and the approval it withdraws happen in one statement.
	slices.Sort(kinds[6:8])
	if !slices.Equal(kinds, want) || got.Total != len(want) {
		t.Fatalf("got %v of %d, want %v", kinds, got.Total, want)
	}
	if cv := got.Events[1].CV; cv == nil || cv.DocumentID != f.cv || len(cv.Fingerprint) != 64 {
		t.Errorf("prepared with %+v", cv)
	}
	if cv := got.Events[4].CV; cv == nil || cv.DocumentID != other.ID {
		t.Errorf("chosen: %+v", cv)
	}
	for _, e := range got.Events {
		if e.Kind == "approval_withdrawn" && (e.Detail == "" || e.Actor != "jobpilot") {
			t.Errorf("a withdrawn approval without its reason: %+v", e)
		}
		if e.Kind == "facts_corrected" && !strings.Contains(e.Detail, "years of experience") {
			t.Errorf("a correction without its fact: %+v", e)
		}
	}
}

// An attempt is never told as an application the employer has, unless their
// form accepted it, and what may have arrived is told as just that.
func TestTheTimelineTellsWhatASendProvesPostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-sends")
	const before = "created:recorded prepared:recorded approved:recorded "
	for _, tc := range []struct {
		name        string
		attempted   bool
		notReceived bool
		sent        bool
		want        string
	}{
		{"accepted", true, false, true, "send_attempted:attempted sent:accepted status_changed:recorded"},
		{"without an answer", true, false, false, "send_attempted:attempted not_sent:unconfirmed"},
		{"refused by the form", true, true, false, "send_attempted:attempted not_sent:failed"},
		{"stopped before the form", false, true, false, "not_sent:failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claim := f.claimed(t)
			if tc.attempted {
				if err := f.st.RecordSubmitAttempt(f.ctx, claim, nil); err != nil {
					t.Fatal(err)
				}
			}
			claim.NotReceived = tc.notReceived
			reason, detail := `The form asks for "Your code 482913", so nothing was sent.`, "The form asks for “…”, so nothing was sent."
			if tc.sent {
				reason = ""
			}
			if err := f.st.FinishOutboxSend(f.ctx, claim, tc.sent, reason); err != nil {
				t.Fatal(err)
			}
			got := f.timeline(t, claim.Entry.ApplicationID)
			if told(got) != before+tc.want {
				t.Fatalf("got  %s\nwant %s", told(got), before+tc.want)
			}
			for _, e := range got.Events[3:] {
				if e.Actor != "sender" || e.Kind == "not_sent" && e.Detail != detail || (e.Kind == "send_attempted") != (e.CV != nil) {
					t.Errorf("%+v", e)
				}
			}
		})
	}

	for _, attempted := range []bool{false, true} {
		t.Run(fmt.Sprint("interrupted, attempted ", attempted), func(t *testing.T) {
			claim := f.claimed(t)
			want := before + "not_sent:failed"
			if attempted {
				if err := f.st.RecordSubmitAttempt(f.ctx, claim, nil); err != nil {
					t.Fatal(err)
				}
				want = before + "send_attempted:attempted not_sent:unconfirmed"
			}
			if _, err := f.pool.Exec(f.ctx, `UPDATE application_outbox SET updated_at=now()-interval '1 hour' WHERE id=$1`, claim.Entry.ID); err != nil {
				t.Fatal(err)
			}
			if n, err := f.st.FailStaleSends(f.ctx, 10*time.Minute, f.user); err != nil || n != 1 {
				t.Fatalf("%d written off, %v", n, err)
			}
			if got := f.timeline(t, claim.Entry.ApplicationID); told(got) != want {
				t.Fatalf("got  %s\nwant %s", told(got), want)
			}
		})
	}

	t.Run("refused when its turn came", func(t *testing.T) {
		entry := f.approved(t)
		if _, err := f.pool.Exec(f.ctx, `UPDATE job_matches SET rejected=true WHERE user_id=$1 AND job_id=$2`, f.user, entry.JobID); err != nil {
			t.Fatal(err)
		}
		claim, ok, err := f.st.ClaimOutboxEntry(f.ctx, 0, false, f.user)
		if err != nil || !ok || claim.Refused == "" {
			t.Fatalf("%+v %v %v", claim, ok, err)
		}
		if got := f.timeline(t, entry.ApplicationID); told(got) != before+"not_sent:failed" {
			t.Fatal(told(got))
		}
	})
	t.Run("refused for a posting that closed with a note", func(t *testing.T) {
		entry := f.approved(t)
		if _, err := f.pool.Exec(f.ctx, `UPDATE jobs SET closed_at=now(), closed_reason='code 482913' WHERE id=$1`, entry.JobID); err != nil {
			t.Fatal(err)
		}
		claim, ok, err := f.st.ClaimOutboxEntry(f.ctx, 0, false, f.user)
		if err != nil || !ok || !strings.Contains(claim.Refused, "482913") {
			t.Fatalf("%+v %v %v", claim, ok, err)
		}
		got := f.timeline(t, entry.ApplicationID)
		if last := got.Events[len(got.Events)-1]; last.Kind != "not_sent" || last.Detail != changedSinceApproval {
			t.Errorf("%+v", last)
		}
	})
	t.Run("marked by hand", func(t *testing.T) {
		entry := f.composed(t)
		if _, err := f.st.UpdateApplication(f.ctx, f.user, entry.ApplicationID, "applied", nil); err != nil {
			t.Fatal(err)
		}
		if got := f.timeline(t, entry.ApplicationID); told(got) != "created:recorded prepared:recorded status_changed:reported" {
			t.Fatal(told(got))
		}
	})
}

// Imported records of the same posting are placed by their own dates, and one
// without a date is not given any.
func TestTheTimelineHoldsImportedEvidencePostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-import")
	entry := f.composed(t)
	board := f.onBoard(t, entry)
	job, err := f.st.Job(f.ctx, f.user, entry.JobID)
	if err != nil {
		t.Fatal(err)
	}
	record := models.ExternalApplicationInput{Employer: job.Job.Company, Title: job.Job.Title, Status: "applied", Source: "synthetic archive", EvidenceKind: "application_receipt"}
	dated, undated, elsewhere := record, record, record
	dated.ExternalKey, dated.AppliedAt, dated.EvidenceRef = "dated", "2026-02-03", "https://ana:pass@mail.example.test/m/1?key=v"
	undated.ExternalKey, undated.EvidenceKind, undated.EvidenceRef = "undated", "user_confirmation", "archive:undated"
	elsewhere.ExternalKey, elsewhere.EvidenceRef = "elsewhere", "archive:elsewhere"
	dated.CanonicalURL, undated.CanonicalURL, elsewhere.CanonicalURL = "https://boards."+board+"1", "https://job-boards."+board+"1", "https://boards."+board+"2"
	first := f.imported(t, dated)
	f.imported(t, undated)
	f.imported(t, elsewhere)
	for _, x := range []models.ExternalOutcomeInput{
		{EventKey: "rejected", Status: "rejected", OccurredAt: "2026-02-20", Source: "synthetic archive", EvidenceKind: "rejection", EvidenceRef: "archive:rejection"},
		{EventKey: "interview", Status: "interview", OccurredAt: "2026-02-03T09:00:00Z", Source: "synthetic archive", EvidenceKind: "interview", EvidenceRef: "your code 482913"},
		{EventKey: "malformed", Status: "interview", OccurredAt: "2026-02-04", Source: "synthetic archive", EvidenceKind: "interview", EvidenceRef: "https://example.org;token=QWERTY"},
		{EventKey: "tenant", Status: "interview", OccurredAt: "2026-02-05", Source: "synthetic archive", EvidenceKind: "interview", EvidenceRef: "https://token-abcdefgh.example.co/reset"},
	} {
		f.outcome(t, first, x)
	}

	got := f.timeline(t, entry.ApplicationID)
	want := "external_application:reported external_outcome:reported external_receipt:reported external_outcome:reported external_outcome:reported external_outcome:reported created:recorded prepared:recorded"
	if told(got) != want || got.Total != 8 {
		t.Fatalf("%d events\ngot  %s\nwant %s", got.Total, told(got), want)
	}
	for i, at := range []string{"", "2026-02-03T09:00:00Z", "2026-02-03", "2026-02-04", "2026-02-05", "2026-02-20"} {
		if e := got.Events[i]; e.OccurredAt != at || e.Actor != "external" || e.RecordedAt.IsZero() || e.EvidenceKind == "" {
			t.Errorf("event %d: %+v", i, e)
		}
	}
	// What the evidence says may be a code or a sign-in link.
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"482913", "ana:pass", "key=v", "/m/1", "synthetic archive", "archive:", "QWERTY", "abcdefgh", "https:", "example."} {
		if strings.Contains(string(raw), text) {
			t.Errorf("the timeline shows %q: %s", text, raw)
		}
	}
}

// An alert says nothing of an application, also once a later outcome does; and
// however few events are asked for, they are the last of all of them.
func TestAnAlertIsNoApplicationAndTheNewestAreTheLatestPostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-alert")
	entry := f.composed(t)
	board := f.onBoard(t, entry)
	job, err := f.st.Job(f.ctx, f.user, entry.JobID)
	if err != nil {
		t.Fatal(err)
	}
	alert := models.ExternalApplicationInput{ExternalKey: "alert", Employer: job.Job.Company, Title: job.Job.Title, Status: "unknown",
		Source: "synthetic archive", EvidenceKind: "alert", EvidenceRef: "archive:alert", CanonicalURL: "https://boards." + board + "1"}
	id := f.imported(t, alert)
	outcome := func(key, status, kind, at string) {
		t.Helper()
		f.outcome(t, id, models.ExternalOutcomeInput{EventKey: key, Status: status, OccurredAt: at, Source: "synthetic archive", EvidenceKind: kind, EvidenceRef: "https://" + key + ".test/1"})
	}
	outcome("late", "rejected", "rejection", "2099-03-01")
	outcome("early", "interview", "interview", "2026-01-15")
	outcome("undated", "interview", "interview", "")
	receipt := alert
	receipt.ExternalKey, receipt.EvidenceKind, receipt.EvidenceRef = "receipt", "generic_receipt", "archive:generic"
	receipt.CanonicalURL = "https://job-boards." + board + "1"
	id = f.imported(t, receipt)
	outcome("last", "offer", "offer", "2099-04-01")
	outcome("before-last", "interview", "interview", "2099-03-15")

	all := f.timeline(t, entry.ApplicationID)
	if want := "external_outcome:reported external_outcome:reported created:recorded prepared:recorded external_outcome:reported external_outcome:reported external_outcome:reported"; told(all) != want || all.Total != 7 {
		t.Fatalf("%d events\ngot  %s\nwant %s", all.Total, told(all), want)
	}
	for _, e := range all.Events {
		if strings.Contains(e.Summary, "Applied") || e.EvidenceKind == alert.EvidenceKind || e.EvidenceKind == receipt.EvidenceKind {
			t.Errorf("the alert became an application: %+v", e)
		}
	}
	const reported = "external_outcome "
	newest := []string{reported, reported + "2026-01-15", "created", "prepared",
		reported + "2099-03-01", reported + "2099-03-15", reported + "2099-04-01"}
	for limit := 1; limit <= len(newest); limit++ {
		got, err := f.st.ApplicationTimeline(f.ctx, f.user, entry.ApplicationID, limit)
		shown := []string{}
		for _, e := range got.Events {
			if e.Actor == "external" {
				e.Kind += " " + e.OccurredAt
			}
			shown = append(shown, e.Kind)
		}
		if err != nil || got.Total != len(newest) || !slices.Equal(shown, newest[len(newest)-limit:]) {
			t.Errorf("limit %d: %q of %d, %v", limit, shown, got.Total, err)
		}
	}
}

// A reason given before is given again when it takes the next approval back.
func TestEveryWithdrawalKeepsItsReasonPostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-again")
	entry := f.composed(t)
	for range 3 {
		if _, err := f.st.ApproveOutboxEntry(f.ctx, f.user, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		if err := returnTo(f, entry.ID); err != nil {
			t.Fatal(err)
		}
		// What made the notice is settled, as when the answer is approved again.
		if _, err := f.pool.Exec(f.ctx, `UPDATE application_outbox SET status='ready' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
	}
	withdrawn := 0
	for _, e := range f.timeline(t, entry.ApplicationID).Events {
		if e.Kind == eventWithdrawn {
			withdrawn++
			if e.Detail != AnswerWithdrawnNotice {
				t.Errorf("%+v", e)
			}
		}
	}
	if now := f.status(t, entry.ID); withdrawn != 3 || len(now.Notices) != 1 {
		t.Fatalf("%d withdrawals, notices %q", withdrawn, now.Notices)
	}
}

func returnTo(f *outboxFixture, id string) error {
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(f.ctx)
	if err := returnToReview(f.ctx, tx, f.user, id, AnswerWithdrawnNotice); err != nil {
		return err
	}
	return tx.Commit(f.ctx)
}

// Taking an application out happens once, also when it is asked for twice at
// the same moment, and asking again later does not move its time.
func TestAnApplicationIsCancelledOncePostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-cancel")
	entry := f.composed(t)
	errs := make(chan error, 4)
	for range cap(errs) {
		go func() {
			_, err := f.st.CancelOutboxEntry(f.ctx, f.user, entry.ID)
			errs <- err
		}()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	first := f.status(t, entry.ID)
	if _, err := f.st.CancelOutboxEntry(f.ctx, f.user, entry.ID); err != nil {
		t.Fatal(err)
	}
	if got := told(f.timeline(t, entry.ApplicationID)); got != "created:recorded prepared:recorded cancelled:recorded" {
		t.Error(got)
	}
	if again := f.status(t, entry.ID); !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Errorf("the time moved from %v to %v", first.UpdatedAt, again.UpdatedAt)
	}
}

// An application and its first event are stored together or not at all.
func TestAnApplicationComesWithItsEventPostgres(t *testing.T) {
	st := accountStore(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, "timeline-created@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "", "", "timeline-created", models.JobInput{Title: "Engineer", Company: "Example Works", Description: "Build.", ApplyURL: "https://example.test/created"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES('` + user.ID + `','` + job.ID + `',false,80)`,
		`ALTER TABLE application_events ADD CONSTRAINT none_created CHECK (event_type<>'created')`,
	} {
		if _, err := st.DB.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if a, err := st.CreateApplication(ctx, user.ID, job.ID); err == nil || a.ID != "" {
		t.Fatalf("created without its event: %+v", a)
	}
	var applications int
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM applications WHERE user_id=$1`, user.ID).Scan(&applications); err != nil || applications != 0 {
		t.Fatalf("%d applications, %v", applications, err)
	}
	if _, err := st.DB.Exec(ctx, `ALTER TABLE application_events DROP CONSTRAINT none_created`); err != nil {
		t.Fatal(err)
	}
	created, err := st.CreateApplication(ctx, user.ID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.ApplicationTimeline(ctx, user.ID, created.ID, 10); err != nil || told(got) != "created:recorded" {
		t.Errorf("%s, %v", told(got), err)
	}
}

// The newest events are returned, with how many there are, to their user only.
func TestTheTimelineIsBoundedAndPrivatePostgres(t *testing.T) {
	f, other := newOutboxFixture(t, "timeline-own"), newOutboxFixture(t, "timeline-other")
	entry := f.composed(t)
	theirs := other.composed(t)
	for range MaxTimeline + 5 {
		if err := recordEvent(f.ctx, f.pool, f.user, entry.ApplicationID, eventApproved, eventData{Actor: "user"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, limit := range []int{1, 7, MaxTimeline, 0, MaxTimeline * 2} {
		got, err := f.st.ApplicationTimeline(f.ctx, f.user, entry.ApplicationID, limit)
		want := limit
		if limit == 0 || limit > MaxTimeline {
			want = MaxTimeline
		}
		if err != nil || len(got.Events) != want || got.Total != MaxTimeline+7 || got.Events[0].Kind != eventApproved {
			t.Errorf("limit %d: %d of %d, %v", limit, len(got.Events), got.Total, err)
		}
	}
	for _, id := range []string{theirs.ApplicationID, "00000000-0000-0000-0000-000000000000", "not-an-id", ""} {
		if got, err := f.st.ApplicationTimeline(f.ctx, f.user, id, 10); !errors.Is(err, pgx.ErrNoRows) || len(got.Events) != 0 {
			t.Errorf("%q: %+v %v", id, got, err)
		}
	}
	if got := other.timeline(t, theirs.ApplicationID); told(got) != "created:recorded prepared:recorded" {
		t.Error(told(got))
	}
}

// Corrections proposed while an application was being prepared are on its
// timeline, and none from before it or after it was made.
func TestTheTimelineHoldsProposedCorrectionsPostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-corrections")
	entry := f.composed(t)
	if _, err := f.st.UpdateApplication(f.ctx, f.user, entry.ApplicationID, "applied", nil); err != nil {
		t.Fatal(err)
	}
	for by, at := range map[string]string{
		RepairByAgent: "created_at", RepairByBrowser: "created_at+interval '1 microsecond'", "before": "created_at-interval '1 day'", "after": "created_at+interval '1 day'",
	} {
		if _, err := f.pool.Exec(f.ctx, `INSERT INTO profile_repairs(user_id,status,proposal,created_at)
			SELECT user_id,'rejected',jsonb_build_object('proposed_by',$2::text),`+at+` FROM applications WHERE id=$1`, entry.ApplicationID, by); err != nil {
			t.Fatal(err)
		}
	}
	actors := []string{}
	for _, e := range f.timeline(t, entry.ApplicationID).Events {
		if e.Kind == "correction_proposed" {
			actors = append(actors, e.Actor)
			if e.Detail != "You rejected it later." {
				t.Errorf("%+v", e)
			}
		}
	}
	if !slices.Equal(actors, []string{"agent", "user"}) {
		t.Fatalf("corrections by %v", actors)
	}
}

// What the user decides about a proposed correction has a time of its own.
func TestTheTimelineHoldsCorrectionDecisionsPostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-decisions")
	entry := f.composed(t)
	propose := func(summary string) ProfileRepair {
		t.Helper()
		r, err := f.st.ProposeProfileUpdate(f.ctx, f.user, map[string]json.RawMessage{"summary": json.RawMessage(`"` + summary + `"`)}, RepairByAgent, func(*models.Profile) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	decide := func(r ProfileRepair, decision, expected string) ProfileRepair {
		t.Helper()
		r, err := f.st.DecideProfileRepair(f.ctx, f.user, r.ID, decision, expected)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	no := propose("Not this one.")
	decide(no, "reject", no.BeforeFingerprint)
	yes := propose("Builds invented services.")
	applied := decide(yes, "apply", yes.BeforeFingerprint)
	decide(yes, "restore", applied.AppliedFingerprint)
	// A decision that fails leaves no trace.
	if _, err := f.st.DecideProfileRepair(f.ctx, f.user, yes.ID, "restore", applied.AppliedFingerprint); !errors.Is(err, ErrRepairConflict) {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range f.timeline(t, entry.ApplicationID).Events {
		if strings.HasPrefix(e.Kind, "correction_") {
			got = append(got, e.Kind+" by "+e.Actor)
			if e.Detail != "" || !strings.HasPrefix(e.ID, "profile_repair:"+no.ID) && !strings.HasPrefix(e.ID, "profile_repair:"+yes.ID) {
				t.Errorf("%+v", e)
			}
		}
	}
	if want := []string{"correction_proposed by agent", "correction_rejected by user", "correction_proposed by agent", "correction_applied by user", "correction_restored by user"}; !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

// A decision comes before what it changes: the approval it takes back, and the
// corrected facts the application is held back for.
func TestACorrectionComesBeforeItsConsequencesPostgres(t *testing.T) {
	f := newOutboxFixture(t, "timeline-consequences")
	entry := f.approved(t)
	propose := func(years string) ProfileRepair {
		t.Helper()
		r, err := f.st.ProposeProfileUpdate(f.ctx, f.user, map[string]json.RawMessage{"years_experience": json.RawMessage(years)}, RepairByBrowser, func(*models.Profile) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	var ids []string
	kinds := func(limit int) (out []string, total int) {
		t.Helper()
		got, err := f.st.ApplicationTimeline(f.ctx, f.user, entry.ApplicationID, limit)
		if err != nil {
			t.Fatal(err)
		}
		ids = nil
		for _, e := range got.Events {
			out, ids = append(out, e.Kind), append(ids, e.ID)
		}
		return out, got.Total
	}
	r := propose("23")
	applied, err := f.st.DecideProfileRepair(f.ctx, f.user, r.ID, "apply", r.BeforeFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	got, total := kinds(4)
	if len(got) != 4 || got[0] != "correction_proposed" || got[1] != "correction_applied" || !slices.Contains(got[2:], eventWithdrawn) || !slices.Contains(got[2:], eventCorrected) {
		t.Fatalf("applying: %v", got)
	}
	if _, err = f.st.DecideProfileRepair(f.ctx, f.user, r.ID, "restore", applied.AppliedFingerprint); err != nil {
		t.Fatal(err)
	}
	if got, _ = kinds(2); !slices.Equal(got, []string{"correction_restored", eventCorrected}) {
		t.Fatalf("taking back: %v", got)
	}
	// Many decisions later the newest ones are still the ones returned.
	rejected := []string{}
	for range 6 {
		r := propose("24")
		rejected = append(rejected, r.ID)
		if _, err := f.st.DecideProfileRepair(f.ctx, f.user, r.ID, "reject", r.BeforeFingerprint); err != nil {
			t.Fatal(err)
		}
	}
	got, now := kinds(3)
	if now != total+2+12 || !slices.Equal(got, []string{"correction_rejected", "correction_proposed", "correction_rejected"}) ||
		!strings.Contains(ids[0], rejected[4]) || !strings.Contains(ids[1], rejected[5]) || !strings.Contains(ids[2], rejected[5]) {
		t.Fatalf("%v %v of %d, had %d, rejected %v", got, ids, now, total, rejected)
	}
}

// Migration 050 gives applications from before it the times that are stored,
// once, and works out no others.
func TestStoredTimesBecomeEventsOncePostgres(t *testing.T) {
	st := accountStore(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, "timeline-backfill@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	cv := `{"document_id":"0a1b2c3d-0000-4000-8000-0123456789ab","filename":"code 482913.pdf","fingerprint":"abc"}`
	applications := map[string]string{}
	for name, set := range map[string]string{
		"waiting":     `status='ready'`,
		"sent":        `status='sent', approved_at='2026-01-02', submit_attempted_at='2026-01-03', sent_at='2026-01-04', sent_cv='` + cv + `'`,
		"unconfirmed": `status='failed', approved_at='2026-01-02', submit_attempted_at='2026-01-03', error='No answer.', updated_at='2026-01-05'`,
		"not sent":    `status='failed', approved_at='2026-01-02', error='The form asks for "Your code 482913".', updated_at='2026-01-05'`,
		"cancelled":   `status='cancelled', updated_at='2026-01-05'`,
	} {
		job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "", "", "backfill-"+name, models.JobInput{Title: "Engineer", Company: "Example " + name, Description: "Build.", ApplyURL: "https://example.test/" + strings.ReplaceAll(name, " ", "-")})
		if err != nil {
			t.Fatal(err)
		}
		var id string
		if err := st.DB.QueryRow(ctx, `INSERT INTO applications(user_id,job_id) VALUES($1,$2) RETURNING id`, user.ID, job.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		applications[name] = id
		if _, err := st.DB.Exec(ctx, `INSERT INTO application_outbox(user_id,job_id,application_id,status,channel,created_at) VALUES($1,$2,$3,'ready','manual','2026-01-01')`, user.ID, job.ID, id); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(ctx, `UPDATE application_outbox SET `+set+` WHERE application_id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	migration, err := os.ReadFile("../../../../migrations/050_application_timeline.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := st.DB.Exec(ctx, string(migration)); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		"waiting":     "prepared:recorded",
		"sent":        "prepared:recorded approved:recorded send_attempted:attempted sent:accepted",
		"unconfirmed": "prepared:recorded approved:recorded send_attempted:attempted not_sent:unconfirmed",
		"not sent":    "prepared:recorded approved:recorded not_sent:failed",
		"cancelled":   "prepared:recorded",
	} {
		got, err := st.ApplicationTimeline(ctx, user.ID, applications[name], MaxTimeline)
		if err != nil || told(got) != want {
			t.Errorf("%s: %v\ngot  %s\nwant %s", name, err, told(got), want)
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), "482913") || strings.Contains(string(raw), "No answer.") {
			t.Errorf("%s shows a file name or an error: %s, %v", name, raw, err)
		}
	}
	var kept int
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM application_events WHERE user_id=$1 AND metadata::text LIKE '%482913%'`, user.ID).Scan(&kept); err != nil || kept != 0 {
		t.Errorf("%d events keep a text of the form or a file name, %v", kept, err)
	}
	if got, err := st.ApplicationTimeline(ctx, user.ID, applications["sent"], MaxTimeline); err != nil || got.Events[2].CV == nil || got.Events[2].CV.Fingerprint != "abc" {
		t.Errorf("the CV sent: %+v, %v", got.Events, err)
	}
}
