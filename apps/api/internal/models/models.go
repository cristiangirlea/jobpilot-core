package models

import (
	"cmp"
	"time"
)

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
	// EmailVerified is false until the user opens the link sent to them;
	// accounts older than verification count as verified.
	EmailVerified bool `json:"email_verified"`
}

type WorkExperience struct {
	ID            string `json:"id,omitempty"`
	Company       string `json:"company"`
	CompanyDomain string `json:"company_domain,omitempty"`
	Title         string `json:"title"`
	StartDate     string `json:"start_date,omitempty"`
	EndDate       string `json:"end_date,omitempty"`
	Current       bool   `json:"current"`
	Description   string `json:"description,omitempty"`
}

type Skill struct {
	ID    string  `json:"id,omitempty"`
	Name  string  `json:"name"`
	Level string  `json:"level,omitempty"`
	Years float64 `json:"years,omitempty"`
}

type Project struct {
	ID          string   `json:"id,omitempty"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	URL         string   `json:"url,omitempty"`
	Skills      []string `json:"skills"`
}

type Profile struct {
	Name string `json:"name"`
	// GivenName and FamilyName answer a form's first and last name fields.
	// Which word of Name is which cannot be told from Name alone.
	GivenName           string           `json:"given_name"`
	FamilyName          string           `json:"family_name"`
	Email               string           `json:"email"`
	Phone               string           `json:"phone"`
	Location            string           `json:"location"`
	LinkedIn            string           `json:"linkedin"`
	GitHub              string           `json:"github"`
	Portfolio           string           `json:"portfolio"`
	CurrentTitle        string           `json:"current_title"`
	DesiredTitles       []string         `json:"desired_titles"`
	Seniority           string           `json:"seniority,omitempty"`
	Seniorities         []string         `json:"seniorities"`
	YearsExperience     float64          `json:"years_experience"`
	Certifications      []string         `json:"certifications"`
	Languages           []string         `json:"languages"`
	SalaryExpectation   float64          `json:"salary_expectation"`
	RateExpectation     float64          `json:"rate_expectation"`
	Currency            string           `json:"currency"`
	WorkPreference      []string         `json:"work_preference"`
	PreferredCountries  []string         `json:"preferred_countries"`
	PreferredTimezones  []string         `json:"preferred_timezones"`
	WorkAuthorization   string           `json:"work_authorization"`
	NoticePeriod        string           `json:"notice_period"`
	IndustryPreferences []string         `json:"industry_preferences"`
	Summary             string           `json:"summary"`
	Experiences         []WorkExperience `json:"experiences"`
	Skills              []Skill          `json:"skills"`
	Projects            []Project        `json:"projects"`
	// FactsAsOf is the correction these facts were read after, nil before any.
	FactsAsOf *time.Time `json:"-"`
}

type BlacklistEntry struct {
	ID             string    `json:"id,omitempty"`
	CompanyName    string    `json:"company_name"`
	CompanyDomain  string    `json:"company_domain,omitempty"`
	NormalizedName string    `json:"normalized_name,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
}

type FilterPreset struct {
	HistoryMode          string   `json:"history_mode"`
	HistoryLookback      string   `json:"history_lookback"`
	HistorySince         string   `json:"history_since"`
	ID                   string   `json:"id,omitempty"`
	Name                 string   `json:"name"`
	Active               bool     `json:"active"`
	IncludedTitles       []string `json:"included_titles"`
	ExcludedTitleWords   []string `json:"excluded_title_words"`
	Locations            []string `json:"locations"`
	RemoteTypes          []string `json:"remote_types"`
	MinSalary            float64  `json:"min_salary"`
	Currency             string   `json:"currency"`
	EmploymentTypes      []string `json:"employment_types"`
	ExcludedIndustries   []string `json:"excluded_industries"`
	RequiredSkills       []string `json:"required_skills"`
	IncludedTechnologies []string `json:"included_technologies"`
	ExcludedTechnologies []string `json:"excluded_technologies"`
	MaxAgeDays           int      `json:"max_age_days"`

	RejectEligibilityRequirements bool `json:"reject_eligibility_requirements"`
	RejectUnlistedLanguages       bool `json:"reject_unlisted_languages"`

	// Version is raised by every change to the stored preset. A save that
	// names a version refuses to overwrite a newer one; zero skips the check.
	Version int64 `json:"version,omitempty"`
}

