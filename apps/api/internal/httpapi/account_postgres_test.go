package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/config"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/db/dbtest"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// ownStore is a store on a database only this test uses.
func ownStore(t *testing.T) *store.Store {
	t.Helper()
	pool, err := database.Open(context.Background(), dbtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return store.New(pool)
}

func emailBody(email string) string {
	b, _ := json.Marshal(map[string]string{"email": email})
	return string(b)
}

// joined signs an account up through the API and returns its session.
func joined(t *testing.T, s *Server, email string) string {
	t.Helper()
	// Signing up is limited per address, and these tests do it often.
	s.limits = newAuthLimits()
	w := call(t, s.Handler(), "POST", "/api/auth/register", "", registerBody(email, ""))
	var x struct {
		Token string `json:"token"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &x) != nil {
		t.Fatalf("sign up %s: %d %s", email, w.Code, w.Body.String())
	}
	return x.Token
}

// Only a signed-in browser downloads or deletes an account, whoever it is: an
// agent token does neither, whatever it may write. A deleted account's
// session and agent tokens stop working, and its address is free again.
func TestExportAndDeleteAccountPostgres(t *testing.T) {
	st, ctx := ownStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	adminEmail, memberEmail := "account-admin-"+run+"@example.test", "account-member-"+run+"@example.test"
	s := &Server{Store: st, Secret: "account-test", TokenTTL: time.Hour, Registration: config.RegistrationOpen, UserAgentTokens: TokensWrite}
	sessions := map[string]string{adminEmail: joined(t, s, adminEmail), memberEmail: joined(t, s, memberEmail)}
	s.AdminEmails, s.Registration = []string{adminEmail}, config.RegistrationInvite
	s.Mailer = newFakeMail()
	h := s.Handler()
	var old []string

	for _, email := range []string{memberEmail, adminEmail} {
		session, id := sessions[email], mustUserID(t, st, email)
		if _, err := st.DB.Exec(ctx, `UPDATE users SET email_verified_at=now() WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		read, _, err := st.CreateAgentToken(ctx, id, "read", []string{auth.ScopeRead}, nil)
		if err != nil {
			t.Fatal(err)
		}
		both, _, err := st.CreateAgentToken(ctx, id, "write", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if w := call(t, h, "GET", "/api/profile", read, ""); w.Code != 200 {
			t.Fatalf("the agent token does not work, so refusing it shows nothing: %d", w.Code)
		}
		for _, route := range []string{"GET /api/account/export", "DELETE /api/account"} {
			method, path, _ := strings.Cut(route, " ")
			for _, agent := range []string{read, both} {
				if w := call(t, h, method, path, agent, emailBody(email)); w.Code != 403 || errorText(t, w) != AccountNeedsSession {
					t.Errorf("%s with an agent token of %s: %d %s", route, email, w.Code, w.Body.String())
				}
			}
			for _, none := range []string{"", "not-a-token"} {
				if w := call(t, h, method, path, none, emailBody(email)); w.Code != 401 {
					t.Errorf("%s with token %q: %d, want 401", route, none, w.Code)
				}
			}
		}

		w := call(t, h, "GET", "/api/account/export", session, "")
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" ||
			w.Header().Get("Content-Disposition") != `attachment; filename="jobpilot-data.json"` {
			t.Fatalf("export: %d %v", w.Code, w.Header())
		}
		var data struct {
			Data map[string][]map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		if account := data.Data["account"]; len(account) != 1 || account[0]["email"] != email || len(data.Data["agent_tokens"]) != 2 {
			t.Errorf("the export of %s holds account %v and %d agent tokens", email, account, len(data.Data["agent_tokens"]))
		}
		shown, _ := privacyOf(t, s)
		keys := []string{}
		for _, x := range shown.Stored {
			keys = append(keys, x.Key)
		}
		slices.Sort(keys)
		if got := slices.Sorted(maps.Keys(data.Data)); !slices.Equal(got, keys) {
			t.Errorf("the export has sections %q, the privacy page says %q", got, keys)
		}

		other := map[string]string{memberEmail: adminEmail, adminEmail: memberEmail}[email]
		for _, wrong := range []string{"", other, email + "x"} {
			if w := call(t, h, "DELETE", "/api/account", session, emailBody(wrong)); w.Code != 422 || errorText(t, w) != store.ErrAccountEmail.Error() {
				t.Errorf("deleting %s with %q: %d %s, want 422", email, wrong, w.Code, w.Body.String())
			}
		}
		if w := call(t, h, "DELETE", "/api/account", session, ""); w.Code != 400 {
			t.Errorf("deleting without a body: %d, want 400", w.Code)
		}
		after := call(t, h, "GET", "/api/account/export", session, "")
		var still struct {
			Data map[string][]map[string]any `json:"data"`
		}
		if err := json.Unmarshal(after.Body.Bytes(), &still); err != nil || after.Code != 200 {
			t.Fatalf("the export after a refused deletion: %d (%v)", after.Code, err)
		}
		for _, sections := range []map[string][]map[string]any{data.Data, still.Data} {
			for _, rows := range sections { // the export promises no order
				slices.SortFunc(rows, func(a, b map[string]any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
			}
		}
		if !reflect.DeepEqual(still.Data, data.Data) {
			t.Errorf("a refused deletion changed the account:\nbefore %v\nafter  %v", data.Data, still.Data)
		}

		if w := call(t, h, "DELETE", "/api/account", session, emailBody(" "+strings.ToUpper(email)+" ")); w.Code != 204 || w.Body.Len() != 0 {
			t.Fatalf("deleting %s: %d %s", email, w.Code, w.Body.String())
		}
		old = append(old, session, read, both)
		for _, token := range []string{session, read, both} {
			if w := call(t, h, "GET", "/api/profile", token, ""); w.Code != 401 {
				t.Errorf("a token of the deleted account still gets %d", w.Code)
			}
		}
		if w := call(t, h, "DELETE", "/api/account", session, emailBody(email)); w.Code != 401 {
			t.Errorf("deleting twice: %d, want 401", w.Code)
		}
		if w := call(t, h, "POST", "/api/auth/login", "", `{"email":"`+email+`","password":"invited-password"}`); w.Code != 401 {
			t.Errorf("signing in to the deleted account: %d, want 401", w.Code)
		}
		if email == memberEmail {
			if w := call(t, h, "GET", "/api/profile", sessions[adminEmail], ""); w.Code != 200 {
				t.Fatalf("deleting one account signed another out: %d", w.Code)
			}
		}
	}

	s.Registration, s.AdminEmails, s.Mailer = config.RegistrationOpen, nil, nil
	again := joined(t, s, memberEmail)
	joined(t, s, adminEmail)
	for _, token := range old {
		if w := call(t, s.Handler(), "GET", "/api/profile", token, ""); w.Code != 401 {
			t.Errorf("once its address signed up again, a token of the deleted account gets %d, want 401", w.Code)
		}
	}
	var fresh struct {
		Data map[string][]map[string]any `json:"data"`
	}
	if err := json.Unmarshal(call(t, s.Handler(), "GET", "/api/account/export", again, "").Body.Bytes(), &fresh); err != nil {
		t.Fatal(err)
	}
	if len(fresh.Data["account"]) != 1 || len(fresh.Data["agent_tokens"]) != 0 {
		t.Errorf("the account signed up again starts with %v", fresh.Data)
	}
}

// The jobs an admin's discovery stored are everyone's: a member's page for one
// is the same after that admin deletes the account.
func TestDeletedAdminLeavesTheCatalogPostgres(t *testing.T) {
	st, ctx := ownStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	adminEmail, memberEmail := "catalog-admin-"+run+"@example.test", "catalog-member-"+run+"@example.test"
	s := &Server{Store: st, Secret: "account-test", TokenTTL: time.Hour, Registration: config.RegistrationOpen}
	admin, member := joined(t, s, adminEmail), joined(t, s, memberEmail)
	s.AdminEmails, s.Registration = []string{adminEmail}, config.RegistrationClosed
	h := s.Handler()

	w := call(t, h, "POST", "/api/discovery/sources", admin, `{"provider":"greenhouse","identifier":"catalog-`+strings.ReplaceAll(run, ".", "-")+`","name":"Example board"}`)
	var source struct {
		ID string `json:"id"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &source) != nil {
		t.Fatalf("add a source: %d %s", w.Code, w.Body.String())
	}
	job, err := st.CreateDiscoveredJob(ctx, mustUserID(t, st, adminEmail), source.ID, "greenhouse", "Example board", run, "catalog-"+run,
		models.JobInput{Title: "Backend Engineer", Company: "Catalog Test " + run, Description: "Build services.", ApplyURL: "https://example.test/catalog-" + run})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,70)`, mustUserID(t, st, memberEmail), job.ID); err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, "POST", "/api/applications", member, `{"job_id":"`+job.ID+`"}`); w.Code != 201 {
		t.Fatalf("apply: %d %s", w.Code, w.Body.String())
	}
	pages := func() string {
		out := ""
		for _, path := range []string{"/api/jobs/" + job.ID, "/api/applications", "/api/matches"} {
			w := call(t, h, "GET", path, member, "")
			if w.Code != 200 {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
			}
			out += w.Body.String()
		}
		return out
	}
	before := pages()
	if !strings.Contains(before, "Catalog Test "+run) {
		t.Fatal("the member's pages do not show the job")
	}
	if w := call(t, h, "DELETE", "/api/account", admin, emailBody(adminEmail)); w.Code != 204 {
		t.Fatalf("delete the admin: %d %s", w.Code, w.Body.String())
	}
	// The admin's source goes with the account, as it does when it is deleted on its own.
	before = strings.ReplaceAll(before, `"source_id":"`+source.ID+`",`, "")
	// The name the admin gave it makes way for the provider's.
	before = strings.ReplaceAll(before, `"source_name":"Example board"`, `"source_name":"greenhouse"`)
	if after := pages(); after != before {
		t.Errorf("the member's pages changed:\nbefore %s\nafter  %s", before, after)
	}
}

// Where others can sign up unconfirmed, by themselves or with an invite, a
// deleted admin's address would make its next owner an admin.
func TestDeletingAnAdminDoesNotGiveTheRoleAwayPostgres(t *testing.T) {
	st := ownStore(t)
	run := time.Now().Format("20060102150405.000000")
	for _, c := range []struct {
		name, mode   string
		named, email bool
		want         int
	}{
		{"open", config.RegistrationOpen, true, false, 409},
		{"open, a member", config.RegistrationOpen, false, false, 204},
		{"open, addresses confirmed", config.RegistrationOpen, true, true, 204},
		{"invite", config.RegistrationInvite, true, false, 409},
		{"invite, a member", config.RegistrationInvite, false, false, 204},
		{"invite, addresses confirmed", config.RegistrationInvite, true, true, 204},
		{"closed", config.RegistrationClosed, true, false, 204},
	} {
		s := &Server{Store: st, Secret: "account-test", TokenTTL: time.Hour, Registration: config.RegistrationOpen}
		address := strings.NewReplacer(" ", "-", ",", "").Replace(c.name) + "-" + run + "@example.test"
		keeper := "keeper-" + address
		joined(t, s, keeper)
		session := joined(t, s, address)
		s.Registration, s.AdminEmails = c.mode, []string{keeper}
		if c.named {
			s.AdminEmails = append(s.AdminEmails, address)
		}
		if c.email {
			s.Mailer = newFakeMail()
			if _, err := st.DB.Exec(context.Background(), `UPDATE users SET email_verified_at=now() WHERE email=$1`, address); err != nil {
				t.Fatal(err)
			}
		}
		var log bytes.Buffer
		usual := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		w := call(t, s.Handler(), "DELETE", "/api/account", session, emailBody(address))
		slog.SetDefault(usual)
		if w.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, w.Code, w.Body.String(), c.want)
		}
		if c.want == 409 && !strings.Contains(errorText(t, w), "Take it out of ADMIN_EMAILS") {
			t.Errorf("%s: %s, want it to say what to do first", c.name, w.Body.String())
		}
		if strings.Contains(log.String(), address) {
			t.Errorf("%s: the log names the address: %q", c.name, log.String())
		}
		taken, err := st.EmailTaken(context.Background(), address)
		if err != nil || taken != (c.want == 409) {
			t.Errorf("%s: the account exists %v (%v) after a %d", c.name, taken, err, w.Code)
		}
	}
}

// A profile change that holds the account's lock makes a deletion give up in
// time, with nothing deleted.
func TestDeletingABusyAccountGivesUpPostgres(t *testing.T) {
	st, ctx := ownStore(t), context.Background()
	email := "busy-" + time.Now().Format("20060102150405.000000") + "@example.test"
	s := &Server{Store: st, Secret: "account-test", TokenTTL: time.Hour, Registration: config.RegistrationOpen}
	session := joined(t, s, email)
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('profile:' || $1::text, 0))`, mustUserID(t, st, email)); err != nil {
		t.Fatal(err)
	}
	begun := time.Now()
	w := call(t, s.Handler(), "DELETE", "/api/account", session, emailBody(email))
	if w.Code != 503 || time.Since(begun) > 20*time.Second {
		t.Errorf("%d after %v: %s, want 503 within seconds", w.Code, time.Since(begun), w.Body.String())
	}
	if taken, err := st.EmailTaken(ctx, email); err != nil || !taken {
		t.Errorf("the account is gone (%v)", err)
	}
}

// poolStore is a store on a pool of its own, set up by configure.
func poolStore(t *testing.T, st *store.Store, configure func(*pgxpool.Config)) *store.Store {
	t.Helper()
	c := st.DB.Config()
	configure(c)
	pool, err := pgxpool.NewWithConfig(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return store.New(pool)
}

// beforeQuery runs do once, before the first statement that starts with sql.
type beforeQuery struct {
	sql  string
	once sync.Once
	do   func()
}

func (b *beforeQuery) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(q.SQL, b.sql) {
		b.once.Do(b.do)
	}
	return ctx
}

func (*beforeQuery) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// An import that found a posting another account pasted in, and lost it to that
// account's deletion before saving the match, stores the posting as its own.
func TestImportOutlivesTheDeletionOfThePostingsOwnerPostgres(t *testing.T) {
	st, ctx := ownStore(t), context.Background()
	const secret = "import-test"
	owner, ownerSession := profileUser(t, st, "import-owner", secret)
	_, session := profileUser(t, st, "import-later", secret)
	body := `{"title":"Backend Engineer","company":"Import Test ` + time.Now().Format("20060102150405.000000") + `","description":"Build Go services."}`
	var first, second models.JobWithMatch
	if w := call(t, (&Server{Store: st, Secret: secret}).Handler(), "POST", "/api/jobs", ownerSession, body); w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &first) != nil {
		t.Fatalf("the first import: %d %s", w.Code, w.Body.String())
	}
	deleted := false
	racing := poolStore(t, st, func(c *pgxpool.Config) {
		c.ConnConfig.Tracer = &beforeQuery{sql: "INSERT INTO job_matches", do: func() {
			if err := st.DeleteAccount(ctx, owner.ID, owner.Email); err != nil {
				t.Errorf("the deletion in between: %v", err)
			}
			deleted = true
		}}
	})
	w := call(t, (&Server{Store: racing, Secret: secret}).Handler(), "POST", "/api/jobs", session, body)
	if !deleted {
		t.Fatal("nothing was deleted in between")
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &second) != nil {
		t.Fatalf("the import that lost the posting: %d %s", w.Code, w.Body.String())
	}
	if second.Job.ID == first.Job.ID || second.Job.Company != first.Job.Company || second.Match.Score == 0 || second.Match.Score != first.Match.Score {
		t.Errorf("the import answered %+v, want the posting stored again and scored as before", second)
	}
}

// Two people can paste the same new posting at the same moment. The later one
// gets the job the earlier one stored.
func TestImportFindsThePostingStoredMeanwhilePostgres(t *testing.T) {
	st, ctx := ownStore(t), context.Background()
	const secret = "import-at-once"
	_, first := profileUser(t, st, "import-first", secret)
	_, second := profileUser(t, st, "import-second", secret)
	company := "Import At Once " + time.Now().Format("20060102150405.000000")
	body := `{"title":"Backend Engineer","company":"` + company + `","description":"Build Go services."}`
	var earlier, later models.JobWithMatch
	racing := poolStore(t, st, func(c *pgxpool.Config) {
		c.ConnConfig.Tracer = &beforeQuery{sql: "INSERT INTO companies", do: func() {
			if w := call(t, (&Server{Store: st, Secret: secret}).Handler(), "POST", "/api/jobs", first, body); w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &earlier) != nil {
				t.Errorf("the earlier import: %d %s", w.Code, w.Body.String())
			}
		}}
	})
	w := call(t, (&Server{Store: racing, Secret: secret}).Handler(), "POST", "/api/jobs", second, body)
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &later) != nil || earlier.Job.ID == "" || later.Job.ID != earlier.Job.ID || later.Match.Score == 0 {
		t.Errorf("the later import: %d %s, want the job %q", w.Code, w.Body.String(), earlier.Job.ID)
	}
	var stored int
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE company=$1`, company).Scan(&stored); err != nil || stored != 1 {
		t.Errorf("%d postings stored (%v), want one", stored, err)
	}
}

