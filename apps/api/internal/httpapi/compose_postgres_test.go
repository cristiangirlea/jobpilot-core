package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// hits counts the requests a fake site received, by path.
type hits struct {
	mu   sync.Mutex
	seen map[string]int
}

func (h *hits) add(path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.seen == nil {
		h.seen = map[string]int{}
	}
	h.seen[path]++
}

func (h *hits) of(path string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seen[path]
}

func (h *hits) total() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	sum := 0
	for _, n := range h.seen {
		sum += n
	}
	return sum
}

// composeEnv is a server on the test database whose accounts and jobs are
// removed when the test ends.
type composeEnv struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	s      *Server
	h      http.Handler
	secret string
	run    string
}

func newComposeEnv(t *testing.T, tag string, configure func(*Server)) *composeEnv {
	t.Helper()
	st := accountsStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	e := &composeEnv{t: t, ctx: ctx, st: st, secret: "compose-test-secret", run: tag + " " + fmt.Sprint(time.Now().UnixNano())}
	// Registered before any account, so it runs after their jobs are gone.
	t.Cleanup(func() {
		if _, err := st.DB.Exec(context.Background(), `DELETE FROM companies WHERE name=$1`, e.company()); err != nil {
			t.Errorf("could not remove the test's company: %v", err)
		}
	})
	e.s = &Server{Store: st, Secret: e.secret, ATS: ats.NewReader()}
	if configure != nil {
		configure(e.s)
	}
	e.h = e.s.Handler()
	return e
}

func (e *composeEnv) company() string { return "Compose Test " + e.run }

// applicant is one account with a profile.
type applicant struct {
	*composeEnv
	user    models.User
	session string
}

func (e *composeEnv) applicant(prefix string) applicant {
	e.t.Helper()
	user, session := profileUser(e.t, e.st, prefix, e.secret)
	e.t.Cleanup(func() {
		if _, err := e.st.DB.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user.ID); err != nil {
			e.t.Errorf("could not remove the test's account: %v", err)
		}
	})
	return applicant{composeEnv: e, user: user, session: session}
}

// job stores a posting found by provider and scores it for the applicant.
func (a applicant) job(name, provider, applyURL string) string {
	a.t.Helper()
	job, err := a.st.CreateDiscoveredJob(a.ctx, a.user.ID, "", provider, provider, "", "compose-"+name+"-"+a.run, models.JobInput{
		Title: "Backend Engineer", Company: a.company(), ApplyURL: applyURL,
		Description: "We build payment services with Go, PostgreSQL and Kafka.",
	})
	if err != nil {
		a.t.Fatal(err)
	}
	a.match(job.ID)
	return job.ID
}

// match scores a posting for the applicant, whoever found it.
func (a applicant) match(jobID string) {
	a.t.Helper()
	if _, err := a.st.SaveJobMatch(a.ctx, a.user.ID, jobID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
		a.t.Fatal(err)
	}
}

// blockedBy reports whether one of the entry's blockers says words.
func blockedBy(entry models.OutboxEntry, words string) bool {
	return slices.ContainsFunc(entry.Blockers, func(blocker string) bool { return strings.Contains(blocker, words) })
}

// compose prepares the application; a refusal's reason is in entry.Error.
func (a applicant) compose(jobID string) (int, models.OutboxEntry) {
	a.t.Helper()
	w := call(a.t, a.h, http.MethodPost, "/api/jobs/"+jobID+"/compose", a.session, "")
	var entry models.OutboxEntry
	if err := json.Unmarshal(w.Body.Bytes(), &entry); err != nil {
		a.t.Fatalf("compose answered %d with %q: %v", w.Code, w.Body.String(), err)
	}
	return w.Code, entry
}

// noEntry fails when the job has an application in the outbox.
func (a applicant) noEntry(what, jobID string) {
	a.t.Helper()
	if entry, err := a.st.OutboxEntryForJob(a.ctx, a.user.ID, jobID); !errors.Is(err, pgx.ErrNoRows) {
		a.t.Fatalf("%s: a closed posting must leave nothing in the outbox, got %+v, %v", what, entry, err)
	}
}