type JobInput struct {
	Title          string     `json:"title"`
	Company        string     `json:"company"`
	CompanyDomain  string     `json:"company_domain,omitempty"`
	Location       string     `json:"location"`
	RemoteType     string     `json:"remote_type"`
	SalaryMin      float64    `json:"salary_min"`
	SalaryMax      float64    `json:"salary_max"`
	Currency       string     `json:"currency"`
	EmploymentType string     `json:"employment_type"`
	Industry       string     `json:"industry"`
	Description    string     `json:"description"`
	ApplyURL       string     `json:"apply_url,omitempty"`
	PostedAt       *time.Time `json:"posted_at,omitempty"`
}

type ApplicationHistory struct {
	Mode     string         `json:"mode"`
	Lookback string         `json:"lookback"`
	Cutoff   string         `json:"cutoff,omitempty"`
	Blocked  bool           `json:"blocked"`
	Entries  []HistoryEntry `json:"entries"`
}

type HistoryEntry struct {
	ID           string     `json:"id"`
	JobID        string     `json:"job_id,omitempty"`
	Employer     string     `json:"employer"`
	Title        string     `json:"title"`
	Requisition  string     `json:"requisition"`
	CanonicalURL string     `json:"canonical_url,omitempty"`
	AppliedAt    string     `json:"applied_at"`
	OutcomeAt    string     `json:"outcome_at"`
	Status       string     `json:"status"`
	Source       string     `json:"source"`
	EvidenceKind string     `json:"evidence_kind"`
	EvidenceRef  string     `json:"evidence_ref"`
	Relation     string     `json:"relation"`
	TitleChanged bool       `json:"title_changed"`
	InWindow     bool       `json:"in_window"`
	DateUnknown  bool       `json:"date_unknown"`
	CV           *HistoryCV `json:"cv,omitempty"`
	CVLabel      string     `json:"cv_label,omitempty"`
	// OutcomeUnclear is set when an imported application's evidence does not
	// settle its latest outcome.
	OutcomeUnclear bool `json:"outcome_unclear,omitempty"`
}

type HistoryCV struct {
	DocumentID string `json:"document_id,omitempty"`
	Filename   string `json:"filename,omitempty"`
	// Fingerprint is the SHA-256 of the file that was sent.
	Fingerprint string `json:"fingerprint,omitempty"`
	VersionAt   string `json:"version_at,omitempty"`
	// State says whether the file can be used again: available, withdrawn,
	// changed, deleted or unverified. It is set where one job or one
	// application is read, and in the outbox.
	State string `json:"state,omitempty"`
	// RoleFamily is the kind of role the stored document was written for.
	RoleFamily string   `json:"role_family,omitempty"`
	Newer      *NewerCV `json:"newer,omitempty"`
}

// NewerCV is a CV stored after the one an earlier application was sent with.
type NewerCV struct {
	DocumentID string    `json:"document_id"`
	Filename   string    `json:"filename"`
	RoleFamily string    `json:"role_family,omitempty"`
	Approved   bool      `json:"approved"`
	CreatedAt  time.Time `json:"created_at"`
}

type Job struct {
	ApplicationHistory *ApplicationHistory `json:"application_history,omitempty"`
	ID                 string              `json:"id"`
	JobInput
	CompanyNormalized  string     `json:"company_normalized"`
	CreatedAt          time.Time  `json:"created_at"`
	SourceID           string     `json:"source_id,omitempty"`
	ExternalID         string     `json:"external_id,omitempty"`
	DiscoveredAt       *time.Time `json:"discovered_at,omitempty"`
	ReferralPartner    string     `json:"referral_partner,omitempty"`
	ReferralDisclosure string     `json:"referral_disclosure,omitempty"`
	SourceName         string     `json:"source_name,omitempty"`
	SourceProvider     string     `json:"source_provider,omitempty"`
	// Slug is the job's readable name in URLs; empty until the job is named.
	Slug string `json:"slug,omitempty"`
	// ClosedAt is set once the posting is known to be gone; ClosedReason says how.
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
	ClosedReason string     `json:"closed_reason,omitempty"`
	// ClosedByListing is set while only the aggregator that listed the posting
	// says it is gone, and the employer's page is not known.
	ClosedByListing bool `json:"closed_by_listing,omitempty"`
	// LastCheckedAt is the latest attempt to check the posting's link, and
	// VerifiedAt the last one that got an answer. CheckProblem says why the
	// latest got none; it says nothing about the posting.
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	CheckProblem  string     `json:"check_problem,omitempty"`
	// EmployerURL is the employer's own application page for a posting found
	// through an aggregator, once the aggregator's redirect has been read.
	EmployerURL string `json:"employer_url,omitempty"`
	// PartnerApplyURL is an authorized partner's link to the posting. It is
	// attribution, never served with the job: only the outbound endpoint
	// returns it, as the place to apply.
	PartnerApplyURL string `json:"-"`
	// AppliedHere is set on a job list or page when this user's application
	// to this job here counts as made.
	AppliedHere bool `json:"applied_here,omitempty"`
}

