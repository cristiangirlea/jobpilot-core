package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"jobpilot/core/api/internal/cv"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

const changesBaseCV = `Ana Example
Backend Engineer

SUMMARY
Builds payment services.

SKILLS
Backend: Go, PostgreSQL

EXPERIENCE
Example Works | Backend Engineer | Lisbon, Portugal | Jan 2020 - Mar 2024
- Built Go services for card payments.
`

// changes reads a CV as the web app does.
func (a applicant) changes(id string) cvDetail {
	a.t.Helper()
	w := call(a.t, a.h, http.MethodGet, "/api/cv/"+id, a.session, "")
	var got cvDetail
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		a.t.Fatalf("reading CV %s: %d %s", id, w.Code, w.Body)
	}
	return got
}

func (a applicant) approveCV(id, body string) (int, string) {
	a.t.Helper()
	w := call(a.t, a.h, http.MethodPost, "/api/cv/"+id+"/approve", a.session, body)
	return w.Code, w.Body.String()
}

func (a applicant) base(name, text string) models.CVDocument {
	a.t.Helper()
	doc, err := a.st.SaveCV(a.ctx, a.user.ID, models.CVDocument{Kind: "base", Filename: name, Format: "txt", ExtractedText: text, Fingerprint: name + a.run}, []byte(text))
	if err != nil {
		a.t.Fatal(err)
	}
	return doc
}

// The review shows the exact wording that is approved, and wording prepared
// after a correction is another CV that waits for an approval of its own.
func TestATailoredCVShowsWhatItChangedPostgres(t *testing.T) {
	e := newComposeEnv(t, "changes", nil)
	ana, bob := e.applicant("changes-ana"), e.applicant("changes-bob")
	base := ana.base("base.txt", changesBaseCV)
	if got := ana.changes(base.ID); got.Changes != nil {
		t.Errorf("an uploaded CV changes nothing: %+v", got.Changes)
	}
	job := ana.posting("Backend Engineer")
	_, entry := ana.compose(job)
	got := ana.changes(entry.CVDocumentID)
	c := got.Changes
	if c == nil || c.Base.ID != base.ID || c.Base.Fingerprint != base.Fingerprint || c.Proposed.ID != entry.CVDocumentID || c.Proposed.Fingerprint != got.Fingerprint || len(c.Blockers)+len(c.Stale) != 0 {
		t.Fatalf("changes: %+v", c)
	}
	if !slices.ContainsFunc(c.Sections, func(s cv.SectionChange) bool {
		return s.Title == "Summary" && s.Status == cv.SectionUnchanged && slices.Equal(s.Lines[0].Evidence, []cv.Evidence{{Source: cv.SourceCV, Text: "Builds payment services."}})
	}) {
		t.Errorf("sections: %+v", c.Sections)
	}
	if w := call(t, e.h, http.MethodGet, "/api/cv/"+entry.CVDocumentID, bob.session, ""); w.Code != http.StatusNotFound {
		t.Errorf("another account reads it: %d", w.Code)
	}
	if code, body := bob.approveCV(entry.CVDocumentID, `{"approved":true}`); code != http.StatusNotFound {
		t.Errorf("another account approves it: %d %s", code, body)
	}
	if code, body := ana.approveCV(entry.CVDocumentID, `{"approved":true}`); code != http.StatusOK {
		t.Fatalf("approve: %d %s", code, body)
	}
	entry = ana.settle(ana.read(entry.ID))
	if entry, err := ana.st.ApproveOutboxEntry(ana.ctx, ana.user.ID, entry.ID, entry.Version); err != nil || entry.Status != models.OutboxApproved {
		t.Fatalf("approve the application: %+v, %v", entry, err)
	}

	ana.correct("Builds card payment services.")
	if entry = ana.read(entry.ID); entry.Status == models.OutboxApproved || entry.ApprovedAt != nil {
		t.Errorf("a correction leaves the application approved: %+v", entry)
	}
	if stale := ana.changes(got.ID).Changes.Stale; len(stale) != 1 || !strings.Contains(stale[0], "corrected after") {
		t.Errorf("stale: %q", stale)
	}
	_, again := ana.compose(job)
	after := ana.changes(again.CVDocumentID)
	if after.ID == got.ID || after.Approved || len(after.Changes.Stale) != 0 || again.ApprovedAt != nil {
		t.Errorf("other wording is a CV of its own, not approved: %+v", after)
	}
	if first := ana.changes(got.ID); !first.Approved || first.ExtractedText != got.ExtractedText {
		t.Errorf("the approved CV changed: %+v", first)
	}

	next := ana.base("newer.txt", strings.Replace(changesBaseCV, "Backend: Go", "Backend: Rust, Go", 1))
	if stale := ana.changes(after.ID).Changes.Stale; len(stale) != 1 || !strings.Contains(stale[0], next.Filename) {
		t.Errorf("after a newer upload: %q", stale)
	}
}

