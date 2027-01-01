package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"jobpilot/core/api/internal/answers"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

// fixedProvider answers every request with one text.
type fixedProvider string

func (fixedProvider) Name() string  { return "fixed" }
func (fixedProvider) Model() string { return "test" }
func (p fixedProvider) Complete(context.Context, llm.Request) (string, error) {
	return string(p), nil
}

// An approved answer that does not fit one form's options outlives the draft
// written for that form: its wording, its approval and the approved
// applications carrying it stay as they were, and the draft is kept for that
// job only. Runs on a migrated database named by JOBPILOT_TEST_DATABASE_URL,
// and is skipped without one.
func TestUnfitApprovedAnswerOutlivesADraftAgainstPostgres(t *testing.T) {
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
	st := New(pool)

	run := time.Now().Format("20060102150405.000000")
	ana, err := st.CreateUser(ctx, "draft-ana-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	cv, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana.pdf", Format: "pdf", Approved: true, Fingerprint: "draft-" + run}, []byte("%PDF-1.4 ana"))
	if err != nil {
		t.Fatal(err)
	}
	newJob := func(name string) models.Job {
		job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "draft-"+name+"-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Draft Test " + run, Description: "Build services in Go.", ApplyURL: "https://example.test/draft-" + name + "-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	answerByID := func(id string) (models.AnswerEntry, bool) {
		bank, err := st.ListAnswers(ctx, ana.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range bank {
			if entry.ID == id {
				return entry, true
			}
		}
		return models.AnswerEntry{}, false
	}

	job, sent := newJob("form"), newJob("sent")
	question := "Are you open to occasional travel? " + run
	saved, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
		QuestionText: question, QuestionNormalized: answers.Normalize(question), Answer: "Maybe",
		RoleFamily: answers.RoleFamily(job.Title), Source: "human", Approved: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
		JobID: sent.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID,
		Answers: []models.OutboxAnswer{{Field: "travel", Label: question, Type: "textarea", Required: true,
			Answer: "Maybe", Source: answers.SourceBank, EntryID: saved.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if entry, err = st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
		t.Fatal(err)
	}

	service := &answers.Service{Bank: st, LLM: llm.New(fixedProvider("Yes"), nil, 0, 0)}
	form := answers.Question{Text: question, Kind: "select", Options: []string{"Yes", "No"}}
	for round := range 2 {
		resolution, err := service.Resolve(ctx, ana.ID, form, answers.Subject{Job: job})
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "Yes" || resolution.Source != answers.SourceAI || !resolution.NeedsReview || resolution.Approved {
			t.Fatalf("round %d: the form gets a draft for review, got %+v", round, resolution)
		}
		if resolution.EntryID == "" || resolution.EntryID == saved.ID {
			t.Fatalf("round %d: the draft is stored apart from the approved answer, got entry %q", round, resolution.EntryID)
		}
		draft, found := answerByID(resolution.EntryID)
		if !found || draft.Approved || draft.Scope != models.AnswerScopeJob || draft.JobID != job.ID || draft.Answer != "Yes" {
			t.Fatalf("round %d: the draft is kept for this job only, unapproved, got %+v", round, draft)
		}
		kept, found := answerByID(saved.ID)
		if !found || !kept.Approved || kept.Answer != "Maybe" || kept.Source != "human" || kept.Scope != models.AnswerScopeRoleFamily {
			t.Fatalf("round %d: the approved answer keeps its wording and approval, got %+v", round, kept)
		}
		if still, err := st.OutboxEntry(ctx, ana.ID, entry.ID); err != nil || still.Status != models.OutboxApproved || still.ApprovedAt == nil {
			t.Fatalf("round %d: the application carrying the answer stays approved, got %+v, %v", round, still, err)
		}
	}

	// An approved answer for this job only that does not fit is kept too, and
	// so is the answer when the form has no job: the draft then has no entry.
	jobOnly, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
		QuestionText: question, QuestionNormalized: answers.Normalize(question), Answer: "Sometimes",
		RoleFamily: answers.RoleFamily(job.Title), Scope: models.AnswerScopeJob, JobID: sent.ID, Source: "human", Approved: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for what, subject := range map[string]answers.Subject{
		"an approved answer for this job only": {Job: sent},
		"a form with no job":                   {Job: models.Job{JobInput: job.JobInput}},
	} {
		resolution, err := service.Resolve(ctx, ana.ID, form, subject)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "Yes" || !resolution.NeedsReview || resolution.Approved || resolution.EntryID != "" {
			t.Fatalf("%s: the draft is offered for review with no entry, got %+v", what, resolution)
		}
		for _, id := range []string{saved.ID, jobOnly.ID} {
			if kept, _ := answerByID(id); !kept.Approved || (kept.Answer != "Maybe" && kept.Answer != "Sometimes") {
				t.Fatalf("%s: the approved answers keep their wording and approval, got %+v", what, kept)
			}
		}
	}
	if kept, _ := answerByID(jobOnly.ID); kept.Answer != "Sometimes" || kept.Scope != models.AnswerScopeJob || kept.JobID != sent.ID {
		t.Fatalf("the job-only answer is as it was, got %+v", kept)
	}

	// The store refuses the same replacement from any draft, whatever wrote it.
	over := saved
	over.ID, over.Answer, over.Source, over.Approved = "", "A newer draft nobody has read.", "ai", false
	if _, err := st.SaveDraftAnswer(ctx, ana.ID, over); !errors.Is(err, ErrAnswerKept) {
		t.Fatalf("a draft over an approved answer of other wording is refused, got %v", err)
	}
	if kept, _ := answerByID(saved.ID); !kept.Approved || kept.Answer != "Maybe" {
		t.Fatalf("the refused draft changed nothing, got %+v", kept)
	}
}

// A draft worded like an approved answer does not take its approval over to
// another question, though the two compare alike.
func TestADraftTakesNoApprovalFromAnotherQuestionPostgres(t *testing.T) {
	const plain, more = "Wie hast du von uns erfahren?", "Wie hast du von uns <und der Konkurrenz> erfahren?"
	f := newOutboxFixture(t, "draft-other")
	job, err := f.st.CreateDiscoveredJob(f.ctx, f.user, "", "", "", "", "draft-other-"+f.name, models.JobInput{
		Title: "Backend Engineer", Company: "Draft Other " + f.name, Description: "Build services in Go.", ApplyURL: "https://example.test/draft-other-" + f.name,
	})
	if err != nil {
		t.Fatal(err)
	}
	approved, err := f.st.SaveAnswer(f.ctx, f.user, models.AnswerEntry{QuestionKey: answers.Classify(more), QuestionText: more, QuestionNormalized: answers.Normalize(more),
		Answer: "LinkedIn", Scope: models.AnswerScopeJob, JobID: job.ID, Source: "human", Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	service := &answers.Service{Bank: f.st, LLM: llm.New(fixedProvider("LinkedIn"), nil, 0, 0)}
	for _, question := range []string{plain, "Woher kennst du uns?", plain} {
		got, err := service.Resolve(f.ctx, f.user, answers.Question{Text: question, Kind: "text"}, answers.Subject{Job: job})
		if err != nil || got.Approved || !got.NeedsReview || got.Source != answers.SourceAI {
			t.Errorf("%s: %+v, %v", question, got, err)
		}
		if question == plain && got.EntryID != approved.ID {
			t.Errorf("the draft names entry %q, want the one it was stored over", got.EntryID)
		}
	}
	list, err := f.st.ListAnswers(f.ctx, f.user, "approved")
	if err != nil || len(list) != 1 || list[0].ID != approved.ID || list[0].QuestionText != more || list[0].QuestionKey != approved.QuestionKey {
		t.Errorf("approved answers %+v, %v", list, err)
	}
}
