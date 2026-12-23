package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/extraction"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

const extractionPostingChanged = "The posting changed since it was read."
const extractionSettingsChanged = "The model or the prompt changed since the posting was read."

// pendingExtractions lists the postings the configured model has not read yet.
func (s *Server) pendingExtractions(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	limit := 50
	if err == nil && query.Has("limit") {
		limit, err = strconv.Atoi(query.Get("limit"))
	}
	if err != nil || limit < 1 || limit > 200 {
		problem(w, 400, "Limit must be an integer between 1 and 200.")
		return
	}
	after := query.Get("after")
	if after != "" && !store.ValidExtractionCursor(after) {
		problem(w, 400, "After must be the next value of an earlier page.")
		return
	}

	out := struct {
		Model         string                     `json:"model"`
		PromptVersion string                     `json:"prompt_version"`
		Jobs          []models.PendingExtraction `json:"jobs"`
		// Next is left out when no page follows.
		Next string `json:"next,omitempty"`
	}{
		Model:         s.ExtractionModel,
		PromptVersion: extraction.PromptVersion,
		Jobs:          []models.PendingExtraction{},
	}
	if s.ExtractionModel != "" {
		list := s.pendingJobs
		if list == nil {
			list = s.Store.PendingExtractions
		}
		out.Jobs, out.Next, err = list(r.Context(), s.ExtractionModel, extraction.PromptVersion, after, limit)
		if err != nil {
			internal(w, err)
			return
		}
	}
	write(w, 200, out)
}

// extractionSummary answers counts only, of matches only the signed-in account's.
func (s *Server) extractionSummary(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	summarize := s.extractionCounts
	if summarize == nil {
		summarize = s.Store.ExtractionSummary
	}
	out, err := summarize(ctx, auth.UserID(ctx), s.ExtractionModel, extraction.PromptVersion)
	if err != nil {
		internal(w, err)
		return
	}
	out.Scoring = "off"
	if s.comparesExtractions() {
		out.Scoring = s.ExtractionScoring
	}
	write(w, 200, out)
}

// extractionFailures are the reasons for having no answer that say something about the posting.
var extractionFailures = []string{"timeout", "cut_off", "bad_response", "status"}

// saveExtraction verifies a model's answer against the stored posting, never against text the client sends,
// or records that the model gave none.
func (s *Server) saveExtraction(w http.ResponseWriter, r *http.Request) {
	if s.ExtractionModel == "" {
		problem(w, 409, extraction.NotConfigured)
		return
	}
	var in struct {
		JobID    string  `json:"job_id"`
		TextHash string  `json:"text_hash"`
		Answer   *string `json:"answer"`
		Failure  *string `json:"failure"`
		// What the posting was asked with, as the pending list named it: required with a failure.
		Model         string `json:"model"`
		PromptVersion string `json:"prompt_version"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(&struct{}{}) != io.EOF {
		problem(w, 400, "Invalid extraction request.")
		return
	}
	if in.JobID == "" || in.TextHash == "" || (in.Answer == nil) == (in.Failure == nil) {
		problem(w, 400, "Job ID, text hash and either answer or failure are required.")
		return
	}
	if in.Failure != nil && !slices.Contains(extractionFailures, *in.Failure) {
		problem(w, 400, "Failure must be one of "+strings.Join(extractionFailures, ", ")+".")
		return
	}
	if in.Failure != nil && (in.Model == "" || in.PromptVersion == "") {
		problem(w, 400, "A failure needs the model and prompt version it happened with.")
		return
	}
	if in.Model != "" && in.Model != s.ExtractionModel || in.PromptVersion != "" && in.PromptVersion != extraction.PromptVersion {
		problem(w, 409, extractionSettingsChanged)
		return
	}

	ctx := r.Context()
	title, description, err := s.Store.ExtractionSource(ctx, in.JobID)
	if errors.Is(err, pgx.ErrNoRows) {
		problem(w, 404, "Record not found.")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if extraction.Hash(title, description) != in.TextHash {
		problem(w, 409, extractionPostingChanged)
		return
	}

	if in.Failure != nil {
		saved, err := s.Store.SaveExtractionFailure(ctx, in.JobID, s.ExtractionModel, extraction.PromptVersion, in.TextHash, *in.Failure)
		if err != nil {
			internal(w, err)
			return
		}
		if !saved {
			problem(w, 409, extractionPostingChanged)
			return
		}
		write(w, 200, map[string]string{"status": "failed", "reason": *in.Failure})
		return
	}

	x := models.JobExtraction{
		JobID:         in.JobID,
		Model:         s.ExtractionModel,
		PromptVersion: extraction.PromptVersion,
		TextHash:      in.TextHash,
		Status:        "ok",
	}
	result, err := extraction.Verify(title, description, []byte(*in.Answer))
	// PostgreSQL JSONB cannot store a NUL in the model's constraint wording.
	hasNUL := slices.ContainsFunc(result.Constraints, func(c models.ExtractedConstraint) bool {
		return strings.ContainsRune(c.Value, 0)
	})
	if err != nil || hasNUL {
		x.Status = "rejected"
		x.Reason = "invalid"
		var refusal *extraction.Error
		if errors.As(err, &refusal) {
			x.Reason = refusal.Reason
		}
	} else {
		x.Extraction = &result
	}

	saved, err := s.Store.SaveExtraction(ctx, x)
	if err != nil {
		internal(w, err)
		return
	}
	if !saved {
		problem(w, 409, extractionPostingChanged)
		return
	}
	defer s.rescoreShadow(in.JobID)
	if x.Status == "rejected" {
		write(w, 200, map[string]string{"status": x.Status, "reason": x.Reason})
		return
	}
	write(w, 200, struct {
		Status  string `json:"status"`
		Dropped int    `json:"dropped"`
	}{Status: x.Status, Dropped: result.Dropped})
}

// rescoreShadow runs after the answer is stored and never fails or delays the request: an account's matching lock can be held for minutes.
func (s *Server) rescoreShadow(jobID string) {
	if !s.comparesExtractions() || s.Discovery == nil {
		return
	}
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		if err := s.Discovery.RescoreShadow(context.Background(), jobID); err != nil {
			slog.Error("write shadow evaluations after an extraction", "job_id", jobID, "error", err)
		}
	}()
}