// What nothing supports is refused with the reason, whoever asks, and can
// still have an approval taken away.
func TestAnUnsupportedTailoredCVIsNotApprovedPostgres(t *testing.T) {
	e := newComposeEnv(t, "unsupported", nil)
	ana := e.applicant("unsupported-ana")
	ana.base("base.txt", changesBaseCV)
	doc, err := e.st.SaveCV(e.ctx, ana.user.ID, models.CVDocument{Kind: "tailored", Filename: "t.pdf", Format: "pdf", Fingerprint: "t" + e.run,
		Parsed: map[string]any{"tailored": cv.Tailored{Name: "Ana Example", Summary: "Builds payment services. Leads a Kafka team."}}}, []byte("%PDF"))
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{}`, `{"approved":true}`} {
		code, answer := ana.approveCV(doc.ID, body)
		if code != http.StatusConflict || !strings.Contains(answer, `Leads a Kafka team.`) || strings.Contains(answer, "Builds payment") || !strings.Contains(answer, "Correct your profile") {
			t.Errorf("%s: %d %s", body, code, answer)
		}
	}
	if got := ana.changes(doc.ID); got.Approved || len(got.Changes.Blockers) != 1 || len(got.Changes.Stale) != 1 {
		t.Errorf("after the refusal: %+v", got.Changes)
	}
	if code, answer := ana.approveCV(doc.ID, `{"approved":false}`); code != http.StatusOK {
		t.Errorf("withdrawing: %d %s", code, answer)
	}
	// The user says it is so: the same CV can be approved.
	profile, err := e.st.Profile(e.ctx, ana.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Summary = "Leads a Kafka team."
	if err := e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
		t.Fatal(err)
	}
	if code, answer := ana.approveCV(doc.ID, `{"approved":true}`); code != http.StatusOK {
		t.Errorf("once the profile says it: %d %s", code, answer)
	}
	// One stored before its parts were kept cannot be compared.
	old := ana.storedCV("tailored", "old", "backend", false)
	ana.exec(`UPDATE cv_documents SET parsed='null' WHERE id=$1`, old.ID)
	if got := ana.changes(old.ID).Changes; got == nil || len(got.Blockers) != 1 || got.Sections == nil || got.Warnings == nil || got.Stale == nil {
		t.Errorf("an old CV: %+v", got)
	}
	if code, answer := ana.approveCV(old.ID, `{"approved":true}`); code != http.StatusConflict || !strings.Contains(answer, "cannot be compared") {
		t.Errorf("an old CV: %d %s", code, answer)
	}
	if code, _ := ana.approveCV("00000000-0000-4000-8000-000000000000", `{}`); code != http.StatusNotFound {
		t.Errorf("a CV that is not there: %d", code)
	}
}

// More years than are known are refused in the summary. In a role's line, where
// they may be somebody else's, the review names them and the user decides.
func TestOverstatedYearsAreRefusedOrNamedPostgres(t *testing.T) {
	e := newComposeEnv(t, "overstated", nil)
	ana := e.applicant("overstated-ana")
	profile, err := e.st.Profile(e.ctx, ana.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	profile.YearsExperience = 4
	if err := e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
		t.Fatal(err)
	}
	for i, x := range []struct {
		line, summary string
		code          int
	}{
		{"I have 12 years of experience delivering joint projects.", "", http.StatusOK},
		{"Hired an engineer with a minimum of 12 years of experience.", "", http.StatusOK},
		{"Built services.", "Engineer with 12 years of experience.", http.StatusConflict},
	} {
		profile.Summary = x.summary
		if err := e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
			t.Fatal(err)
		}
		role := models.WorkExperience{Title: "Engineer", Company: "Example Works", StartDate: "2020", EndDate: "2024", Description: "- " + x.line}
		if _, err := e.st.AddExperience(e.ctx, ana.user.ID, role); err != nil {
			t.Fatal(err)
		}
		doc, err := e.st.SaveCV(e.ctx, ana.user.ID, models.CVDocument{Kind: "tailored", Filename: "t.pdf", Format: "pdf", Fingerprint: fmt.Sprint("t", i, e.run),
			Parsed: map[string]any{"tailored": cv.Tailored{Summary: x.summary, Experiences: []cv.TailoredRole{{Title: role.Title, Company: role.Company, Period: "2020 - 2024", Bullets: []string{x.line}}}}}}, []byte("%PDF"))
		if err != nil {
			t.Fatal(err)
		}
		if w := call(t, e.h, http.MethodGet, "/api/cv/"+doc.ID, ana.session, ""); strings.Contains(w.Body.String(), "names 12 years of experience") != (x.summary == "") {
			t.Errorf("%q: the review says %s", x.line, w.Body)
		}
		code, answer := ana.approveCV(doc.ID, `{"approved":true}`)
		if code != x.code || code == http.StatusConflict && !strings.Contains(answer, "it states 12 years of experience") {
			t.Errorf("%q: %d %s", x.line, code, answer)
		}
		ana.exec(`DELETE FROM work_experiences WHERE user_id=$1`, ana.user.ID)
	}
}

// A correction waits while a CV is approved, so the approval is of what the
// profile said at that moment, and the next one is of the corrected profile.
func TestACorrectionWaitsForTheApprovalOfACVPostgres(t *testing.T) {
	e := newComposeEnv(t, "approval", nil)
	ana := e.applicant("approval-ana")
	profile, err := e.st.Profile(e.ctx, ana.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Summary = "Leads a Kafka team."
	if err := e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
		t.Fatal(err)
	}
	doc, err := e.st.SaveCV(e.ctx, ana.user.ID, models.CVDocument{Kind: "tailored", Filename: "t.pdf", Format: "pdf", Fingerprint: "t" + e.run,
		Parsed: map[string]any{"tailored": cv.Tailored{Summary: profile.Summary}}}, []byte("%PDF"))
	if err != nil {
		t.Fatal(err)
	}
	corrected, proposal := make(chan struct{}), ana.propose("Builds payment services.")
	racing := poolStore(t, e.st, func(c *pgxpool.Config) {
		c.ConnConfig.Tracer = &beforeQuery{sql: "UPDATE cv_documents\n\t\tSET approved", do: func() {
			go func() { defer close(corrected); ana.accept(proposal) }()
			e.locksProfile(ana.user.ID)
			select {
			case <-corrected:
				t.Error("the correction did not wait")
			default:
			}
		}}
	})
	if approved, err := racing.ApproveCV(e.ctx, ana.user.ID, doc.ID); err != nil || !approved.Approved {
		t.Fatalf("approving: %v, %v", approved.Approved, err)
	}
	<-corrected
	if got := ana.changes(doc.ID); len(got.Changes.Blockers) != 1 {
		t.Errorf("after the correction: %+v", got.Changes)
	}
	if code, answer := ana.approveCV(doc.ID, `{"approved":true}`); code != http.StatusConflict || !strings.Contains(answer, "Leads a Kafka team.") {
		t.Errorf("approving it again: %d %s", code, answer)
	}
}

// locksProfile fails unless another session holds the user's profile lock, as
// a session of another process would find it.
func (e *composeEnv) locksProfile(userID string) {
	e.t.Helper()
	var free bool
	if err := e.st.DB.QueryRow(e.ctx, `SELECT pg_try_advisory_xact_lock_shared(hashtextextended('profile:'||$1::text,0))`, userID).Scan(&free); err != nil || free {
		e.t.Errorf("the profile can be read and changed meanwhile: %v, %v", free, err)
	}
}

// uploadChanges are the ways the CVs that a tailored one is compared with change.
var uploadChanges = map[string]func(applicant, models.CVDocument) error{
	"a deletion": func(a applicant, base models.CVDocument) error { return a.st.DeleteCV(a.ctx, a.user.ID, base.ID) },
	"an upload": func(a applicant, _ models.CVDocument) error {
		_, err := a.st.SaveCV(a.ctx, a.user.ID, models.CVDocument{Kind: "base", Filename: "next.txt", Format: "txt", ExtractedText: "Ana Example", Fingerprint: "next" + a.run}, []byte("next"))
		return err
	},
	"another upload's approval": func(a applicant, _ models.CVDocument) error {
		var id string
		err := a.st.DB.QueryRow(a.ctx, `SELECT id FROM cv_documents WHERE user_id=$1 AND filename='other.txt'`, a.user.ID).Scan(&id)
		if err == nil {
			_, err = a.st.SetCVApproval(a.ctx, a.user.ID, id, true)
		}
		return err
	},
}

// The uploads a CV is compared with neither come nor go while it is approved,
// and an approval that changes which of them counts waits too.
func TestTheUploadsWaitForTheApprovalOfACVPostgres(t *testing.T) {
	for name, change := range uploadChanges {
		t.Run(name, func(t *testing.T) {
			e := newComposeEnv(t, "uploads", nil)
			ana := e.applicant("uploads-ana")
			ana.base("other.txt", "Ana Example")
			base := ana.base("base.txt", strings.Replace(changesBaseCV, "Builds payment services.", "Leads a Kafka team.", 1))
			// No parent is stored, so the newest upload stands in for it.
			doc, err := e.st.SaveCV(e.ctx, ana.user.ID, models.CVDocument{Kind: "tailored", Filename: "t.pdf", Format: "pdf", Fingerprint: "t" + e.run,
				Parsed: map[string]any{"tailored": cv.Tailored{Summary: "Leads a Kafka team."}}}, []byte("%PDF"))
			if err != nil {
				t.Fatal(err)
			}
			racing := poolStore(t, e.st, func(c *pgxpool.Config) {
				c.ConnConfig.Tracer = &beforeQuery{sql: "UPDATE cv_documents\n\t\tSET approved", do: func() { e.locksProfile(ana.user.ID) }}
			})
			if approved, err := racing.ApproveCV(e.ctx, ana.user.ID, doc.ID); err != nil || !approved.Approved {
				t.Fatalf("approving: %v, %v", approved.Approved, err)
			}
			// The change itself waits for a session that holds the lock, seen in the
			// database, and goes on once that one commits.
			tx, err := e.st.DB.Begin(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(e.ctx) }()
			if _, err := tx.Exec(e.ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('profile:'||$1::text,0))`, ana.user.ID); err != nil {
				t.Fatal(err)
			}
			changed := make(chan error, 1)
			go func() { changed <- change(ana, base) }()
			e.waitsForProfile(ana.user.ID)
			select {
			case err := <-changed:
				t.Errorf("%s did not wait: %v", name, err)
				changed <- err
			default:
			}
			if err := tx.Commit(e.ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-changed; err != nil {
				t.Fatal(err)
			}
			if got := ana.changes(doc.ID); len(got.Changes.Blockers) != 1 {
				t.Errorf("after %s: %+v", name, got.Changes)
			}
			if code, _ := ana.approveCV(doc.ID, `{"approved":true}`); code != http.StatusConflict {
				t.Errorf("approving it again: %d", code)
			}
		})
	}
}

