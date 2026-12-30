package jobpilot

import "time"

// Wire types mirror the JSON the REST API returns. Unknown fields are ignored
// on decode, so additive API changes never break the tools. Summary types are
// what list tools return: they drop the job description so a page of matches
// stays small in the host model's context; get_job carries the full text.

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
	// OutcomeUnclear: the evidence does not settle the latest outcome.
	OutcomeUnclear bool `json:"outcome_unclear,omitempty"`
}

type HistoryCV struct {
	DocumentID  string `json:"document_id"`
	Filename    string `json:"filename"`
	VersionAt   string `json:"version_at"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// State: available, withdrawn, changed, deleted or unverified. Only the
	// user can use an earlier CV again, in the web app's outbox.
	State      string   `json:"state,omitempty"`
	RoleFamily string   `json:"role_family,omitempty"`
	Newer      *NewerCV `json:"newer,omitempty"`
}

type NewerCV struct {
	DocumentID string    `json:"document_id"`
	Filename   string    `json:"filename"`
	RoleFamily string    `json:"role_family,omitempty"`
	Approved   bool      `json:"approved"`
	CreatedAt  time.Time `json:"created_at"`
}

type Job struct {
	ApplicationHistory *ApplicationHistory `json:"application_history,omitempty"`
	// AppliedHere is set when the user's application to this job here counts as made.
	AppliedHere bool `json:"applied_here,omitempty"`

	ID              string     `json:"id"`
	Title           string     `json:"title"`
	Company         string     `json:"company"`
	CompanyDomain   string     `json:"company_domain,omitempty"`
	Location        string     `json:"location"`
	RemoteType      string     `json:"remote_type"`
	SalaryMin       float64    `json:"salary_min"`
	SalaryMax       float64    `json:"salary_max"`
	Currency        string     `json:"currency"`
	EmploymentType  string     `json:"employment_type"`
	Industry        string     `json:"industry"`
	Description     string     `json:"description"`
	ApplyURL        string     `json:"apply_url"`
	EmployerURL     string     `json:"employer_url,omitempty"`
	PostedAt        *time.Time `json:"posted_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	DiscoveredAt    *time.Time `json:"discovered_at,omitempty"`
	SourceName      string     `json:"source_name,omitempty"`
	SourceProvider  string     `json:"source_provider,omitempty"`
	ClosedAt        *time.Time `json:"closed_at,omitempty"`
	ClosedReason    string     `json:"closed_reason,omitempty"`
	ClosedByListing bool       `json:"closed_by_listing,omitempty"`
	// LastCheckedAt is the latest attempt to check the link, VerifiedAt the last
	// that got an answer; CheckProblem says why the latest got none.
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	CheckProblem  string     `json:"check_problem,omitempty"`
}

// JobReport is the wire shape of POST /api/jobs/{id}/report: whether the
// posting closed for everyone, or is hidden from this user until its link or
// a second person confirms it.
type JobReport struct {
	Closed       bool   `json:"closed"`
	Reason       string `json:"reason,omitempty"`
	HiddenForYou bool   `json:"hidden_for_you"`
	Message      string `json:"message"`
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
}

func (e *Evaluation) normalize() {
	e.RejectionReasons = nonNil(e.RejectionReasons)
	e.Warnings = nonNil(e.Warnings)
	e.Reasons = nonNil(e.Reasons)
	e.MatchedSkills = nonNil(e.MatchedSkills)
	e.MissingSkills = nonNil(e.MissingSkills)
	e.RedFlags = nonNil(e.RedFlags)
	if e.Breakdown == nil {
		e.Breakdown = map[string]int{}
	}
}

type JobWithMatch struct {
	Job          Job         `json:"job"`
	Match        Evaluation  `json:"match"`
	MatchID      string      `json:"match_id,omitempty"`
	Extraction   *Extraction `json:"extraction,omitempty"`
	EmployerText string      `json:"employer_text,omitempty"`
	// EarlierClosures are the times the posting had closed and opened again.
	EarlierClosures []JobClosure `json:"earlier_closures,omitempty"`
}

type JobClosure struct {
	ClosedAt   time.Time `json:"closed_at"`
	Reason     string    `json:"reason"`
	ReopenedAt time.Time `json:"reopened_at"`
}

