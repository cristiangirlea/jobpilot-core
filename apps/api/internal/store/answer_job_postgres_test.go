package store

import (
	"testing"

	"jobpilot/core/api/internal/models"
)

// The list names the job a job-only answer is for, among the user's own jobs only.
func TestListAnswersNamesTheJobPostgres(t *testing.T) {
	ctx, pool, f := newAnswerScopeFixture(t)
	for _, match := range []struct {
		user models.User
		job  models.Job
	}{{f.ana, f.backendA}, {f.ana, f.backendB}, {f.bob, f.bobsJob}, {f.bob, f.backendA}} {
		if _, err := f.st.SaveJobMatch(ctx, match.user.ID, match.job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
			t.Fatal(err)
		}
	}
	save := func(user models.User, name, scope, jobID string, approved bool) string {
		return f.save(t, ctx, user, models.AnswerEntry{QuestionKey: "other", QuestionText: name, QuestionNormalized: name, Answer: "An answer.",
			RoleFamily: "backend", Scope: scope, JobID: jobID, Source: "human", Approved: approved}).ID
	}
	approved := save(f.ana, "approved", models.AnswerScopeJob, f.backendA.ID, true)
	draft := save(f.ana, "draft", models.AnswerScopeJob, f.backendA.ID, false)
	gone := save(f.ana, "gone", models.AnswerScopeJob, f.backendB.ID, true)
	foreign := save(f.ana, "foreign", models.AnswerScopeJob, f.bobsJob.ID, true)
	family := save(f.ana, "family", models.AnswerScopeRoleFamily, f.backendA.ID, false)
	global := save(f.ana, "global", models.AnswerScopeGlobal, "", true)
	bobs := save(f.bob, "bobs", models.AnswerScopeJob, f.backendA.ID, true)
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, f.backendB.ID); err != nil {
		t.Fatal(err)
	}

	list := func(user models.User, status string) map[string]models.AnswerEntry {
		t.Helper()
		all, err := f.st.ListAnswers(ctx, user.ID, status)
		if err != nil {
			t.Fatal(err)
		}
		byID := map[string]models.AnswerEntry{}
		for _, entry := range all {
			byID[entry.ID] = entry
		}
		return byID
	}
	named := func(entry models.AnswerEntry) {
		t.Helper()
		if entry.Job == nil || entry.Job.ID != f.backendA.ID || entry.Job.Title != "Backend Engineer" || entry.Job.Company != f.backendA.Company || entry.Job.Slug == "" {
			t.Errorf("%s: want the job named, got %+v", entry.QuestionText, entry.Job)
		}
	}
	all := list(f.ana, "")
	if len(all) != 6 {
		t.Fatalf("want Ana's six answers, got %d", len(all))
	}
	named(all[approved])
	named(all[draft])
	named(list(f.ana, "approved")[approved])
	named(list(f.ana, "pending")[draft])
	named(list(f.bob, "")[bobs])
	if entry := all[gone]; entry.Job != nil || entry.JobID != "" || entry.Scope != models.AnswerScopeJob {
		t.Errorf("a deleted job leaves the answer without one, got %+v", entry)
	}
	// Another user's job is not named, nor called deleted: its id stays.
	if entry := all[foreign]; entry.Job != nil || entry.JobID != f.bobsJob.ID {
		t.Errorf("a job that is not the user's must not be named, got %+v", entry.Job)
	}
	for _, id := range []string{family, global} {
		if all[id].Job != nil {
			t.Errorf("%s: only a job-only answer names a job, got %+v", all[id].QuestionText, all[id].Job)
		}
	}
}

// A rejected job keeps its name but not its slug, which is part of the apply
// URL, whichever rule rejected it; for a user it is open to nothing changes.
func TestListAnswersWithholdsARejectedJobsSlugPostgres(t *testing.T) {
	ctx, pool, f := newAnswerScopeFixture(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []models.User{f.ana, f.bob} {
		for _, job := range []models.Job{f.backendA, f.backendB, f.front} {
			if _, err := f.st.SaveJobMatch(ctx, user.ID, job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, job := range []models.Job{f.backendA, f.backendB} {
			f.save(t, ctx, user, models.AnswerEntry{QuestionKey: "other", QuestionText: "Why us?", QuestionNormalized: "why us", Answer: "An answer.",
				RoleFamily: "backend", Scope: models.AnswerScopeJob, JobID: job.ID, Source: "human", Approved: true})
		}
	}
	want := func(user models.User, a, b bool) {
		t.Helper()
		all, err := f.st.ListAnswers(ctx, user.ID, "")
		if err != nil || len(all) != 2 {
			t.Fatalf("want two answers, got %d, %v", len(all), err)
		}
		for _, entry := range all {
			open := map[string]bool{f.backendA.ID: a, f.backendB.ID: b}[entry.JobID]
			if entry.Job == nil || entry.Job.ID != entry.JobID || entry.Job.Title == "" || entry.Job.Company == "" || (entry.Job.Slug != "") != open {
				t.Errorf("want its own job, slug %v, got %+v", open, entry.Job)
			}
		}
	}
	want(f.ana, true, true)
	exec(`UPDATE job_matches SET rejected=true WHERE user_id=$1 AND job_id=$2`, f.ana.ID, f.backendA.ID)
	want(f.ana, false, true)
	want(f.bob, true, true)

	// Rejected by the filter's rule on earlier applications, which no match row says.
	exec(`INSERT INTO filter_presets (user_id, name, active, history_mode) VALUES ($1, 'Test', true, 'company')`, f.ana.ID)
	want(f.ana, false, true)
	application, err := f.st.CreateApplication(ctx, f.ana.ID, f.front.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpdateApplication(ctx, f.ana.ID, application.ID, "applied", nil); err != nil {
		t.Fatal(err)
	}
	want(f.ana, false, false)
	want(f.bob, true, true)
}
