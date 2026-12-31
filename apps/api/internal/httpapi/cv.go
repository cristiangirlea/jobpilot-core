package httpapi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/cv"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// keepApprovedField carries a file that must not replace an approved CV.
const keepApprovedField = "file_unless_approved"

// uploadCV accepts a CV file, extracts and parses it, and stores it unapproved.
//
// Parsing never writes to the profile: the response is a proposal the user
// reviews, and importing is a separate, explicit call. That is the approval gate
// the product promises, and it is enforced here rather than in the UI.
func (s *Server) uploadCV(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, cv.MaxUploadBytes+(1<<20))
	if err := r.ParseMultipartForm(cv.MaxUploadBytes); err != nil {
		problem(w, 400, "Upload a CV file as multipart form data under the field name \"file\".")
		return
	}
	// The caller who wants an approval kept names the file differently, so an
	// API that does not know the rule finds no file and stores nothing. A part
	// without a filename is parsed as a value; it names the field all the same.
	sent := func(field string) bool {
		return len(r.MultipartForm.File[field])+len(r.MultipartForm.Value[field]) > 0
	}
	field, keepApproved := "file", sent(keepApprovedField)
	if keepApproved {
		if sent("file") {
			problem(w, 400, "Upload one file, as \"file\" or as \""+keepApprovedField+"\".")
			return
		}
		field = keepApprovedField
	}
	file, header, err := r.FormFile(field)
	if err != nil {
		problem(w, 400, "No file was uploaded under the field name \""+field+"\".")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, cv.MaxUploadBytes+1))
	if err != nil {
		internal(w, err)
		return
	}
	filename := filepath.Base(header.Filename)
	text, format, err := cv.ExtractUpload(r.Context(), filename, data)
	switch {
	case r.Context().Err() != nil:
		// The uploader is gone; there is no one to answer.
		return
	case errors.Is(err, cv.ErrPDFWorker):
		internal(w, err)
		return
	case errors.Is(err, cv.ErrPDFBusy):
		problem(w, 503, err.Error())
		return
	}
	if err != nil {
		// These are all user-correctable conditions, not server faults.
		problem(w, 400, err.Error())
		return
	}
	parsed := cv.Parse(text)

	sum := sha256.Sum256(data)
	document := models.CVDocument{
		Kind:          "base",
		Label:         strings.TrimSpace(r.FormValue("label")),
		Filename:      filename,
		Format:        format,
		ContentType:   header.Header.Get("Content-Type"),
		SizeBytes:     len(data),
		ExtractedText: text,
		Parsed:        toMap(parsed),
		RoleFamily:    answers.RoleFamily(parsed.CurrentTitle),
		Technologies:  answers.TechnologySignature(20, parsed.CurrentTitle, text),
	}
	document.Fingerprint = hex.EncodeToString(sum[:])

	save := s.Store.SaveCV
	if keepApproved {
		save = s.Store.SaveCVUnlessApproved
	}
	saved, err := save(r.Context(), auth.UserID(r.Context()), document, data)
	if errors.Is(err, store.ErrCVApproved) {
		write(w, http.StatusConflict, map[string]string{"code": CVApprovedCode, "error": fmt.Sprintf(
			"This exact file is already stored and approved as CV %s (%s). Nothing was saved, so its approval and the applications using it stay as they are. To replace it, upload a changed file.",
			saved.ID, cmp.Or(saved.Label, saved.Filename))})
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	write(w, 201, saved)
}

func (s *Server) listCVs(w http.ResponseWriter, r *http.Request) {
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		var err error
		if offset, err = strconv.Atoi(raw); err != nil || offset < 0 || offset > 1<<30 {
			problem(w, 422, "offset must be a whole number, 0 or more.")
			return
		}
	}
	x, e := s.Store.ListCVsFrom(r.Context(), auth.UserID(r.Context()), offset)
	respond(w, x, e)
}