// Writing the same CV again from a newer upload names that upload.
func TestATailoredCVNamesTheUploadItWasLastWrittenFromPostgres(t *testing.T) {
	e := newComposeEnv(t, "parent", nil)
	ana := e.applicant("parent-ana")
	first := ana.base("first.txt", changesBaseCV)
	job := ana.posting("Backend Engineer")
	_, entry := ana.compose(job)
	written := entry.CVDocumentID
	if got := ana.changes(written); got.ParentID != first.ID {
		t.Fatalf("written from %s, not %s", got.ParentID, first.ID)
	}
	second := ana.base("second.txt", changesBaseCV+" ")
	_, entry = ana.compose(job)
	if got := ana.changes(entry.CVDocumentID); got.ID != written || got.ParentID != second.ID || got.Changes.Base.ID != second.ID || len(got.Changes.Stale) != 0 {
		t.Errorf("written from %s, compared with %+v, stale %q", got.ParentID, got.Changes.Base, got.Changes.Stale)
	}
}

// refusedCV stores a tailored CV and returns the refusal of its approval.
func (a applicant) refusedCV(name string, tailored any) string {
	a.t.Helper()
	doc, err := a.st.SaveCV(a.ctx, a.user.ID, models.CVDocument{Kind: "tailored", Filename: name + ".pdf", Format: "pdf", Fingerprint: name + a.run,
		Parsed: map[string]any{"tailored": tailored}}, []byte("%PDF"))
	if err != nil {
		a.t.Fatal(err)
	}
	code, answer := a.approveCV(doc.ID, `{"approved":true}`)
	if stored, err := a.st.CV(a.ctx, a.user.ID, doc.ID); err != nil || code != http.StatusConflict || stored.Approved {
		a.t.Errorf("%s: %d %s, approved %v, %v", name, code, answer, stored.Approved, err)
	}
	return answer
}