// ApplyTarget is where a person applies: the partner link, else the
// employer's own page, else the apply URL. It is empty for a job whose links
// were withheld.
func (j Job) ApplyTarget() string {
	return cmp.Or(j.PartnerApplyURL, j.EmployerURL, j.ApplyURL)
}

// FormTarget is where the application form is read: the employer's own page,
// else the apply URL. A partner link is attribution, never a form.
func (j Job) FormTarget() string {
	return cmp.Or(j.EmployerURL, j.ApplyURL)
}

type Evaluation struct {
	Rejected         bool           `json:"rejected"`
	RejectionReasons []string       `json:"rejection_reasons"`
	Warnings         []string       `json:"warnings"`
	Score            int            `json:"score"`
	Reasons          []string       `json:"reasons"`
	MatchedSkills    []string       `json:"matched_skills"`
	MissingSkills    []string       `json:"missing_skills"`
	RedFlags         []string       `json:"red_flags"`
	Breakdown        map[string]int `json:"breakdown"`
	// PostedAt and TextKey are the job's posting date and the MD5 of the
	// description this evaluation used.
	PostedAt *time.Time `json:"-"`
	TextKey  string     `json:"-"`
}

type JobClosure struct {
	ClosedAt   time.Time `json:"closed_at"`
	Reason     string    `json:"reason"`
	ReopenedAt time.Time `json:"reopened_at"`
}

type JobWithMatch struct {
	Job     Job        `json:"job"`
	Match   Evaluation `json:"match"`
	MatchID string     `json:"match_id,omitempty"`
	// Reported is set on one job's detail when this user reported the posting
	// as no longer available.
	Reported bool `json:"reported,omitempty"`
	// EarlierClosures, on one job's detail, are the times it had closed and
	// opened again, the latest first.
	EarlierClosures []JobClosure `json:"earlier_closures,omitempty"`
	// EarlierApplication is set on one job's detail when this user must not
	// apply to it again, and says why.
	EarlierApplication string `json:"earlier_application,omitempty"`
	// OtherListings, on one job's detail, are the user's other open jobs that
	// lead to the same posting.
	OtherListings []OtherListing `json:"other_listings,omitempty"`
	// Extraction is set on one job's detail when the score used the model's
	// reading of the posting; its entries quote the employer's text.
	Extraction *Extraction `json:"extraction,omitempty"`
}

type Application struct {
	ID        string    `json:"id"`
	JobID     string    `json:"job_id"`
	Status    string    `json:"status"`
	Notes     string    `json:"notes"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Job       *Job      `json:"job,omitempty"`
}

type Documents struct {
	RecruiterMessage string            `json:"recruiter_message"`
	CoverLetter      string            `json:"cover_letter"`
	CandidateSummary string            `json:"candidate_summary"`
	Answers          map[string]string `json:"answers"`
}

type AccountSettings struct {
	QuietApplicationDays int `json:"quiet_application_days"`
}

type DiscoverySettings struct {
	Enabled         bool       `json:"enabled"`
	IntervalMinutes int        `json:"interval_minutes"`
	AutoPrepare     bool       `json:"auto_prepare"`
	MinScore        int        `json:"min_score"`
	MaxJobsPerRun   int        `json:"max_jobs_per_run"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	NextRunAt       *time.Time `json:"next_run_at,omitempty"`

	// Version is raised by every save. A save that names a version refuses to
	// overwrite a newer one; zero skips the check.
	Version int64 `json:"version,omitempty"`
}

