package store

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"jobpilot/core/api/internal/company"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

func TestJobsAppliedFilterPostgres(t *testing.T) {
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
	s := New(pool)
	run := fmt.Sprint(time.Now().UnixNano())
	sequence := 0

	usr, err := s.CreateUser(ctx, fmt.Sprintf("applied-filter-%s@example.test", run), "fake")
	if err != nil {
		t.Fatal(err)
	}
	u := usr.ID
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, u); err != nil {
			t.Error(err)
		}
	})
	job := func(employer, title, url string, score int) string {
		t.Helper()
		sequence++
		key := fmt.Sprintf("applied-filter-%s-%d", run, sequence)
		var id string
		err := pool.QueryRow(ctx, `INSERT INTO jobs(user_id,title,company,company_normalized,description,apply_url,employer_url,fingerprint,slug) VALUES($1,$2,$3,$4,'Build services.',$5,$5,$6,$6) RETURNING id`, u, title, employer, company.Normalize(employer), url, key).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, id); err != nil {
				t.Error(err)
			}
		})
		if _, err := pool.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,$3)`, u, id, score); err != nil {
			t.Fatal(err)
		}
		return id
	}
	history := func(employer, title, url, date string) {
		t.Helper()
		sequence++
		in := models.HistoryImport{Mode: "preview", AllowPossibleDuplicates: true, Record: models.ExternalApplicationInput{
			ExternalKey: fmt.Sprintf("applied:%s:%d", run, sequence), Employer: employer, Title: title, CanonicalURL: url,
			AppliedAt: date, Status: "applied", Source: "Fixture ledger", EvidenceKind: "application_receipt", EvidenceRef: fmt.Sprintf("fixture:%d", sequence),
		}}
		key := []byte("applied-filter-test-key")
		preview, err := s.ImportExternalHistory(ctx, u, in, key)
		if err != nil {
			t.Fatal(err)
		}
		in.Mode, in.PreviewToken = "commit", preview.PreviewToken
		if _, err := s.ImportExternalHistory(ctx, u, in, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveFilter(ctx, u, models.FilterPreset{
		Name: "Applied filter", Active: true, HistoryMode: "warn", HistoryLookback: "three_months",
		IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{}, RemoteTypes: []string{},
		EmploymentTypes: []string{}, ExcludedIndustries: []string{}, RequiredSkills: []string{}, IncludedTechnologies: []string{}, ExcludedTechnologies: []string{},
	}); err != nil {
		t.Fatal(err)
	}

	recent := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	old := time.Now().UTC().AddDate(-2, 0, 0).Format("2006-01-02")
	inside := job("Inside Robotics", "Engineer", "https://boards.greenhouse.io/inside/jobs/1", 90)
	history("Inside Robotics", "Engineer", "https://boards.greenhouse.io/inside/jobs/1", recent)
	outside := job("Outside Robotics", "Engineer", "https://boards.greenhouse.io/outside/jobs/1", 85)
	history("Outside Robotics", "Engineer", "https://boards.greenhouse.io/outside/jobs/1", old)
	linkless := job("Linkless Labs", "Engineer", "https://boards.greenhouse.io/linkless/jobs/1", 80)
	history("Linkless Labs", "Some role", "", recent)
	made := job("Made Systems", "Engineer", "https://boards.greenhouse.io/made/jobs/1", 75)
	sibling := job("Made Systems", "Designer", "https://boards.greenhouse.io/made/jobs/2", 70)
	draft := job("Draft Works", "Engineer", "https://boards.greenhouse.io/draft/jobs/1", 65)
	plain := job("Plain Industries", "Engineer", "https://boards.greenhouse.io/plain/jobs/1", 60)
	withdrawn := job("Withdrawn Studio", "Engineer", "https://boards.greenhouse.io/withdrawn/jobs/1", 55)

	apply := func(user, id string, statuses ...string) {
		t.Helper()
		a, err := s.CreateApplication(ctx, user, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, status := range statuses {
			if _, err := s.UpdateApplication(ctx, user, a.ID, status, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	apply(u, made, "applied")
	// Withdrawn after it was sent: the application was still made.
	apply(u, withdrawn, "applied", "withdrawn")

	// Another user's application to the same posting is not this user's.
	other, err := s.CreateUser(ctx, fmt.Sprintf("applied-filter-other-%s@example.test", run), "fake")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, other.ID); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,60)`, other.ID, plain); err != nil {
		t.Fatal(err)
	}
	apply(other.ID, plain, "applied")
	if rows, _, err := s.Jobs(ctx, other.ID, JobQuery{Applied: "only"}); err != nil || len(rows) != 1 || rows[0].Job.ID != plain || !rows[0].Job.AppliedHere {
		t.Fatalf("the other user's own application: %v, %v", rows, err)
	}
	apply(u, draft)

	appliedHere := []string{made, withdrawn}
	applied := []string{inside, linkless, made, sibling, withdrawn}
	others := []string{outside, draft, plain}
	ids := func(rows []models.JobWithMatch) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.Job.ID)
		}
		return out
	}
	for _, tc := range []struct {
		applied string
		want    []string
	}{
		{"", append(append([]string{}, applied...), others...)},
		{"only", applied},
		{"hide", others},
	} {
		for _, summary := range []bool{false, true} {
			rows, total, err := s.Jobs(ctx, u, JobQuery{Applied: tc.applied, Summary: summary})
			if err != nil {
				t.Fatal(err)
			}
			got := ids(rows)
			if total != len(tc.want) || !sameIDs(got, tc.want) {
				t.Fatalf("applied=%q summary=%v: got %v (total %d), want %v", tc.applied, summary, got, total, tc.want)
			}
			for _, r := range rows {
				if r.Job.AppliedHere != slices.Contains(appliedHere, r.Job.ID) {
					t.Errorf("applied=%q: job %s applied_here = %v", tc.applied, r.Job.Title+" at "+r.Job.Company, r.Job.AppliedHere)
				}
			}
		}
		// Two at a time, the pages hold every job once and agree on the total.
		var paged []string
		for offset := 0; offset < len(tc.want)+2; offset += 2 {
			rows, total, err := s.Jobs(ctx, u, JobQuery{Applied: tc.applied, Summary: true, Limit: 2, Offset: offset})
			if err != nil {
				t.Fatal(err)
			}
			if total != len(tc.want) {
				t.Fatalf("applied=%q offset %d: total %d, want %d", tc.applied, offset, total, len(tc.want))
			}
			paged = append(paged, ids(rows)...)
		}
		if len(paged) != len(tc.want) || !sameIDs(paged, tc.want) {
			t.Fatalf("applied=%q paged: got %v, want %v", tc.applied, paged, tc.want)
		}
	}

	// A job page agrees with the list.
	for _, id := range []string{made, withdrawn, sibling, draft, plain} {
		got, err := s.Job(ctx, u, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Job.AppliedHere != slices.Contains(appliedHere, id) {
			t.Errorf("job %s: applied_here = %v", got.Job.Title, got.Job.AppliedHere)
		}
		matched, err := s.Match(ctx, u, got.MatchID)
		if err != nil {
			t.Fatal(err)
		}
		if matched.Job.AppliedHere != got.Job.AppliedHere {
			t.Errorf("match %s: applied_here = %v, job page says %v", got.Job.Title, matched.Job.AppliedHere, got.Job.AppliedHere)
		}
	}
}

func sameIDs(got, want []string) bool {
	a, b := slices.Clone(got), slices.Clone(want)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
