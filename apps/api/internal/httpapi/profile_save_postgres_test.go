package httpapi

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// profileUser creates an account with a saved profile and a session for it.
func profileUser(t *testing.T, st *store.Store, prefix, secret string) (models.User, string) {
	t.Helper()
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000000")
	u, err := st.CreateUser(ctx, prefix+"-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Profile(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Name, p.Summary, p.YearsExperience = "Ana Example", "Builds payment services.", 5
	p.DesiredTitles, p.Seniorities, p.Seniority = []string{"Backend Engineer"}, []string{"senior"}, "senior"
	if err = st.SaveProfile(ctx, u.ID, p); err != nil {
		t.Fatal(err)
	}
	session, err := auth.Token(u.ID, u.Email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return u, session
}

// A save changes only the fields its body names, so a field another writer
// (a CV import, a second tab) saved since the page loaded is kept.
func TestProfileSaveKeepsFieldsItDoesNotSendPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "profile-save-secret"
	u, session := profileUser(t, st, "profile-save", secret)
	h := (&Server{Store: st, Secret: secret}).Handler()
	stored := func(t *testing.T) models.Profile {
		t.Helper()
		p, err := st.Profile(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	put := func(t *testing.T, body string) models.Profile {
		t.Helper()
		w := call(t, h, "PUT", "/api/profile", session, body)
		if w.Code != 200 {
			t.Fatalf("PUT %s = %d %s", body, w.Code, w.Body)
		}
		var answered models.Profile
		if err := json.Unmarshal(w.Body.Bytes(), &answered); err != nil {
			t.Fatal(err)
		}
		return answered
	}

	// Another writer saves the name after the page loaded.
	p := stored(t)
	p.Name = "Ana Imported"
	if err := st.SaveProfile(ctx, u.ID, p); err != nil {
		t.Fatal(err)
	}
	answered := put(t, `{"summary":"Builds data platforms."}`)
	got := stored(t)
	if got.Name != "Ana Imported" || got.Summary != "Builds data platforms." || got.YearsExperience != 5 ||
		!slices.Equal(got.DesiredTitles, []string{"Backend Engineer"}) || !slices.Equal(got.Seniorities, []string{"senior"}) {
		t.Fatalf("a summary-only save changed other fields: %+v", got)
	}
	if answered.Name != "Ana Imported" || answered.Summary != "Builds data platforms." {
		t.Fatalf("the answer is not the saved profile: %+v", answered)
	}

	for _, tc := range []struct {
		body string
		want []string
	}{
		{`{"seniority":"lead"}`, []string{"lead"}},
		{`{"seniorities":["Staff","staff","mid"]}`, []string{"staff", "mid"}},
		{`{"seniorities":[],"seniority":"junior"}`, []string{"junior"}},
		{`{"seniorities":[]}`, []string{}},
	} {
		put(t, tc.body)
		got := stored(t)
		wantOne := ""
		if len(tc.want) > 0 {
			wantOne = tc.want[0]
		}
		if !slices.Equal(got.Seniorities, tc.want) || got.Seniority != wantOne {
			t.Fatalf("PUT %s: seniorities %v (%q), want %v", tc.body, got.Seniorities, got.Seniority, tc.want)
		}
	}

	put(t, `{"seniorities":["senior","lead"]}`)
	put(t, `{"seniority":null,"name":null}`)
	if got := stored(t); !slices.Equal(got.Seniorities, []string{"senior", "lead"}) || got.Name != "Ana Imported" {
		t.Fatalf("null for a text field must keep it: seniorities %v name %q", got.Seniorities, got.Name)
	}

	put(t, `{"desired_titles":null}`)
	if got := stored(t); len(got.DesiredTitles) != 0 || got.Name != "Ana Imported" {
		t.Fatalf("a null list must clear only that list: %+v", got)
	}

	// A body naming nothing saves nothing new, and still answers with the profile.
	unchanged := stored(t)
	for _, body := range []string{`{}`, `null`} {
		if answered := put(t, body); answered.Name != unchanged.Name || answered.Summary != unchanged.Summary {
			t.Fatalf("PUT %s answered %+v", body, answered)
		}
		if got := stored(t); got.Name != unchanged.Name || got.Summary != unchanged.Summary || !slices.Equal(got.Seniorities, unchanged.Seniorities) {
			t.Fatalf("PUT %s changed the profile: %+v", body, got)
		}
	}

	// An address a CV import stored is judged when a body sends it, not when it is left out.
	p = stored(t)
	p.Email = "ana..example@example.test"
	if err := st.SaveProfile(ctx, u.ID, p); err != nil {
		t.Fatal(err)
	}
	put(t, `{"summary":"Saved without the address."}`)
	if w := call(t, h, "PUT", "/api/profile", session, `{"email":"ana..example@example.test","summary":"Sent with it."}`); w.Code != 422 {
		t.Fatalf("a stored invalid address sent back = %d %s, want 422", w.Code, w.Body)
	}
	if got := stored(t); got.Summary != "Saved without the address." {
		t.Fatalf("a refused save changed the summary: %q", got.Summary)
	}

	// A whole profile still replaces every field it carries.
	whole := models.Profile{Name: "Ana Whole", Email: u.Email, Currency: "EUR", YearsExperience: 7, Seniorities: []string{"mid"}}
	body, _ := json.Marshal(whole)
	put(t, string(body))
	if got := stored(t); got.Name != "Ana Whole" || got.Summary != "" || got.YearsExperience != 7 || !slices.Equal(got.Seniorities, []string{"mid"}) {
		t.Fatalf("a whole profile did not replace the fields: %+v", got)
	}

	before := stored(t)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"name":"Changed","email":"not an address"}`, 422},
		{`{"name":"Changed","Email":"not an address"}`, 422},
		{`{"name":"Changed","email":"not an address","email":null}`, 422},
		{`{"name":"Changed","email":"not an address","Email":null}`, 422},
		{`{"name":"Changed","years_experience":-1}`, 422},
		{`{"name":"Changed","salary_expectation":-5}`, 422},
		{`{"name":"Changed","seniorities":["boss"]}`, 422},
		{`{"name":"Changed","seniority":"boss"}`, 422},
		{`{"name":"Changed","nickname":"Ana"}`, 400},
		{`["name"]`, 400},
		{`{"name":`, 400},
	} {
		if w := call(t, h, "PUT", "/api/profile", session, tc.body); w.Code != tc.code {
			t.Fatalf("PUT %s = %d %s, want %d", tc.body, w.Code, w.Body, tc.code)
		}
		if got := stored(t); got.Name != before.Name || got.YearsExperience != before.YearsExperience {
			t.Fatalf("a refused save %s changed the profile: %+v", tc.body, got)
		}
	}
}

// A save whose re-score fails is still saved, and the answer says so with the
// not-rescored code the clients word themselves.
func TestProfileSaveNotRescoredPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "profile-rescore-secret"
	u, session := profileUser(t, st, "profile-rescore", secret)
	h := (&Server{Store: st, Discovery: discovery.NewService(st), Secret: secret, rescoreTimeout: time.Nanosecond}).Handler()
	w := call(t, h, "PUT", "/api/profile", session, `{"summary":"Saved before the re-score."}`)
	var body map[string]string
	if w.Code != 500 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != NotRescoredCode || body["error"] != NotRescored {
		t.Fatalf("a save whose re-score failed = %d %s", w.Code, w.Body)
	}
	got, err := st.Profile(ctx, u.ID)
	if err != nil || got.Summary != "Saved before the re-score." || got.Name != "Ana Example" {
		t.Fatalf("the save must stand without its re-score: %+v %v", got, err)
	}
}

// A save that names no field still re-scores, so "save your profile again"
// after a failed re-score repairs the matches.
func TestProfileSaveWithNothingChangedRescoresPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "profile-empty-secret"
	u, session := profileUser(t, st, "profile-empty", secret)
	run := time.Now().Format("20060102150405.000000000")
	company := "Empty Save " + run
	job, err := st.CreateDiscoveredJob(ctx, u.ID, "", "", "", "", run, models.JobInput{Title: "Engineer", Company: company, Description: "Build Go services", ApplyURL: "https://example.test/empty-save/" + run})
	if err != nil {
		t.Fatal(err)
	}
	// Below, a match scored against an earlier profile.
	if _, err = st.AddBlacklist(ctx, u.ID, models.BlacklistEntry{CompanyName: company}); err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,70)`, u.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Discovery: discovery.NewService(st), Secret: secret}).Handler()
	if w := call(t, h, "PUT", "/api/profile", session, `{}`); w.Code != 200 {
		t.Fatalf("an empty save = %d %s", w.Code, w.Body)
	}
	matched, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !matched.Match.Rejected {
		t.Fatal("an empty save did not re-score the matches")
	}
}

// A save waits for a profile write in progress and applies its fields on top
// of what that write committed, not on top of what was there before it.
func TestProfileSaveWaitsForTheProfileLockPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "profile-lock-secret"
	u, session := profileUser(t, st, "profile-lock", secret)
	h := (&Server{Store: st, Secret: secret}).Handler()

	// A write in progress holds the user's profile lock, as an import does.
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('profile:' || $1::text, 0))`, u.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- call(t, h, "PUT", "/api/profile", session, `{"summary":"Saved from the setup page."}`).Code
	}()
	select {
	case code := <-done:
		t.Fatalf("the save did not wait for the profile lock (answered %d)", code)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err = tx.Exec(ctx, `UPDATE user_profiles SET name='Ana Imported' WHERE user_id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 200 {
		t.Fatalf("save = %d", code)
	}
	got, err := st.Profile(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Ana Imported" || got.Summary != "Saved from the setup page." {
		t.Fatalf("the save overwrote the committed write: name %q summary %q", got.Name, got.Summary)
	}
}

