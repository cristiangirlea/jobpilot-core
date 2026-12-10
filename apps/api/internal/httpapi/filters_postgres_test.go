package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
)

// Older clients must not disable rules during an unrelated edit.
func TestFilterPutPreservesOmittedGatesPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "filter-put-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
	const secret = "filter-put-test-secret"
	token, err := auth.Token(u.ID, u.Email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Discovery: discovery.NewService(st), Secret: secret, TokenTTL: time.Hour}).Handler()
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		path := "/api/filters"
		if method == http.MethodPut {
			created := call(t, h, http.MethodPost, path, token, `{"name":"Invalid policy test"}`)
			if created.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", created.Code, created.Body)
			}
			var f models.FilterPreset
			if err := json.Unmarshal(created.Body.Bytes(), &f); err != nil {
				t.Fatal(err)
			}
			path += "/" + f.ID
		}
		invalid := call(t, h, method, path, token, `{"name":"Invalid policy","history_mode":"never"}`)
		if invalid.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s invalid history_mode: %d %s", method, invalid.Code, invalid.Body)
		}
	}
	for _, tc := range []struct {
		name, fields          string
		eligibility, language bool
	}{
		{"omit both", "", true, true},
		{"disable eligibility only", `,"reject_eligibility_requirements":false`, false, true},
		{"disable language only", `,"reject_unlisted_languages":false`, true, false},
		{"disable both", `,"reject_eligibility_requirements":false,"reject_unlisted_languages":false`, false, false},
		{"explicit true", `,"reject_eligibility_requirements":true,"reject_unlisted_languages":true`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created := call(t, h, http.MethodPost, "/api/filters", token, `{"name":"Gates","history_mode":"company","history_lookback":"since","history_since":"2026-01-15","reject_eligibility_requirements":true,"reject_unlisted_languages":true}`)
			if created.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", created.Code, created.Body)
			}
			var f models.FilterPreset
			if err := json.Unmarshal(created.Body.Bytes(), &f); err != nil {
				t.Fatal(err)
			}
			updated := call(t, h, http.MethodPut, "/api/filters/"+f.ID, token, `{"name":"Edited","max_age_days":7`+tc.fields+`}`)
			if updated.Code != http.StatusOK {
				t.Fatalf("update: %d %s", updated.Code, updated.Body)
			}
			if err := json.Unmarshal(updated.Body.Bytes(), &f); err != nil {
				t.Fatal(err)
			}
			if f.HistoryMode != "company" || f.HistoryLookback != "since" || f.HistorySince != "2026-01-15" {
				t.Fatalf("response history policy changed: %+v", f)
			}
			if f.RejectEligibilityRequirements != tc.eligibility || f.RejectUnlistedLanguages != tc.language || f.MaxAgeDays != 7 {
				t.Fatalf("response rules changed: %+v", f)
			}
			stored, err := st.Filters(ctx, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, got := range stored {
				if got.ID == f.ID {
					found = true
					if got.HistoryMode != "company" || got.HistoryLookback != "since" || got.HistorySince != "2026-01-15" {
						t.Fatalf("stored history policy changed: %+v", got)
					}
					if got.RejectEligibilityRequirements != tc.eligibility || got.RejectUnlistedLanguages != tc.language || got.MaxAgeDays != 7 {
						t.Fatalf("stored rules changed: %+v", got)
					}
				}
			}
			if !found {
				t.Fatal("missing stored filter")
			}
		})
	}
}

