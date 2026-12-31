package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// fileCV stores an approved CV under the fingerprint of its bytes, as uploads do.
func (a applicant) fileCV(kind, name, family string) models.CVDocument {
	a.t.Helper()
	data := []byte("%PDF-1.4 " + name + a.run)
	sum := sha256.Sum256(data)
	doc, err := a.st.SaveCV(a.ctx, a.user.ID, models.CVDocument{Kind: kind, Label: name, Filename: name + ".pdf", Format: "pdf", RoleFamily: family, Fingerprint: hex.EncodeToString(sum[:]), Parsed: map[string]any{"tailored": map[string]any{"summary": "", "skills": []string{}, "experiences": []any{}}}}, data)
	if err == nil {
		doc, err = a.st.SetCVApproval(a.ctx, a.user.ID, doc.ID, true)
	}
	if err != nil {
		a.t.Fatal(err)
	}
	return doc
}

// sent makes an application for title as if it had been sent with cv.
func (a applicant) sent(title string, cv models.CVDocument) models.OutboxEntry {
	a.t.Helper()
	code, entry := a.compose(a.posting(title))
	if code != http.StatusCreated {
		a.t.Fatalf("compose %s: %d %+v", title, code, entry)
	}
	a.exec(`UPDATE application_outbox SET status='sent', cv_document_id=$2, sent_cv=jsonb_build_object('document_id',$3::text,'filename',$4::text,'fingerprint',$5::text) WHERE id=$1`,
		entry.ID, cv.ID, cv.ID, cv.Filename, cv.Fingerprint)
	a.exec(`UPDATE applications SET status='applied' WHERE id=$1`, entry.ApplicationID)
	return entry
}

func (a applicant) exec(sql string, args ...any) {
	a.t.Helper()
	if tag, err := a.st.DB.Exec(a.ctx, sql, args...); err != nil || tag.RowsAffected() == 0 {
		a.t.Fatalf("%s: %d rows, %v", sql, tag.RowsAffected(), err)
	}
}

// reuse asks for the CV of an earlier application.
func (a applicant) reuse(token string, entry models.OutboxEntry, cvID, earlier string) (int, models.OutboxEntry) {
	a.t.Helper()
	w := call(a.t, a.h, http.MethodPost, "/api/outbox/"+entry.ID+"/cv", token, fmt.Sprintf(`{"cv_document_id":%q,"version":%d,"earlier_application":%q}`, cvID, entry.Version, earlier))
	var out models.OutboxEntry
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		a.t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	return w.Code, out
}