// Extraction is the model's reading of the posting that the score used. Every
// quote, skill and value in it comes from the employer's text.
type Extraction struct {
	Required    []ExtractedSkills     `json:"required"`
	NiceToHave  []ExtractedSkills     `json:"nice_to_have"`
	Stack       []ExtractedSkills     `json:"stack"`
	Seniority   ExtractedSeniority    `json:"seniority"`
	MinYears    *int                  `json:"min_years"`
	Constraints []ExtractedConstraint `json:"constraints"`
}

// ExtractedSkills is one entry: any one of Skills meets it.
type ExtractedSkills struct {
	Skills []string `json:"skills"`
	Quote  string   `json:"quote"`
}

type ExtractedSeniority struct {
	Level string  `json:"level"`
	Quote *string `json:"quote"`
}

type ExtractedConstraint struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Hard  bool   `json:"hard"`
	Quote string `json:"quote"`
}

func (x *Extraction) normalize() {
	if x == nil {
		return
	}
	for _, list := range []*[]ExtractedSkills{&x.Required, &x.NiceToHave, &x.Stack} {
		if *list == nil {
			*list = []ExtractedSkills{}
		}
		for i := range *list {
			(*list)[i].Skills = nonNil((*list)[i].Skills)
		}
	}
	if x.Constraints == nil {
		x.Constraints = []ExtractedConstraint{}
	}
}

type JobSummary struct {
	ApplicationHistory *ApplicationHistory `json:"application_history,omitempty"`
	AppliedHere        bool                `json:"applied_here,omitempty"`

	ID             string     `json:"id"`
	Title          string     `json:"title"`
	Company        string     `json:"company"`
	Location       string     `json:"location"`
	RemoteType     string     `json:"remote_type"`
	SalaryMin      float64    `json:"salary_min"`
	SalaryMax      float64    `json:"salary_max"`
	Currency       string     `json:"currency"`
	EmploymentType string     `json:"employment_type"`
	Industry       string     `json:"industry"`
	ApplyURL       string     `json:"apply_url"`
	EmployerURL    string     `json:"employer_url,omitempty"`
	PostedAt       *time.Time `json:"posted_at,omitempty"`
	Source         string     `json:"source,omitempty"`
	// Closed postings can no longer be applied to.
	Closed          bool   `json:"closed,omitempty"`
	ClosedReason    string `json:"closed_reason,omitempty"`
	ClosedByListing bool   `json:"closed_by_listing,omitempty"`
	// LastCheckedAt is the latest attempt to check the link, VerifiedAt the last
	// that got an answer; CheckProblem says why the latest got none.
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	CheckProblem  string     `json:"check_problem,omitempty"`
}

func summarizeJob(j Job) JobSummary {
	source := j.SourceName
	switch {
	case source != "" && j.SourceProvider != "":
		source += " (" + j.SourceProvider + ")"
	case source == "":
		source = j.SourceProvider
	}
	return JobSummary{ApplicationHistory: j.ApplicationHistory, AppliedHere: j.AppliedHere, ID: j.ID, Title: j.Title, Company: j.Company, Location: j.Location, RemoteType: j.RemoteType, SalaryMin: j.SalaryMin, SalaryMax: j.SalaryMax, Currency: j.Currency, EmploymentType: j.EmploymentType, Industry: j.Industry, ApplyURL: j.ApplyURL, EmployerURL: j.EmployerURL, PostedAt: j.PostedAt, Source: source, Closed: j.ClosedAt != nil, ClosedReason: j.ClosedReason, ClosedByListing: j.ClosedByListing, LastCheckedAt: j.LastCheckedAt, VerifiedAt: j.VerifiedAt, CheckProblem: j.CheckProblem}
}

type MatchSummary struct {
	Job              JobSummary `json:"job"`
	Score            int        `json:"score"`
	Rejected         bool       `json:"rejected"`
	RejectionReasons []string   `json:"rejection_reasons"`
	Warnings         []string   `json:"warnings"`
	MatchedSkills    []string   `json:"matched_skills"`
	MissingSkills    []string   `json:"missing_skills"`
}

