package jobpilot

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ExternalApplicationInput contains historical facts only; dates stay empty when unknown.
// CVVersion is an opaque historical reference, never a selection or an approval.
type ExternalApplicationInput struct {
	ExternalKey  string `json:"external_key"`
	Employer     string `json:"employer"`
	Title        string `json:"title,omitempty"`
	Requisition  string `json:"requisition,omitempty"`
	CanonicalURL string `json:"canonical_url,omitempty"`
	AppliedAt    string `json:"applied_at,omitempty"`
	OutcomeAt    string `json:"outcome_at,omitempty"`
	Status       string `json:"status"`
	Source       string `json:"source"`
	EvidenceRef  string `json:"evidence_ref"`
	EvidenceKind string `json:"evidence_kind"`
	CVVersion    string `json:"cv_version,omitempty"`
}

type ExternalApplication struct {
	ID string `json:"id"`
	ExternalApplicationInput
	ImportedAt      time.Time         `json:"imported_at"`
	Outcomes        []ExternalOutcome `json:"outcomes,omitempty"`
	LatestStatus    string            `json:"latest_status"`
	LatestOutcomeAt string            `json:"latest_outcome_at"`
	OutcomeUnclear  bool              `json:"outcome_unclear"`
}

// ExternalOutcomeInput is what later became of an imported application.
type ExternalOutcomeInput struct {
	EventKey     string `json:"event_key"`
	Status       string `json:"status"`
	OccurredAt   string `json:"occurred_at,omitempty"`
	Source       string `json:"source"`
	EvidenceRef  string `json:"evidence_ref"`
	EvidenceKind string `json:"evidence_kind"`
}

type ExternalOutcome struct {
	ID string `json:"id"`
	ExternalOutcomeInput
	RecordedAt time.Time `json:"recorded_at"`
}

type OutcomeImport struct {
	ApplicationID string               `json:"application_id"`
	Outcome       ExternalOutcomeInput `json:"outcome"`
	Mode          string               `json:"mode,omitempty"` // preview or commit
	PreviewToken  string               `json:"preview_token,omitempty"`
	Reviewed      bool                 `json:"reviewed,omitempty"`
}

type OutcomePreview struct {
	Action          string              `json:"action"` // create, unchanged, conflict, review
	Reasons         []string            `json:"reasons"`
	PreviewToken    string              `json:"preview_token"`
	Application     ExternalApplication `json:"application"`
	LatestStatus    string              `json:"latest_status"`
	LatestOutcomeAt string              `json:"latest_outcome_at"`
	OutcomeUnclear  bool                `json:"outcome_unclear"`
}

type HistoryImport struct {
	Record                  ExternalApplicationInput `json:"record"`
	Mode                    string                   `json:"mode,omitempty"` // preview or commit
	PreviewToken            string                   `json:"preview_token,omitempty"`
	AllowPossibleDuplicates bool                     `json:"allow_possible_duplicates,omitempty"`
}

type HistoryCandidate struct {
	Record ExternalApplication `json:"record"`
	Kind   string              `json:"kind"` // exact or possible; never automatically merged
}

type HistoryPreview struct {
	Action       string               `json:"action"` // create, unchanged, conflict, review
	PreviewToken string               `json:"preview_token"`
	Candidates   []HistoryCandidate   `json:"candidates"`
	Record       *ExternalApplication `json:"record,omitempty"`
}

type HistoryPage struct {
	Items []ExternalApplication `json:"items"`
	Next  string                `json:"next"`
}

func addHistoryTools(s *mcp.Server, c *Client) {
	addTool(s, &mcp.Tool{Name: "import_external_application", Title: "Import external application history",
		Description: "Preview private historical facts without a catalog job or submission. Default mode preview. Review candidates, then commit the identical record with preview_token. Conflicts never overwrite. allow_possible_duplicates acknowledges possible related roles only; exact duplicates require reconciliation. Generic receipts/alerts must remain unknown. Dates are empty when unknown, YYYY-MM-DD or RFC3339. CV version is a historical reference, not approval. Never pass email bodies, credentials or codes.",
		Annotations: writeTool(true)}, func(ctx context.Context, _ *mcp.CallToolRequest, in HistoryImport) (*mcp.CallToolResult, HistoryPreview, error) {
		if in.Mode == "" {
			in.Mode = "preview"
		}
		if in.Mode != "preview" && in.Mode != "commit" {
			return nil, HistoryPreview{}, errors.New("mode must be preview or commit")
		}
		var out HistoryPreview
		err := c.do(ctx, http.MethodPost, "/api/application-history/import", in, &out, defaultTimeout)
		return nil, out, toolError(err)
	})
	addTool(s, &mcp.Tool{Name: "add_external_outcome", Title: "Add a later outcome to an imported application",
		Description: "Add what later became of an imported application (id from list_external_applications); the import and earlier outcomes stay. Preview, show the user any reasons, then commit the same outcome with preview_token, and reviewed:true once they agree. status: interview, rejected, offer or withdrawn. evidence_kind: interview, rejection, offer or user_confirmation; a receipt or alert proves no outcome. event_key is unique per piece of evidence. occurred_at stays empty when unknown. Never pass email bodies, credentials or codes.",
		Annotations: writeTool(true)}, func(ctx context.Context, _ *mcp.CallToolRequest, in OutcomeImport) (*mcp.CallToolResult, OutcomePreview, error) {
		if in.ApplicationID == "" {
			return nil, OutcomePreview{}, errors.New("application_id is required")
		}
		var out OutcomePreview
		body := map[string]any{"outcome": in.Outcome, "mode": in.Mode, "preview_token": in.PreviewToken, "reviewed": in.Reviewed}
		err := c.do(ctx, http.MethodPost, "/api/application-history/"+url.PathEscape(in.ApplicationID)+"/outcomes", body, &out, defaultTimeout)
		return nil, out, toolError(err)
	})
	addTool(s, &mcp.Tool{Name: "list_external_applications", Title: "Read external application history",
		Description: "Read the user's external history: the imports as they were, later outcomes, and the latest one worked out from them (outcome_unclear: the evidence does not settle it). No apply links or actions. Follow next with after for another page.", Annotations: readOnly()}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		After string `json:"after,omitempty"`
		Limit int    `json:"limit,omitempty"`
	}) (*mcp.CallToolResult, HistoryPage, error) {
		if in.Limit == 0 {
			in.Limit = 50
		}
		if in.Limit < 1 || in.Limit > 100 {
			return nil, HistoryPage{}, errors.New("limit must be 1 to 100")
		}
		var out HistoryPage
		err := c.do(ctx, http.MethodGet, "/api/application-history?after="+url.QueryEscape(in.After)+"&limit="+strconv.Itoa(in.Limit), nil, &out, defaultTimeout)
		return nil, out, toolError(err)
	})
}
