package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

const choicePosting = "We build payment services with Go, PostgreSQL and Kafka."

// posting stores a job with this title, matched for the applicant.
func (a applicant) posting(title string) string {
	a.t.Helper()
	name := strings.ReplaceAll(strings.ToLower(title), " ", "-") + "-" + a.user.ID
	job, err := a.st.CreateDiscoveredJob(a.ctx, a.user.ID, "", "", "", "", "choice-"+name, models.JobInput{
		Title: title, Company: a.company(), ApplyURL: "https://jobs.example.test/" + name, Description: choicePosting,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	a.match(job.ID)
	return job.ID
}

func (a applicant) storedCV(kind, name, family string, approved bool) models.CVDocument {
	a.t.Helper()
	profile, err := a.st.Profile(a.ctx, a.user.ID)
	if err != nil {
		a.t.Fatal(err)
	}
	doc, err := a.st.SaveCV(a.ctx, a.user.ID, models.CVDocument{
		Kind: kind, Label: name, Filename: name + ".pdf", Format: "pdf", RoleFamily: family, Approved: approved,
		Technologies: answers.TechnologySignature(20, choicePosting), ExtractedText: "Go PostgreSQL Kafka", Fingerprint: "f0" + name + a.run,
		Parsed: map[string]any{"tailored": map[string]any{"name": profile.Name, "summary": "", "skills": []string{}, "experiences": []any{}}},
	}, []byte("%PDF-1.4 "+name))
	if err != nil {
		a.t.Fatal(err)
	}
	if approved {
		if _, err := a.st.SetCVApproval(a.ctx, a.user.ID, doc.ID, true); err != nil {
			a.t.Fatal(err)
		}
	}
	return doc
}

// choose attaches a CV as the web app does; a refusal is in the second value.
func (a applicant) choose(token, entryID, cvID string, version int64) (int, models.OutboxEntry, map[string]string) {
	a.t.Helper()
	w := call(a.t, a.h, http.MethodPost, "/api/outbox/"+entryID+"/cv", token, fmt.Sprintf(`{"cv_document_id":%q,"version":%d}`, cvID, version))
	var entry models.OutboxEntry
	refusal := map[string]string{}
	if w.Code == http.StatusOK {
		_ = json.Unmarshal(w.Body.Bytes(), &entry)
	} else {
		_ = json.Unmarshal(w.Body.Bytes(), &refusal)
	}
	return w.Code, entry, refusal
}

func (a applicant) read(entryID string) models.OutboxEntry {
	a.t.Helper()
	entry, err := a.st.OutboxEntry(a.ctx, a.user.ID, entryID)
	if err != nil {
		a.t.Fatal(err)
	}
	return entry
}

// settle clears what a job without a readable form always leaves, so the
// entry's status follows its CV alone.
func (a applicant) settle(entry models.OutboxEntry) models.OutboxEntry {
	a.t.Helper()
	left := slices.DeleteFunc(slices.Clone(entry.Blockers), func(b string) bool {
		return b != store.CVBlocker && b != store.BaseCVBlocker && b != store.RoleBlocker
	})
	status := models.OutboxReady
	if len(left) > 0 {
		status = models.OutboxNeedsReview
	}
	if _, err := a.st.DB.Exec(a.ctx, `UPDATE application_outbox SET blockers=$2, status=$3 WHERE id=$1`, entry.ID, left, status); err != nil {
		a.t.Fatal(err)
	}
	return a.read(entry.ID)
}

func noticed(entry models.OutboxEntry, words string) bool {
	return slices.ContainsFunc(entry.Notices, func(n string) bool { return strings.Contains(n, words) })
}

// Applications in different role families carry different approved CVs, and
// the user can put any of their CVs on any of them. Another CV withdraws the
// approval; preparing the application again keeps the choice, whatever is
// uploaded or approved since. Skipped without JOBPILOT_TEST_DATABASE_URL.
func TestChooseOutboxCVPostgres(t *testing.T) {
	e := newComposeEnv(t, "choice", nil)
	ana := e.applicant("choice-ana")
	backendCV := ana.storedCV("tailored", "backend-cv", "backend", true)
	dataCV := ana.storedCV("tailored", "data-cv", "data", true)

	backendJob, dataJob := ana.posting("Backend Engineer"), ana.posting("Data Engineer")
	code, backend := ana.compose(backendJob)
	if code != http.StatusCreated || backend.CVDocumentID != backendCV.ID {
		t.Fatalf("the backend role should carry the backend CV, got %d %s", code, backend.CVDocumentID)
	}
	code, data := ana.compose(dataJob)
	if code != http.StatusCreated || data.CVDocumentID != dataCV.ID {
		t.Fatalf("the data role should carry the data CV, got %d %s", code, data.CVDocumentID)
	}
	if data.CV == nil || data.CV.Fingerprint != dataCV.Fingerprint || data.CV.RoleFamily != "data" || data.CV.Label != "data-cv" {
		t.Fatalf("the entry should name its exact CV: %+v", data.CV)
	}

	// Approved with one CV, then given another: the approval is gone.
	backend = ana.settle(backend)
	approved, err := ana.st.ApproveOutboxEntry(ana.ctx, ana.user.ID, backend.ID, backend.Version)
	if err != nil || approved.Status != models.OutboxApproved {
		t.Fatalf("approve: %v, %+v", err, approved)
	}
	code, same, _ := ana.choose(ana.session, backend.ID, backendCV.ID, backend.Version)
	if code != http.StatusOK || same.Status != models.OutboxApproved || same.ApprovedAt == nil || !same.ApprovedAt.Equal(*approved.ApprovedAt) || same.CVDecision != store.CVDecisionChosen {
		t.Fatalf("choosing the CV it already carries keeps the approval, got %d %+v", code, same)
	}
	code, switched, _ := ana.choose(ana.session, backend.ID, dataCV.ID, same.Version)
	if code != http.StatusOK || switched.CVDocumentID != dataCV.ID || switched.CV == nil || switched.CV.Fingerprint != dataCV.Fingerprint {
		t.Fatalf("the chosen CV should be attached, got %d %+v", code, switched)
	}
	if switched.Status != models.OutboxReady || switched.ApprovedAt != nil || !noticed(switched, store.CVChoiceNotice) || switched.Job == nil {
		t.Fatalf("another CV must withdraw the approval and say so, got %s %v %q", switched.Status, switched.ApprovedAt, switched.Notices)
	}
	w := call(t, e.h, http.MethodPost, "/api/outbox/"+backend.ID+"/approve", ana.session, fmt.Sprintf(`{"version":%d}`, same.Version))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), OutboxChangedCode) {
		t.Fatalf("an approval of what was shown before the change must be refused, got %d %s", w.Code, w.Body)
	}
	if other := ana.read(data.ID); other.CVDocumentID != dataCV.ID || other.Version != data.Version {
		t.Fatalf("another application must not change: %+v", other)
	}

	// Prepared again: the choice stands, also against a newer approved upload
	// that fits, and there is no change to report.
	ana.storedCV("base", "upload", "backend", true)
	for range 2 {
		code, again := ana.compose(backendJob)
		if code != http.StatusCreated || again.CVDocumentID != dataCV.ID || again.CVDecision != store.CVDecisionChosen || noticed(again, "replaced its CV") {
			t.Fatalf("preparing again must keep the chosen CV, got %d %s %s %q", code, again.CVDocumentID, again.CVDecision, again.Notices)
		}
	}

	// One not approved blocks, by its kind, until it is approved.
	for kind, blocker := range map[string]string{"tailored": store.CVBlocker, "base": store.BaseCVBlocker} {
		draft := ana.storedCV(kind, "draft-"+kind, "backend", false)
		now := ana.settle(ana.read(backend.ID))
		code, held, _ := ana.choose(ana.session, backend.ID, draft.ID, now.Version)
		if code != http.StatusOK || held.Status != models.OutboxNeedsReview || !slices.Equal(held.Blockers, []string{blocker}) {
			t.Fatalf("an unapproved %s CV must block, got %d %s %q", kind, code, held.Status, held.Blockers)
		}
		if _, again := ana.compose(backendJob); again.CVDocumentID != draft.ID || !slices.Contains(again.Blockers, blocker) {
			t.Fatalf("preparing again keeps the unapproved choice and its blocker, got %s %q", again.CVDocumentID, again.Blockers)
		}
		ana.settle(ana.read(backend.ID))
		if _, err := ana.st.SetCVApproval(ana.ctx, ana.user.ID, draft.ID, true); err != nil {
			t.Fatal(err)
		}
		if freed := ana.read(backend.ID); freed.Status != models.OutboxReady || len(freed.Blockers) != 0 {
			t.Fatalf("approving the chosen CV should free the entry, got %s %q", freed.Status, freed.Blockers)
		}

		// Unapproved once more, then an approved one chosen instead.
		if _, err := ana.st.SetCVApproval(ana.ctx, ana.user.ID, draft.ID, false); err != nil {
			t.Fatal(err)
		}
		blocked := ana.read(backend.ID)
		if !slices.Equal(blocked.Blockers, []string{blocker}) {
			t.Fatalf("withdrawing the CV's approval should block, got %q", blocked.Blockers)
		}
		if code, freed, _ := ana.choose(ana.session, backend.ID, backendCV.ID, blocked.Version); code != http.StatusOK || freed.Status != models.OutboxReady || len(freed.Blockers) != 0 {
			t.Fatalf("an approved CV should replace the blocked one, got %d %s %q", code, freed.Status, freed.Blockers)
		}
	}
}

