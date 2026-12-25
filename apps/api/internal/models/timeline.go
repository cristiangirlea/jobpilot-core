package models

import "time"

// TimelineEvent is one thing that happened to an application.
type TimelineEvent struct {
	// ID names the record the event is read from.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// OccurredAt is RFC 3339, a bare date, or empty when it is not known.
	OccurredAt string    `json:"occurred_at"`
	RecordedAt time.Time `json:"recorded_at"`
	// Actor is user, agent, sender, jobpilot or external, or empty when it was
	// not recorded.
	Actor string `json:"actor"`
	// Certainty says what the event proves: recorded (done here), reported
	// (someone said so), attempted, accepted (the employer's form took it),
	// unconfirmed (it may have reached the employer) or failed.
	Certainty string `json:"certainty"`
	Summary   string `json:"summary"`
	Detail    string `json:"detail,omitempty"`
	// CV is the file chosen or sent.
	CV *TimelineCV `json:"cv,omitempty"`
	// CorrectionID is the proposed wording the event is about.
	CorrectionID string `json:"correction_id,omitempty"`
	// EvidenceKind is what an imported claim rests on. The imported record
	// itself (ID) holds the rest, which may be a sign-in link or a code.
	EvidenceKind string `json:"evidence_kind,omitempty"`
}

// TimelineCV names a CV file without its file name, which is anybody's text.
type TimelineCV struct {
	DocumentID  string `json:"document_id"`
	Fingerprint string `json:"fingerprint"` // SHA-256 of the file
}

// Timeline holds the newest events of an application, oldest first, those
// without a known date before them. Total counts the older ones too.
type Timeline struct {
	Events []TimelineEvent `json:"events"`
	Total  int             `json:"total"`
}