// summarizeMatch builds the list view. Rejected jobs lose their apply URL,
// matching the web UI, which withholds the apply action for them.
func summarizeMatch(x JobWithMatch) MatchSummary {
	x.Match.normalize()
	job := summarizeJob(x.Job)
	if x.Match.Rejected {
		job.ApplyURL = ""
	}
	return MatchSummary{Job: job, Score: x.Match.Score, Rejected: x.Match.Rejected, RejectionReasons: x.Match.RejectionReasons, Warnings: x.Match.Warnings, MatchedSkills: x.Match.MatchedSkills, MissingSkills: x.Match.MissingSkills}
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

type ApplicationSummary struct {
	ID        string      `json:"id"`
	JobID     string      `json:"job_id"`
	Status    string      `json:"status"`
	Notes     string      `json:"notes"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
	Job       *JobSummary `json:"job,omitempty"`
}

func summarizeApplication(a Application) ApplicationSummary {
	out := ApplicationSummary{ID: a.ID, JobID: a.JobID, Status: a.Status, Notes: a.Notes, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt}
	if a.Job != nil {
		job := summarizeJob(*a.Job)
		out.Job = &job
	}
	return out
}

type Documents struct {
	RecruiterMessage string            `json:"recruiter_message"`
	CoverLetter      string            `json:"cover_letter"`
	CandidateSummary string            `json:"candidate_summary"`
	Answers          map[string]string `json:"answers"`
}

func (d *Documents) normalize() {
	if d.Answers == nil {
		d.Answers = map[string]string{}
	}
}

// ApplicationDetail is the wire shape of GET /api/applications/{id}.
type ApplicationDetail struct {
	Application  Application `json:"application"`
	Documents    Documents   `json:"documents"`
	Blocked      bool        `json:"blocked"`
	BlockReasons []string    `json:"block_reasons"`
}

type ApplicationView struct {
	Application  ApplicationSummary `json:"application"`
	Documents    Documents          `json:"documents"`
	Blocked      bool               `json:"blocked"`
	BlockReasons []string           `json:"block_reasons"`
	// Timeline is absent when the API is too old to have one.
	*Timeline
}

// Timeline is the wire shape of GET /api/applications/{id}/timeline.
type Timeline struct {
	Events []TimelineEvent `json:"timeline"`
	Total  int             `json:"timeline_total"`
}

type TimelineCV struct {
	DocumentID  string `json:"document_id"`
	Fingerprint string `json:"fingerprint"`
}

type TimelineEvent struct {
	ID           string      `json:"id"`
	Kind         string      `json:"kind"`
	OccurredAt   string      `json:"occurred_at"`
	RecordedAt   string      `json:"recorded_at"`
	Actor        string      `json:"actor"`
	Certainty    string      `json:"certainty"`
	Summary      string      `json:"summary"`
	Detail       string      `json:"detail,omitempty"`
	CorrectionID string      `json:"correction_id,omitempty"`
	CV           *TimelineCV `json:"cv,omitempty"`
	EvidenceKind string      `json:"evidence_kind,omitempty"`
}

// Dashboard is the wire shape of GET /api/dashboard.
type Dashboard struct {
	ProfileCompleteness   int            `json:"profile_completeness"`
	JobsImported          int            `json:"jobs_imported"`
	JobsRejectedBlacklist int            `json:"jobs_rejected_blacklist"`
	JobsRejectedFilters   int            `json:"jobs_rejected_filters"`
	GoodMatches           int            `json:"good_matches"`
	ApplicationsDrafted   int            `json:"applications_drafted"`
	ApplicationsApplied   int            `json:"applications_applied"`
	TopJobs               []JobWithMatch `json:"top_jobs"`
	NextActions           []string       `json:"next_actions"`
}

type DashboardView struct {
	ProfileCompleteness   int            `json:"profile_completeness"`
	JobsImported          int            `json:"jobs_imported"`
	JobsRejectedBlacklist int            `json:"jobs_rejected_blacklist"`
	JobsRejectedFilters   int            `json:"jobs_rejected_filters"`
	GoodMatches           int            `json:"good_matches"`
	ApplicationsDrafted   int            `json:"applications_drafted"`
	ApplicationsApplied   int            `json:"applications_applied"`
	TopJobs               []MatchSummary `json:"top_jobs"`
	NextActions           []string       `json:"next_actions"`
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
	Skills      []string `json:"skills,omitempty"`
}

type Profile struct {
	Name                string           `json:"name"`
	GivenName           string           `json:"given_name"`
	FamilyName          string           `json:"family_name"`
	Email               string           `json:"email"`
	Phone               string           `json:"phone"`
	Location            string           `json:"location"`
	LinkedIn            string           `json:"linkedin"`
	GitHub              string           `json:"github"`
	Portfolio           string           `json:"portfolio"`
	CurrentTitle        string           `json:"current_title"`
	DesiredTitles       []string         `json:"desired_titles,omitempty"`
	Seniorities         []string         `json:"seniorities,omitempty"`
	YearsExperience     float64          `json:"years_experience"`
	Certifications      []string         `json:"certifications,omitempty"`
	Languages           []string         `json:"languages,omitempty"`
	SalaryExpectation   float64          `json:"salary_expectation"`
	RateExpectation     float64          `json:"rate_expectation"`
	Currency            string           `json:"currency"`
	WorkPreference      []string         `json:"work_preference,omitempty"`
	PreferredCountries  []string         `json:"preferred_countries,omitempty"`
	PreferredTimezones  []string         `json:"preferred_timezones,omitempty"`
	WorkAuthorization   string           `json:"work_authorization"`
	NoticePeriod        string           `json:"notice_period"`
	IndustryPreferences []string         `json:"industry_preferences,omitempty"`
	Summary             string           `json:"summary"`
	Experiences         []WorkExperience `json:"experiences,omitempty"`
	Skills              []Skill          `json:"skills,omitempty"`
	Projects            []Project        `json:"projects,omitempty"`
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// FilterPreset mirrors the API's filter shape. Positive lists are OR rules
// and the excluded lists are NOT rules; only the active preset is applied.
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

	// Version is the stored preset's version (API contract 23); sent back,
	// it makes the API refuse the save if the preset changed in between.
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

	// Version (API contract 38): see FilterPreset.
	Version int64 `json:"version,omitempty"`
}

// ImportedJob is what import_job returns: the catalog job as a summary plus
// the user's evaluation of it. The description is omitted because the caller
// just supplied it.
type ImportedJob struct {
	Job     JobSummary `json:"job"`
	Match   Evaluation `json:"match"`
	MatchID string     `json:"match_id,omitempty"`
}

type SourceValidation struct {
	Count       int    `json:"count"`
	SampleTitle string `json:"sample_title"`
}

type FilterList struct {
	Filters []FilterPreset `json:"filters"`
}

type SourceList struct {
	Sources []DiscoverySource `json:"sources"`
}

type BlacklistEntry struct {
	ID             string    `json:"id,omitempty"`
	CompanyName    string    `json:"company_name"`
	CompanyDomain  string    `json:"company_domain,omitempty"`
	NormalizedName string    `json:"normalized_name,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
}

type Blacklist struct {
	Entries []BlacklistEntry `json:"entries"`
}

type DiscoverySettings struct {
	Enabled         bool       `json:"enabled"`
	IntervalMinutes int        `json:"interval_minutes"`
	AutoPrepare     bool       `json:"auto_prepare"`
	MinScore        int        `json:"min_score"`
	MaxJobsPerRun   int        `json:"max_jobs_per_run"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	NextRunAt       *time.Time `json:"next_run_at,omitempty"`

	// Version (API contract 38): see FilterPreset.
	Version int64 `json:"version,omitempty"`
}

type CatalogSummary struct {
	LastJobAt   *time.Time `json:"last_job_at"`
	JobsLast24h int        `json:"jobs_last_24h"`
	JobsLast7d  int        `json:"jobs_last_7d"`
	OpenJobs    int        `json:"open_jobs"`
	OpenMatches int        `json:"open_matches"`
}

type FindJobsResult struct {
	Scored  int            `json:"scored"`
	Summary CatalogSummary `json:"summary"`
}

// JobInput is the manual-import request body. The API decodes it with unknown
// fields disallowed, so this must carry exactly the fields it accepts.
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
	ApplyURL       string     `json:"apply_url"`
	PostedAt       *time.Time `json:"posted_at,omitempty"`
}
