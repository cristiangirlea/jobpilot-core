package store

import (
	"context"
	"os"
	"testing"
)

// The migration keeps the closings from before it, once however often it runs.
func TestEarlierClosingsAreKeptOncePostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	migration, err := os.ReadFile("../../../../migrations/052_job_availability.sql")
	if err != nil {
		t.Fatal(err)
	}
	steps := []string{
		`DROP TRIGGER jobs_keep_closure ON jobs`, `DROP TABLE job_closures`,
		`INSERT INTO jobs(title,company,company_normalized,description,slug,fingerprint,apply_url,closed_at,closed_reason) VALUES
			('Closed','Example Works','example works','','closings-1','closings-1','https://example.test/1','2026-01-02','gone'),
			('Open','Example Works','example works','','closings-2','closings-2','https://example.test/2',NULL,'')`,
		string(migration), string(migration),
	}
	for _, step := range steps {
		if _, err := st.DB.Exec(ctx, step); err != nil {
			t.Fatal(err)
		}
	}
	var closings, all int
	var reason string
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE j.title='Closed' AND j.closed_at=c.closed_at), count(*), min(c.reason)
		FROM job_closures c JOIN jobs j ON j.id=c.job_id`).Scan(&closings, &all, &reason); err != nil {
		t.Fatal(err)
	}
	if closings != 1 || all != 1 || reason != "gone" {
		t.Errorf("%d closings kept of %d, %q", closings, all, reason)
	}
}
