package store

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"jobpilot/core/api/internal/extraction"
	"jobpilot/core/api/internal/models"
)

func TestExtractionsAgainstPostgres(t *testing.T) {
	s := emailTokenStore(t)
	ctx := context.Background()
	// Rolled back, so no other package's test ever scores or lists these jobs.
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	const title = "Entwickler für Prüfungen"
	const description = "Große Geräte prüfen.\nMaßnahmen planen."
	insert := func(created string, discovered, closed bool) string {
		t.Helper()
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO jobs (title, company, company_normalized, description, created_at, discovered_at, closed_at)
			VALUES ($1, 'Example GmbH', 'example gmbh', $2, $3::text::timestamptz,
				CASE WHEN $4 THEN now() END, CASE WHEN $5 THEN now() END)
			RETURNING id`, title, description, created, discovered, closed).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	open := insert("2200-06-01T00:00:00Z", true, false)
	older := insert("2200-01-01T00:00:00Z", true, false)
	closed := insert("2199-01-01T00:00:00Z", true, true)
	pasted := insert("2199-01-01T00:00:00Z", false, false)
	model := "store-extraction-" + open
	const prompt = extraction.PromptVersion
	hash := extraction.Hash(title, description)

	pending := func(limit int) []models.PendingExtraction {
		t.Helper()
		jobs, _, err := pendingExtractions(ctx, tx, model, prompt, "", limit)
		if err != nil {
			t.Fatal(err)
		}
		var own []models.PendingExtraction
		for _, job := range jobs {
			switch job.ID {
			case open, older, closed, pasted:
				own = append(own, job)
			}
		}
		return own
	}
	if got := pending(1); len(got) != 1 || got[0].ID != open {
		t.Fatalf("pending with limit 1 = %+v, want the newest job", got)
	}
	want := []models.PendingExtraction{
		{ID: open, Title: title, Description: description, TextHash: hash},
		{ID: older, Title: title, Description: description, TextHash: hash},
	}
	if got := pending(200); !slices.Equal(got, want) {
		t.Fatalf("pending = %+v, want %+v", got, want)
	}
	if gotTitle, gotDescription, err := extractionSource(ctx, tx, closed); err != nil || gotTitle != title || gotDescription != description {
		t.Fatalf("closed discovered source = %q, %q, %v", gotTitle, gotDescription, err)
	}
	if _, _, err := extractionSource(ctx, tx, pasted); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("pasted source error = %v, want not found", err)
	}

	save := func(id, model, prompt, hash, status string, wantSaved bool) {
		t.Helper()
		x := models.JobExtraction{JobID: id, Model: model, PromptVersion: prompt, TextHash: hash, Status: status}
		if status == "ok" {
			x.Extraction = &models.Extraction{}
		} else {
			x.Reason = "not_json"
		}
		saved, err := saveExtraction(ctx, tx, x)
		if err != nil || saved != wantSaved {
			t.Fatalf("SaveExtraction(%s) = %v, %v, want %v", id, saved, err, wantSaved)
		}
	}
	count := func(id string) int {
		t.Helper()
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM job_extractions WHERE job_id=$1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	save(open, model, prompt, extraction.Hash(title, "Old text"), "ok", false)
	save(pasted, model, prompt, hash, "ok", false)
	if count(open) != 0 || count(pasted) != 0 {
		t.Fatal("a stale or private extraction was written")
	}
	save(open, model+"-other", prompt, hash, "ok", true)
	save(older, model, prompt+"-other", hash, "ok", true)
	if got := pending(200); !slices.Equal(got, want) {
		t.Fatalf("other model or prompt hid a job: %+v", got)
	}
	save(open, model, prompt, hash, "ok", true)
	if got := pending(200); !slices.Equal(got, want[1:]) {
		t.Fatalf("pending after accepted answer = %+v, want the older job", got)
	}
	save(older, model, prompt, hash, "rejected", true)
	if got := pending(200); len(got) != 0 {
		t.Fatalf("pending after rejected answer = %+v", got)
	}

	const edited = description + "\nGo-Kenntnisse erforderlich."
	if _, err := tx.Exec(ctx, `UPDATE jobs SET description=$2 WHERE id=$1`, open, edited); err != nil {
		t.Fatal(err)
	}
	newHash := extraction.Hash(title, edited)
	want[0].Description, want[0].TextHash = edited, newHash
	if got := pending(200); !slices.Equal(got, want[:1]) {
		t.Fatalf("pending after edit = %+v, want the edited job", got)
	}
	save(open, model, prompt, newHash, "rejected", true)
	var storedHash, status, reason string
	if err := tx.QueryRow(ctx, `SELECT text_hash, status, reason FROM job_extractions
		WHERE job_id=$1 AND model=$2 AND prompt_version=$3`, open, model, prompt).Scan(&storedHash, &status, &reason); err != nil {
		t.Fatal(err)
	}
	if count(open) != 2 || storedHash != newHash || status != "rejected" || reason != "not_json" {
		t.Fatalf("replacement has hash %q, status %q, reason %q, or left an extra row", storedHash, status, reason)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, open); err != nil {
		t.Fatal(err)
	}
	save(open, model, prompt, newHash, "ok", false)
	if count(open) != 0 {
		t.Fatal("deleting the job did not remove its extractions")
	}
}

// A page ends where the next one starts, also between jobs stored at the same moment.
func TestPendingExtractionsPagesAgainstPostgres(t *testing.T) {
	ctx, tx := shadowStoreTx(t)
	model := "store-extraction-pages"
	var want []string
	for _, created := range []string{"2300-01-03T00:00:00.000002Z", "2300-01-03T00:00:00.000001Z", "2300-01-02T00:00:00Z", "2300-01-02T00:00:00Z", "2300-01-02T00:00:00Z", "2300-01-01T00:00:00Z"} {
		id := insertShadowJob(t, ctx, tx, "Go required.", false)
		if _, err := tx.Exec(ctx, `UPDATE jobs SET created_at=$2::text::timestamptz WHERE id=$1`, id, created); err != nil {
			t.Fatal(err)
		}
		want = append(want, id)
	}
	slices.Sort(want[2:5])
	for _, limit := range []int{1, 2, 3, 4, 6} {
		var got []string
		after := ""
		for len(got) < len(want) {
			jobs, next, err := pendingExtractions(ctx, tx, model, extraction.PromptVersion, after, limit)
			if err != nil || len(jobs) == 0 {
				t.Fatalf("limit %d: page after %q has %d jobs, %v", limit, after, len(jobs), err)
			}
			for _, job := range jobs {
				got = append(got, job.ID)
			}
			if (next != "") != (len(jobs) == limit) || (next != "" && !ValidExtractionCursor(next)) {
				t.Fatalf("limit %d: next = %q after %d jobs", limit, next, len(jobs))
			}
			after = next
		}
		if !slices.Equal(got[:len(want)], want) {
			t.Fatalf("limit %d: read %v, want %v", limit, got, want)
		}
	}
	// The place stays good when the job it names is answered and leaves the list.
	_, next, err := pendingExtractions(ctx, tx, model, extraction.PromptVersion, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, want[2]); err != nil {
		t.Fatal(err)
	}
	if jobs, _, err := pendingExtractions(ctx, tx, model, extraction.PromptVersion, next, 1); err != nil || len(jobs) != 1 || jobs[0].ID != want[3] {
		t.Fatalf("after a job that left the list: %+v, %v", jobs, err)
	}
}

func TestExtractionFailuresAgainstPostgres(t *testing.T) {
	ctx, tx := shadowStoreTx(t)
	const text, prompt = "Go required.", extraction.PromptVersion
	job := insertShadowJob(t, ctx, tx, text, false)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE jobs SET created_at='2300-01-01' WHERE id=$1`, job)
	model, hash := "store-extraction-failures-"+job, extraction.Hash(shadowPostingTitle, text)
	pending := func(model, prompt string) bool {
		t.Helper()
		jobs, _, err := pendingExtractions(ctx, tx, model, prompt, "", 200)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(jobs, func(p models.PendingExtraction) bool { return p.ID == job })
	}
	fail := func(hash, reason string, want bool) {
		t.Helper()
		if saved, err := saveExtractionFailure(ctx, tx, job, model, prompt, hash, reason); err != nil || saved != want {
			t.Fatalf("recording %q = %v, %v, want %v", reason, saved, err, want)
		}
	}
	waiting := func() map[string]int {
		t.Helper()
		out, err := extractionSummary(ctx, tx, insertShadowUser(t, ctx, tx), model, prompt)
		if err != nil || out.CurrentExtractions != 0 && out.FailedPostings != nil {
			t.Fatalf("summary = %+v, %v", out, err)
		}
		return out.FailedPostings
	}
	fail(extraction.Hash(shadowPostingTitle, "Old text."), "timeout", false)
	if !pending(model, prompt) || waiting() != nil {
		t.Fatal("a failure for other text was recorded")
	}
	for _, other := range [][2]string{{model + "-other", prompt}, {model, prompt + "-other"}} {
		if saved, err := saveExtractionFailure(ctx, tx, job, other[0], other[1], hash, "status"); err != nil || !saved || !pending(model, prompt) || waiting() != nil {
			t.Fatalf("a failure of %q counts for %q %q: %v, %v", other, model, prompt, saved, err)
		}
		exec(`DELETE FROM extraction_failures WHERE job_id=$1`, job)
	}
	fail(hash, "timeout", true)
	if pending(model, prompt) || !pending(model+"-other", prompt) || !pending(model, prompt+"-other") {
		t.Fatal("a failure holds for its model and prompt only")
	}
	if got := waiting(); !maps.Equal(got, map[string]int{"timeout": 1}) {
		t.Fatalf("waiting = %v", got)
	}
	for _, tc := range []struct {
		age  string
		want bool
	}{{"6 days 23 hours", false}, {"7 days 1 minute", true}} {
		exec(`UPDATE extraction_failures SET failed_at=now()-$2::text::interval WHERE job_id=$1`, job, tc.age)
		if got := pending(model, prompt); got != tc.want || (waiting() == nil) != tc.want {
			t.Fatalf("asked again after %s: %v, want %v", tc.age, got, tc.want)
		}
	}
	// Failing again starts the wait again, with the newer reason.
	fail(hash, "cut_off", true)
	if got := waiting(); pending(model, prompt) || !maps.Equal(got, map[string]int{"cut_off": 1}) {
		t.Fatalf("a second failure left %v", got)
	}
	exec(`UPDATE jobs SET description='Rust required.' WHERE id=$1`, job)
	if !pending(model, prompt) || waiting() != nil {
		t.Fatal("an edited posting waits for the failure of its old text")
	}
	exec(`UPDATE jobs SET description=$2 WHERE id=$1`, job, text)
	// An answer is not touched by a failure, and ends the wait.
	if saved, err := saveExtraction(ctx, tx, models.JobExtraction{JobID: job, Model: model, PromptVersion: prompt, TextHash: hash, Status: "ok", Extraction: &models.Extraction{}}); err != nil || !saved {
		t.Fatal(saved, err)
	}
	fail(hash, "timeout", true)
	if answers, err := currentExtractions(ctx, tx, model, prompt, []string{job}); err != nil || len(answers) != 1 || waiting() != nil {
		t.Fatalf("the answer after a failure = %+v, %v", answers, err)
	}
	exec(`DELETE FROM job_extractions WHERE job_id=$1`, job)
	exec(`UPDATE jobs SET closed_at=now() WHERE id=$1`, job)
	if waiting() != nil {
		t.Fatal("a closed posting is counted as waiting")
	}
	var rows int
	exec(`DELETE FROM jobs WHERE id=$1`, job)
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM extraction_failures WHERE job_id=$1`, job).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a deleted job left %d failures, %v", rows, err)
	}
}

func TestARejectedAnswerKeepsAnAcceptedOneAgainstPostgres(t *testing.T) {
	ctx, tx := shadowStoreTx(t)
	job := insertShadowJob(t, ctx, tx, "Go required.", false)
	save := func(text, status string, dropped int) {
		t.Helper()
		x := models.JobExtraction{JobID: job, Model: "store-extraction-kept", PromptVersion: extraction.PromptVersion, TextHash: extraction.Hash(shadowPostingTitle, text), Status: status}
		if status == "ok" {
			x.Extraction = &models.Extraction{Dropped: dropped}
		} else {
			x.Reason = "quote"
		}
		if saved, err := saveExtraction(ctx, tx, x); err != nil || !saved {
			t.Fatalf("saving %s = %v, %v", status, saved, err)
		}
	}
	stored := func() (status, reason, dropped string) {
		t.Helper()
		if err := tx.QueryRow(ctx, `SELECT status, reason, COALESCE(extraction->>'dropped', '') FROM job_extractions WHERE job_id=$1`, job).Scan(&status, &reason, &dropped); err != nil {
			t.Fatal(err)
		}
		return status, reason, dropped
	}
	check := func(when, wantStatus, wantDropped string) {
		t.Helper()
		if status, reason, dropped := stored(); status != wantStatus || dropped != wantDropped || (reason == "") != (status == "ok") {
			t.Fatalf("%s: stored %q %q %q, want %q %q", when, status, reason, dropped, wantStatus, wantDropped)
		}
	}
	save("Go required.", "rejected", 0)
	check("a first rejection", "rejected", "")
	save("Go required.", "ok", 1)
	check("accepted after a rejection", "ok", "1")
	save("Go required.", "rejected", 0)
	check("rejected after an acceptance", "ok", "1")
	save("Go required.", "ok", 2)
	check("accepted again", "ok", "2")
	if _, err := tx.Exec(ctx, `UPDATE jobs SET description='Rust required.' WHERE id=$1`, job); err != nil {
		t.Fatal(err)
	}
	save("Rust required.", "rejected", 0)
	check("rejected for a new text", "rejected", "")
}

// An answer for text that changes while it is being stored is refused, not stored.
func TestSaveExtractionWaitsForAConcurrentEditAgainstPostgres(t *testing.T) {
	s := emailTokenStore(t)
	ctx := context.Background()
	const title, description = "Backend Engineer", "Go required."
	var id string
	// Closed, so no other package's test scores or lists it.
	err := s.DB.QueryRow(ctx, `INSERT INTO jobs (title, company, company_normalized, description, discovered_at, closed_at)
		VALUES ($1, 'Example GmbH', 'example gmbh', $2, now(), now()) RETURNING id`, title, description).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := s.DB.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, id); err != nil {
			t.Error(err)
		}
	})
	x := models.JobExtraction{JobID: id, Model: "store-extraction-race-" + id, PromptVersion: extraction.PromptVersion,
		TextHash: extraction.Hash(title, description), Status: "ok", Extraction: &models.Extraction{}}

	edit, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = edit.Rollback(ctx) }()
	if _, err := edit.Exec(ctx, `UPDATE jobs SET description=$2 WHERE id=$1`, id, description+" Rust required."); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		saved bool
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		saved, err := s.SaveExtraction(ctx, x)
		done <- outcome{saved, err}
	}()
	var editor int
	if err := edit.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&editor); err != nil {
		t.Fatal(err)
	}
	// Commit only once the save is waiting for the edit; a save that did not wait answers first.
	var got outcome
	answered := false
	for deadline := time.Now().Add(20 * time.Second); !answered; {
		var waiting int
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, editor).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case got = <-done:
			answered = true
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the save neither waited for the edit nor answered")
		}
	}
	if err := edit.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if !answered {
		got = <-done
	}
	if got.err != nil || got.saved {
		t.Fatalf("SaveExtraction during an edit = %v, %v, want refused", got.saved, got.err)
	}
	var n int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM job_extractions WHERE job_id=$1`, id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("an answer for the old text was stored: %d rows, %v", n, err)
	}
}