func TestChooseOutboxCVRefusalsPostgres(t *testing.T) {
	e := newComposeEnv(t, "choice refused", nil)
	ana, bob := e.applicant("choice-refused-ana"), e.applicant("choice-refused-bob")
	mine := ana.storedCV("tailored", "mine", "backend", true)
	other := ana.storedCV("tailored", "other", "data", true)
	theirs := bob.storedCV("tailored", "theirs", "backend", true)
	_, entry := ana.compose(ana.posting("Backend Engineer"))
	if _, entry = ana.compose(entry.JobID); entry.CVDocumentID != mine.ID || entry.Version != 2 {
		t.Fatalf("setup: %+v", entry)
	}
	agent, _, err := e.st.CreateAgentToken(e.ctx, ana.user.ID, "choice", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what, token, entry, cv string
		version                int64
		want                   int
		code                   string
	}{
		{"nobody signed in", "", entry.ID, other.ID, entry.Version, http.StatusUnauthorized, ""},
		{"an agent token", agent, entry.ID, other.ID, entry.Version, http.StatusForbidden, ""},
		{"another user", bob.session, entry.ID, theirs.ID, entry.Version, http.StatusNotFound, ""},
		{"another user, an older version", bob.session, entry.ID, theirs.ID, entry.Version - 1, http.StatusNotFound, ""},
		{"another user's CV", ana.session, entry.ID, theirs.ID, entry.Version, http.StatusNotFound, ""},
		{"a CV id that is none", ana.session, entry.ID, "nonsense", entry.Version, http.StatusNotFound, ""},
		{"an entry id that is none", ana.session, "nonsense", other.ID, entry.Version, http.StatusNotFound, ""},
		{"an older version", ana.session, entry.ID, other.ID, entry.Version - 1, http.StatusConflict, OutboxChangedCode},
		{"a version not reached", ana.session, entry.ID, other.ID, entry.Version + 1, http.StatusConflict, OutboxChangedCode},
		{"no version", ana.session, entry.ID, other.ID, 0, http.StatusUnprocessableEntity, ""},
		{"no CV", ana.session, entry.ID, "", entry.Version, http.StatusUnprocessableEntity, ""},
	} {
		code, _, refusal := ana.choose(c.token, c.entry, c.cv, c.version)
		if code != c.want || refusal["code"] != c.code || (refusal["error"] == "" && c.want != http.StatusUnauthorized) {
			t.Errorf("%s: want %d %q, got %d %q", c.what, c.want, c.code, code, refusal)
		}
	}
	for _, body := range []string{`{`, `[]`, `{"cv_document_id":"` + other.ID + `","version":1,"approve":true}`, `{"cv_document_id":"` + other.ID + `","version":1}{}`} {
		if w := call(t, e.h, http.MethodPost, "/api/outbox/"+entry.ID+"/cv", ana.session, body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", body, w.Code)
		}
	}
	if now := ana.read(entry.ID); now.CVDocumentID != mine.ID || now.Version != entry.Version || now.CVDecision != entry.CVDecision {
		t.Fatalf("a refusal must change nothing: %+v", now)
	}

	for _, status := range []string{models.OutboxSending, models.OutboxSent, models.OutboxFailed, models.OutboxCancelled} {
		if _, err := e.st.DB.Exec(e.ctx, `UPDATE application_outbox SET status=$2 WHERE id=$1`, entry.ID, status); err != nil {
			t.Fatal(err)
		}
		if code, _, refusal := ana.choose(ana.session, entry.ID, other.ID, entry.Version); code != http.StatusConflict || refusal["error"] == "" {
			t.Errorf("a %s entry keeps its CV, got %d %q", status, code, refusal)
		}
		// Nor does its state show to anyone else.
		for _, version := range []int64{entry.Version, entry.Version + 1} {
			if code, _, _ := ana.choose(bob.session, entry.ID, theirs.ID, version); code != http.StatusNotFound {
				t.Errorf("another user's choice on a %s entry: want 404, got %d", status, code)
			}
		}
		if now := ana.read(entry.ID); now.CVDocumentID != mine.ID || now.Status != status {
			t.Fatalf("a refused choice on a %s entry changed it: %+v", status, now)
		}
	}
}

