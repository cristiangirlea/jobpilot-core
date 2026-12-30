package jobpilot

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// aiTimeout allows a primary call to time out before the backup answers.
const aiTimeout = 6 * time.Minute

// uploadTimeout covers sending up to 12 MB and the API extracting and parsing it.
const uploadTimeout = 90 * time.Second

func (c *Client) AIStatus(ctx context.Context) (AIStatus, error) {
	var out AIStatus
	return out, c.get(ctx, "/api/ai/status", &out)
}

// Answers lists the bank. status is pending, approved, or empty for all.
func (c *Client) Answers(ctx context.Context, status string) ([]AnswerEntry, error) {
	path := "/api/answers"
	if status != "" {
		path += "?status=" + url.QueryEscape(status)
	}
	var out []AnswerEntry
	return out, c.get(ctx, path, &out)
}

type answerWrite struct {
	QuestionText string   `json:"question_text"`
	Answer       string   `json:"answer"`
	RoleFamily   string   `json:"role_family,omitempty"`
	Scope        string   `json:"scope,omitempty"`
	JobID        string   `json:"job_id,omitempty"`
	Technologies []string `json:"technologies,omitempty"`
	Approved     *bool    `json:"approved"`
}

func (c *Client) SaveAnswer(ctx context.Context, in answerWrite) (AnswerEntry, error) {
	var out AnswerEntry
	return out, c.do(ctx, http.MethodPost, "/api/answers", in, &out, c.timeout)
}

type answerPatch struct {
	Answer   string `json:"answer"`
	Approved *bool  `json:"approved"`
	Scope    string `json:"scope,omitempty"`
	JobID    string `json:"job_id,omitempty"`
}

func (c *Client) UpdateAnswer(ctx context.Context, id string, in answerPatch) (AnswerEntry, error) {
	var out AnswerEntry
	return out, c.do(ctx, http.MethodPatch, "/api/answers/"+url.PathEscape(id), in, &out, c.timeout)
}

type resolveRequest struct {
	Questions []Question `json:"questions"`
}

type Question struct {
	Text      string   `json:"text"`
	Kind      string   `json:"kind,omitempty"`
	Options   []string `json:"options,omitempty"`
	MaxLength int      `json:"max_length,omitempty"`
}

// ResolveAnswers answers a set of screening questions for one job. The API
// persists any model-written draft unapproved, so this is a write.
func (c *Client) ResolveAnswers(ctx context.Context, jobID string, questions []Question) (ResolvedAnswers, error) {
	var out ResolvedAnswers
	body := resolveRequest{Questions: questions}
	return out, c.do(ctx, http.MethodPost, "/api/jobs/"+url.PathEscape(jobID)+"/answers", body, &out, aiTimeout)
}

func (c *Client) CVs(ctx context.Context) ([]CVDocument, error) {
	var out []CVDocument
	return out, c.get(ctx, "/api/cv", &out)
}

func (c *Client) CV(ctx context.Context, id string) (CVDocument, error) {
	var out CVDocument
	return out, c.get(ctx, "/api/cv/"+url.PathEscape(id), &out)
}

// UploadCV sends a CV the way the web app's /cv page does: multipart, the file
// and an optional "label". The API stores it unapproved. The web app names the
// file "file"; this name makes the API refuse the file of a CV the user already
// approved, whose approval the upload would clear, with the applications using
// it. An API that does not know the name finds no file and stores nothing.
func (c *Client) UploadCV(ctx context.Context, file cvFile, label string) (CVDocument, error) {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="file_unless_approved"; filename="`+quoteEscaper.Replace(file.name)+`"`)
	header.Set("Content-Type", cvContentType(file.name))
	part, err := form.CreatePart(header)
	if err != nil {
		return CVDocument{}, err
	}
	if _, err = part.Write(file.data); err != nil {
		return CVDocument{}, err
	}
	if label = strings.TrimSpace(label); label != "" {
		if err = form.WriteField("label", label); err != nil {
			return CVDocument{}, err
		}
	}
	if err = form.Close(); err != nil {
		return CVDocument{}, err
	}
	var out CVDocument
	body := rawBody{data: buf.Bytes(), contentType: form.FormDataContentType()}
	return out, c.do(ctx, http.MethodPost, "/api/cv", body, &out, uploadTimeout)
}

// quoteEscaper is what multipart.CreateFormFile applies to a file name; it is
// repeated here because that helper always says application/octet-stream,
// and the API keeps the content type to serve the file back with.
var quoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, "\\\"")

func cvContentType(name string) string {
	if strings.EqualFold(filepath.Ext(name), ".pdf") {
		return "application/pdf"
	}
	return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
}

// ApproveCV always sends a body: the endpoint decodes one, so a bodiless
// POST is a 400.
func (c *Client) ApproveCV(ctx context.Context, id string, approved bool) (CVDocument, error) {
	var out CVDocument
	body := map[string]bool{"approved": approved}
	return out, c.do(ctx, http.MethodPost, "/api/cv/"+url.PathEscape(id)+"/approve", body, &out, c.timeout)
}

func (c *Client) TailorCV(ctx context.Context, jobID string) (TailoredCV, error) {
	var out TailoredCV
	return out, c.do(ctx, http.MethodPost, "/api/jobs/"+url.PathEscape(jobID)+"/cv", nil, &out, aiTimeout)
}

func (c *Client) Compose(ctx context.Context, jobID string) (OutboxEntry, error) {
	var out OutboxEntry
	return out, c.do(ctx, http.MethodPost, "/api/jobs/"+url.PathEscape(jobID)+"/compose", nil, &out, aiTimeout)
}

func (c *Client) Outbox(ctx context.Context, status string) ([]OutboxEntry, error) {
	path := "/api/outbox"
	if status != "" {
		path += "?status=" + url.QueryEscape(status)
	}
	var out []OutboxEntry
	return out, c.get(ctx, path, &out)
}

func (c *Client) OutboxEntry(ctx context.Context, id string) (OutboxEntry, error) {
	var out OutboxEntry
	return out, c.get(ctx, "/api/outbox/"+url.PathEscape(id), &out)
}

func (c *Client) CancelOutboxEntry(ctx context.Context, id string) (OutboxEntry, error) {
	var out OutboxEntry
	return out, c.do(ctx, http.MethodPost, "/api/outbox/"+url.PathEscape(id)+"/cancel", nil, &out, c.timeout)
}

// ProposeOutboxCorrection stores wording for the user to accept in the web app.
func (c *Client) ProposeOutboxCorrection(ctx context.Context, in outboxCorrectionInput) (OutboxEntry, error) {
	// Also when this server signed in as the user.
	body := map[string]any{"version": in.Version, "basis": in.Basis, "proposed_by": "agent"}
	for name, value := range map[string]string{"cover_letter": in.CoverLetter, "field": in.Field, "answer": in.Answer, "replaces": in.Replaces} {
		if value != "" {
			body[name] = value
		}
	}
	var out OutboxEntry
	return out, c.do(ctx, http.MethodPost, "/api/outbox/"+url.PathEscape(in.OutboxID)+"/corrections", body, &out, c.timeout)
}

func (c *Client) DetectBoard(ctx context.Context, raw string) (DetectedBoard, error) {
	var out DetectedBoard
	body := map[string]string{"url": raw}
	return out, c.do(ctx, http.MethodPost, "/api/discovery/detect", body, &out, c.timeout)
}

func (c *Client) BoardSuggestions(ctx context.Context) ([]BoardSuggestion, error) {
	var out []BoardSuggestion
	return out, c.get(ctx, "/api/discovery/suggestions", &out)
}