type DiscoverySource struct {
	ID                  string     `json:"id,omitempty"`
	Provider            string     `json:"provider"`
	Name                string     `json:"name"`
	Identifier          string     `json:"identifier"`
	SearchQuery         string     `json:"search_query"`
	ExcludedSearchQuery string     `json:"excluded_search_query"`
	Active              bool       `json:"active"`
	LastCrawledAt       *time.Time `json:"last_crawled_at,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
	CreatedAt           time.Time  `json:"created_at,omitempty"`

	// Version is raised by every edit, not by a crawl; see DiscoverySettings.
	Version int64 `json:"version,omitempty"`
}

type DiscoveredJob struct {
	ExternalID string
	Input      JobInput
}

// CatalogSummary is what a user who does not run discovery sees of it: how
// fresh the shared catalog is and how many open jobs fit them.
type CatalogSummary struct {
	LastJobAt   *time.Time `json:"last_job_at"`
	JobsLast24h int        `json:"jobs_last_24h"`
	JobsLast7d  int        `json:"jobs_last_7d"`
	OpenJobs    int        `json:"open_jobs"`
	OpenMatches int        `json:"open_matches"`
}

type DiscoveryRun struct {
	ID                   string     `json:"id"`
	Status               string     `json:"status"`
	JobsSeen             int        `json:"jobs_seen"`
	JobsAdded            int        `json:"jobs_added"`
	JobsRejected         int        `json:"jobs_rejected"`
	ApplicationsPrepared int        `json:"applications_prepared"`
	DuplicatesSkipped    int        `json:"duplicates_skipped"`
	ErrorMessage         string     `json:"error_message,omitempty"`
	StartedAt            time.Time  `json:"started_at"`
	CompletedAt          *time.Time `json:"completed_at,omitempty"`
}

// Answer scopes: where an approved answer is reused.
const (
	AnswerScopeGlobal     = "global"      // every job
	AnswerScopeRoleFamily = "role_family" // jobs of the answer's role family
	AnswerScopeJob        = "job"         // the answer's job only
)

// AnswerEntry is one reusable application answer. Answers are private per user
// and are only reused once approved, so an unreviewed generated answer can
// never reach an employer on its own.
//
// Scope is where an approved answer is reused: "global" (every job),
// "role_family" (jobs of RoleFamily), or "job" (JobID only). For the other
// scopes JobID is the job a draft was written for, if any.
type AnswerEntry struct {
	// Job is the job a job-only answer is for, in the list only: absent when it was deleted or is not one of the user's.
	Job                *AnswerJob `json:"job,omitempty"`
	ID                 string     `json:"id,omitempty"`
	QuestionKey        string     `json:"question_key"`
	QuestionText       string     `json:"question_text"`
	QuestionNormalized string     `json:"question_normalized,omitempty"`
	Answer             string     `json:"answer"`
	RoleFamily         string     `json:"role_family"`
	Scope              string     `json:"scope"`
	JobID              string     `json:"job_id,omitempty"`
	Technologies       []string   `json:"technologies"`
	Source             string     `json:"source"`
	Approved           bool       `json:"approved"`
	UsageCount         int        `json:"usage_count"`
	CreatedAt          time.Time  `json:"created_at,omitempty"`
	UpdatedAt          time.Time  `json:"updated_at,omitempty"`
	LastUsedAt         *time.Time `json:"last_used_at,omitempty"`
}

// AnswerJob names a job and is enough to link to its page.
type AnswerJob struct {
	ID      string `json:"id"`
	Slug    string `json:"slug"`
	Title   string `json:"title"`
	Company string `json:"company"`
}

// CVDocument is one stored CV: the original file, what was read out of it, and
// whether the user has approved it for sending.
//
// Parsed is deliberately typed as a free-form map here so the models package
// does not depend on the parser; the cv package owns that shape.
type CVDocument struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	Label         string         `json:"label,omitempty"`
	Filename      string         `json:"filename"`
	Format        string         `json:"format"`
	ContentType   string         `json:"content_type,omitempty"`
	SizeBytes     int            `json:"size_bytes"`
	ExtractedText string         `json:"extracted_text,omitempty"`
	Parsed        map[string]any `json:"parsed,omitempty"`
	RoleFamily    string         `json:"role_family,omitempty"`
	Technologies  []string       `json:"technologies,omitempty"`
	Approved      bool           `json:"approved"`
	ApprovedAt    *time.Time     `json:"approved_at,omitempty"`
	ParentID      string         `json:"parent_id,omitempty"`
	Fingerprint   string         `json:"fingerprint,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	// FactsAsOf is Profile.FactsAsOf of the profile a tailored CV was written from.
	FactsAsOf *time.Time `json:"-"`
}