// A save from a preset that changed after it was opened answers 409 with
// filter_changed and keeps the other save's change; without a version it
// saves as before.
func TestFilterPutRefusesAStaleVersionPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "filter-stale-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
	const secret = "filter-stale-test-secret"
	token, err := auth.Token(u.ID, u.Email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Discovery: discovery.NewService(st), Secret: secret, TokenTTL: time.Hour}).Handler()
	created := call(t, h, http.MethodPost, "/api/filters", token, `{"name":"Main","active":true,"locations":["Lisbon"],"excluded_technologies":["PHP"]}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	var f models.FilterPreset
	if err := json.Unmarshal(created.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	if f.Version != 1 {
		t.Fatalf("a new preset should answer version 1: %s", created.Body)
	}
	path := "/api/filters/" + f.ID
	body := func(version int64, locations, excluded string) string {
		return `{"name":"Main","active":true,"version":` + strconv.FormatInt(version, 10) + `,"locations":` + locations + `,"excluded_technologies":` + excluded + `,"reject_eligibility_requirements":false,"reject_unlisted_languages":false,"history_mode":"warn","history_lookback":"all","history_since":""}`
	}
	first := call(t, h, http.MethodPut, path, token, body(1, `["Lisbon"]`, `["PHP","Perl"]`))
	if first.Code != http.StatusOK {
		t.Fatalf("first save: %d %s", first.Code, first.Body)
	}
	stale := call(t, h, http.MethodPut, path, token, body(1, `["Porto"]`, `["PHP"]`))
	var problem struct{ Error, Code string }
	_ = json.Unmarshal(stale.Body.Bytes(), &problem)
	if stale.Code != http.StatusConflict || problem.Code != FilterChangedCode || problem.Error == "" {
		t.Fatalf("a save from version 1 after version 2 was stored: %d %s", stale.Code, stale.Body)
	}
	listed := call(t, h, http.MethodGet, "/api/filters", token, "")
	var presets []models.FilterPreset
	if err := json.Unmarshal(listed.Body.Bytes(), &presets); err != nil || len(presets) != 1 {
		t.Fatalf("list: %s %v", listed.Body, err)
	}
	if p := presets[0]; p.Version != 2 || len(p.ExcludedTechnologies) != 2 || p.Locations[0] != "Lisbon" {
		t.Fatalf("the refused save must change nothing: %+v", p)
	}
	// A body without the rule fields, as older clients send, is filled in
	// from the stored preset; with a stale version it is still refused.
	partial := call(t, h, http.MethodPut, path, token, `{"name":"Main","active":true,"version":1,"locations":["Porto"],"excluded_technologies":["PHP"]}`)
	if partial.Code != http.StatusConflict {
		t.Fatalf("a stale save without the rule fields: %d %s", partial.Code, partial.Body)
	}
	versioned := call(t, h, http.MethodPost, "/api/filters", token, `{"name":"Second","version":7}`)
	var second models.FilterPreset
	if err := json.Unmarshal(versioned.Body.Bytes(), &second); err != nil || versioned.Code != http.StatusCreated || second.Version != 1 {
		t.Fatalf("a new preset starts at version 1 whatever it names: %d %s", versioned.Code, versioned.Body)
	}
	unversioned := call(t, h, http.MethodPut, path, token, `{"name":"Main","active":true,"locations":["Porto"],"excluded_technologies":["PHP"],"reject_eligibility_requirements":false,"reject_unlisted_languages":false,"history_mode":"warn","history_lookback":"all","history_since":""}`)
	if unversioned.Code != http.StatusOK {
		t.Fatalf("a save without a version: %d %s", unversioned.Code, unversioned.Body)
	}
}

// A filter save's re-score waits for a matching pass in progress and scores
// with the filter as it stands then: a save that lands meanwhile is what the
// stored matches show, not the save that started the re-score.
func TestFilterSaveRescoresWithTheLatestFilterPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "filter-rescore-secret"
	u, session := profileUser(t, st, "filter-rescore", secret)
	run := time.Now().Format("20060102150405.000000000")
	job, err := st.CreateDiscoveredJob(ctx, u.ID, "", "", "", "", run, models.JobInput{Title: "Platform Engineer", Company: "Filter Rescore " + run, Description: "Build Go services", ApplyURL: "https://example.test/filter-rescore/" + run})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,70)`, u.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	empty := models.FilterPreset{Name: "Main", Active: true, IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{},
		RemoteTypes: []string{}, Currency: "EUR", EmploymentTypes: []string{}, ExcludedIndustries: []string{}, RequiredSkills: []string{},
		IncludedTechnologies: []string{}, ExcludedTechnologies: []string{}}
	f, err := st.SaveFilter(ctx, u.ID, empty)
	if err != nil {
		t.Fatal(err)
	}
	svc := discovery.NewService(st)
	h := (&Server{Store: st, Discovery: svc, Secret: secret}).Handler()

	// Without another save, the job passes this filter.
	baseline := call(t, h, http.MethodPut, "/api/filters/"+f.ID, session, `{"name":"Main","active":true,"version":`+strconv.FormatInt(f.Version, 10)+`}`)
	if baseline.Code != http.StatusOK {
		t.Fatalf("baseline save: %d %s", baseline.Code, baseline.Body)
	}
	if err = json.Unmarshal(baseline.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	if matched, err := st.Job(ctx, u.ID, job.ID); err != nil || matched.Match.Rejected {
		t.Fatalf("the job should pass the filter before the exclusion: %+v %v", matched.Match, err)
	}

	unlock := svc.LockMatching(u.ID)
	done := make(chan int, 1)
	go func() {
		done <- call(t, h, http.MethodPut, "/api/filters/"+f.ID, session, `{"name":"Main renamed","active":true,"version":`+strconv.FormatInt(f.Version, 10)+`}`).Code
	}()
	// The save commits first; only its re-score is held back.
	var renamed models.FilterPreset
	for deadline := time.Now().Add(10 * time.Second); renamed.Name != "Main renamed"; time.Sleep(20 * time.Millisecond) {
		active, err := st.ActiveFilter(ctx, u.ID)
		if err != nil || active == nil {
			unlock()
			t.Fatalf("active filter: %v %v", active, err)
		}
		renamed = *active
		if time.Now().After(deadline) {
			unlock()
			t.Fatal("the save did not commit")
		}
	}
	select {
	case code := <-done:
		unlock()
		t.Fatalf("the save's re-score did not wait for the matching lock (answered %d)", code)
	case <-time.After(300 * time.Millisecond):
	}
	// Another save lands while the first one's re-score waits.
	renamed.ExcludedTitleWords = []string{"Engineer"}
	if _, err = st.SaveFilter(ctx, u.ID, renamed); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()
	if code := <-done; code != http.StatusOK {
		t.Fatalf("save = %d", code)
	}
	matched, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !matched.Match.Rejected {
		t.Fatal("the re-score used the filter as it was saved, not as it stood when the re-score ran")
	}
}