func TestDatesAndYearsRefuseTheApprovalPostgres(t *testing.T) {
	e := newComposeEnv(t, "conflicts", nil)
	ana := e.applicant("conflicts-ana")
	// Without an uploaded CV the profile alone is asked.
	if answer := ana.refusedCV("nobase", cv.Tailored{Skills: []string{"Kafka"}}); !strings.Contains(answer, `nothing in your profile or CV says`) {
		t.Errorf("without a CV: %s", answer)
	}
	ana.base("base.txt", changesBaseCV)
	profile, err := e.st.Profile(e.ctx, ana.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	profile.YearsExperience = 4
	if err := e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddExperience(e.ctx, ana.user.ID, models.WorkExperience{Title: "Backend Engineer", Company: "Example Works", StartDate: "Jan 2017", EndDate: "Mar 2024"}); err != nil {
		t.Fatal(err)
	}
	if answer := ana.refusedCV("dates", cv.Tailored{Experiences: []cv.TailoredRole{{Title: "Backend Engineer", Company: "Example Works", Period: "Jan 2017 - Mar 2024"}}}); !strings.Contains(answer, "2017") || !strings.Contains(answer, "2020") {
		t.Errorf("dates: %s", answer)
	}
	if answer := ana.refusedCV("years", cv.Tailored{Summary: "12 years of experience."}); !strings.Contains(answer, "12 years") {
		t.Errorf("years: %s", answer)
	}
	if answer := ana.refusedCV("dotted", cv.Tailored{Summary: "12 years of Node.js experience."}); !strings.Contains(answer, "it states 12 years of experience") {
		t.Errorf("years of a dotted technology: %s", answer)
	}
	// Not even in the profile's own words.
	profile.Summary = "Backend engineer with 12 years of experience."
	if err := e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
		t.Fatal(err)
	}
	if answer := ana.refusedCV("stated", cv.Tailored{Summary: profile.Summary}); !strings.Contains(answer, "it states 12 years of experience") {
		t.Errorf("the profile's own words: %s", answer)
	}
	if answer := ana.refusedCV("unread", map[string]any{"summary": []int{1}}); !strings.Contains(answer, "Not every part of this CV could be read") {
		t.Errorf("unread: %s", answer)
	}
}

