package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// GET /api/answers names a job-only answer's job in the words the web app
// reads, and leaves the field out once the job is deleted.
func TestAnswerListNamesItsJobPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st, run := store.New(pool), time.Now().Format("20060102150405.000000")
	email := "answer-job-" + run + "@example.test"
	user, err := st.CreateUser(ctx, email, "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.InsertJob(ctx, user.ID, models.JobInput{
		Title: "Backend Engineer", Company: "Answer Job Test " + run, Description: "Build services.", ApplyURL: "https://example.test/answer-job-" + run,
	}, models.Evaluation{Score: 80}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveAnswer(ctx, user.ID, models.AnswerEntry{QuestionKey: "other", QuestionText: "Why us?", QuestionNormalized: "why us", Answer: "An answer.",
		RoleFamily: "backend", Scope: models.AnswerScopeJob, JobID: job.Job.ID, Source: "human", Approved: true}); err != nil {
		t.Fatal(err)
	}
	token, err := auth.Token(user.ID, email, "answer-job-test-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Secret: "answer-job-test-secret", FrontendURL: "http://localhost:3000"}).Handler()
	list := func(token string) (int, []map[string]any) {
		r := httptest.NewRequest(http.MethodGet, "/api/answers", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out []map[string]any
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out) != 1 {
				t.Fatalf("want one answer, got %s, %v", w.Body, err)
			}
		}
		return w.Code, out
	}
	if code, _ := list("nobody"); code != http.StatusUnauthorized {
		t.Errorf("without a session: want 401, got %d", code)
	}
	want := map[string]any{"id": job.Job.ID, "slug": job.Job.Slug, "title": job.Job.Title, "company": job.Job.Company}
	if code, got := list(token); code != http.StatusOK || !reflect.DeepEqual(got[0]["job"], want) {
		t.Errorf("want %v, got %d %v", want, code, got)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, job.Job.ID); err != nil {
		t.Fatal(err)
	}
	_, got := list(token)
	if _, named := got[0]["job"]; named || got[0]["scope"] != "job" {
		t.Errorf("a deleted job must be left out, got %v", got[0])
	}
}