// cvDetail is one CV and, for a tailored one, what it changed.
type cvDetail struct {
	models.CVDocument
	Changes *cv.Changes `json:"changes,omitempty"`
}

func (s *Server) getCV(w http.ResponseWriter, r *http.Request) {
	uid := auth.UserID(r.Context())
	x := cvDetail{}
	var e error
	if x.CVDocument, e = s.Store.CV(r.Context(), uid, r.PathValue("id")); e == nil {
		x.Changes, e = s.Store.CVChanges(r.Context(), uid, x.CVDocument)
	}
	respond(w, x, e)
}

// downloadCV serves the original bytes, which is what an application attaches.
func (s *Server) downloadCV(w http.ResponseWriter, r *http.Request) {
	doc, data, err := s.Store.CVFile(r.Context(), auth.UserID(r.Context()), r.PathValue("id"))
	if err != nil {
		respond(w, nil, err)
		return
	}
	contentType := doc.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+doc.Filename+"\"")
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

type approvalRequest struct {
	Approved *bool `json:"approved"`
}

// approveCV records the user's decision about whether this CV may be sent.
func (s *Server) approveCV(w http.ResponseWriter, r *http.Request) {
	var body approvalRequest
	if !decode(w, r, &body) {
		return
	}
	approved := true
	if body.Approved != nil {
		approved = *body.Approved
	}
	uid := auth.UserID(r.Context())
	if !approved {
		x, e := s.Store.SetCVApproval(r.Context(), uid, r.PathValue("id"), false)
		respond(w, x, e)
		return
	}
	x, e := s.Store.ApproveCV(r.Context(), uid, r.PathValue("id"))
	var refusal store.CVRefusal
	if errors.As(e, &refusal) {
		problem(w, 409, refusal.Error())
		return
	}
	respond(w, x, e)
}

func (s *Server) deleteCV(w http.ResponseWriter, r *http.Request) {
	if e := s.Store.DeleteCV(r.Context(), auth.UserID(r.Context()), r.PathValue("id")); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			problem(w, 404, "CV not found.")
			return
		}
		internal(w, e)
		return
	}
	w.WriteHeader(204)
}

type cvImportRequest = store.CVImportRequest
type cvImportResponse = store.CVImportResponse

func (s *Server) reviewCVImport(w http.ResponseWriter, r *http.Request) {
	review, err := s.Store.CVImportReview(r.Context(), auth.UserID(r.Context()), r.PathValue("id"))
	respondRepair(w, review, err)
}

// importCV copies reviewed CV data into the profile. Only non-empty values are
// written, so an unreadable field in the CV can never blank out something the
// user already filled in by hand.
func (s *Server) importCV(w http.ResponseWriter, r *http.Request) {
	var body cvImportRequest
	if !decode(w, r, &body) {
		return
	}
	ctx := r.Context()
	uid := auth.UserID(ctx)

	var response store.CVImportResponse
	err := s.saveCompanies(r, func(ctx context.Context, uid string) (err error) {
		response, err = s.Store.ImportCV(ctx, uid, r.PathValue("id"), body)
		return err
	})
	if err != nil {
		respondRepair(w, nil, err)
		return
	}

	if response.Unchanged {
		write(w, 200, response)
		return
	}

	// Employers and skills feed matching and exclusion, so existing jobs are
	// re-evaluated immediately rather than waiting for the next discovery run.
	if err = s.reevaluateJobs(r); err != nil {
		internal(w, err)
		return
	}
	if response.Profile, err = s.Store.Profile(ctx, uid); err != nil {
		internal(w, err)
		return
	}
	write(w, 200, response)
}

// toMap round-trips the parse through JSON so the store holds exactly what the
// API returns, with no second definition of the shape to keep in sync.
func toMap(parsed cv.Parsed) map[string]any {
	raw, err := json.Marshal(parsed)
	if err != nil {
		return map[string]any{}
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}