// A second report closes a posting for everyone, unless the first reporter's
// account was deleted while its link was checked.
func TestReportOutlivesTheDeletionOfTheOtherReporterPostgres(t *testing.T) {
	st, ctx := ownStore(t), context.Background()
	const secret = "report-test"
	_, owner := profileUser(t, st, "report-owner", secret)
	for _, leaves := range []bool{false, true} {
		reporter, earlier := profileUser(t, st, "report-earlier", secret)
		_, later := profileUser(t, st, "report-later", secret)
		body := `{"title":"Backend Engineer","company":"Report Test ` + time.Now().Format("20060102150405.000000") + `","description":"Build Go services."}`
		h := (&Server{Store: st, Secret: secret}).Handler()
		var job models.JobWithMatch
		for _, session := range []string{owner, earlier, later} {
			if w := call(t, h, "POST", "/api/jobs", session, body); w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &job) != nil {
				t.Fatalf("importing: %d %s", w.Code, w.Body.String())
			}
		}
		path := "/api/jobs/" + job.Job.ID + "/report"
		if w := call(t, h, "POST", path, earlier, ""); w.Code != 200 {
			t.Fatalf("the first report: %d %s", w.Code, w.Body.String())
		}
		reached := false
		racing := poolStore(t, st, func(c *pgxpool.Config) {
			c.ConnConfig.Tracer = &beforeQuery{sql: "SELECT 1 FROM jobs WHERE id=$1 FOR NO KEY UPDATE", do: func() {
				reached = true
				if !leaves {
					return
				}
				if err := st.DeleteAccount(ctx, reporter.ID, reporter.Email); err != nil {
					t.Errorf("the deletion in between: %v", err)
				}
			}}
		})
		var answer jobReport
		if w := call(t, (&Server{Store: racing, Secret: secret}).Handler(), "POST", path, later, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &answer) != nil || !reached {
			t.Fatalf("the second report: %d %s, reached the closing %v", w.Code, w.Body.String(), reached)
		}
		if answer.Closed == leaves || answer.HiddenForYou != leaves {
			t.Errorf("first reporter leaves %v: the second was answered %+v", leaves, answer)
		}
		var seen models.JobWithMatch
		if w := call(t, h, "GET", "/api/jobs/"+job.Job.ID, owner, ""); json.Unmarshal(w.Body.Bytes(), &seen) != nil || (seen.Job.ClosedAt != nil) == leaves {
			t.Errorf("first reporter leaves %v: someone else sees it closed at %v", leaves, seen.Job.ClosedAt)
		}
	}
}