// The CV sent with an earlier application is offered again only while it is
// the same approved file, and using it is a choice like any other.
func TestCVOfAnEarlierApplicationPostgres(t *testing.T) {
	e := newComposeEnv(t, "earlier cv", nil)
	ana, bob := e.applicant("earlier-ana"), e.applicant("earlier-bob")
	old := ana.fileCV("tailored", "old", "backend")
	past := ana.sent("Backend Engineer", old)
	other := ana.fileCV("tailored", "other", "data")
	code, next := ana.compose(ana.posting("Data Engineer"))
	if code != http.StatusCreated {
		t.Fatalf("compose: %d %+v", code, next)
	}
	match, err := e.st.Job(e.ctx, ana.user.ID, next.JobID)
	if err != nil {
		t.Fatal(err)
	}

	// Everywhere one job or application is read, and in the outbox's list.
	recorded := func(what string) *models.HistoryCV {
		t.Helper()
		seen := map[string]*models.HistoryCV{}
		for _, path := range []string{"/api/jobs/" + next.JobID, "/api/matches/" + match.MatchID, "/api/applications/" + next.ApplicationID, "/api/outbox/" + next.ID, "/api/outbox"} {
			w := call(t, e.h, http.MethodGet, path, ana.session, "")
			type read struct {
				ID          string              `json:"id"`
				Job         *models.Job         `json:"job"`
				Application *models.Application `json:"application"`
			}
			var one read
			if path == "/api/outbox" {
				var all []read
				_ = json.Unmarshal(w.Body.Bytes(), &all)
				one = all[slices.IndexFunc(all, func(x read) bool { return x.ID == next.ID })]
			} else if err := json.Unmarshal(w.Body.Bytes(), &one); err != nil {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body)
			}
			if one.Application != nil {
				one.Job = one.Application.Job
			}
			if w.Code != http.StatusOK || one.Job == nil || one.Job.ApplicationHistory == nil || len(one.Job.ApplicationHistory.Entries) != 1 {
				t.Fatalf("%s, %s: want one earlier application, got %d %s", what, path, w.Code, w.Body)
			}
			seen[path] = one.Job.ApplicationHistory.Entries[0].CV
		}
		first := seen["/api/jobs/"+next.JobID]
		for path, cv := range seen {
			if fmt.Sprint(first == nil) != fmt.Sprint(cv == nil) || (cv != nil && (cv.State != first.State || cv.DocumentID != first.DocumentID || (cv.Newer == nil) != (first.Newer == nil))) {
				t.Errorf("%s: %s says %+v, the job says %+v", what, path, cv, first)
			}
		}
		return first
	}
	state := func(want string) *models.HistoryCV {
		t.Helper()
		cv := recorded(want)
		if cv == nil || cv.State != want || cv.DocumentID != old.ID {
			t.Fatalf("want a CV that is %s, got %+v", want, cv)
		}
		return cv
	}

	if cv := state(store.SentCVAvailable); cv.RoleFamily != "backend" || cv.Newer != nil {
		t.Errorf("a CV for another kind of role is no newer version: %+v", cv)
	}
	newer := ana.fileCV("tailored", "newer", "backend")
	if cv := state(store.SentCVAvailable); cv.Newer == nil || cv.Newer.DocumentID != newer.ID || cv.Newer.Filename != "newer.pdf" || cv.Newer.RoleFamily != "backend" || !cv.Newer.Approved {
		t.Errorf("the newer CV for the same roles is not named: %+v", cv.Newer)
	}

	// Approved with another CV, then given the earlier one: the approval is
	// gone, and one given for what was shown before is refused.
	next = ana.settle(ana.read(next.ID))
	next, err = e.st.ChooseOutboxCV(e.ctx, ana.user.ID, next.ID, other.ID, next.Version)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := e.st.ApproveOutboxEntry(e.ctx, ana.user.ID, next.ID, next.Version)
	if err != nil {
		t.Fatal(err)
	}
	code, next = ana.reuse(ana.session, approved, old.ID, past.ApplicationID)
	if code != http.StatusOK || next.CVDocumentID != old.ID || next.CVDecision != store.CVDecisionChosen || next.Status != models.OutboxReady || next.ApprovedAt != nil || !noticed(next, store.CVChoiceNotice) {
		t.Fatalf("using the earlier CV: %d %+v", code, next)
	}
	if w := call(t, e.h, http.MethodPost, "/api/outbox/"+next.ID+"/approve", ana.session, fmt.Sprintf(`{"version":%d}`, approved.Version)); w.Code != http.StatusConflict {
		t.Fatalf("a stale approval: %d %s", w.Code, w.Body)
	}
	if w := call(t, e.h, http.MethodPost, "/api/outbox/"+next.ID+"/cv", ana.session, fmt.Sprintf(`{"cv_document_id":%q,"version":%d}`, other.ID, next.Version)); w.Code != http.StatusOK {
		t.Fatalf("back to the other CV: %d %s", w.Code, w.Body)
	}
	if next, err = e.st.ApproveOutboxEntry(e.ctx, ana.user.ID, next.ID, ana.read(next.ID).Version); err != nil {
		t.Fatal(err)
	}

	refusedFor := func(what, cvID, earlier string, want int) {
		t.Helper()
		if code, got := ana.reuse(ana.session, next, cvID, earlier); code != want || got.Error == "" {
			t.Errorf("%s: want a refusal with %d, got %d %+v", what, want, code, got)
		}
		if now := ana.read(next.ID); now.CVDocumentID != other.ID || now.Version != next.Version || now.ApprovedAt == nil {
			t.Errorf("%s: a refusal changed the application: %+v", what, now)
		}
	}
	refused := func(what string, want int) {
		t.Helper()
		refusedFor(what, old.ID, past.ApplicationID, want)
	}
	// Only what the earlier application was sent with counts as its CV.
	refusedFor("a CV that was never sent", newer.ID, past.ApplicationID, http.StatusConflict)
	refusedFor("no such earlier application", old.ID, next.ApplicationID, http.StatusConflict)
	stale := next
	stale.Version--
	if code, _ := ana.reuse(ana.session, stale, old.ID, past.ApplicationID); code != http.StatusConflict {
		t.Errorf("a choice on an old version: %d", code)
	}
	ana.exec(`UPDATE application_outbox SET status='sending' WHERE id=$1`, next.ID)
	refused("being sent", http.StatusConflict)
	ana.exec(`UPDATE application_outbox SET status='approved' WHERE id=$1`, next.ID)

	// An agent reads what is known of the CV, and never chooses one.
	for _, scopes := range [][]string{{auth.ScopeRead}, {auth.ScopeRead, auth.ScopeWrite}} {
		token, _, err := e.st.CreateAgentToken(e.ctx, ana.user.ID, fmt.Sprint("earlier-cv-", len(scopes)), scopes, nil)
		if err != nil {
			t.Fatal(err)
		}
		if w := call(t, e.h, http.MethodGet, "/api/jobs/"+next.JobID, token, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"available"`) {
			t.Errorf("%v: %d %s", scopes, w.Code, w.Body)
		}
		if code, _ := ana.reuse(token, next, old.ID, past.ApplicationID); code != http.StatusForbidden {
			t.Errorf("an agent with %v chose the CV: %d", scopes, code)
		}
	}
	// A lookup that fails says nothing, not that the CV is gone.
	cancelled, cancel := context.WithCancel(e.ctx)
	cancel()
	job := match.Job
	if err := e.st.DescribeSentCVs(cancelled, ana.user.ID, &job); err == nil || job.ApplicationHistory.Entries[0].CV.State != "" {
		t.Errorf("a failed lookup: %q, %v", job.ApplicationHistory.Entries[0].CV.State, err)
	}

	// Another account sees none of it, and cannot name the document.
	bob.match(next.JobID)
	_, theirs := bob.compose(next.JobID)
	theirs = bob.read(theirs.ID)
	if theirs.ID == "" || theirs.Job == nil || theirs.Job.ApplicationHistory != nil && len(theirs.Job.ApplicationHistory.Entries) > 0 {
		t.Fatalf("Bob sees Ana's applications: %+v", theirs.Job)
	}
	if code, _ := bob.reuse(bob.session, theirs, old.ID, past.ApplicationID); code != http.StatusNotFound {
		t.Errorf("Bob used Ana's CV: %d", code)
	}
	// Nor through a record that names a document of somebody else.
	foreign := bob.fileCV("tailored", "foreign", "backend")
	ana.exec(`UPDATE application_outbox SET sent_cv=sent_cv||jsonb_build_object('document_id',$2::text) WHERE id=$1`, past.ID, foreign.ID)
	if cv := recorded("another account's CV"); cv == nil || cv.State != store.SentCVDeleted || cv.RoleFamily != "" || cv.Newer != nil {
		t.Errorf("another account's CV: %+v", cv)
	}
	ana.exec(`UPDATE application_outbox SET sent_cv=sent_cv||jsonb_build_object('document_id',$2::text) WHERE id=$1`, past.ID, old.ID)

	// Withdrawn: shown, never approved again.
	if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, old.ID, false); err != nil {
		t.Fatal(err)
	}
	state(store.SentCVWithdrawn)
	refused("withdrawn", http.StatusConflict)
	if doc, err := e.st.CV(e.ctx, ana.user.ID, old.ID); err != nil || doc.Approved {
		t.Fatalf("the withdrawn CV: %+v, %v", doc, err)
	}
	if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, old.ID, true); err != nil {
		t.Fatal(err)
	}

	// Changed: the bytes decide when it is used, whatever the row says of them.
	ana.exec(`UPDATE cv_documents SET data='another file' WHERE id=$1`, old.ID)
	state(store.SentCVChanged)
	refused("another file under the same name", http.StatusConflict)
	ana.exec(`UPDATE cv_documents SET fingerprint=encode(sha256(data),'hex') WHERE id=$1`, old.ID)
	state(store.SentCVChanged)
	refused("changed", http.StatusConflict)

	// Sent before the file was recorded: named, not offered.
	ana.exec(`UPDATE application_outbox SET sent_cv=NULL WHERE id=$1`, past.ID)
	state(store.SentCVUnverified)
	refused("sent before the file was recorded", http.StatusConflict)

	// Deleted: the record stands, and no file comes back.
	ana.exec(`UPDATE application_outbox SET sent_cv=jsonb_build_object('document_id',$2::text,'filename','old.pdf','fingerprint',$3::text) WHERE id=$1`, past.ID, old.ID, old.Fingerprint)
	if err := e.st.DeleteCV(e.ctx, ana.user.ID, old.ID); err != nil {
		t.Fatal(err)
	}
	if cv := state(store.SentCVDeleted); cv.Filename != "old.pdf" {
		t.Errorf("the deleted CV lost its name: %+v", cv)
	}
	refused("deleted", http.StatusNotFound)

	// No CV known at all: still history.
	ana.exec(`UPDATE application_outbox SET sent_cv=NULL WHERE id=$1`, past.ID)
	if cv := recorded("no CV known"); cv != nil {
		t.Errorf("a CV nobody recorded: %+v", cv)
	}
}

// Each of several earlier applications keeps its own CV, and an automatic pick
// can be confirmed through one, which settles a role nobody recognizes.
func TestCVsOfSeveralEarlierApplicationsPostgres(t *testing.T) {
	e := newComposeEnv(t, "several cvs", nil)
	ana := e.applicant("several-ana")
	first, second := ana.fileCV("tailored", "first", "backend"), ana.fileCV("tailored", "second", "backend")
	one, two, again := ana.sent("Backend Engineer", first), ana.sent("Senior Backend Engineer", second), ana.sent("Lead Backend Engineer", first)
	_, next := ana.compose(ana.posting("Chief Example Wrangler"))
	next = ana.read(next.ID)
	if !slices.Contains(next.Blockers, store.RoleBlocker) {
		t.Fatalf("setup: the role is known: %+v", next.Blockers)
	}
	states := func(want map[string]string) {
		t.Helper()
		got := map[string]string{}
		for _, x := range ana.read(next.ID).Job.ApplicationHistory.Entries {
			got[x.ID] = x.CV.DocumentID + " " + x.CV.State
		}
		if !maps.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
	states(map[string]string{one.ApplicationID: first.ID + " available", two.ApplicationID: second.ID + " available", again.ApplicationID: first.ID + " available"})
	if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, second.ID, false); err != nil {
		t.Fatal(err)
	}
	states(map[string]string{one.ApplicationID: first.ID + " available", two.ApplicationID: second.ID + " withdrawn", again.ApplicationID: first.ID + " available"})
	if code, _ := ana.reuse(ana.session, next, first.ID, two.ApplicationID); code != http.StatusConflict {
		t.Errorf("one application's CV was taken for another's: %d", code)
	}
	ana.exec(`UPDATE application_outbox SET cv_document_id=$2, cv_decision='matched' WHERE id=$1`, next.ID, first.ID)
	code, chosen := ana.reuse(ana.session, ana.read(next.ID), first.ID, again.ApplicationID)
	if code != http.StatusOK || chosen.CVDocumentID != first.ID || chosen.CVDecision != store.CVDecisionChosen || slices.Contains(chosen.Blockers, store.RoleBlocker) {
		t.Errorf("confirming the CV it carries: %d %+v", code, chosen)
	}
}

// A later upload is the newer version of an uploaded CV, approved or not.
func TestNewerUploadOfAnEarlierCVPostgres(t *testing.T) {
	e := newComposeEnv(t, "newer upload", nil)
	ana := e.applicant("newer-ana")
	old := ana.fileCV("base", "upload-1", "")
	ana.sent("Backend Engineer", old)
	_, next := ana.compose(ana.posting("Data Engineer"))
	ana.fileCV("tailored", "tailored", "backend")
	newer := func() *models.NewerCV {
		t.Helper()
		return ana.read(next.ID).Job.ApplicationHistory.Entries[0].CV.Newer
	}
	if got := newer(); got != nil {
		t.Errorf("a tailored CV is no newer upload: %+v", got)
	}
	upload := ana.fileCV("base", "upload-2", "")
	if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, upload.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := newer(); got == nil || got.DocumentID != upload.ID || got.Approved {
		t.Errorf("the newer upload: %+v", got)
	}
}