// JobPilot cannot tell the role of every title. Whatever CV such a job gets,
// uploaded, reused or written for it, waits until the user chooses it.
func TestUnclearRoleBlocksPickedCVPostgres(t *testing.T) {
	e := newComposeEnv(t, "unclear", nil)
	const unclear = "Payments Specialist"
	if family := answers.RoleFamily(unclear); family != answers.RoleGeneral {
		t.Fatalf("setup: %q is %s", unclear, family)
	}
	for _, kind := range []string{"base", "tailored"} {
		a := e.applicant("unclear-" + kind)
		cv := a.storedCV(kind, "picked", answers.RoleGeneral, true)
		job := a.posting(unclear)
		_, entry := a.compose(job)
		if entry.CVDocumentID != cv.ID || !slices.Contains(entry.Blockers, store.RoleBlocker) || entry.Status != models.OutboxNeedsReview {
			t.Fatalf("%s: a CV picked for an unclear role must block, got %s %q", kind, entry.CVDocumentID, entry.Blockers)
		}
		if _, entry = a.compose(job); !slices.Contains(entry.Blockers, store.RoleBlocker) {
			t.Fatalf("%s: preparing again must not clear the blocker, got %q", kind, entry.Blockers)
		}
		entry = a.settle(entry)
		if _, err := a.st.ApproveOutboxEntry(a.ctx, a.user.ID, entry.ID, entry.Version); err == nil {
			t.Fatalf("%s: approved with the blocker standing", kind)
		}
		code, entry, _ := a.choose(a.session, entry.ID, cv.ID, entry.Version)
		if code != http.StatusOK || len(entry.Blockers) != 0 || entry.Status != models.OutboxReady {
			t.Fatalf("%s: choosing that CV clears the blocker, got %d %q", kind, code, entry.Blockers)
		}
		if _, entry = a.compose(job); slices.Contains(entry.Blockers, store.RoleBlocker) || entry.CVDocumentID != cv.ID {
			t.Fatalf("%s: a chosen CV needs no second choice, got %q", kind, entry.Blockers)
		}
	}

	// No CV yet: one is written for the posting. Approving it is not a choice.
	a := e.applicant("unclear-written")
	job := a.posting(unclear)
	_, entry := a.compose(job)
	if entry.CVDecision != decisionGenerated || !slices.Contains(entry.Blockers, store.CVBlocker) || !slices.Contains(entry.Blockers, store.RoleBlocker) {
		t.Fatalf("a CV written for the posting waits for approval and a choice, got %s %q", entry.CVDecision, entry.Blockers)
	}
	if _, err := a.st.SetCVApproval(a.ctx, a.user.ID, entry.CVDocumentID, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if entry = a.read(entry.ID); slices.Contains(entry.Blockers, store.CVBlocker) || !slices.Contains(entry.Blockers, store.RoleBlocker) {
			t.Fatalf("approved, it still waits for the choice, got %q", entry.Blockers)
		}
		if code, again := a.compose(job); code != http.StatusCreated || again.CVDocumentID != entry.CVDocumentID || !slices.Contains(again.Blockers, store.RoleBlocker) {
			t.Fatalf("prepared again it keeps its approved CV and the blocker, got %d %s %q", code, again.CVDocumentID, again.Blockers)
		}
	}
	entry = a.settle(a.read(entry.ID))
	if code, chosen, _ := a.choose(a.session, entry.ID, entry.CVDocumentID, entry.Version); code != http.StatusOK || chosen.Status != models.OutboxReady {
		t.Fatalf("the choice frees it, got %d %s %q", code, chosen.Status, chosen.Blockers)
	}
	// Another opening with the same title at the same employer is another job.
	twin, err := a.st.CreateDiscoveredJob(a.ctx, a.user.ID, "", "", "", "", "choice-twin-"+a.user.ID, models.JobInput{
		Title: unclear, Company: a.company(), Location: "Porto", ApplyURL: "https://jobs.example.test/twin-" + a.user.ID, Description: choicePosting,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.match(twin.ID)
	if _, next := a.compose(twin.ID); next.JobID == job || next.CVDocumentID != entry.CVDocumentID || !slices.Contains(next.Blockers, store.RoleBlocker) {
		t.Fatalf("a CV written for the other opening blocks here, got %s %q", next.CVDocumentID, next.Blockers)
	}
}

// Every stored CV can be reached, a hundred at a time.
func TestCVListReadsPastAHundredPostgres(t *testing.T) {
	e := newComposeEnv(t, "cv pages", nil)
	ana, bob := e.applicant("cv-pages-ana"), e.applicant("cv-pages-bob")
	theirs := bob.storedCV("base", "theirs", "backend", true)
	if _, err := e.st.DB.Exec(e.ctx, `INSERT INTO cv_documents(user_id,kind,filename,format,data,fingerprint,approved,created_at)
		SELECT $1,'base','cv-'||n||'.txt','text','test','page-'||n,true,now() FROM generate_series(1,101) n`, ana.user.ID); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, page := range []struct {
		query string
		want  int
	}{{"", 100}, {"?offset=100", 1}, {"?offset=101", 0}} {
		w := call(t, e.h, http.MethodGet, "/api/cv"+page.query, ana.session, "")
		var docs []models.CVDocument
		if err := json.Unmarshal(w.Body.Bytes(), &docs); err != nil || w.Code != http.StatusOK || docs == nil || len(docs) != page.want {
			t.Fatalf("%q: want %d CVs, got %d %d, %v", page.query, page.want, w.Code, len(docs), err)
		}
		for _, doc := range docs {
			if seen[doc.ID] || doc.ID == theirs.ID {
				t.Fatalf("%q: %s should not be on this page", page.query, doc.Filename)
			}
			seen[doc.ID] = true
		}
	}
	for _, query := range []string{"?offset=-1", "?offset=x", "?offset=1.5", "?offset=99999999999999999999"} {
		if w := call(t, e.h, http.MethodGet, "/api/cv"+query, ana.session, ""); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: want 422, got %d", query, w.Code)
		}
	}
}

// Where preparing again does pick another CV, the entry says which it was.
func TestPreparingAgainReportsAnotherCVPostgres(t *testing.T) {
	e := newComposeEnv(t, "replaced", nil)
	ana := e.applicant("replaced-ana")
	first := ana.storedCV("base", "first", "backend", true)
	job := ana.posting("Backend Engineer")
	_, entry := ana.compose(job)
	if entry.CVDocumentID != first.ID || noticed(entry, "replaced its CV") {
		t.Fatalf("the first time there is nothing to report, got %s %q", entry.CVDocumentID, entry.Notices)
	}
	if _, entry = ana.compose(job); noticed(entry, "replaced its CV") {
		t.Fatalf("the same CV is no change, got %q", entry.Notices)
	}
	second := ana.storedCV("base", "second", "backend", true)
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE cv_documents SET approved_at=approved_at-interval '1 day' WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	_, entry = ana.compose(job)
	if entry.CVDocumentID != second.ID || !noticed(entry, "replaced its CV: it was first.pdf (version f0first") {
		t.Fatalf("a replaced CV must be named, got %s %q", entry.CVDocumentID, entry.Notices)
	}
	code, back, _ := ana.choose(ana.session, entry.ID, first.ID, entry.Version)
	if code != http.StatusOK || noticed(back, "replaced its CV") || noticed(back, "had approved") {
		t.Fatalf("the user's own choice answers the notice, got %d %q", code, back.Notices)
	}
	if err := e.st.DeleteCV(e.ctx, ana.user.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	_, entry = ana.compose(job)
	if entry.CVDocumentID != second.ID || entry.CVDecision != decisionBase || !noticed(entry, "because the one it carried was deleted") {
		t.Fatalf("a deleted choice is replaced and reported, got %s %s %q", entry.CVDocumentID, entry.CVDecision, entry.Notices)
	}
}
