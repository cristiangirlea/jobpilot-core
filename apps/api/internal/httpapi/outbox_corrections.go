package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// CorrectionNeedsSession is the refusal an agent token gets from the routes
// that decide about a proposed correction.
const CorrectionNeedsSession = "Accept or decline a proposed correction in the web app: what an employer reads is your decision, which an agent token cannot make."

// proposeCorrection stores wording for the cover letter or one answer of a
// prepared application, for the user to accept. It changes nothing else.
func (s *Server) proposeCorrection(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version     int64  `json:"version"`
		CoverLetter string `json:"cover_letter"`
		Field       string `json:"field"`
		Answer      string `json:"answer"`
		Basis       string `json:"basis"`
		Replaces    string `json:"replaces"`
		ProposedBy  string `json:"proposed_by"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(&struct{}{}) != io.EOF {
		problem(w, 400, "Expected one JSON object with the version, the basis, and a cover letter or a field with its answer.")
		return
	}
	if body.ProposedBy != "" && body.ProposedBy != "agent" {
		problem(w, http.StatusUnprocessableEntity, "proposed_by may only say agent.")
		return
	}
	entry, err := s.Store.ProposeCorrection(r.Context(), auth.UserID(r.Context()), r.PathValue("id"), store.CorrectionProposal{
		Version: body.Version, CoverLetter: body.CoverLetter, Field: body.Field, Answer: body.Answer, Basis: body.Basis, Replaces: body.Replaces, ByAgent: body.ProposedBy != "",
	})
	if err == nil {
		write(w, http.StatusCreated, entry)
		return
	}
	respondCorrection(w, entry, err)
}

func (s *Server) acceptCorrection(w http.ResponseWriter, r *http.Request) {
	s.decideCorrection(w, r, true)
}

func (s *Server) declineCorrection(w http.ResponseWriter, r *http.Request) {
	s.decideCorrection(w, r, false)
}

func (s *Server) decideCorrection(w http.ResponseWriter, r *http.Request, accept bool) {
	var body struct {
		Version int64 `json:"version"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(&struct{}{}) != io.EOF {
		problem(w, 400, "Expected one JSON object with the version of the application.")
		return
	}
	entry, err := s.Store.DecideCorrection(r.Context(), auth.UserID(r.Context()), r.PathValue("id"), r.PathValue("correction"), body.Version, accept)
	respondCorrection(w, entry, err)
}

func respondCorrection(w http.ResponseWriter, entry models.OutboxEntry, err error) {
	var invalid store.CorrectionInvalid
	switch {
	case errors.As(err, &invalid):
		problem(w, http.StatusUnprocessableEntity, invalid.Error())
	case errors.Is(err, store.ErrOutboxCorrectionStale):
		write(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": OutboxChangedCode})
	case errors.Is(err, store.ErrCorrectionNotFound):
		problem(w, http.StatusNotFound, err.Error())
	default:
		respondOutbox(w, entry, err)
	}
}

// keptCorrections are the wordings the user accepted for a job's application,
// as its new preparation takes them over, and those it leaves out: accepted
// before the profile was corrected, or for a question the form no longer asks.
// A form that could not be read says nothing about its questions.
type keptCorrections struct {
	letter  *models.OutboxCorrection
	answers map[string]models.OutboxCorrection
	known   []string
	dropped []string
	notices []string
}

func (s *Server) keptCorrections(ctx context.Context, uid string, job models.Job, profile models.Profile) (*keptCorrections, error) {
	accepted, err := s.Store.AcceptedCorrections(ctx, uid, job.ID, profile.FactsAsOf)
	if err != nil {
		return nil, err
	}
	kept := &keptCorrections{answers: map[string]models.OutboxCorrection{}}
	for _, x := range accepted {
		kept.known = append(kept.known, x.ID)
		switch {
		case x.Outdated:
			kept.drop(x.OutboxCorrection, "you accepted it before your profile was corrected")
		case x.Target == models.CorrectionLetter:
			kept.letter = &x.OutboxCorrection
		default:
			kept.answers[x.Field] = x.OutboxCorrection
		}
	}
	return kept, nil
}

func (k *keptCorrections) drop(x models.OutboxCorrection, why string) {
	what := "cover letter"
	if x.Target == models.CorrectionAnswer {
		what = fmt.Sprintf("answer to %q", x.Label)
	}
	k.dropped = append(k.dropped, x.ID)
	k.notices = append(k.notices, fmt.Sprintf("The corrected %s was not kept: %s.", what, why))
}

// answer is the accepted wording for a field the form still asks the same of.
func (k *keptCorrections) answer(field ats.Field, answer models.OutboxAnswer) (models.OutboxAnswer, bool) {
	if k == nil {
		return answer, false
	}
	x, ok := k.answers[field.Name]
	if !ok {
		return answer, false
	}
	kept, ok := store.KeepCorrection(answer, x, field.MaxLength)
	if ok {
		delete(k.answers, field.Name)
	}
	return kept, ok
}

// settle notes the answers a form that was read had no place for.
func (k *keptCorrections) settle() {
	left := make([]models.OutboxCorrection, 0, len(k.answers))
	for _, x := range k.answers {
		left = append(left, x)
	}
	slices.SortFunc(left, func(a, b models.OutboxCorrection) int { return strings.Compare(a.Field, b.Field) })
	for _, x := range left {
		k.drop(x, "the form asks something else now")
	}
}