// Outbox statuses. Composition never sends: an entry waits at ready until the
// user approves it.
const (
	OutboxNeedsReview = "needs_review" // something is missing or unapproved
	OutboxReady       = "ready"        // complete, waiting for the user
	OutboxApproved    = "approved"     // released by the user
	OutboxSending     = "sending"      // being posted to the employer's form
	OutboxSent        = "sent"
	OutboxFailed      = "failed"
	OutboxCancelled   = "cancelled"
)

// Channels an application can go out through.
const (
	ChannelATSForm = "ats_form" // the employer's own ATS form
	ChannelEmail   = "email"
	ChannelManual  = "manual" // the user applies themselves
)

// OutboxAnswer is one resolved form field, kept with its provenance so a review
// shows where each answer came from.
type OutboxAnswer struct {
	Field       string   `json:"field"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Answer      string   `json:"answer"`
	Source      string   `json:"source"`
	NeedsReview bool     `json:"needs_review"`
	EntryID     string   `json:"entry_id,omitempty"`
	Options     []string `json:"options,omitempty"`
	// Selections are the options a multi-select answer chooses, one by one:
	// an option's text may hold a comma, so Answer is never split again.
	Selections []string `json:"selections,omitempty"`
}

// OutboxEntry is one application composed in full and held for approval.
type OutboxEntry struct {
	ID                string         `json:"id"`
	JobID             string         `json:"job_id"`
	ApplicationID     string         `json:"application_id,omitempty"`
	Status            string         `json:"status"`
	Channel           string         `json:"channel"`
	ATSProvider       string         `json:"ats_provider,omitempty"`
	CVDocumentID      string         `json:"cv_document_id,omitempty"`
	CVDecision        string         `json:"cv_decision,omitempty"`
	CoverLetter       string         `json:"cover_letter"`
	CoverLetterSource string         `json:"cover_letter_source"`
	Form              map[string]any `json:"form,omitempty"`
	Answers           []OutboxAnswer `json:"answers"`
	Blockers          []string       `json:"blockers"`
	Notices           []string       `json:"notices"`
	NeedsReview       int            `json:"needs_review"`
	Error             string         `json:"error,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
	ApprovedAt        *time.Time     `json:"approved_at,omitempty"`
	SentAt            *time.Time     `json:"sent_at,omitempty"`
	Version           int64          `json:"version"` // raised each time the entry is prepared again
	Job               *Job           `json:"job,omitempty"`
	CV                *OutboxCV      `json:"cv,omitempty"`
	SentCV            *SentCV        `json:"sent_cv,omitempty"` // of a sent entry only
	// Corrections are the latest wordings proposed for its letter and answers, the open ones first.
	Corrections []OutboxCorrection `json:"corrections,omitempty"`
	// Review is set when one entry is read by itself.
	Review *OutboxReview `json:"review,omitempty"`
	// FactsAsOf is Profile.FactsAsOf of the profile an entry being stored was written from.
	FactsAsOf *time.Time `json:"-"`
	// Why a failed entry is not to be finished by hand either, and, on an open
	// one read by itself, why it is not to be approved.
	EarlierApplication string `json:"earlier_application,omitempty"`
	// CorrectionsKnown and CorrectionsDropped are, of an entry being stored, the
	// ids of the accepted corrections it was prepared with and of those it left out.
	CorrectionsKnown   []string `json:"-"`
	CorrectionsDropped []string `json:"-"`
}

// OutboxReview is what stands between an entry and its approval now, beyond
// its blockers and the closing of its posting, which the entry itself says.
type OutboxReview struct {
	ApplicationStatus string   `json:"application_status"` // what the user recorded of the application, "" without one
	Rejected          bool     `json:"rejected"`           // the user's rules refuse the job, so nothing but removing it is left
	Refusals          []string `json:"refusals"`           // every other reason an approval would be refused
	OwnAnswers        []string `json:"own_answers"`        // fields that take the user's saved answer, and no proposed wording
	// Drafts says of each field with a drafted answer how the stored draft
	// stands: waiting or approved with the wording carried, or changed since.
	Drafts map[string]OutboxDraft `json:"drafts"`
	// MayHaveArrived is set on a failed entry nobody confirmed or refused.
	MayHaveArrived bool `json:"may_have_arrived"`
}

