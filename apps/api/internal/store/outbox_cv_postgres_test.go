package store

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

type cvChoiceEnv struct {
	t    *testing.T
	ctx  context.Context
	st   *Store
	run  string
	user models.User
}

func newCVChoiceEnv(t *testing.T, tag string) *cvChoiceEnv {
	t.Helper()
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated throwaway database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e := &cvChoiceEnv{t: t, ctx: ctx, st: New(pool), run: tag + time.Now().Format("20060102150405.000000")}
	if e.user, err = e.st.CreateUser(ctx, e.run+"@example.test", "not a real hash"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, e.user.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM jobs WHERE company=$1`, "CV Choice "+e.run)
	})
	return e
}

func (e *cvChoiceEnv) cv(name string, approved bool) models.CVDocument {
	e.t.Helper()
	doc, err := e.st.SaveCV(e.ctx, e.user.ID, models.CVDocument{Kind: "tailored", Filename: name + ".pdf", Format: "pdf", Approved: approved, Fingerprint: name + e.run, Parsed: map[string]any{"tailored": map[string]any{"summary": "", "skills": []string{}, "experiences": []any{}}}}, []byte("%PDF "+name))
	if err != nil {
		e.t.Fatal(err)
	}
	return doc
}

func (e *cvChoiceEnv) entry(name, cvID string) models.OutboxEntry {
	e.t.Helper()
	job, err := e.st.CreateDiscoveredJob(e.ctx, e.user.ID, "", "", "", "", e.run+name, models.JobInput{Title: "Backend Engineer", Company: "CV Choice " + e.run, ApplyURL: "https://example.test/" + name + e.run})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.SaveJobMatch(e.ctx, e.user.ID, job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
		e.t.Fatal(err)
	}
	application, err := e.st.CreateApplication(e.ctx, e.user.ID, job.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	entry, err := e.st.SaveOutboxEntry(e.ctx, e.user.ID, models.OutboxEntry{JobID: job.ID, ApplicationID: application.ID, CVDocumentID: cvID, CVDecision: "reused", Status: models.OutboxReady, Answers: []models.OutboxAnswer{{Field: "resume", Source: "cv"}}})
	if err != nil {
		e.t.Fatal(err)
	}
	return entry
}

// Preparing an application takes a while. A CV the user chose meanwhile is
// never written over by what was composed without it.
func TestSaveOutboxEntryKeepsAChoiceMadeMeanwhilePostgres(t *testing.T) {
	e := newCVChoiceEnv(t, "meanwhile")
	first, second := e.cv("first", true), e.cv("second", true)
	entry := e.entry("job", first.ID)
	chosen, err := e.st.ChooseOutboxCV(e.ctx, e.user.ID, entry.ID, second.ID, entry.Version)
	if err != nil {
		t.Fatal(err)
	}
	for _, composed := range []models.OutboxEntry{
		{CVDocumentID: first.ID, CVDecision: "reused"},
		{CVDocumentID: first.ID, CVDecision: CVDecisionChosen},
		{CVDocumentID: second.ID, CVDecision: "reused"},
		{},
	} {
		composed.JobID, composed.Status, composed.CoverLetter = entry.JobID, models.OutboxReady, "another letter"
		if _, err := e.st.SaveOutboxEntry(e.ctx, e.user.ID, composed); !errors.Is(err, ErrOutboxCVChosen) {
			t.Fatalf("composed with %s %q: want a refusal, got %v", composed.CVDocumentID, composed.CVDecision, err)
		}
	}
	if now, err := e.st.OutboxEntry(e.ctx, e.user.ID, entry.ID); err != nil || now.CVDocumentID != second.ID || now.Version != chosen.Version || now.CoverLetter != "" {
		t.Fatalf("a refused save must change nothing: %+v, %v", now, err)
	}
	if _, err := e.st.SaveOutboxEntry(e.ctx, e.user.ID, models.OutboxEntry{JobID: entry.JobID, Status: models.OutboxReady, CVDocumentID: second.ID, CVDecision: CVDecisionChosen}); err != nil {
		t.Fatalf("composed with the chosen CV: %v", err)
	}
}

// An approval being withdrawn at the moment its CV is chosen is seen.
func TestChooseOutboxCVWaitsForAnApprovalChangePostgres(t *testing.T) {
	e := newCVChoiceEnv(t, "waits")
	first, second := e.cv("first", true), e.cv("second", true)
	entry := e.entry("job", first.ID)
	tx, err := e.st.DB.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `UPDATE cv_documents SET approved=false, approved_at=NULL WHERE id=$1`, second.ID); err != nil {
		t.Fatal(err)
	}
	type result struct {
		entry models.OutboxEntry
		err   error
	}
	done := make(chan result, 1)
	go func() {
		got, err := e.st.ChooseOutboxCV(e.ctx, e.user.ID, entry.ID, second.ID, entry.Version)
		done <- result{got, err}
	}()
	select {
	case got := <-done:
		t.Fatalf("the choice must wait for the approval change, got %+v", got)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.entry.Status != models.OutboxNeedsReview || !slices.Equal(got.entry.Blockers, []string{CVBlocker}) {
		t.Fatalf("the withdrawn approval must block, got %+v", got)
	}
}

// What was sent stays on record: the file's name and hash, in the entry and in
// the application history, also once the CV is deleted.
func TestSentCVOutlastsTheDocumentPostgres(t *testing.T) {
	e := newCVChoiceEnv(t, "outlasts")
	cv := e.cv("sent", true)
	entry := e.entry("job", cv.ID)
	send := func(claim OutboxClaim, sent bool) models.OutboxEntry {
		t.Helper()
		if _, err := e.st.DB.Exec(e.ctx, `UPDATE application_outbox SET status='sending', approved_at=now(), submit_attempted_at=NULL WHERE id=$1`, claim.Entry.ID); err != nil {
			t.Fatal(err)
		}
		var err error
		if claim.Entry, err = e.st.OutboxEntry(e.ctx, e.user.ID, claim.Entry.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.st.RecordSubmitAttempt(e.ctx, claim, &cv.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		if err := e.st.FinishOutboxSend(e.ctx, claim, sent, "refused"); err != nil {
			t.Fatal(err)
		}
		got, err := e.st.OutboxEntry(e.ctx, e.user.ID, claim.Entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	record := models.SentCV{DocumentID: cv.ID, Filename: "sent.pdf", Fingerprint: "hash-of-the-file"}
	if failed := send(OutboxClaim{UserID: e.user.ID, Entry: entry, CV: &record}, false); failed.SentCV != nil {
		t.Fatalf("a failed entry names no sent CV: %+v", failed.SentCV)
	}
	if got := send(OutboxClaim{UserID: e.user.ID, Entry: entry, CV: &record}, true); got.SentCV == nil || *got.SentCV != record {
		t.Fatalf("a sent entry names its file, got %+v", got.SentCV)
	}
	// Read as a user does: on another job of the same employer.
	next := e.entry("next", cv.ID)
	recorded := func() *models.HistoryCV {
		t.Helper()
		job, err := e.st.Job(e.ctx, e.user.ID, next.JobID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Job.ApplicationHistory != nil {
			for _, past := range job.Job.ApplicationHistory.Entries {
				if past.JobID == entry.JobID {
					return past.CV
				}
			}
		}
		t.Fatalf("the application is missing from the history: %+v", job.Job.ApplicationHistory)
		return nil
	}
	history := func() models.HistoryCV {
		t.Helper()
		cv := recorded()
		if cv == nil {
			t.Fatal("the history names no CV")
		}
		return *cv
	}
	want := models.HistoryCV{DocumentID: cv.ID, Filename: "sent.pdf", Fingerprint: "hash-of-the-file"}
	check := func(when string) {
		t.Helper()
		got := history()
		if got.VersionAt == "" {
			t.Fatalf("%s: the version's time is missing: %+v", when, got)
		}
		got.VersionAt = ""
		if got != want {
			t.Fatalf("%s: got %+v, want %+v", when, got, want)
		}
	}
	check("sent")
	// Uploaded again under another name, then deleted.
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE cv_documents SET filename='renamed.pdf' WHERE id=$1`, cv.ID); err != nil {
		t.Fatal(err)
	}
	check("renamed")
	if err := e.st.DeleteCV(e.ctx, e.user.ID, cv.ID); err != nil {
		t.Fatal(err)
	}
	check("deleted")
	if got, err := e.st.OutboxEntry(e.ctx, e.user.ID, entry.ID); err != nil || got.CV != nil || got.SentCV == nil || *got.SentCV != record || got.Status != models.OutboxSent {
		t.Fatalf("the sent entry keeps its record without the CV, got %+v, %v", got, err)
	}

	// A form that took no CV: none is named, though the entry carries one.
	older := e.cv("older", true)
	entry, cv = e.entry("before", older.ID), older
	if got := send(OutboxClaim{UserID: e.user.ID, Entry: entry}, true); got.SentCV == nil || *got.SentCV != (models.SentCV{}) || got.CVDocumentID != older.ID {
		t.Fatalf("want an empty record beside the carried CV, got %+v", got.SentCV)
	}
	if got := recorded(); got != nil {
		t.Fatalf("no CV was sent, but the history names %+v", got)
	}

	// Sent before this was recorded: the history still names the stored CV.
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE application_outbox SET sent_cv=NULL WHERE id=$1`, entry.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := e.st.OutboxEntry(e.ctx, e.user.ID, entry.ID); err != nil || got.SentCV != nil {
		t.Fatalf("nothing recorded, nothing named: %+v, %v", got.SentCV, err)
	}
	want = models.HistoryCV{DocumentID: older.ID, Filename: "older.pdf"}
	check("sent without a record")
}

// Two first preparations at once: the one that stores last found no entry,
// yet a CV the user chose on the other's entry meanwhile stays, and without a
// choice the replaced CV is reported.
func TestFirstPreparationsAtOnceSeeEachOtherPostgres(t *testing.T) {
	for _, decision := range []string{CVDecisionChosen, "reused"} {
		e := newCVChoiceEnv(t, "at-once-"+decision)
		first, second := e.cv("first", true), e.cv("second", true)
		job, err := e.st.CreateDiscoveredJob(e.ctx, e.user.ID, "", "", "", "", e.run, models.JobInput{Title: "Backend Engineer", Company: "CV Choice " + e.run, ApplyURL: "https://example.test/" + e.run})
		if err != nil {
			t.Fatal(err)
		}
		tx, err := e.st.DB.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(e.ctx)
		if _, err := tx.Exec(e.ctx, `INSERT INTO application_outbox(user_id,job_id,status,cv_document_id,cv_decision) VALUES($1,$2,'ready',$3,$4)`, e.user.ID, job.ID, second.ID, decision); err != nil {
			t.Fatal(err)
		}
		type result struct {
			entry models.OutboxEntry
			err   error
		}
		done := make(chan result, 1)
		go func() {
			got, err := e.st.SaveOutboxEntry(e.ctx, e.user.ID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, CVDocumentID: first.ID, CVDecision: "reused"})
			done <- result{got, err}
		}()
		for waiting, deadline := false, time.Now().Add(10*time.Second); !waiting; time.Sleep(10 * time.Millisecond) {
			select {
			case got := <-done:
				t.Fatalf("%s: the save must wait for the other one, got %+v", decision, got)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the save never reached the other entry", decision)
			}
			if err := e.st.DB.QueryRow(e.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)) AND query LIKE '%INSERT INTO application_outbox%')`, int32(tx.Conn().PgConn().PID())).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(e.ctx); err != nil {
			t.Fatal(err)
		}
		got := <-done
		if decision == CVDecisionChosen {
			if !errors.Is(got.err, ErrOutboxCVChosen) {
				t.Fatalf("the choice must stand, got %+v", got)
			}
			continue
		}
		if got.err != nil || got.entry.CVDocumentID != first.ID || got.entry.Version != 2 || len(got.entry.Notices) != 1 || !strings.Contains(got.entry.Notices[0], "it was second.pdf") {
			t.Fatalf("the replaced CV must be reported, got %+v", got)
		}
	}
}

