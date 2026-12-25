package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// Only what the user ticked in the review reaches the profile.
func TestCVImportWritesOnlyWhatWasSelectedPostgres(t *testing.T) {
	dsn := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated throwaway database")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := store.New(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const secret = "cv-import-test-only"
	h := (&Server{Store: st, Discovery: discovery.NewService(st), Secret: secret}).Handler()
	run := fmt.Sprint(time.Now().UnixNano())
	user := func(name string) (string, string) {
		u, err := st.CreateUser(ctx, "cv-import-"+name+run+"@example.test", "fake")
		must(err)
		t.Cleanup(func() {
			if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID); err != nil {
				t.Error(err)
			}
		})
		token, err := auth.Token(u.ID, u.Email, secret, time.Hour)
		must(err)
		return u.ID, token
	}
	ana, session := user("ana")
	_, bob := user("bob")
	call := func(token, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.10:5555"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	must(st.SaveProfile(ctx, ana, models.Profile{Name: "Alex Example", Email: "kept@example.test"}))
	_, err = st.AddExperience(ctx, ana, models.WorkExperience{Company: "Example Works", Title: "Engineer", StartDate: "2020", Current: true, Description: "By hand."})
	must(err)
	_, err = st.AddSkill(ctx, ana, models.Skill{Name: "Go", Level: "advanced", Years: 3})
	must(err)
	reading := map[string]any{
		"name": "Alex Example", "email": "from-cv@example.test", "phone": "555-0100", "summary": "An invented summary.",
		"experiences": []models.WorkExperience{{Company: "Example Works", Title: "Engineer", StartDate: "2020", EndDate: "2024"}, {Company: "Ticked Example", Title: "Developer"}, {Company: "Unticked Example", Title: "Tester"}},
		"skills":      []models.Skill{{Name: "Go", Years: 5}, {Name: "Golang"}, {Name: "Rust"}, {Name: "Perl"}},
	}
	upload := func() models.CVDocument {
		t.Helper()
		doc, err := st.SaveCV(ctx, ana, models.CVDocument{Kind: "base", Filename: "synthetic.txt", Format: "text", Fingerprint: "synthetic-import", Parsed: reading}, []byte("synthetic import"))
		must(err)
		return doc
	}
	doc := upload()
	path := "/api/cv/" + doc.ID + "/import"
	review := func() (got store.CVImportReview) {
		t.Helper()
		code, body := call(session, "GET", path, "")
		if code != 200 {
			t.Fatalf("the review: %d %s", code, body)
		}
		must(json.Unmarshal([]byte(body), &got))
		return got
	}
	// state is all the profile holds, in words.
	state := func() string {
		t.Helper()
		p, err := st.Profile(ctx, ana)
		must(err)
		list, err := st.Blacklist(ctx, ana)
		must(err)
		out := []string{p.Name, p.Email, p.Phone, p.Summary, fmt.Sprint(len(list))}
		for _, x := range p.Experiences {
			out = append(out, fmt.Sprintf("%s %s-%s %t %s", x.Company, x.StartDate, x.EndDate, x.Current, x.Description))
		}
		for _, x := range p.Skills {
			out = append(out, fmt.Sprintf("%s %s %g", x.Name, x.Level, x.Years))
		}
		return strings.Join(out, "|")
	}
	post := func(token, fingerprint string, keys ...string) (int, string) {
		raw, _ := json.Marshal(map[string]any{"fingerprint": fingerprint, "items": append([]string{}, keys...)})
		return call(token, "POST", path, string(raw))
	}

	job, err := st.CreateDiscoveredJob(ctx, ana, "", "", "", "", "cv-import-"+run, models.JobInput{Title: "Engineer", Company: "CV Import Test " + run, Description: "An invented posting."})
	must(err)
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, job.ID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM companies WHERE name=$1`, job.Company); err != nil {
			t.Error(err)
		}
	})
	_, err = st.SaveJobMatch(ctx, ana, job.ID, models.Evaluation{Score: 1}, "")
	must(err)
	// match is the stored score, which any re-score replaces.
	match := func() int {
		t.Helper()
		x, err := st.Job(ctx, ana, job.ID)
		must(err)
		return x.Match.Score
	}

	untouched := state()
	first := review()
	marks := map[string]string{}
	for _, item := range first.Items {
		marks[item.Key] = item.Status
	}
	for key, want := range map[string]string{"field:name": "same", "field:email": "change", "field:phone": "new", "experience:0": "change", "experience:1": "new", "skill:0": "change", "skill:1": "similar", "skill:2": "new"} {
		if marks[key] != want {
			t.Errorf("%s is %q, want %q", key, marks[key], want)
		}
	}
	if len(first.Items) != 11 {
		t.Errorf("%d items", len(first.Items))
	}
	for _, method := range []string{"GET", "POST"} {
		if code, _ := call(bob, method, path, `{"items":[]}`); code != 404 {
			t.Errorf("another user's %s: %d", method, code)
		}
	}
	// A re-score that cannot succeed fails an import, but not one with nothing to do.
	working := h
	h = (&Server{Store: st, Discovery: discovery.NewService(st), Secret: secret, rescoreTimeout: time.Nanosecond}).Handler()
	if code, body := post(session, first.Fingerprint); code != 200 {
		t.Errorf("nothing selected, without a re-score: %d %s", code, body)
	}
	h = working
	if code, body := post(session, first.Fingerprint); code != 200 || !strings.Contains(body, `"imported_fields":[]`) {
		t.Errorf("nothing selected: %d %s", code, body)
	}
	if code, body := post(session, first.Fingerprint, "field:name"); code != 200 || !strings.Contains(body, `"imported_fields":[]`) {
		t.Errorf("only what is there already: %d %s", code, body)
	}
	for _, fingerprint := range []string{first.Fingerprint, "", "stale"} {
		if code, _ := call(session, "POST", path, `{"fingerprint":"`+fingerprint+`","items":null}`); code != 400 {
			t.Errorf("null instead of a selection: %d", code)
		}
	}
	if code, _ := post(session, first.Fingerprint, "field:phone", "skill:99"); code != 400 {
		t.Errorf("an unknown item: %d", code)
	}
	if code, _ := post(session, "", "field:phone"); code != 409 {
		t.Errorf("no review: %d", code)
	}
	if got := match(); got != 1 {
		t.Errorf("nothing was imported, and the match was scored again: %d", got)
	}
	if got := state(); got != untouched {
		t.Fatalf("reading, an empty selection and refusals changed the profile:\n%s\n%s", got, untouched)
	}

	code, body := post(session, first.Fingerprint, "field:name", "field:phone", "experience:0", "experience:1", "skill:0", "skill:1")
	if code != 200 || !strings.Contains(body, `"imported_fields":["phone"],"added_experiences":1,"updated_experiences":1,"added_skills":1,"updated_skills":1,"excluded_employers":["Ticked Example"]`) {
		t.Errorf("the import: %d %s", code, body)
	}
	if got := match(); got == 1 {
		t.Error("the match was not scored again after the import")
	}
	want := "Alex Example|kept@example.test|555-0100||0|Example Works 2020-2024 false By hand.|Ticked Example - false |Go advanced 5|Golang  0"
	if got := state(); got != want {
		t.Errorf("after the import:\n%s\nwant:\n%s", got, want)
	}
	// The same review again: the profile is no longer the one it showed.
	if code, body := post(session, first.Fingerprint, "skill:2"); code != 409 || !strings.Contains(body, "Open it again") {
		t.Errorf("a review the profile outgrew: %d %s", code, body)
	}
	if got := state(); got != want {
		t.Errorf("a refused import changed the profile: %s", got)
	}
	latest := review()
	reading["phone"] = "555-0199"
	if again := upload(); again.ID != doc.ID {
		t.Fatalf("the same file uploaded again is %s, not %s", again.ID, doc.ID)
	}
	if code, _ := post(session, latest.Fingerprint, "skill:2"); code != 409 || state() != want {
		t.Errorf("a review of an earlier reading of the CV: %d", code)
	}
	for _, item := range latest.Items {
		if done := map[string]bool{"field:phone": true, "experience:0": true, "experience:1": true, "skill:0": true, "skill:1": true}[item.Key]; done && item.Status != store.ImportSame {
			t.Errorf("%s is %s after it was imported", item.Key, item.Status)
		}
	}

	// What the CV lists twice is saved once, with what both say.
	role := func(description, end string) models.WorkExperience {
		return models.WorkExperience{Company: "Ticked Example", Title: "Developer", Description: description, EndDate: end}
	}
	reading["experiences"] = []models.WorkExperience{role("- Used C++", ""), role("- Used C", "2023")}
	reading["skills"] = []models.Skill{{Name: "\u00b5Vision", Years: 2}, {Name: "\u03bcVision", Years: 3}}
	upload()
	code, body = post(session, review().Fingerprint, "experience:0", "skill:0")
	if code != 200 || !strings.Contains(body, `"added_experiences":0,"updated_experiences":1,"added_skills":1,"updated_skills":0`) {
		t.Errorf("roles and skills listed twice: %d %s", code, body)
	}
	want = strings.Replace(want, "Ticked Example - false ", "Ticked Example -2023 false - Used C++\n- Used C", 1) + "|\u00b5Vision  2"
	if got := state(); got != want {
		t.Errorf("after importing what is listed twice:\n%s\nwant:\n%s", got, want)
	}

	// The same skill in another spelling of its letters changes the saved one.
	vision := func() (found []models.Skill) {
		p, err := st.Profile(ctx, ana)
		must(err)
		for _, x := range p.Skills {
			if strings.HasSuffix(x.Name, "Vision") {
				found = append(found, x)
			}
		}
		return found
	}
	kept := vision()
	reading["experiences"], reading["skills"] = []models.WorkExperience{}, []models.Skill{{Name: "\u03bcVision", Years: 4}}
	upload()
	if code, body = post(session, review().Fingerprint, "skill:0"); code != 200 || !strings.Contains(body, `"added_skills":0,"updated_skills":1`) {
		t.Errorf("a skill in another spelling: %d %s", code, body)
	}
	if after := vision(); len(kept) != 1 || len(after) != 1 || after[0].ID != kept[0].ID || after[0].Years != 4 {
		t.Errorf("the skill is %+v, was %+v", after, kept)
	}

	// A role listed twice reaches an empty profile as one.
	eve, evening := user("eve")
	reading["experiences"], reading["skills"] = []models.WorkExperience{role("- Used C++", ""), role("- Used C", "2023")}, []models.Skill{}
	own, err := st.SaveCV(ctx, eve, models.CVDocument{Kind: "base", Filename: "synthetic.txt", Format: "text", Fingerprint: "synthetic-import", Parsed: reading}, []byte("synthetic import"))
	must(err)
	path = "/api/cv/" + own.ID + "/import"
	code, body = call(evening, "GET", path, "")
	var hers store.CVImportReview
	must(json.Unmarshal([]byte(body), &hers))
	if code, body = post(evening, hers.Fingerprint, "experience:0"); code != 200 || !strings.Contains(body, `"added_experiences":1`) {
		t.Errorf("a repeated role into an empty profile: %d %s", code, body)
	}
	if p, err := st.Profile(ctx, eve); err != nil || len(p.Experiences) != 1 || p.Experiences[0].EndDate != "2023" || p.Experiences[0].Description != "- Used C++\n- Used C" {
		t.Errorf("the repeated role is saved as %+v, %v", p.Experiences, err)
	}
	path = "/api/cv/" + doc.ID + "/import"

	// A request without a review only adds, and knows a skill saved with spaces.
	if _, err = pool.Exec(ctx, `UPDATE skills SET name=' Go ' WHERE user_id=$1 AND name='Go'`, ana); err != nil {
		t.Fatal(err)
	}
	reading["skills"] = []models.Skill{{Name: "go", Years: 9}, {Name: "Rust"}}
	upload()
	code, body = call(session, "POST", path, `{"fields":["phone"],"import_skills":true}`)
	if code != 200 || !strings.Contains(body, `"imported_fields":["phone"],"added_experiences":0,"updated_experiences":0,"added_skills":1,"updated_skills":0`) {
		t.Errorf("without a review: %d %s", code, body)
	}
}