// OutboxDraft is the stored draft an answer carries. UpdatedAt names it as it
// is now, for approving exactly that.
type OutboxDraft struct {
	State     string    `json:"state"`
	UpdatedAt time.Time `json:"updated_at"`
}

// States of a drafted answer in OutboxReview.
const (
	DraftWaiting  = "waiting"
	DraftApproved = "approved"
	DraftChanged  = "changed"
)

// Targets and states of an OutboxCorrection.
const (
	CorrectionLetter   = "cover_letter"
	CorrectionAnswer   = "answer"
	CorrectionPending  = "pending"
	CorrectionAccepted = "accepted"
	CorrectionDeclined = "declined"
)

// OutboxCorrection is wording proposed for the cover letter or one answer of
// an application, with the wording it was proposed against and what it rests
// on. It is part of the application only once the user accepts it.
type OutboxCorrection struct {
	ID         string    `json:"id"`
	Target     string    `json:"target"`
	Field      string    `json:"field,omitempty"`
	Label      string    `json:"label,omitempty"`
	Before     string    `json:"before"`
	Text       string    `json:"text"`
	Selections []string  `json:"selections,omitempty"`
	Basis      string    `json:"basis"`
	ProposedBy string    `json:"proposed_by"` // agent or user
	Status     string    `json:"status"`      // pending, accepted, declined or replaced
	Version    int64     `json:"version"`     // of the entry it was proposed for
	CreatedAt  time.Time `json:"created_at"`
	// AcceptedAt stays when an accepted wording is later replaced or taken back,
	// which DecidedAt is then the time of.
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
	DecidedAt  *time.Time `json:"decided_at,omitempty"`
}

// OtherListing is another job of the user's for the same posting.
type OtherListing struct {
	ID         string `json:"id"`
	Slug       string `json:"slug,omitempty"`
	Title      string `json:"title"`
	Company    string `json:"company"`
	SourceName string `json:"source_name,omitempty"`
}

// SentCV is the CV file an application was sent with; its fields are empty when
// the employer's form took none. It stays as it was when
// the CV is deleted.
type SentCV struct {
	DocumentID  string `json:"document_id"`
	Filename    string `json:"filename"`
	Fingerprint string `json:"fingerprint"` // SHA-256 of the file
}

// OutboxCV is the CV an outbox entry carries, read as it is now rather than as
// it was when the entry was composed, so an approval given since shows. It is
// absent when the CV was deleted. Alignment and Missing come from a tailored
// CV's parse (parsed.tailored); Alignment is nil for a CV that was not tailored.
type OutboxCV struct {
	ID          string   `json:"id"`
	Label       string   `json:"label,omitempty"`
	Filename    string   `json:"filename"`
	Kind        string   `json:"kind"`
	RoleFamily  string   `json:"role_family,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"` // SHA-256 of the file: a CV's file never changes
	Approved    bool     `json:"approved"`
	Alignment   *float64 `json:"alignment,omitempty"`
	Missing     []string `json:"missing,omitempty"`
}

// Invite is a single-use sign-up code an admin created. The code itself is
// returned once at creation; CodePrefix tells two invites apart.
type Invite struct {
	ID         string     `json:"id"`
	Note       string     `json:"note"`
	CodePrefix string     `json:"code_prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	UsedAt     *time.Time `json:"used_at,omitempty"`
}

// AgentToken is a long-lived credential for an agent host or script. The
// token itself is returned once at creation and never again; everything here
// is safe to list.
type AgentToken struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	Scopes      []string   `json:"scopes"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// Notification is one thing that waits, or waited, for the user. Kind names
// what it is (answer, cv, outbox, and kinds added later) and SubjectID the
// thing in its own table; Detail holds what a reader needs to show it,
// including href, the web page where it is resolved.
type Notification struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	SubjectID  string         `json:"subject_id"`
	Title      string         `json:"title"`
	Detail     map[string]any `json:"detail"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	ResolvedAt *time.Time     `json:"resolved_at,omitempty"`
}

// NotificationFeed is a page of notifications and how many are open in all.
// Next, when set, is the after value for the following page.
type NotificationFeed struct {
	Open  int            `json:"open"`
	Items []Notification `json:"items"`
	Next  string         `json:"next,omitempty"`
}