// A CV import can add an employer to refuse, so it waits for a matching pass in
// progress, saves after it and scores with what was saved meanwhile: an
// exclusion added during the pass rejects the job.
func TestCVImportRescoresUnderTheMatchingLockPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "import-rescore-secret"
	u, session := profileUser(t, st, "import-rescore", secret)
	run := time.Now().Format("20060102150405.000000000")
	company := "Rescore Lock " + run
	job, err := st.CreateDiscoveredJob(ctx, u.ID, "", "", "", "", run, models.JobInput{Title: "Engineer", Company: company, Description: "Build Go services", ApplyURL: "https://example.test/rescore/" + run})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,70)`, u.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	// Only a re-score opens this one again.
	closed, err := st.CreateDiscoveredJob(ctx, u.ID, "", "", "", "", run+"-closed", models.JobInput{Title: "Backend Engineer", Company: "Rescore Other " + run, Description: "Build Go services", ApplyURL: "https://example.test/rescore-other/" + run})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,true,0)`, u.ID, closed.ID); err != nil {
		t.Fatal(err)
	}
	doc, err := st.SaveCV(ctx, u.ID, models.CVDocument{Kind: "base", Filename: "synthetic.txt", Format: "text", Parsed: map[string]any{"phone": "+40 700 000 000"}}, []byte("synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	svc := discovery.NewService(st)
	h := (&Server{Store: st, Discovery: svc, Secret: secret}).Handler()

	unlock := svc.LockMatching(u.ID)
	done := make(chan int, 1)
	go func() {
		done <- call(t, h, "POST", "/api/cv/"+doc.ID+"/import", session, `{"fields":["phone"]}`).Code
	}()
	waiting := func() {
		t.Helper()
		select {
		case code := <-done:
			unlock()
			t.Fatalf("the import did not wait for the matching lock (answered %d)", code)
		case <-time.After(300 * time.Millisecond):
		}
	}
	waiting()
	if _, err = st.AddBlacklist(ctx, u.ID, models.BlacklistEntry{CompanyName: company}); err != nil {
		unlock()
		t.Fatal(err)
	}
	// The pass read the exclusions before that and saves the match it scored.
	if _, err = st.DB.Exec(ctx, `UPDATE job_matches SET rejected=false,rejection_reasons='[]' WHERE user_id=$1 AND job_id=$2`, u.ID, job.ID); err != nil {
		unlock()
		t.Fatal(err)
	}
	waiting()
	if p, err := st.Profile(ctx, u.ID); err != nil || p.Phone != "" {
		unlock()
		t.Fatalf("the import saved before the pass had finished: %q, %v", p.Phone, err)
	}
	unlock()
	if code := <-done; code != 200 {
		t.Fatalf("import = %d", code)
	}
	if p, err := st.Profile(ctx, u.ID); err != nil || p.Phone != "+40 700 000 000" {
		t.Fatalf("the import did not save the phone: %q, %v", p.Phone, err)
	}
	matched, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !matched.Match.Rejected || matched.Job.ApplyURL != "" {
		t.Fatal("the import re-scored with exclusions read before the matching lock")
	}
	if opened, err := st.Job(ctx, u.ID, closed.ID); err != nil || opened.Match.Rejected {
		t.Fatalf("the import did not re-score the other matches: %+v, %v", opened.Match, err)
	}
}

// An account that has saved nothing has no profile row. Every page in the menu
// reads its lists all the same, so each one is [], never null.
func TestFreshAccountListsAreEmptyNotNullPostgres(t *testing.T) {
	st := accountsStore(t)
	const secret = "fresh-account-secret"
	u, err := st.CreateUser(context.Background(), "fresh-"+time.Now().Format("20060102150405.000000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	session, err := auth.Token(u.ID, u.Email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Secret: secret, Discovery: &discovery.Service{Store: st}}).Handler()

	profileLists := func(method, body string) {
		t.Helper()
		w := call(t, h, method, "/api/profile", session, body)
		var got map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil {
			t.Fatalf("%s /api/profile = %d %s", method, w.Code, w.Body)
		}
		for _, list := range []string{"desired_titles", "seniorities", "certifications", "languages", "work_preference",
			"preferred_countries", "preferred_timezones", "industry_preferences", "experiences", "skills", "projects"} {
			if string(got[list]) != "[]" {
				t.Errorf("%s /api/profile: %s = %s, want []", method, list, got[list])
			}
		}
	}
	profileLists("GET", "")
	for _, path := range []string{"experiences", "skills", "projects", "blacklist", "filters", "matches", "applications",
		"answers", "cv", "outbox", "profile/repairs", "tokens", "discovery/runs"} {
		if w := call(t, h, "GET", "/api/"+path, session, ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Errorf("GET /api/%s = %d %s, want []", path, w.Code, w.Body)
		}
	}
	// The first save creates the row and answers the same way.
	profileLists("PUT", `{"name":"Ana Example"}`)
}