// An approval given before statements were checked, or before the sources
// changed, reaches no employer and no other application.
func TestAnApprovedCVThatNothingBacksAnymorePostgres(t *testing.T) {
	e := newComposeEnv(t, "withdrawn", nil)
	ana := e.applicant("withdrawn-ana")
	base := ana.base("base.txt", changesBaseCV)
	job := ana.posting("Backend Engineer")
	_, entry := ana.compose(job)
	written := entry.CVDocumentID
	if code, body := ana.approveCV(written, `{}`); code != http.StatusOK {
		t.Fatalf("approve: %d %s", code, body)
	}
	entry = ana.settle(ana.read(entry.ID))
	if list, err := e.st.ApprovedTailoredCVs(e.ctx, ana.user.ID, "backend", 20); err != nil || len(list) != 1 {
		t.Fatalf("a CV with its evidence is reused: %d, %v", len(list), err)
	}
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE cv_documents SET parsed=jsonb_set(parsed,'{tailored,summary}','"Leads a Kafka team."') WHERE id=$1`, written); err != nil {
		t.Fatal(err)
	}
	if list, err := e.st.ApprovedTailoredCVs(e.ctx, ana.user.ID, "backend", 20); err != nil || len(list) != 0 {
		t.Errorf("reused: %+v, %v", list, err)
	}
	if _, err := ana.st.ApproveOutboxEntry(ana.ctx, ana.user.ID, entry.ID, entry.Version); err == nil || !strings.Contains(err.Error(), "Leads a Kafka team.") {
		t.Errorf("the application is approved with it: %v", err)
	}
	// Its review says so before anybody tries.
	says := func(list []string) (n int) {
		for _, text := range list {
			if strings.Contains(text, "Leads a Kafka team.") {
				n++
			}
		}
		return n
	}
	if got, err := e.st.ReviewOutboxEntry(e.ctx, ana.user.ID, entry.ID); err != nil || says(got.Blockers) != 0 || says(got.Review.Refusals) != 1 {
		t.Errorf("reviewed: %q, %+v, %v", got.Blockers, got.Review, err)
	}

	// Another posting gives the same file. That application is held back with the
	// reason; the first one and the CV keep their approval.
	ana.exec(`UPDATE application_outbox SET status='approved', approved_at=now() WHERE id=$1`, entry.ID)
	refused := func(e models.OutboxEntry) bool {
		return e.Status == models.OutboxNeedsReview && slices.ContainsFunc(e.Blockers, func(b string) bool { return strings.Contains(b, "Leads a Kafka team.") }) && !slices.Contains(e.Blockers, store.CVBlocker)
	}
	_, other := ana.compose(ana.posting("Backend Developer"))
	if other.CVDocumentID != written || !refused(other) {
		t.Errorf("prepared with it: %s, %q", other.Status, other.Blockers)
	}
	if got, err := e.st.ReviewOutboxEntry(e.ctx, ana.user.ID, other.ID); err != nil || says(got.Blockers) != 1 || says(got.Review.Refusals) != 0 {
		t.Errorf("reviewed with its blocker: %q, %+v, %v", got.Blockers, got.Review, err)
	}
	stands := func(what string) {
		t.Helper()
		doc, err := e.st.CV(e.ctx, ana.user.ID, written)
		if first := ana.read(entry.ID); err != nil || !doc.Approved || first.Status != models.OutboxApproved || !slices.Equal(first.Blockers, entry.Blockers) {
			t.Errorf("%s: the CV is approved %v, the first application is %s with %q, %v", what, doc.Approved, first.Status, first.Blockers, err)
		}
	}
	stands("after preparing another")
	// Choosing it is the user's to do, and is held back the same way, also once
	// it is prepared again.
	code, chosen, _ := ana.choose(ana.session, other.ID, written, ana.read(other.ID).Version)
	if code != http.StatusOK || !refused(chosen) || len(chosen.Blockers) != len(other.Blockers) {
		t.Errorf("chosen: %d %s, %q", code, chosen.Status, chosen.Blockers)
	}
	if _, again := ana.compose(other.JobID); again.CVDecision != store.CVDecisionChosen || !refused(again) {
		t.Errorf("chosen and prepared again: %s, %q", again.Status, again.Blockers)
	}
	stands("after choosing it for another")
	// Nor is it taken from an earlier application.
	doc, err := e.st.CV(e.ctx, ana.user.ID, written)
	if err != nil {
		t.Fatal(err)
	}
	past := ana.sent("Platform Engineer", doc)
	before := ana.read(other.ID)
	if code, got := ana.reuse(ana.session, before, written, past.ApplicationID); code != http.StatusConflict || !strings.Contains(got.Error, "Leads a Kafka team.") {
		t.Errorf("reused from an earlier application: %d %q", code, got.Error)
	}
	if after := ana.read(other.ID); after.Version != before.Version || after.CVDocumentID != before.CVDocumentID || !slices.Equal(after.Blockers, before.Blockers) {
		t.Errorf("the refusal changed the application: %+v", after)
	}
	// Another CV for the application takes the reason away with it.
	backed := ana.storedCV("tailored", "backed", "backend", true)
	if code, got, _ := ana.choose(ana.session, other.ID, backed.ID, ana.read(other.ID).Version); code != http.StatusOK || refused(got) {
		t.Errorf("another CV: %d %q", code, got.Blockers)
	}
	if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, backed.ID, false); err != nil {
		t.Fatal(err)
	}
	// Preparing the first application again asks for a review of it alone.
	if _, again := ana.compose(job); again.CVDocumentID != written || !refused(again) {
		t.Errorf("prepared again: %s, %q", again.Status, again.Blockers)
	}
	if code, body := ana.approveCV(written, `{"approved":false}`); code != http.StatusOK {
		t.Errorf("withdrawing: %d %s", code, body)
	}

	// The CV it was written from is gone, and another account's never counts.
	if err := e.st.DeleteCV(e.ctx, ana.user.ID, base.ID); err != nil {
		t.Fatal(err)
	}
	if got := ana.changes(written); got.ParentID != "" || got.Changes.Base.Kind != cv.SourceProfile || len(got.Changes.Blockers) < 2 {
		t.Errorf("after the upload is deleted: parent %q, %+v", got.ParentID, got.Changes)
	}
	theirs := e.applicant("withdrawn-bob").base("theirs.txt", changesBaseCV)
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE cv_documents SET parent_id=$2 WHERE id=$1`, written, theirs.ID); err != nil {
		t.Fatal(err)
	}
	if c := ana.changes(written).Changes; c == nil || c.Base.Kind != cv.SourceProfile || c.Base.ID != "" || len(c.Blockers) < 2 {
		t.Errorf("compared with another account's CV: %+v", c)
	}
}

