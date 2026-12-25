package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// repairBody reads one small JSON object and nothing after it. Unknown fields
// are refused: profile facts belong only in a proposal's changes.
func repairBody(w http.ResponseWriter, r *http.Request, out any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		problem(w, 400, "Invalid repair request.")
		return false
	}
	if err := d.Decode(&struct{}{}); err != io.EOF {
		problem(w, 400, "Expected one JSON object.")
		return false
	}
	return true
}

func validUUID(s string) bool {
	var id pgtype.UUID
	return id.Scan(s) == nil && id.Valid
}

// ProfileBusy is the answer when a repair or an import ran out of its time,
// which happens while another write holds the same user's profile lock.
const ProfileBusy = "The profile is busy with another change. Reload and try again in a moment."

// profileBusy reports the errors of a profile transaction that ran out of time:
// its own deadline, a lock wait, a statement or an idle limit. All roll back.
func profileBusy(e error) bool {
	if errors.Is(e, context.DeadlineExceeded) {
		return true
	}
	var pg *pgconn.PgError
	return errors.As(e, &pg) && (pg.Code == "55P03" || pg.Code == "57014" || pg.Code == "25P03")
}

func respondRepair(w http.ResponseWriter, v any, e error) {
	if profileBusy(e) {
		problem(w, 503, ProfileBusy)
		return
	}
	if errors.Is(e, store.ErrRepairConflict) || errors.Is(e, store.ErrRepairKept) || errors.Is(e, store.ErrImportChanged) {
		problem(w, 409, e.Error())
		return
	}
	if errors.Is(e, store.ErrRepairInvalid) || errors.Is(e, store.ErrImportUnknown) {
		problem(w, 400, e.Error())
		return
	}
	respond(w, v, e)
}

func (s *Server) proposeProfileRepair(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SourceCVID string                     `json:"source_cv_id"`
		Changes    map[string]json.RawMessage `json:"changes"`
	}
	if !repairBody(w, r, &body) {
		return
	}
	if body.Changes == nil && !validUUID(body.SourceCVID) {
		problem(w, 400, "A source CV ID is required.")
		return
	}
	if body.Changes != nil && body.SourceCVID != "" {
		problem(w, 400, "Propose a source CV or changes, not both.")
		return
	}
	by := store.RepairByBrowser
	if !auth.IsSession(r.Context()) {
		by = store.RepairByAgent
	}
	if body.Changes == nil {
		v, e := s.Store.ProposeProfileRepair(r.Context(), auth.UserID(r.Context()), body.SourceCVID, by)
		respondRepair(w, v, e)
		return
	}
	v, e := s.Store.ProposeProfileUpdate(r.Context(), auth.UserID(r.Context()), body.Changes, by, func(p *models.Profile) error {
		if _, given := body.Changes["email"]; given {
			if e := validEmail(p.Email); e != nil {
				return e
			}
		}
		if _, given := body.Changes["seniorities"]; given {
			if e := normalizeSeniorities(p); e != nil {
				return e
			}
		}
		return validNumbers(p)
	})
	var invalid profileInvalid
	if errors.As(e, &invalid) {
		problem(w, 400, string(invalid))
		return
	}
	respondRepair(w, v, e)
}

func (s *Server) getProfileRepair(w http.ResponseWriter, r *http.Request) {
	if !validUUID(r.PathValue("id")) {
		problem(w, 404, "Record not found.")
		return
	}
	v, e := s.Store.ProfileRepair(r.Context(), auth.UserID(r.Context()), r.PathValue("id"))
	respondRepair(w, v, e)
}

func (s *Server) listProfileRepairs(w http.ResponseWriter, r *http.Request) {
	v, e := s.Store.ProfileRepairs(r.Context(), auth.UserID(r.Context()))
	respondRepair(w, v, e)
}

func (s *Server) deleteProfileRepair(w http.ResponseWriter, r *http.Request) {
	if e := s.Store.DeleteProfileRepair(r.Context(), auth.UserID(r.Context()), r.PathValue("id")); e != nil {
		respondRepair(w, nil, e)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) decideProfileRepair(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Decision            string `json:"decision"`
		ExpectedFingerprint string `json:"expected_fingerprint"`
		// Fields are the changes to apply; without them all are applied.
		Fields json.RawMessage `json:"fields"`
	}
	if !repairBody(w, r, &body) {
		return
	}
	var fields []string
	if body.Fields != nil && (body.Decision != "apply" || json.Unmarshal(body.Fields, &fields) != nil || fields == nil) {
		problem(w, 400, "Name the changes to apply as a list of fields.")
		return
	}
	if body.Decision != "apply" && body.Decision != "reject" && body.Decision != "restore" {
		problem(w, 400, "Choose apply, reject or restore.")
		return
	}
	if !validUUID(r.PathValue("id")) {
		problem(w, 404, "Record not found.")
		return
	}
	var v store.ProfileRepair
	decide := func(ctx context.Context, uid string) (e error) {
		v, e = s.Store.DecideProfileRepair(ctx, uid, r.PathValue("id"), body.Decision, body.ExpectedFingerprint, fields...)
		return e
	}
	var e error
	if body.Decision == "reject" {
		e = decide(r.Context(), auth.UserID(r.Context()))
	} else {
		e = s.saveCompanies(r, decide)
	}
	if e != nil {
		respondRepair(w, v, e)
		return
	}
	// Roles, skills and exclusions feed matching, so stored jobs are scored again.
	// The decision is committed by now: a failure here is not a refused decision.
	if body.Decision != "reject" {
		if e = s.reevaluateJobs(r); e != nil {
			internal(w, e)
			return
		}
	}
	write(w, 200, v)
}