// Entries prepared before an unknown kind of role asked for a choice ask now.
func TestBlockUnclearRolesPostgres(t *testing.T) {
	e := newCVChoiceEnv(t, "unclear")
	cv := e.cv("cv", true)
	type row struct {
		title, status, decision string
		blocked                 bool
	}
	rows := map[string]row{
		"ready":     {"Payments Specialist", models.OutboxReady, "base", true},
		"approved":  {"Payments Specialist", models.OutboxApproved, "reused", true},
		"review":    {"Payments Specialist", models.OutboxNeedsReview, "generated", true},
		"undecided": {"Payments Specialist", models.OutboxReady, "", true},
		"chosen":    {"Payments Specialist", models.OutboxApproved, CVDecisionChosen, false},
		"known":     {"Backend Engineer", models.OutboxApproved, "base", false},
		"taken":     {"Payments Specialist", models.OutboxSending, "base", true},
		"posted":    {"Payments Specialist", models.OutboxSending, "base", false},
		"sent":      {"Payments Specialist", models.OutboxSent, "base", false},
		"failed":    {"Payments Specialist", models.OutboxFailed, "base", false},
		"cancelled": {"Payments Specialist", models.OutboxCancelled, "base", false},
	}
	entries := map[string]models.OutboxEntry{}
	for name, r := range rows {
		entry := e.entry(name, cv.ID)
		if _, err := e.st.DB.Exec(e.ctx, `UPDATE jobs SET title=$2 WHERE id=$1`, entry.JobID, r.title); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.DB.Exec(e.ctx, `UPDATE application_outbox SET status=$2, cv_decision=$3, approved_at=CASE WHEN $2 IN ('approved','sending','sent') THEN now() END, submit_attempted_at=CASE WHEN $4 THEN now() END WHERE id=$1`, entry.ID, r.status, r.decision, name == "posted"); err != nil {
			t.Fatal(err)
		}
		entries[name] = entry
	}
	if n, err := e.st.BlockUnclearRoles(e.ctx, "00000000-0000-0000-0000-000000000000"); err != nil || n != 0 {
		t.Fatalf("another user's run changed %d, %v", n, err)
	}
	for run, want := range []int64{5, 0} {
		if n, err := e.st.BlockUnclearRoles(e.ctx, e.user.ID); err != nil || n != want {
			t.Fatalf("run %d: changed %d, want %d, %v", run, n, want, err)
		}
		for name, r := range rows {
			got, err := e.st.OutboxEntry(e.ctx, e.user.ID, entries[name].ID)
			if err != nil {
				t.Fatal(err)
			}
			if !r.blocked {
				if got.Status != r.status || len(got.Blockers) != 0 || got.Version != entries[name].Version {
					t.Errorf("%s must stay as it is, got %s %q", name, got.Status, got.Blockers)
				}
				continue
			}
			told := slices.Contains(got.Notices, roleApprovalWithdrawn)
			if got.Status != models.OutboxNeedsReview || got.ApprovedAt != nil || !slices.Equal(got.Blockers, []string{RoleBlocker}) || told != (r.status == models.OutboxApproved || name == "taken") || got.Version != entries[name].Version+1 {
				t.Errorf("%s must wait for a choice, got %s %q %q", name, got.Status, got.Blockers, got.Notices)
			}
		}
	}
	// Approving the CV anew is not a choice either.
	for _, approved := range []bool{false, true} {
		if _, err := e.st.SetCVApproval(e.ctx, e.user.ID, cv.ID, approved); err != nil {
			t.Fatal(err)
		}
	}
	var held models.OutboxEntry
	for _, name := range []string{"taken", "approved"} {
		var err error
		if held, err = e.st.OutboxEntry(e.ctx, e.user.ID, entries[name].ID); err != nil {
			t.Fatal(err)
		}
		var refusal OutboxRefusal
		if _, err := e.st.ApproveOutboxEntry(e.ctx, e.user.ID, held.ID, held.Version); !errors.As(err, &refusal) || held.Status != models.OutboxNeedsReview {
			t.Fatalf("%s: approved without a choice: %s, %v", name, held.Status, err)
		}
	}
	if freed, err := e.st.ChooseOutboxCV(e.ctx, e.user.ID, held.ID, cv.ID, held.Version); err != nil || freed.Status != models.OutboxReady || len(freed.Blockers) != 0 {
		t.Fatalf("a choice frees it, got %s %q, %v", freed.Status, freed.Blockers, err)
	}
}