// stalledReader takes no byte of a download until released.
type stalledReader struct {
	*httptest.ResponseRecorder
	started chan struct{}
	release <-chan struct{}
}

func (s *stalledReader) Write(p []byte) (int, error) {
	if s.Header().Get("Content-Disposition") != "" {
		select {
		case s.started <- struct{}{}:
		default:
		}
		<-s.release
	}
	return s.ResponseRecorder.Write(p)
}

// A download holds a database connection for as long as its reader takes, so
// slow readers in several accounts must leave some to everyone else, however
// small the pool.
func TestStalledExportsLeaveConnectionsToOthersPostgres(t *testing.T) {
	st := ownStore(t)
	for connections, downloads := range map[int32]int{3: 2, 2: 1} {
		t.Run(fmt.Sprintf("%d connections", connections), func(t *testing.T) { stalledExports(t, st, connections, downloads) })
	}
}

func stalledExports(t *testing.T, st *store.Store, connections int32, downloads int) {
	const secret = "stalled-test"
	sessions := make([]string, 4)
	for i := range sessions {
		_, sessions[i] = profileUser(t, st, "stalled", secret)
	}
	small := poolStore(t, st, func(c *pgxpool.Config) { c.MinConns, c.MaxConns = 0, connections })
	h := (&Server{Store: small, Secret: secret}).Handler()
	release := make(chan struct{})
	var running sync.WaitGroup
	free := sync.OnceFunc(func() { close(release); running.Wait() })
	defer free()
	download := func(session string) (*stalledReader, <-chan struct{}) {
		w := &stalledReader{httptest.NewRecorder(), make(chan struct{}, 1), release}
		r := httptest.NewRequest("GET", "/api/account/export", nil)
		r.Header.Set("Authorization", "Bearer "+session)
		done := make(chan struct{})
		running.Go(func() { defer close(done); h.ServeHTTP(w, r) })
		return w, done
	}
	stalled := make([]*stalledReader, downloads)
	for i := range stalled {
		stalled[i], _ = download(sessions[i])
		select {
		case <-stalled[i].started:
		case <-time.After(10 * time.Second):
			t.Fatalf("download %d did not start", i+1)
		}
	}
	next, done := download(sessions[2])
	select {
	case <-done:
		if next.Code != 429 || errorText(t, next.ResponseRecorder) != "Other people are downloading their data right now. Try again in a few minutes." {
			t.Errorf("one more download: %d %s, want 429", next.Code, next.Body.String())
		}
	case <-next.started:
		t.Error("one more download started")
	case <-time.After(10 * time.Second):
		t.Error("one more download was not answered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/profile", nil)
	r.Header.Set("Authorization", "Bearer "+sessions[3])
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("an ordinary request meanwhile: %d %s", w.Code, w.Body.String())
	}
	free()
	for i, s := range stalled {
		if s.Code != 200 || !json.Valid(s.Body.Bytes()) {
			t.Errorf("stalled download %d ended as %d with %d bytes", i+1, s.Code, s.Body.Len())
		}
	}
	if w := call(t, h, "GET", "/api/account/export", sessions[2], ""); w.Code != 200 {
		t.Errorf("a download once the others ended: %d %s", w.Code, w.Body.String())
	}
}