// An approved CV stored before its parts were kept is not used until its
// application is prepared again, which gives the same file its parts.
func TestAnApprovedCVWithoutItsPartsPostgres(t *testing.T) {
	e := newComposeEnv(t, "partless", nil)
	ana := e.applicant("partless-ana")
	ana.base("base.txt", changesBaseCV)
	job := ana.posting("Backend Engineer")
	_, entry := ana.compose(job)
	written := entry.CVDocumentID
	if code, body := ana.approveCV(written, `{}`); code != http.StatusOK {
		t.Fatalf("approve: %d %s", code, body)
	}
	entry = ana.settle(ana.read(entry.ID))
	ana.exec(`UPDATE cv_documents SET parsed=parsed-'tailored' WHERE id=$1`, written)
	if list, err := e.st.ApprovedTailoredCVs(e.ctx, ana.user.ID, "backend", 20); err != nil || len(list) != 0 {
		t.Errorf("reused: %+v, %v", list, err)
	}
	if _, err := e.st.ApproveOutboxEntry(e.ctx, ana.user.ID, entry.ID, entry.Version); err == nil || !strings.Contains(err.Error(), "cannot be compared") {
		t.Errorf("the application is approved with it: %v", err)
	}
	_, again := ana.compose(job)
	if got := ana.changes(written); again.CVDocumentID != written || !got.Approved || len(got.Changes.Blockers) != 0 || len(got.Changes.Sections) == 0 {
		t.Errorf("prepared again with %s: approved %v, %+v", again.CVDocumentID, got.Approved, got.Changes)
	}
	if again = ana.settle(again); again.Status != models.OutboxReady {
		t.Errorf("the application is %s, %q", again.Status, again.Blockers)
	}

	// The same for a CV the user chose, and for parts stored as nothing.
	code, chosen, _ := ana.choose(ana.session, again.ID, written, ana.read(again.ID).Version)
	if code != http.StatusOK || chosen.CVDecision != store.CVDecisionChosen {
		t.Fatalf("choosing it: %d %+v", code, chosen)
	}
	incomparable := func(e models.OutboxEntry) bool {
		return slices.ContainsFunc(e.Blockers, func(b string) bool { return strings.Contains(b, "cannot be compared") })
	}
	for _, missing := range []string{`parsed-'tailored'`, `jsonb_set(parsed,'{tailored}','null')`, `'null'`, `jsonb_set(parsed,'{tailored}','{}')`, `jsonb_set(parsed,'{tailored}','{"role_family":"backend"}')`,
		`jsonb_set(parsed,'{tailored}','{"summary":5,"skills":[],"experiences":"none"}')`} {
		ana.exec(`UPDATE cv_documents SET parsed=`+missing+` WHERE id=$1`, written)
		if code, answer := ana.approveCV(written, `{}`); code != http.StatusConflict || !strings.Contains(answer, "cannot be compared") {
			t.Errorf("%s: approved with %d %s", missing, code, answer)
		}
		_, again = ana.compose(job)
		if got := ana.changes(written); again.CVDocumentID != written || again.CVDecision != store.CVDecisionChosen || incomparable(again) || !got.Approved || len(got.Changes.Blockers) != 0 {
			t.Errorf("%s: prepared again with %s, %q, %+v", missing, again.CVDocumentID, again.Blockers, got.Changes)
		}
	}
	// Parts that say nothing beside a file that says something are none.
	ana.exec(`UPDATE cv_documents SET parsed=jsonb_set(parsed,'{tailored}','{"summary":"","skills":[],"experiences":[]}') WHERE id=$1`, written)
	if code, answer := ana.approveCV(written, `{}`); code != http.StatusConflict || !strings.Contains(answer, "cannot be compared") {
		t.Errorf("empty parts: approved with %d %s", code, answer)
	}
	before := ana.changes(written)
	_, again = ana.compose(job)
	if got := ana.changes(written); again.CVDocumentID != written || again.CVDecision != store.CVDecisionChosen || incomparable(again) || !got.Approved || got.Fingerprint != before.Fingerprint || len(got.Changes.Blockers) != 0 || len(got.Changes.Sections) == 0 {
		t.Errorf("empty parts: prepared again with %s %s, %q, %+v", again.CVDocumentID, again.CVDecision, again.Blockers, got.Changes)
	}
	// Parts that say something are kept as they are.
	ana.exec(`UPDATE cv_documents SET parsed=jsonb_set(parsed,'{tailored}','{"summary":"Leads a Kafka team.","skills":[],"experiences":[]}') WHERE id=$1`, written)
	ana.compose(job)
	if got := ana.changes(written); !strings.Contains(strings.Join(got.Changes.Blockers, ""), "Leads a Kafka team.") {
		t.Errorf("parts that say something were replaced: %+v", got.Changes)
	}
	// A chosen file that comes out otherwise stays the choice, held back.
	ana.exec(`UPDATE cv_documents SET parsed=parsed-'tailored', fingerprint='other' || id WHERE id=$1`, written)
	if _, again = ana.compose(job); again.CVDocumentID != written || again.CVDecision != store.CVDecisionChosen || !incomparable(again) {
		t.Errorf("another file: %s %s, %q", again.CVDocumentID, again.CVDecision, again.Blockers)
	}
}
