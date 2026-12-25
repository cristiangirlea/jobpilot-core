package models

import "time"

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
	ImportedAt time.Time `json:"imported_at"`
	// Outcomes were added after the import, in the order they were recorded.
	Outcomes []ExternalOutcome `json:"outcomes,omitempty"`
	// LatestStatus is worked out from the import and its outcomes, and
	// OutcomeUnclear says that they do not settle it.
	LatestStatus    string `json:"latest_status"`
	LatestOutcomeAt string `json:"latest_outcome_at"`
	OutcomeUnclear  bool   `json:"outcome_unclear"`
}

// ExternalOutcomeInput is what later became of an imported application, with
// its evidence. OccurredAt stays empty when unknown.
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
	Outcome      ExternalOutcomeInput `json:"outcome"`
	Mode         string               `json:"mode,omitempty"` // preview or commit
	PreviewToken string               `json:"preview_token,omitempty"`
	// Reviewed acknowledges the preview's reasons for a review.
	Reviewed bool `json:"reviewed,omitempty"`
}

type OutcomePreview struct {
	Action       string   `json:"action"` // create, unchanged, conflict, review
	Reasons      []string `json:"reasons"`
	PreviewToken string   `json:"preview_token"`
	// Application is as it is stored, and after a commit with the outcome.
	Application ExternalApplication `json:"application"`
	// What the application's latest outcome is with this one added.
	LatestStatus    string `json:"latest_status"`
	LatestOutcomeAt string `json:"latest_outcome_at"`
	OutcomeUnclear  bool   `json:"outcome_unclear"`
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