type jobLink struct {
	employer, reason string
	closedAt         *time.Time
	checkedAt        *time.Time
}

func (e *composeEnv) link(jobID string) jobLink {
	e.t.Helper()
	var l jobLink
	if err := e.st.DB.QueryRow(e.ctx, `SELECT employer_url,closed_reason,closed_at,last_checked_at FROM jobs WHERE id=$1`, jobID).
		Scan(&l.employer, &l.reason, &l.closedAt, &l.checkedAt); err != nil {
		e.t.Fatal(err)
	}
	return l
}

// Preparing an application asks the aggregator where the posting applies,
// reads the form there, and checks the posting's link at most once. A posting
// that has gone closes and leaves nothing in the outbox. The aggregator, the
// employer's page and the employer's board are local servers that count what
// they are asked. This runs on a migrated database named by
// JOBPILOT_TEST_DATABASE_URL, and is skipped without one.
func TestComposeLinkHandlingPostgres(t *testing.T) {
	var aggregator, employer, board hits
	var beforeGone func()
	employerSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		employer.add(r.URL.Path)
	}))
	t.Cleanup(employerSite.Close)

	const openID, failingID, closedViaAggregator, closedDirect = "4000001", "4000500", "4000404", "4000405"
	boardSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		board.add(r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/jobs/"+failingID) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/jobs/"+openID) {
			if beforeGone != nil {
				beforeGone()
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"title":"Backend Engineer","company_name":"Example","questions":[
			{"label":"First Name","required":true,"fields":[{"name":"first_name","type":"input_text"}]}]}`)
	}))
	t.Cleanup(boardSite.Close)

	e := newComposeEnv(t, "links", func(s *Server) {
		s.Discovery = &discovery.Service{Store: s.Store, Links: discovery.NewLinkChecker(true)}
		s.ATS = ats.NewReader().WithGreenhouseBase(boardSite.URL)
	})
	boardName := "example" + fmt.Sprint(time.Now().UnixNano())
	posting := func(id string) string { return "https://boards.greenhouse.io/" + boardName + "/jobs/" + id }
	formPath := func(id string) string { return "/v1/boards/" + boardName + "/jobs/" + id }

	// Where each aggregator posting applies; one with no entry names no employer.
	applies := map[string]string{
		"/found":      posting(openID),
		"/elsewhere":  employerSite.URL + "/careers/1",
		"/gone":       employerSite.URL + "/careers/gone",
		"/boardgone":  posting(closedViaAggregator),
		"/boardflaky": posting(failingID),
	}
	aggregatorSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aggregator.add(r.URL.Path)
		if page, asked := strings.CutSuffix(r.URL.Path, "/apply"); asked {
			if target := applies[page]; target != "" {
				http.Redirect(w, r, target, http.StatusFound)
			}
			return
		}
		switch r.URL.Path {
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
		case "/flaky":
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(aggregatorSite.Close)

	ana := e.applicant("compose-links")
	const aggregated, direct = "arbeitnow", ""
	asked := func(what, page string, wantPage, wantApply int) {
		t.Helper()
		if got, gotApply := aggregator.of(page), aggregator.of(page+"/apply"); got != wantPage || gotApply != wantApply {
			t.Fatalf("%s: the aggregator's page was asked %d times and where it applies %d times, want %d and %d", what, got, gotApply, wantPage, wantApply)
		}
	}
	manual := func(what string, code int, entry models.OutboxEntry) {
		t.Helper()
		if code != http.StatusCreated || entry.Channel != models.ChannelManual || !blockedBy(entry, "has to be submitted by hand") {
			t.Fatalf("%s: want an application to submit by hand, got %d %+v", what, code, entry)
		}
	}

	// The aggregator names the employer's board: the form is read there, in
	// the same request, and the posting's link was checked once.
	found := ana.job("found", aggregated, aggregatorSite.URL+"/found")
	code, entry := ana.compose(found)
	if code != http.StatusCreated || entry.Channel != models.ChannelATSForm || entry.ATSProvider != ats.ProviderGreenhouse ||
		len(entry.Answers) != 1 || entry.Answers[0].Label != "First Name" {
		t.Fatalf("the form should be read at the employer's board, got %d %+v", code, entry)
	}
	asked("first time", "/found", 1, 1)
	if l := e.link(found); l.employer != posting(openID) || l.closedAt != nil || l.checkedAt == nil || board.of(formPath(openID)) != 1 {
		t.Fatalf("the employer's page should be stored and its form read once: %+v, %d reads", l, board.of(formPath(openID)))
	}
	// Prepared again, the stored page is used: the form proves the posting is
	// open, so the aggregator is not asked anything.
	again, second := ana.compose(found)
	if again != http.StatusCreated || second.ID != entry.ID || second.Channel != models.ChannelATSForm || board.of(formPath(openID)) != 2 {
		t.Fatalf("preparing again should read the form again into the same entry, got %d %+v", again, second)
	}
	asked("second time", "/found", 1, 1)

	// The employer's page is no form this software reads. The link was
	// checked while finding it, and is not checked again.
	elsewhere := ana.job("elsewhere", aggregated, aggregatorSite.URL+"/elsewhere")
	code, entry = ana.compose(elsewhere)
	manual("an employer page that is no form", code, entry)
	asked("an employer page that is no form", "/elsewhere", 1, 1)
	if l := e.link(elsewhere); l.employer != applies["/elsewhere"] || l.closedAt != nil || employer.of("/careers/1") != 0 {
		t.Fatalf("the employer's page should be stored, and not fetched in the request that found it: %+v, %d fetches", l, employer.of("/careers/1"))
	}
	// Prepared again there is no form to prove it open, so both addresses are
	// checked, once each; where it applies is known and not asked again.
	code, entry = ana.compose(elsewhere)
	manual("the same posting again", code, entry)
	asked("the same posting again", "/elsewhere", 2, 1)
	if employer.of("/careers/1") != 1 {
		t.Fatalf("the employer's page should be checked once, got %d", employer.of("/careers/1"))
	}

	// The aggregator names no employer and its page fails: one check, which
	// neither closes the posting nor is repeated.
	flaky := ana.job("flaky", aggregated, aggregatorSite.URL+"/flaky")
	code, entry = ana.compose(flaky)
	manual("a failing page", code, entry)
	asked("a failing page", "/flaky", 1, 1)
	if l := e.link(flaky); l.employer != "" || l.closedAt != nil || l.checkedAt == nil {
		t.Fatalf("a failing page says nothing about the posting: %+v", l)
	}
	// The background check now leaves the aggregator alone for a while; a user
	// preparing the application asks it again.
	code, entry = ana.compose(flaky)
	manual("a failing page again", code, entry)
	asked("a failing page again", "/flaky", 2, 2)

	// A link with no aggregator behind it and no form to read is checked once.
	plain := ana.job("plain", direct, employerSite.URL+"/careers/2")
	before := aggregator.total()
	code, entry = ana.compose(plain)
	manual("a plain employer link", code, entry)
	if employer.of("/careers/2") != 1 || employer.of("/careers/2/apply") != 0 || aggregator.total() != before {
		t.Fatalf("a plain link should be checked once and asked nothing else, got %d and %d", employer.of("/careers/2"), employer.of("/careers/2/apply"))
	}

	// The employer's board is found but fails: the application is prepared
	// without its form, the page found stays recorded, and neither the link
	// is checked again nor the posting closed, the first time or the second.
	boardFlaky := ana.job("boardflaky", aggregated, aggregatorSite.URL+"/boardflaky")
	var verified *time.Time
	for reads, what := range []string{"a board that fails", "the same board again"} {
		code, entry = ana.compose(boardFlaky)
		if code != http.StatusCreated || entry.Channel != models.ChannelManual || !blockedBy(entry, "could not be read") {
			t.Fatalf("%s: want an application whose form could not be read, got %d %+v", what, code, entry)
		}
		asked(what, "/boardflaky", 1, 1)
		if l := e.link(boardFlaky); l.employer != posting(failingID) || l.closedAt != nil || board.of(formPath(failingID)) != reads+1 {
			t.Fatalf("%s: the posting stays open with its employer page: %+v, %d reads", what, l, board.of(formPath(failingID)))
		}
		if job, err := e.st.Job(e.ctx, ana.user.ID, boardFlaky); err != nil || job.Job.CheckProblem != "the employer's application form could not be read" ||
			job.Job.VerifiedAt == nil || !job.Job.LastCheckedAt.After(*job.Job.VerifiedAt) {
			t.Errorf("%s: the check that failed is not recorded: %q, checked %v, verified %v, %v", what, job.Job.CheckProblem, job.Job.LastCheckedAt, job.Job.VerifiedAt, err)
		} else if verified != nil && !job.Job.VerifiedAt.Equal(*verified) {
			t.Errorf("%s: verified moved from %v to %v", what, verified, job.Job.VerifiedAt)
		} else {
			verified = job.Job.VerifiedAt
		}
	}

	// The board says a posting is gone that a repost replaced meanwhile: the
	// repost stays open, and preparing again reads its form.
	replaced := ana.job("replaced", direct, posting("4000406"))
	beforeGone = func() {
		posted := time.Now()
		if err := e.st.AttachRepost(e.ctx, replaced, "compose-repost"+boardName, openID, models.JobInput{ApplyURL: posting(openID), PostedAt: &posted}, nil); err != nil {
			t.Error(err)
		}
	}
	code, entry = ana.compose(replaced)
	beforeGone = nil
	if code != http.StatusConflict || !strings.Contains(entry.Error, "posted again") {
		t.Errorf("a posting replaced while its form was read: %d %+v", code, entry)
	}
	if l := e.link(replaced); l.closedAt != nil {
		t.Errorf("the repost closed for the old posting's answer: %+v", l)
	}
	if code, entry = ana.compose(replaced); code != http.StatusCreated || entry.Channel != models.ChannelATSForm {
		t.Errorf("the repost prepared: %d %+v", code, entry)
	}

	// The aggregator's page is gone: the posting closes, nothing else is
	// asked, and no application is prepared, then or later.
	boardReads := board.total()
	gone := ana.job("gone", aggregated, aggregatorSite.URL+"/gone")
	for _, what := range []string{"a page that is gone", "the same page again"} {
		code, entry = ana.compose(gone)
		if code != http.StatusConflict || !strings.Contains(entry.Error, discovery.ReasonNotFound) {
			t.Fatalf("%s: want a 409 saying why, got %d %+v", what, code, entry)
		}
		asked(what, "/gone", 1, 0)
		if l := e.link(gone); l.closedAt == nil || l.reason != discovery.ReasonNotFound || l.employer != "" || board.total() != boardReads || employer.total() != 2 {
			t.Fatalf("%s: the posting should close and no one else be asked: %+v", what, l)
		}
		ana.noEntry(what, gone)
	}

	// The aggregator's page is up but the employer's board no longer has the
	// posting: it closes, and where it applied is still recorded.
	boardGone := ana.job("boardgone", aggregated, aggregatorSite.URL+"/boardgone")
	code, entry = ana.compose(boardGone)
	if code != http.StatusConflict || !strings.Contains(entry.Error, discovery.ReasonBoard) {
		t.Fatalf("a posting gone from the board: want a 409 saying why, got %d %+v", code, entry)
	}
	asked("a posting gone from the board", "/boardgone", 1, 1)
	if l := e.link(boardGone); l.closedAt == nil || l.reason != discovery.ReasonBoard || l.employer != posting(closedViaAggregator) || board.of(formPath(closedViaAggregator)) != 1 {
		t.Fatalf("a posting gone from the board should close and keep its employer page: %+v", l)
	}
	ana.noEntry("a posting gone from the board", boardGone)

	// The same for a link straight to the board, which no link check precedes.
	before, fetched := aggregator.total(), employer.total()
	directGone := ana.job("directgone", direct, posting(closedDirect))
	code, entry = ana.compose(directGone)
	if code != http.StatusConflict || !strings.Contains(entry.Error, discovery.ReasonBoard) {
		t.Fatalf("a board link that is gone: want a 409 saying why, got %d %+v", code, entry)
	}
	if l := e.link(directGone); l.closedAt == nil || l.reason != discovery.ReasonBoard || l.checkedAt == nil || board.of(formPath(closedDirect)) != 1 ||
		aggregator.total() != before || employer.total() != fetched {
		t.Fatalf("a board link that is gone should close on the board's answer alone: %+v", l)
	}
	ana.noEntry("a board link that is gone", directGone)

	// The postings that stayed open are still open.
	for name, id := range map[string]string{"found": found, "elsewhere": elsewhere, "flaky": flaky, "plain": plain, "boardflaky": boardFlaky} {
		if l := e.link(id); l.closedAt != nil {
			t.Fatalf("%s should still be open: %+v", name, l)
		}
	}
}

// Preparing an application again keeps the tailored CV the user approved for
// it while that CV was built from their latest uploaded CV, and chooses afresh
// once the approval is withdrawn or another upload becomes the latest. With an
// approved upload that already fits the posting, choosing afresh gives that
// upload, so the two outcomes differ. Skipped without
// JOBPILOT_TEST_DATABASE_URL.
func TestComposeKeepsApprovedTailoredCVPostgres(t *testing.T) {
	e := newComposeEnv(t, "kept", nil)
	upload := func(a applicant, text string) models.CVDocument {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, _ := form.CreateFormFile("file", "cv.txt")
		_, _ = part.Write([]byte(text))
		_ = form.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/cv", &body)
		r.RemoteAddr = "192.0.2.20:5555"
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.Header.Set("Authorization", "Bearer "+a.session)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		var doc models.CVDocument
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != http.StatusCreated || doc.Kind != "base" || doc.Approved {
			t.Fatalf("an upload should be stored as an unapproved base CV, got %d %q", w.Code, w.Body.String())
		}
		return doc
	}
	approve := func(a applicant, id string, approved bool) {
		t.Helper()
		if _, err := e.st.SetCVApproval(e.ctx, a.user.ID, id, approved); err != nil {
			t.Fatal(err)
		}
	}
	// kept asks keptCV itself; it returns the CV it would keep, or "".
	kept := func(a applicant, jobID string) string {
		t.Helper()
		decision, ok, err := e.s.keptCV(e.ctx, a.user.ID, jobID, models.Profile{})
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return ""
		}
		if decision.Decision != decisionReused || !decision.Approved || decision.CV.ID == "" {
			t.Fatalf("a kept CV is an approved one, reused: %+v", decision)
		}
		return decision.CV.ID
	}
	// prepared composes and checks the entry is blocked exactly when its CV
	// still waits for approval.
	prepared := func(what string, a applicant, jobID, wantDecision string) models.OutboxEntry {
		t.Helper()
		code, entry := a.compose(jobID)
		if code != http.StatusCreated || entry.CVDecision != wantDecision || entry.CVDocumentID == "" {
			t.Fatalf("%s: want a %s CV, got %d %s %q", what, wantDecision, code, entry.CVDecision, entry.CVDocumentID)
		}
		if blocked := slices.Contains(entry.Blockers, store.CVBlocker); blocked != (wantDecision == decisionGenerated) {
			t.Fatalf("%s: only a CV waiting for approval blocks, got blockers %q", what, entry.Blockers)
		}
		return entry
	}
	stored := func(a applicant, id string) models.CVDocument {
		t.Helper()
		doc, err := e.st.CV(e.ctx, a.user.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	text := func(extra string) string {
		return "Ana Example\nBackend Engineer\nSkills: Go, PostgreSQL, Kafka\n" + extra + " " + e.run
	}
	// tailoredFor uploads a CV, prepares the application and approves the
	// tailored CV made from the upload.
	tailoredFor := func(a applicant, jobID string) (base, tailored string) {
		t.Helper()
		if got := kept(a, jobID); got != "" {
			t.Fatalf("nothing was prepared yet, so nothing is kept: %s", got)
		}
		base = upload(a, text("first")).ID
		tailored = prepared("the first time", a, jobID, decisionGenerated).CVDocumentID
		if doc := stored(a, tailored); doc.Kind != "tailored" || doc.ParentID != base || doc.Approved {
			t.Fatalf("the tailored CV should be an unapproved one built from the upload: %+v", doc)
		}
		if got := kept(a, jobID); got != "" {
			t.Fatal("a tailored CV that is not approved is not kept")
		}
		approve(a, tailored, true)
		if got := kept(a, jobID); got != tailored {
			t.Fatalf("the approved tailored CV should be kept, got %q", got)
		}
		return base, tailored
	}

	// Approved, and prepared again: the same CV, still approved. The upload is
	// approved too and fits the posting, so only keeping explains the answer.
	ana := e.applicant("compose-kept")
	job := ana.job("kept", "", "https://jobs.example.test/kept/"+fmt.Sprint(time.Now().UnixNano()))
	base, tailored := tailoredFor(ana, job)
	approve(ana, base, true)
	approvedAt := stored(ana, tailored).ApprovedAt
	for _, what := range []string{"prepared again", "and once more"} {
		if entry := prepared(what, ana, job, decisionReused); entry.CVDocumentID != tailored {
			t.Fatalf("%s: the approved tailored CV should be kept, got %s, want %s", what, entry.CVDocumentID, tailored)
		}
		if doc := stored(ana, tailored); !doc.Approved || approvedAt == nil || doc.ApprovedAt == nil || !doc.ApprovedAt.Equal(*approvedAt) {
			t.Fatalf("%s: preparing again must not touch the approval: %+v", what, doc)
		}
	}

	// The approval withdrawn: the CV is chosen afresh, here the upload.
	approve(ana, tailored, false)
	if got := kept(ana, job); got != "" {
		t.Fatalf("a CV whose approval was withdrawn is not kept, got %s", got)
	}
	if entry := prepared("after the approval was withdrawn", ana, job, decisionBase); entry.CVDocumentID != base {
		t.Fatalf("after the approval was withdrawn the upload should be chosen, got %s", entry.CVDocumentID)
	}
	// The entry now carries the upload itself, which is not a tailored CV to keep.
	if got := kept(ana, job); got != "" {
		t.Fatalf("an uploaded CV is chosen each time, not kept: %s", got)
	}
	// Approved again, it is not picked up from an entry that carries another CV.
	approve(ana, tailored, true)
	if got := kept(ana, job); got != "" {
		t.Fatalf("only the CV the entry carries can be kept, got %s", got)
	}

	// A newer upload. While it waits for approval the approved one is still
	// the latest and the tailored CV is kept; approved, it replaces both.
	bob := e.applicant("compose-kept-newer")
	job = bob.job("newer", "", "https://jobs.example.test/newer/"+fmt.Sprint(time.Now().UnixNano()))
	base, tailored = tailoredFor(bob, job)
	approve(bob, base, true)
	newer := upload(bob, text("second")).ID
	if got := kept(bob, job); got != tailored {
		t.Fatalf("an upload that is not approved does not replace the approved one, got %q", got)
	}
	approve(bob, newer, true)
	// Both approvals are dated here, so their order is not the database clock's.
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE cv_documents SET approved_at=CASE WHEN id=$1 THEN timestamptz '2026-01-02 10:00+00'
		ELSE timestamptz '2026-01-01 10:00+00' END WHERE id IN ($1,$2)`, newer, base); err != nil {
		t.Fatal(err)
	}
	if got := kept(bob, job); got != "" {
		t.Fatalf("a tailored CV built from an older upload is not kept, got %s", got)
	}
	if entry := prepared("after a newer upload", bob, job, decisionBase); entry.CVDocumentID != newer {
		t.Fatalf("after a newer upload it should be chosen, got %s, want %s", entry.CVDocumentID, newer)
	}
	if doc := stored(bob, tailored); !doc.Approved {
		t.Fatalf("the older tailored CV stays approved for other applications: %+v", doc)
	}

	// No upload at all: the tailored CV is built from the profile and kept,
	// until a first upload arrives.
	carol := e.applicant("compose-kept-profile")
	job = carol.job("profile", "", "https://jobs.example.test/profile/"+fmt.Sprint(time.Now().UnixNano()))
	tailored = prepared("with no upload", carol, job, decisionGenerated).CVDocumentID
	if doc := stored(carol, tailored); doc.ParentID != "" {
		t.Fatalf("with no upload the tailored CV has no parent: %+v", doc)
	}
	approve(carol, tailored, true)
	if got := kept(carol, job); got != tailored {
		t.Fatalf("a CV built from the profile is kept while there is no upload, got %q", got)
	}
	if entry := prepared("with no upload, again", carol, job, decisionReused); entry.CVDocumentID != tailored {
		t.Fatalf("with no upload the approved CV should be kept, got %s", entry.CVDocumentID)
	}
	upload(carol, text("first"))
	if got := kept(carol, job); got != "" {
		t.Fatalf("a first upload replaces a CV built from the profile alone, got %s", got)
	}

	// A kept CV the user deletes leaves the entry without one: nothing is
	// kept, and preparing again makes a new one that waits for approval.
	dan := e.applicant("compose-kept-deleted")
	job = dan.job("deleted", "", "https://jobs.example.test/deleted/"+fmt.Sprint(time.Now().UnixNano()))
	_, tailored = tailoredFor(dan, job)
	if err := e.st.DeleteCV(e.ctx, dan.user.ID, tailored); err != nil {
		t.Fatal(err)
	}
	if entry, err := e.st.OutboxEntryForJob(e.ctx, dan.user.ID, job); err != nil || entry.CVDocumentID != "" {
		t.Fatalf("the entry of a deleted CV carries none: %q, %v", entry.CVDocumentID, err)
	}
	if got := kept(dan, job); got != "" {
		t.Fatalf("a deleted CV is not kept, got %s", got)
	}
	if entry := prepared("after the CV was deleted", dan, job, decisionGenerated); entry.CVDocumentID == tailored {
		t.Fatal("after the CV was deleted a new one should be made")
	}

	// Two accounts preparing for one posting each keep their own CV, and one
	// withdrawing an approval does not touch the other's.
	erin, frank := e.applicant("compose-kept-shared-a"), e.applicant("compose-kept-shared-b")
	job = erin.job("shared", "", "https://jobs.example.test/shared/"+fmt.Sprint(time.Now().UnixNano()))
	frank.match(job)
	_, erins := tailoredFor(erin, job)
	_, franks := tailoredFor(frank, job)
	if erins == franks || kept(erin, job) != erins || kept(frank, job) != franks {
		t.Fatalf("each account keeps its own CV: %s and %s, kept %q and %q", erins, franks, kept(erin, job), kept(frank, job))
	}
	approve(erin, erins, false)
	if kept(erin, job) != "" || kept(frank, job) != franks {
		t.Fatalf("one account's withdrawal is its own: kept %q and %q", kept(erin, job), kept(frank, job))
	}
	if entry := prepared("the other account, again", frank, job, decisionReused); entry.CVDocumentID != franks {
		t.Fatalf("the other account keeps its CV, got %s, want %s", entry.CVDocumentID, franks)
	}
}