// Migration 040 rewords a stored blocker, so approving the CV still clears it.
func TestSentCVMigrationKeepsBlockersClearablePostgres(t *testing.T) {
	e := newCVChoiceEnv(t, "migrated")
	raw, err := os.ReadFile("../../../../migrations/040_sent_cv_file.sql")
	if err != nil {
		t.Fatal(err)
	}
	cv, err := e.st.SaveCV(e.ctx, e.user.ID, models.CVDocument{Kind: "base", Filename: "upload.pdf", Format: "pdf", Fingerprint: "upload" + e.run}, []byte("%PDF upload"))
	if err != nil {
		t.Fatal(err)
	}
	entry := e.entry("job", cv.ID)
	const before = "Your CV is no longer approved. Approve it again, or prepare this application again to attach another."
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE application_outbox SET status='needs_review', blockers=ARRAY['Another reason.',$2] WHERE id=$1`, entry.ID, before); err != nil {
		t.Fatal(err)
	}
	// Only the statement under test: the rest of the file locks tables other tests use.
	_, statement, found := strings.Cut(string(raw), "UPDATE application_outbox SET blockers")
	statement, _, ended := strings.Cut(statement, ";")
	if !found || !ended {
		t.Fatal("the migration no longer rewords the blocker")
	}
	for range 2 {
		if _, err := e.st.DB.Exec(e.ctx, "UPDATE application_outbox SET blockers"+statement); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := e.st.OutboxEntry(e.ctx, e.user.ID, entry.ID); err != nil || !slices.Equal(got.Blockers, []string{"Another reason.", BaseCVBlocker}) {
		t.Fatalf("the old wording should be replaced, got %q, %v", got.Blockers, err)
	}
	if _, err := e.st.SetCVApproval(e.ctx, e.user.ID, cv.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, err := e.st.OutboxEntry(e.ctx, e.user.ID, entry.ID); err != nil || !slices.Equal(got.Blockers, []string{"Another reason."}) {
		t.Fatalf("approving the CV clears its blocker alone, got %q, %v", got.Blockers, err)
	}
}
