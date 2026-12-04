package store

import (
	"context"
	"reflect"
	"testing"

	"jobpilot/core/api/internal/answers"
)

// Each match comes back as its title and description apart, best first, and
// only the user's own matches.
func TestMatchTextsReturnTitleAndDescriptionApartPostgres(t *testing.T) {
	s := emailTokenStore(t)
	ctx := context.Background()
	user := func() string {
		var id string
		if err := s.DB.QueryRow(ctx, `INSERT INTO users (email, password_hash)
			VALUES (gen_random_uuid()::text || '@example.test', 'unused') RETURNING id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = s.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, id) })
		return id
	}
	job := func(title, description string) string {
		var id string
		if err := s.DB.QueryRow(ctx, `INSERT INTO jobs (title, company, company_normalized, description, discovered_at)
			VALUES ($1, 'Example GmbH', 'example gmbh', $2, now()) RETURNING id`, title, description).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = s.DB.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, id) })
		return id
	}
	mine, other := user(), user()
	best, worse := job("Go", "Further information below."), job("Engineer for GitHub", "Actions improve delivery.")
	for _, m := range []struct {
		user, job string
		score     int
	}{{mine, best, 90}, {mine, worse, 50}, {other, worse, 99}} {
		if _, err := s.DB.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,$3)`, m.user, m.job, m.score); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.MatchTexts(ctx, mine, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"Go", "Further information below."}, {"Engineer for GitHub", "Actions improve delivery."}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MatchTexts = %q, want %q", got, want)
	}
	// Read apart, the title "Go" is asked for once and no GitHub Actions is read across the fields.
	jobs := map[string]int{}
	for _, s := range answers.SuggestSkills(nil, nil, got) {
		jobs[s.Name] = s.Jobs
	}
	if jobs["Go"] != 1 || jobs["GitHub Actions"] != 0 {
		t.Errorf("demand: Go %d, GitHub Actions %d; want 1 and 0", jobs["Go"], jobs["GitHub Actions"])
	}
}
