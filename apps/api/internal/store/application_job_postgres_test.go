package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"jobpilot/core/api/internal/models"
)

// An application record says where its job came from; a rejection still
// withholds the job's links.
func TestApplicationNamesItsJobsSourcePostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated throwaway database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)
	stamp := time.Now().UnixNano()
	user, err := st.CreateUser(ctx, fmt.Sprintf("application-source-%d@example.test", stamp), "fake")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID)
	link := fmt.Sprintf("https://example.test/%d", stamp)
	job, err := st.InsertJob(ctx, user.ID, models.JobInput{Title: "Engineer", Company: "Source Test", Description: "Build the service.", ApplyURL: link}, models.Evaluation{Score: 80}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE jobs SET source_name='Example Board' WHERE id=$1`, job.Job.ID); err != nil {
		t.Fatal(err)
	}
	created, err := st.CreateApplication(ctx, user.ID, job.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, rejected := range []bool{false, true} {
		if _, err = pool.Exec(ctx, `UPDATE job_matches SET rejected=$2 WHERE job_id=$1`, job.Job.ID, rejected); err != nil {
			t.Fatal(err)
		}
		one, err := st.Application(ctx, user.ID, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		list, err := st.Applications(ctx, user.ID)
		if err != nil || len(list) != 1 {
			t.Fatalf("one application expected, got %d, %v", len(list), err)
		}
		for name, got := range map[string]*models.Job{"record": one.Job, "list": list[0].Job} {
			if got.SourceName != "Example Board" || got.Description != "Build the service." {
				t.Errorf("%s, rejected %v: got source %q, description %q", name, rejected, got.SourceName, got.Description)
			}
			// The slug is made from the end of the link a rejection withholds.
			if got.Slug != "" {
				t.Errorf("%s, rejected %v: the record carries the slug %q", name, rejected, got.Slug)
			}
			if withheld := got.ApplyURL == ""; withheld != rejected {
				t.Errorf("%s, rejected %v: apply link %q", name, rejected, got.ApplyURL)
			}
		}
	}
}
