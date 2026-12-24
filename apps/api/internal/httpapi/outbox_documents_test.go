package httpapi

import (
	"testing"

	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/models"
)

func TestADocumentFillsNoTextBoxAboutTheCurrentEmployer(t *testing.T) {
	for _, c := range []struct {
		label, kind string
		want        bool
	}{
		{"Why are you leaving your current employer? No cover letter needed.", ats.TypeTextarea, false},
		{"Notice period at your current employer, if not in your CV", ats.TypeText, false},
		{"Cover letter", ats.TypeTextarea, true},
		{"Cover letter: why our company?", ats.TypeTextarea, true},
		{"CV that shows your current employer", ats.TypeFile, true},
	} {
		if got := takesDocument(ats.Field{Label: c.label, Type: c.kind}); got != c.want {
			t.Errorf("%s %q takes a document: %v, want %v", c.kind, c.label, got, c.want)
		}
	}
}

// Filling a form in puts the letter and the CV where they are asked for, and
// leaves a question about the current employer to the user.
func TestAFormQuestionAboutTheCurrentEmployerTakesNoDocumentPostgres(t *testing.T) {
	a := newComposeEnv(t, "documents", nil).applicant("documents")
	form := ats.Form{Fields: []ats.Field{
		{Name: "letter", Label: "Cover letter", Type: ats.TypeTextarea, Role: ats.RoleCoverLetter},
		{Name: "resume", Label: "CV that shows your current employer", Type: ats.TypeFile, Role: ats.RoleResume},
		{Name: "why", Label: "Why are you leaving your current employer? No cover letter needed.", Type: ats.TypeTextarea, Role: ats.RoleCoverLetter, Required: true},
		{Name: "team", Label: "Team size at your current company, if not in your CV", Type: ats.TypeText, Role: ats.RoleResume, Required: true},
	}}
	got, pending := a.s.answerForm(a.ctx, a.user.ID, form, models.Profile{}, models.JobWithMatch{})
	for i, source := range []string{"cover_letter", "cv", answers.SourceUnanswered, answers.SourceUnanswered} {
		if got[i].Source != source || got[i].NeedsReview != (i > 1) || (got[i].Answer == "") != (i > 1) {
			t.Errorf("%q: got %+v, want source %s", got[i].Label, got[i], source)
		}
	}
	if pending != 2 {
		t.Errorf("%d answers wait for the user, want 2", pending)
	}
}
