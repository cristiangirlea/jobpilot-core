package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
)

// With scoring on, a re-score, a manual import and the job page use the current extraction; without one, the rules.
func TestScoringOnRoutesAgainstPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "scoring-on-test-secret"
	job := models.JobInput{
		Title: "Backend Engineer", Company: "Example GmbH", Description: "Go and Rust required.",
		ApplyURL: "https://example.test/jobs/scoring-on",
	}
	answered := shadowRouteJob(t, ctx, st, job, discovery.Fingerprint(job))
	unanswered := shadowRouteJob(t, ctx, st, models.JobInput{
		Title: "Platform Engineer", Company: "Example GmbH", Description: "Go and Rust required.",
	}, "")
	model := "http-scoring-on-" + answered
	saveShadowRouteAnswer(t, ctx, st, answered, model, job)

	for _, mode := range []string{"on", "shadow"} {
		t.Run(mode, func(t *testing.T) {
			user, token := shadowRouteAccount(t, ctx, st, secret)
			if err := st.SaveProfile(ctx, user.ID, models.Profile{Name: "Alex Example", DesiredTitles: []string{"Backend Engineer"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.AddSkill(ctx, user.ID, models.Skill{Name: "Go"}); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{answered, unanswered} {
				if _, err := st.SaveJobMatch(ctx, user.ID, id, models.Evaluation{Score: 55}, ""); err != nil {
					t.Fatal(err)
				}
			}
			svc := &discovery.Service{Store: st, ExtractionModel: model, ShadowScoring: true, UseExtraction: mode == "on"}
			s := &Server{Store: st, Discovery: svc, Secret: secret, ExtractionModel: model, ExtractionScoring: mode}
			h := s.Handler()
			read := func(id string) models.JobWithMatch {
				t.Helper()
				w := call(t, h, "GET", "/api/jobs/"+id, token, "")
				var out models.JobWithMatch
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
					t.Fatalf("GET job = %d %s", w.Code, w.Body)
				}
				return out
			}
			// A match stored before the switch still shows the rules' result, so the page shows no extraction for it.
			if stale := read(answered); stale.Extraction != nil || stale.Match.Score != 55 {
				t.Fatalf("match not yet re-scored = score %d, extraction %+v; want the stored match and no extraction", stale.Match.Score, stale.Extraction)
			}
			if w := call(t, h, "POST", "/api/filters", token, `{"name":"Backend roles","active":true}`); w.Code != 201 {
				t.Fatalf("POST filter = %d %s", w.Code, w.Body)
			}
			got := read(answered)
			if mode == "on" {
				if len(got.Match.MissingSkills) != 0 || got.Extraction == nil || len(got.Extraction.Required) != 1 ||
					got.Extraction.Required[0].Quote != job.Description {
					t.Fatalf("answered job = missing %v, extraction %+v; want the extraction's match and its entries", got.Match.MissingSkills, got.Extraction)
				}
			} else if len(got.Match.MissingSkills) != 1 || got.Extraction != nil {
				t.Fatalf("answered job in shadow = missing %v, extraction %+v; want the rules' match and no extraction", got.Match.MissingSkills, got.Extraction)
			}
			if other := read(unanswered); len(other.Match.MissingSkills) != 1 || other.Extraction != nil {
				t.Fatalf("unanswered job = missing %v, extraction %+v; want the rules' match", other.Match.MissingSkills, other.Extraction)
			}
			if mode == "on" {
				// A replacement answer keeps its row; until the match is re-scored with it, the page shows none.
				if _, err := st.DB.Exec(ctx, `UPDATE job_extractions SET created_at=created_at+interval '1 second' WHERE job_id=$1 AND model=$2`, answered, model); err != nil {
					t.Fatal(err)
				}
				if got := read(answered); got.Extraction != nil {
					t.Fatalf("after a replaced answer, extraction = %+v; want none until the match is re-scored", got.Extraction)
				}
				if _, err := st.DB.Exec(ctx, `UPDATE job_extractions SET created_at=created_at-interval '1 second' WHERE job_id=$1 AND model=$2`, answered, model); err != nil {
					t.Fatal(err)
				}
				s.extractionShown = func(context.Context, string, string) (*models.Extraction, error) {
					return nil, errors.New("example lookup failure")
				}
				if got := read(answered); got.Extraction != nil || len(got.Match.MissingSkills) != 0 {
					t.Fatalf("with a failed lookup = missing %v, extraction %+v; want the job served without it", got.Match.MissingSkills, got.Extraction)
				}
				s.extractionShown = nil
			}

			body, err := json.Marshal(job)
			if err != nil {
				t.Fatal(err)
			}
			w := call(t, h, "POST", "/api/jobs", token, string(body))
			var imported models.JobWithMatch
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &imported) != nil || imported.Job.ID != answered {
				t.Fatalf("POST job = %d %s", w.Code, w.Body)
			}
			if wantMissing := map[string]int{"on": 0, "shadow": 1}[mode]; len(imported.Match.MissingSkills) != wantMissing {
				t.Fatalf("imported match missing %v, want %d", imported.Match.MissingSkills, wantMissing)
			}
		})
	}
}
