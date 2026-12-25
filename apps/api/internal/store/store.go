package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/company"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/slug"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type Store struct{ DB *pgxpool.Pool }

var ErrDuplicateJob = errors.New("discovered job already exists")
var ErrApplicationBlocked = errors.New("application actions are blocked for this rejected job")
var ErrDuplicateDiscoverySource = errors.New("a discovery source with the same provider, identifier, and query already exists")

// These refuse an edit that names an older version than the stored one, so
// two edits that started from the same values cannot silently undo each other.
var (
	ErrDiscoverySettingsChanged = errors.New("The discovery settings were changed since they were opened; your changes were not saved. Check the current settings and save again.")
	ErrDiscoverySourceChanged   = errors.New("This source was changed since it was opened; your changes were not saved. Open it again to see the change.")
)

func New(db *pgxpool.Pool) *Store { return &Store{DB: db} }

const userColumns = `id,email,created_at,email_verified_at IS NOT NULL`

// User reads one account.
func (s *Store) User(ctx context.Context, id string) (models.User, error) {
	var u models.User
	err := s.DB.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id=$1`, id).Scan(&u.ID, &u.Email, &u.CreatedAt, &u.EmailVerified)
	return u, err
}

func (s *Store) CreateUser(ctx context.Context, email, hash string) (models.User, error) {
	var u models.User
	err := s.DB.QueryRow(ctx, `INSERT INTO users(email,password_hash) VALUES(lower($1),$2) RETURNING `+userColumns, email, hash).Scan(&u.ID, &u.Email, &u.CreatedAt, &u.EmailVerified)
	if isUniqueViolation(err) {
		err = ErrEmailTaken
	}
	return u, err
}

// Credentials reads an account by email with its password hash and its
// session generation, together, so a session signed after checking the
// password belongs to the generation that password was set in.
func (s *Store) Credentials(ctx context.Context, email string) (models.User, string, int64, error) {
	var u models.User
	var hash string
	var generation int64
	err := s.DB.QueryRow(ctx, `SELECT `+userColumns+`,password_hash,session_generation FROM users WHERE email=lower($1)`, email).Scan(&u.ID, &u.Email, &u.CreatedAt, &u.EmailVerified, &hash, &generation)
	return u, hash, generation, err
}

// SessionGeneration implements auth.TokenVerifier.
func (s *Store) SessionGeneration(ctx context.Context, userID string) (int64, error) {
	var generation int64
	err := s.DB.QueryRow(ctx, `SELECT session_generation FROM users WHERE id=$1`, userID).Scan(&generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, auth.ErrSessionEnded
	}
	return generation, err
}

func (s *profileStore) Profile(ctx context.Context, userID string) (models.Profile, error) {
	var p models.Profile
	err := s.DB.QueryRow(ctx, `SELECT name,given_name,family_name,email,phone,location,linkedin,github,portfolio,current_title,desired_titles,seniority,seniorities,years_experience,certifications,languages,salary_expectation,rate_expectation,currency,work_preference,preferred_countries,preferred_timezones,work_authorization,notice_period,industry_preferences,summary,facts_corrected_at FROM user_profiles WHERE user_id=$1`, userID).Scan(&p.Name, &p.GivenName, &p.FamilyName, &p.Email, &p.Phone, &p.Location, &p.LinkedIn, &p.GitHub, &p.Portfolio, &p.CurrentTitle, &p.DesiredTitles, &p.Seniority, &p.Seniorities, &p.YearsExperience, &p.Certifications, &p.Languages, &p.SalaryExpectation, &p.RateExpectation, &p.Currency, &p.WorkPreference, &p.PreferredCountries, &p.PreferredTimezones, &p.WorkAuthorization, &p.NoticePeriod, &p.IndustryPreferences, &p.Summary, &p.FactsAsOf)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, userID).Scan(&p.Email)
		if err != nil {
			return p, err
		}
	} else if err != nil {
		return p, err
	}
	emptyProfileLists(&p)
	if len(p.Seniorities) == 0 && p.Seniority != "" {
		p.Seniorities = []string{p.Seniority}
	}
	if p.Experiences, err = s.Experiences(ctx, userID); err != nil {
		return p, err
	}
	if p.Skills, err = s.Skills(ctx, userID); err != nil {
		return p, err
	}
	if p.Projects, err = s.Projects(ctx, userID); err != nil {
		return p, err
	}
	return p, nil
}

// emptyProfileLists makes every unset list [] rather than nil. The columns are
// NOT NULL, and a profile with no row yet would reach clients as null lists.
func emptyProfileLists(p *models.Profile) {
	for _, list := range []*[]string{&p.DesiredTitles, &p.Seniorities, &p.Certifications, &p.Languages,
		&p.WorkPreference, &p.PreferredCountries, &p.PreferredTimezones, &p.IndustryPreferences} {
		if *list == nil {
			*list = []string{}
		}
	}
}

func (s *profileStore) SaveProfile(ctx context.Context, u string, p models.Profile) error {
	emptyProfileLists(&p)
	_, err := s.DB.Exec(ctx, `INSERT INTO user_profiles(user_id,name,given_name,family_name,email,phone,location,linkedin,github,portfolio,current_title,desired_titles,seniority,seniorities,years_experience,certifications,languages,salary_expectation,rate_expectation,currency,work_preference,preferred_countries,preferred_timezones,work_authorization,notice_period,industry_preferences,summary) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27) ON CONFLICT(user_id) DO UPDATE SET name=EXCLUDED.name,given_name=EXCLUDED.given_name,family_name=EXCLUDED.family_name,email=EXCLUDED.email,phone=EXCLUDED.phone,location=EXCLUDED.location,linkedin=EXCLUDED.linkedin,github=EXCLUDED.github,portfolio=EXCLUDED.portfolio,current_title=EXCLUDED.current_title,desired_titles=EXCLUDED.desired_titles,seniority=EXCLUDED.seniority,seniorities=EXCLUDED.seniorities,years_experience=EXCLUDED.years_experience,certifications=EXCLUDED.certifications,languages=EXCLUDED.languages,salary_expectation=EXCLUDED.salary_expectation,rate_expectation=EXCLUDED.rate_expectation,currency=EXCLUDED.currency,work_preference=EXCLUDED.work_preference,preferred_countries=EXCLUDED.preferred_countries,preferred_timezones=EXCLUDED.preferred_timezones,work_authorization=EXCLUDED.work_authorization,notice_period=EXCLUDED.notice_period,industry_preferences=EXCLUDED.industry_preferences,summary=EXCLUDED.summary,updated_at=now()`, u, p.Name, p.GivenName, p.FamilyName, p.Email, p.Phone, p.Location, p.LinkedIn, p.GitHub, p.Portfolio, p.CurrentTitle, p.DesiredTitles, p.Seniority, p.Seniorities, p.YearsExperience, p.Certifications, p.Languages, p.SalaryExpectation, p.RateExpectation, p.Currency, p.WorkPreference, p.PreferredCountries, p.PreferredTimezones, p.WorkAuthorization, p.NoticePeriod, p.IndustryPreferences, p.Summary)
	return err
}

func (s *profileStore) Experiences(ctx context.Context, u string) ([]models.WorkExperience, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,company,company_domain,title,start_date,end_date,current,description FROM work_experiences WHERE user_id=$1 ORDER BY current DESC,start_date DESC`, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.WorkExperience{}
	for rows.Next() {
		var x models.WorkExperience
		if err = rows.Scan(&x.ID, &x.Company, &x.CompanyDomain, &x.Title, &x.StartDate, &x.EndDate, &x.Current, &x.Description); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *profileStore) AddExperience(ctx context.Context, u string, x models.WorkExperience) (models.WorkExperience, error) {
	err := s.DB.QueryRow(ctx, `INSERT INTO work_experiences(user_id,company,company_domain,title,start_date,end_date,current,description) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, u, x.Company, x.CompanyDomain, x.Title, x.StartDate, x.EndDate, x.Current, x.Description).Scan(&x.ID)
	return x, err
}

func (s *profileStore) Skills(ctx context.Context, u string) ([]models.Skill, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,name,level,years FROM skills WHERE user_id=$1 ORDER BY lower(name)`, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.Skill{}
	for rows.Next() {
		var x models.Skill
		if err = rows.Scan(&x.ID, &x.Name, &x.Level, &x.Years); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// MatchTexts returns the title and description of the user's best matches,
// accepted ones first, as two texts each, for counting which technologies
// postings ask for: apart, no phrase is read across them.
func (s *Store) MatchTexts(ctx context.Context, u string, limit int) ([][]string, error) {
	// Text sampling uses the stored score; history does not change the posting text.
	rows, err := s.DB.Query(ctx, `SELECT j.title, COALESCE(j.description,'') FROM job_matches m JOIN jobs j ON j.id=m.job_id WHERE m.user_id=$1 ORDER BY m.rejected ASC,m.score DESC,j.created_at DESC LIMIT $2`, u, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]string, error) {
		var title, description string
		err := row.Scan(&title, &description)
		return []string{title, description}, err
	})
}
func (s *profileStore) AddSkill(ctx context.Context, u string, x models.Skill) (models.Skill, error) {
	err := s.DB.QueryRow(ctx, `INSERT INTO skills(user_id,name,level,years) VALUES($1,$2,$3,$4) ON CONFLICT(user_id,name) DO UPDATE SET level=EXCLUDED.level,years=EXCLUDED.years RETURNING id`, u, x.Name, x.Level, x.Years).Scan(&x.ID)
	return x, err
}

func (s *profileStore) Projects(ctx context.Context, u string) ([]models.Project, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,name,description,url,skills FROM projects WHERE user_id=$1 ORDER BY name`, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.Project{}
	for rows.Next() {
		var x models.Project
		if err = rows.Scan(&x.ID, &x.Name, &x.Description, &x.URL, &x.Skills); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *profileStore) AddProject(ctx context.Context, u string, x models.Project) (models.Project, error) {
	err := s.DB.QueryRow(ctx, `INSERT INTO projects(user_id,name,description,url,skills) VALUES($1,$2,$3,$4,$5) RETURNING id`, u, x.Name, x.Description, x.URL, x.Skills).Scan(&x.ID)
	return x, err
}

func (s *profileStore) Blacklist(ctx context.Context, u string) ([]models.BlacklistEntry, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,company_name,company_domain,normalized_name,reason,created_at FROM company_blacklist WHERE user_id=$1 ORDER BY company_name`, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.BlacklistEntry{}
	for rows.Next() {
		var x models.BlacklistEntry
		if err = rows.Scan(&x.ID, &x.CompanyName, &x.CompanyDomain, &x.NormalizedName, &x.Reason, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *profileStore) AddBlacklist(ctx context.Context, u string, x models.BlacklistEntry) (models.BlacklistEntry, error) {
	x.NormalizedName = company.Normalize(x.CompanyName)
	err := s.DB.QueryRow(ctx, `INSERT INTO company_blacklist(user_id,company_name,company_domain,normalized_name,reason) VALUES($1,$2,$3,$4,$5) ON CONFLICT(user_id,normalized_name,company_domain) DO UPDATE SET company_name=EXCLUDED.company_name,reason=EXCLUDED.reason RETURNING id,created_at`, u, x.CompanyName, company.NormalizeDomain(x.CompanyDomain), x.NormalizedName, x.Reason).Scan(&x.ID, &x.CreatedAt)
	return x, err
}

func (s *Store) Filters(ctx context.Context, u string) ([]models.FilterPreset, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,name,active,included_titles,excluded_title_words,locations,remote_types,min_salary,currency,employment_types,excluded_industries,required_skills,included_technologies,excluded_technologies,max_age_days,reject_eligibility_requirements,reject_unlisted_languages,history_mode,history_lookback,COALESCE(to_char(history_cutoff_date,'YYYY-MM-DD'),''),version FROM filter_presets WHERE user_id=$1 ORDER BY created_at DESC`, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.FilterPreset{}
	for rows.Next() {
		var x models.FilterPreset
		if err = rows.Scan(&x.ID, &x.Name, &x.Active, &x.IncludedTitles, &x.ExcludedTitleWords, &x.Locations, &x.RemoteTypes, &x.MinSalary, &x.Currency, &x.EmploymentTypes, &x.ExcludedIndustries, &x.RequiredSkills, &x.IncludedTechnologies, &x.ExcludedTechnologies, &x.MaxAgeDays, &x.RejectEligibilityRequirements, &x.RejectUnlistedLanguages, &x.HistoryMode, &x.HistoryLookback, &x.HistorySince, &x.Version); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *Store) ActiveFilter(ctx context.Context, u string) (*models.FilterPreset, error) {
	rows, err := s.Filters(ctx, u)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].Active {
			return &rows[i], nil
		}
	}
	return nil, nil
}

// filterLockSQL holds one account's filter-preset lock for a transaction.
const filterLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('filters:' || $1::text, 0))`

// ErrFilterChanged refuses a save that names an older version of a preset
// than the stored one, so two saves that started from the same preset cannot
// silently undo each other.
var ErrFilterChanged = errors.New("This filter was changed since it was opened; your changes were not saved. Open it again to see the change.")

// SaveFilter creates a preset when x has no id and replaces the stored one
// otherwise. With x.Version set, a stored preset changed since that version is
// left alone and ErrFilterChanged returned. Every change raises the version,
// including a preset turned off because another one became active.
func (s *Store) SaveFilter(ctx context.Context, u string, x models.FilterPreset) (models.FilterPreset, error) {
	if err := ValidateHistoryPolicy(&x); err != nil {
		return x, err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return x, err
	}
	defer tx.Rollback(ctx)
	// Every save takes the account's lock before reading anything, also on an
	// account with no presets yet: the version read below stays current until
	// the update, and saves queue instead of deadlocking on each other's rows.
	if _, err = tx.Exec(ctx, filterLockSQL, u); err != nil {
		return x, err
	}
	if x.ID != "" {
		var stored int64
		if err = tx.QueryRow(ctx, `SELECT version FROM filter_presets WHERE id=$1 AND user_id=$2`, x.ID, u).Scan(&stored); err != nil {
			return x, err
		}
		if x.Version != 0 && x.Version != stored {
			return x, ErrFilterChanged
		}
	}
	// The others are turned off before this one is written: the database
	// refuses a second active preset even for the moment in between.
	if x.Active {
		if _, err = tx.Exec(ctx, `UPDATE filter_presets SET active=false,version=version+1 WHERE user_id=$1 AND active AND id IS DISTINCT FROM NULLIF($2,'')::uuid`, u, x.ID); err != nil {
			return x, err
		}
	}
	if x.ID == "" {
		err = tx.QueryRow(ctx, `INSERT INTO filter_presets(user_id,name,active,included_titles,excluded_title_words,locations,remote_types,min_salary,currency,employment_types,excluded_industries,required_skills,included_technologies,excluded_technologies,max_age_days,reject_eligibility_requirements,reject_unlisted_languages,history_mode,history_lookback,history_cutoff_date) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,NULLIF($20,'')::date) RETURNING id,version`, u, x.Name, x.Active, x.IncludedTitles, x.ExcludedTitleWords, x.Locations, x.RemoteTypes, x.MinSalary, x.Currency, x.EmploymentTypes, x.ExcludedIndustries, x.RequiredSkills, x.IncludedTechnologies, x.ExcludedTechnologies, x.MaxAgeDays, x.RejectEligibilityRequirements, x.RejectUnlistedLanguages, x.HistoryMode, x.HistoryLookback, x.HistorySince).Scan(&x.ID, &x.Version)
	} else {
		err = tx.QueryRow(ctx, `UPDATE filter_presets SET name=$3,active=$4,included_titles=$5,excluded_title_words=$6,locations=$7,remote_types=$8,min_salary=$9,currency=$10,employment_types=$11,excluded_industries=$12,required_skills=$13,included_technologies=$14,excluded_technologies=$15,max_age_days=$16,reject_eligibility_requirements=$17,reject_unlisted_languages=$18,history_mode=$19,history_lookback=$20,history_cutoff_date=NULLIF($21,'')::date,version=version+1 WHERE id=$1 AND user_id=$2 RETURNING version`, x.ID, u, x.Name, x.Active, x.IncludedTitles, x.ExcludedTitleWords, x.Locations, x.RemoteTypes, x.MinSalary, x.Currency, x.EmploymentTypes, x.ExcludedIndustries, x.RequiredSkills, x.IncludedTechnologies, x.ExcludedTechnologies, x.MaxAgeDays, x.RejectEligibilityRequirements, x.RejectUnlistedLanguages, x.HistoryMode, x.HistoryLookback, x.HistorySince).Scan(&x.Version)
	}
	if err != nil {
		return x, err
	}
	err = tx.Commit(ctx)
	return x, err
}

func (s *Store) InsertJob(ctx context.Context, u string, in models.JobInput, e models.Evaluation, filterID string) (models.JobWithMatch, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.JobWithMatch{}, err
	}
	defer tx.Rollback(ctx)
	normalized := company.Normalize(in.Company)
	domain := company.NormalizeDomain(in.CompanyDomain)
	var companyID string
	err = tx.QueryRow(ctx, `INSERT INTO companies(name,normalized_name,domain) VALUES($1,$2,$3) ON CONFLICT(normalized_name,domain) DO UPDATE SET name=EXCLUDED.name RETURNING id`, in.Company, normalized, domain).Scan(&companyID)
	if err != nil {
		return models.JobWithMatch{}, err
	}
	var j models.Job
	j.JobInput = in
	j.CompanyNormalized = normalized
	j.CompanyDomain = domain
	err = tx.QueryRow(ctx, `INSERT INTO jobs(user_id,company_id,title,company,company_normalized,company_domain,location,remote_type,salary_min,salary_max,currency,employment_type,industry,description,apply_url,posted_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) RETURNING id,created_at`, u, companyID, in.Title, in.Company, normalized, domain, in.Location, in.RemoteType, in.SalaryMin, in.SalaryMax, in.Currency, in.EmploymentType, in.Industry, in.Description, in.ApplyURL, in.PostedAt).Scan(&j.ID, &j.CreatedAt)
	if err != nil {
		return models.JobWithMatch{}, err
	}
	if j.Slug, err = nameJob(ctx, tx, j.ID, slug.Job(in.ApplyURL, "", in.Company, in.Title)); err != nil {
		return models.JobWithMatch{}, err
	}
	rej, _ := json.Marshal(e.RejectionReasons)
	warn, _ := json.Marshal(e.Warnings)
	reasons, _ := json.Marshal(e.Reasons)
	matched, _ := json.Marshal(e.MatchedSkills)
	missing, _ := json.Marshal(e.MissingSkills)
	red, _ := json.Marshal(e.RedFlags)
	breakdown, _ := json.Marshal(e.Breakdown)
	var matchID string
	var fid any = nil
	if filterID != "" {
		fid = filterID
	}
	// Scoring writes the base match; history is applied when it is read.
	err = tx.QueryRow(ctx, `INSERT INTO job_matches(user_id,job_id,filter_id,rejected,score,rejection_reasons,warnings,reasons,matched_skills,missing_skills,red_flags,breakdown) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, u, j.ID, fid, e.Rejected, e.Score, rej, warn, reasons, matched, missing, red, breakdown).Scan(&matchID)
	if err != nil {
		return models.JobWithMatch{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return models.JobWithMatch{}, err
	}
	return s.Job(ctx, u, j.ID)
}

// CatalogJob reads a job from the shared catalog by id, without a per-user
// match. Callers that show a job alongside user-scoped data use it to label
// that data; visibility itself is still governed by the user's job_matches row.
func (s *Store) CatalogJob(ctx context.Context, id string) (models.Job, error) {
	var j models.Job
	err := s.DB.QueryRow(ctx, `SELECT id,title,company,company_normalized,company_domain,location,remote_type,salary_min,salary_max,currency,employment_type,industry,description,apply_url,posted_at,created_at,COALESCE(source_id::text,''),external_id,discovered_at,referral_partner,referral_disclosure,source_name,source_provider,slug,closed_at,closed_reason,last_checked_at,verified_at,check_problem,`+closedByListingSQL+` FROM jobs WHERE id=$1`, id).Scan(&j.ID, &j.Title, &j.Company, &j.CompanyNormalized, &j.CompanyDomain, &j.Location, &j.RemoteType, &j.SalaryMin, &j.SalaryMax, &j.Currency, &j.EmploymentType, &j.Industry, &j.Description, &j.ApplyURL, &j.PostedAt, &j.CreatedAt, &j.SourceID, &j.ExternalID, &j.DiscoveredAt, &j.ReferralPartner, &j.ReferralDisclosure, &j.SourceName, &j.SourceProvider, &j.Slug, &j.ClosedAt, &j.ClosedReason, &j.LastCheckedAt, &j.VerifiedAt, &j.CheckProblem, &j.ClosedByListing)
	return j, err
}

// closedByListingSQL tells whether only the aggregator that listed a job said it
// is gone: once the employer's page is known, that page alone closes it.
const closedByListingSQL = `(closed_at IS NOT NULL AND employer_url='' AND source_provider IN ('arbeitnow','remotive') AND closed_reason LIKE 'its link now returns %')`

// catalogJobColumns and scanCatalogJob read a catalog job the same way
// wherever one is looked up.
const catalogJobColumns = `id,title,company,company_normalized,company_domain,location,remote_type,salary_min,salary_max,currency,employment_type,industry,description,apply_url,posted_at,created_at,COALESCE(source_id::text,''),external_id,discovered_at,referral_partner,referral_disclosure,source_name,source_provider,slug,closed_at,closed_reason,last_checked_at,verified_at,check_problem,` + closedByListingSQL + ``

func scanCatalogJob(row scanner) (models.Job, error) {
	var j models.Job
	err := row.Scan(&j.ID, &j.Title, &j.Company, &j.CompanyNormalized, &j.CompanyDomain, &j.Location, &j.RemoteType, &j.SalaryMin, &j.SalaryMax, &j.Currency, &j.EmploymentType, &j.Industry, &j.Description, &j.ApplyURL, &j.PostedAt, &j.CreatedAt, &j.SourceID, &j.ExternalID, &j.DiscoveredAt, &j.ReferralPartner, &j.ReferralDisclosure, &j.SourceName, &j.SourceProvider, &j.Slug, &j.ClosedAt, &j.ClosedReason, &j.LastCheckedAt, &j.VerifiedAt, &j.CheckProblem, &j.ClosedByListing)
	return j, err
}

// CatalogJobByFingerprint finds the job a posting's fingerprint belongs to:
// the job stored with it, or the job it was recognised as a repost of.
func (s *Store) CatalogJobByFingerprint(ctx context.Context, fingerprint string) (models.Job, error) {
	return scanCatalogJob(s.DB.QueryRow(ctx, `SELECT `+catalogJobColumns+` FROM jobs
		WHERE fingerprint=$1 OR id IN (SELECT job_id FROM job_fingerprint_aliases WHERE fingerprint=$1)
		ORDER BY fingerprint=$1 DESC LIMIT 1`, fingerprint))
}

// KnownFingerprints reports which of these fingerprints the catalog already
// holds, in one query, so a discovery run can put new postings first. A
// repost's fingerprint counts once it has been recognised.
func (s *Store) KnownFingerprints(ctx context.Context, fingerprints []string) (map[string]bool, error) {
	known := map[string]bool{}
	if len(fingerprints) == 0 {
		return known, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT fingerprint FROM jobs WHERE fingerprint = ANY($1)
		UNION SELECT fingerprint FROM job_fingerprint_aliases WHERE fingerprint = ANY($1)`, fingerprints)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var fingerprint string
		if err = rows.Scan(&fingerprint); err != nil {
			return nil, err
		}
		known[fingerprint] = true
	}
	return known, rows.Err()
}

// RepostCandidates returns the jobs one provider has stored for a company,
// newest first: the only jobs a new posting from that provider can repost.
func (s *Store) RepostCandidates(ctx context.Context, provider, companyNormalized string) ([]models.Job, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+catalogJobColumns+` FROM jobs
		WHERE company_normalized=$1 AND source_provider=$2 ORDER BY created_at DESC LIMIT 200`, companyNormalized, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Job
	for rows.Next() {
		job, scanErr := scanCatalogJob(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// RepeatGroups lists the provider and company pairs that hold more than one
// open job with the same title and location: the only places an older copy
// of a reposted opening can be.
func (s *Store) RepeatGroups(ctx context.Context) ([][2]string, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT source_provider, company_normalized FROM (
		SELECT source_provider, company_normalized FROM jobs WHERE closed_at IS NULL AND source_provider<>''
		GROUP BY source_provider, company_normalized, lower(regexp_replace(title, '\s+', ' ', 'g')), lower(regexp_replace(location, '\s+', ' ', 'g'))
		HAVING count(*) > 1) repeats`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var group [2]string
		if err = rows.Scan(&group[0], &group[1]); err != nil {
			return nil, err
		}
		out = append(out, group)
	}
	return out, rows.Err()
}

// CloseReposts closes these jobs as older copies of a reposted opening,
// except any a user has an application or outbox entry for: that work stays
// attached to an open job. It reports how many it closed.
func (s *Store) CloseReposts(ctx context.Context, ids []string, reason string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.DB.Exec(ctx, `UPDATE jobs SET closed_at=now(), closed_reason=$2
		WHERE id = ANY($1::uuid[]) AND closed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM applications a WHERE a.job_id=jobs.id)
		AND NOT EXISTS (SELECT 1 FROM application_outbox o WHERE o.job_id=jobs.id)`, ids, reason)
	return tag.RowsAffected(), err
}

// AttachRepost records fingerprint as another posting of job id. Its link,
// external id, date and text replace the stored ones together, so that no
// scoring reads one without the other, when it was posted later, and
// when the job is closed for a reason in reopen, such as its old link going
// dead: the job opens again. A posting that kept its id and only moved keeps
// the earlier date. The employer's page known for another link goes with it.
func (s *Store) AttachRepost(ctx context.Context, id, fingerprint, externalID string, in models.JobInput, reopen []string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO job_fingerprint_aliases(fingerprint, job_id) VALUES($1,$2)
		ON CONFLICT (fingerprint) DO UPDATE SET job_id=EXCLUDED.job_id`, fingerprint, id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE jobs SET apply_url=$2, external_id=$3, description=coalesce(nullif($6,''), description),
			posted_at=CASE WHEN external_id<>'' AND external_id=$3 THEN least(posted_at,$4) ELSE $4 END,
			employer_url=CASE WHEN apply_url=$2 THEN employer_url ELSE '' END,
			employer_lookup_after=CASE WHEN apply_url=$2 THEN employer_lookup_after END,
			last_checked_at=CASE WHEN apply_url=$2 THEN last_checked_at END,
			verified_at=CASE WHEN apply_url=$2 THEN verified_at END,
			check_problem=CASE WHEN apply_url=$2 THEN check_problem ELSE '' END,
			closed_at=CASE WHEN closed_reason=ANY($5) THEN NULL ELSE closed_at END,
			closed_reason=CASE WHEN closed_reason=ANY($5) THEN '' ELSE closed_reason END
		WHERE id=$1 AND (posted_at IS NULL AND $4::timestamptz IS NOT NULL OR posted_at<$4 OR external_id<>'' AND external_id=$3 OR closed_reason=ANY($5))`,
		id, in.ApplyURL, externalID, in.PostedAt, reopen, in.Description); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) CreateDiscoveredJob(ctx context.Context, createdBy, sourceID, sourceProvider, sourceName, externalID, fingerprint string, in models.JobInput) (models.Job, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.Job{}, err
	}
	defer tx.Rollback(ctx)
	normalized := company.Normalize(in.Company)
	domain := company.NormalizeDomain(in.CompanyDomain)
	var companyID string
	if err = tx.QueryRow(ctx, `INSERT INTO companies(name,normalized_name,domain) VALUES($1,$2,$3) ON CONFLICT(normalized_name,domain) DO UPDATE SET name=EXCLUDED.name RETURNING id`, in.Company, normalized, domain).Scan(&companyID); err != nil {
		return models.Job{}, err
	}
	var sid any
	if sourceID != "" {
		sid = sourceID
	}
	var j models.Job
	j.JobInput = in
	j.CompanyNormalized = normalized
	j.CompanyDomain = domain
	j.SourceID = sourceID
	j.SourceProvider = sourceProvider
	j.SourceName = sourceName
	j.ExternalID = externalID
	err = tx.QueryRow(ctx, `INSERT INTO jobs(user_id,company_id,title,company,company_normalized,company_domain,location,remote_type,salary_min,salary_max,currency,employment_type,industry,description,apply_url,posted_at,source_id,external_id,fingerprint,discovered_at,source_provider,source_name) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,CASE WHEN $17::uuid IS NULL THEN NULL ELSE now() END,$20,$21) RETURNING id,created_at,discovered_at`, createdBy, companyID, in.Title, in.Company, normalized, domain, in.Location, in.RemoteType, in.SalaryMin, in.SalaryMax, in.Currency, in.EmploymentType, in.Industry, in.Description, in.ApplyURL, in.PostedAt, sid, externalID, fingerprint, sourceProvider, sourceName).Scan(&j.ID, &j.CreatedAt, &j.DiscoveredAt)
	if err != nil {
		return j, err
	}
	if j.Slug, err = nameJob(ctx, tx, j.ID, slug.Job(in.ApplyURL, sourceProvider, in.Company, in.Title)); err != nil {
		return j, err
	}
	return j, tx.Commit(ctx)
}

// RefreshDescription stores a provider's current text for a job already in
// the catalog.
func (s *Store) RefreshDescription(ctx context.Context, id, description string) error {
	_, err := s.DB.Exec(ctx, `UPDATE jobs SET description=$2 WHERE id=$1 AND description<>$2`, id, description)
	return err
}

// EarlierClosures are the times a job had closed and opened again, the latest first.
func (s *Store) EarlierClosures(ctx context.Context, jobID string) ([]models.JobClosure, error) {
	rows, err := s.DB.Query(ctx, `SELECT closed_at,reason,reopened_at FROM job_closures WHERE job_id=$1 AND reopened_at IS NOT NULL ORDER BY closed_at DESC LIMIT 10`, jobID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.JobClosure])
}

// CorrectPostedDates stores the day a provider's postings first appeared,
// where none or a later one is stored: a later one is a refresh.
func (s *Store) CorrectPostedDates(ctx context.Context, provider string, listed []models.DiscoveredJob) error {
	var ids []string
	var dates []time.Time
	for _, posting := range listed {
		if posting.ExternalID != "" && posting.Input.PostedAt != nil {
			ids, dates = append(ids, posting.ExternalID), append(dates, *posting.Input.PostedAt)
		}
	}
	_, err := s.DB.Exec(ctx, `UPDATE jobs j SET posted_at=l.posted
		FROM (SELECT id, min(posted) AS posted FROM unnest($2::text[], $3::timestamptz[]) x(id, posted) GROUP BY id) l
		WHERE j.source_provider=$1 AND j.external_id=l.id AND (j.posted_at IS NULL OR j.posted_at>l.posted)`, provider, ids, dates)
	return err
}

// OtherListings are the user's other jobs that lead to the same posting on a
// known employer board, so that one of them is applied to and not each. As in
// the job list, not those rejected, closed or reported gone by them.
func (s *Store) OtherListings(ctx context.Context, userID, jobID string) ([]models.OtherListing, error) {
	rows, err := s.DB.Query(ctx, `SELECT j.id, j.slug, j.title, j.company, j.source_name
		FROM (SELECT job_posting_key($1, j) AS posting FROM jobs j WHERE j.id=$2) this
		JOIN effective_job_matches m ON m.user_id=$1 AND m.job_id<>$2 AND NOT m.rejected
		JOIN jobs j ON j.id=m.job_id AND j.closed_at IS NULL
		WHERE this.posting<>'' AND job_posting_key($1, j)=this.posting
			AND NOT EXISTS(SELECT 1 FROM job_reports r WHERE r.job_id=j.id AND r.user_id=$1) ORDER BY j.created_at, j.id LIMIT 10`, userID, jobID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.OtherListing])
}

// LinkToCheck is a job whose posting link is due a liveness check. The source
// and any employer URL already found decide whether the check also asks the
// aggregator where the posting applies.
type LinkToCheck struct {
	ID             string `db:"id"`
	Title          string `db:"title"`
	ApplyURL       string `db:"apply_url"`
	SourceProvider string `db:"source_provider"`
	EmployerURL    string `db:"employer_url"`
	// EmployerAsked is set while the aggregator's answer that it names no
	// employer page still counts, so it is not asked again.
	EmployerAsked bool `db:"employer_asked"`
}

const linkToCheckColumns = `j.id,j.title,j.apply_url,j.source_provider,j.employer_url,COALESCE(j.employer_lookup_after>now(),false) AS employer_asked`

// LinksPerSite is how many jobs of a batch of checks may have a link on one site.
const LinksPerSite = 10

// LinksToCheck returns open jobs that somebody still matches: first those
// posted in the last two weeks or with an application prepared and not sent,
// then the rest, each least recently checked first, and at most LinksPerSite
// with a link on one site, be it the aggregator's or the employer's. Jobs
// nobody could apply to anyway are not worth a request. Postings of the
// redirecting providers that were never asked for the employer's page are due
// at once, before all others.
func (s *Store) LinksToCheck(ctx context.Context, olderThan time.Duration, limit int, redirecting []string) ([]LinkToCheck, error) {
	// This checks all users at once; history-excluded jobs may still need their links checked.
	rows, err := s.DB.Query(ctx, `SELECT `+linkToCheckColumns+` FROM jobs j
		CROSS JOIN LATERAL (SELECT j.source_provider=ANY($2) AND j.employer_url='' AND j.employer_lookup_after IS NULL AS never_asked) lookup
		WHERE j.closed_at IS NULL AND j.apply_url<>''
		AND (j.last_checked_at IS NULL OR j.last_checked_at < now()-$1::interval OR lookup.never_asked)
		AND EXISTS(SELECT 1 FROM job_matches m WHERE m.job_id=j.id AND NOT m.rejected)
		ORDER BY lookup.never_asked DESC, (COALESCE(j.posted_at,j.created_at)>now()-interval '14 days'
			OR EXISTS(SELECT 1 FROM application_outbox o WHERE o.job_id=j.id AND o.status IN ('needs_review','ready','approved'))) DESC,
			j.last_checked_at NULLS FIRST, j.id`,
		fmt.Sprintf("%d seconds", int(olderThan.Seconds())), redirecting)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	batch, asked := []LinkToCheck{}, map[string]int{}
	for len(batch) < limit && rows.Next() {
		link, err := pgx.RowToStructByName[LinkToCheck](rows)
		if err != nil {
			return nil, err
		}
		// Where the check asks, which for some links is not the site they name.
		asks, _ := ats.AskPosting(link.ApplyURL)
		sites := []string{siteOf(asks)}
		if link.EmployerURL != "" {
			asks, _ = ats.AskPosting(link.EmployerURL)
			if employer := siteOf(asks); employer != sites[0] {
				sites = append(sites, employer)
			}
		}
		if slices.ContainsFunc(sites, func(site string) bool { return asked[site] >= LinksPerSite }) {
			continue
		}
		for _, site := range sites {
			asked[site]++
		}
		batch = append(batch, link)
	}
	rows.Close()
	return batch, rows.Err()
}

func siteOf(link string) string {
	parsed, err := url.Parse(link)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if port := parsed.Port(); port != "" && port != "80" && port != "443" {
		host += ":" + port
	}
	return host
}

// RecordLinkCheck notes that a job's link was checked and, when the check was
// definite, closes the job with the reason the user will see. A non-empty
// employerURL records where the posting applies; an empty one keeps what is
// known. It is for an answer; RecordLinkResult also takes a check without one.
func (s *Store) RecordLinkCheck(ctx context.Context, id string, closed bool, reason, employerURL string) error {
	_, err := s.DB.Exec(ctx, `UPDATE jobs SET last_checked_at=now(), verified_at=now(), check_problem='',
		closed_at=CASE WHEN $2 THEN COALESCE(closed_at,now()) ELSE closed_at END,
		closed_reason=CASE WHEN $2 AND closed_at IS NULL THEN $3 ELSE closed_reason END,
		employer_url=CASE WHEN $4<>'' THEN $4 ELSE employer_url END WHERE id=$1`, id, closed, reason, employerURL)
	return err
}

// LinkAnswer is what a check of a posting's links found. Problem says why there
// was no answer, and is empty when there was one.
type LinkAnswer struct {
	Closed          bool
	Reason, Problem string
}

// RecordLinkResult is RecordLinkCheck for the links that were checked. It
// reports false, and stores nothing, when a repost replaced them or another
// check found the employer's page meanwhile: what the aggregator alone says
// does not count against that page. It does so too when the posting closed
// before this check found that page, which then did not close it.
// askAgain, if any, is when the aggregator that named no employer page may be
// asked again.
func (s *Store) RecordLinkResult(ctx context.Context, link LinkToCheck, answer LinkAnswer, employerURL string, askAgain *time.Duration) (bool, error) {
	var seconds *float64
	if askAgain != nil {
		value := askAgain.Seconds()
		seconds = &value
	}
	tag, err := s.DB.Exec(ctx, `UPDATE jobs SET last_checked_at=now(), check_problem=$7,
		verified_at=CASE WHEN $7='' THEN now() ELSE verified_at END,
		closed_at=CASE WHEN $2 THEN COALESCE(closed_at,now()) ELSE closed_at END,
		closed_reason=CASE WHEN $2 AND closed_at IS NULL THEN $3 ELSE closed_reason END,
		employer_url=CASE WHEN $4<>'' THEN $4 ELSE employer_url END,
		employer_lookup_after=COALESCE(now()+make_interval(secs => $6::float8),employer_lookup_after)
		WHERE id=$1 AND apply_url=$5 AND employer_url=$8 AND (closed_at IS NULL OR $4='')`,
		link.ID, answer.Closed, answer.Reason, employerURL, link.ApplyURL, seconds, answer.Problem, link.EmployerURL)
	return tag.RowsAffected() > 0, err
}

// ReportsToClose is how many people must report a posting gone, when its
// link cannot confirm it, before it closes for everyone. One is not enough:
// the catalog is shared, and a mistaken report must not hide a live job.
const ReportsToClose = 2

// ReasonReported is why a job closed on reports alone is closed, in the words
// its page shows.
const ReasonReported = "two people reported it is no longer available"

// reopenReportedSQL opens those of the jobs $1 that closed for reason $2, on
// reports alone, and have fewer than $3 reports left.
const reopenReportedSQL = `UPDATE jobs SET closed_at=NULL, closed_reason='' WHERE id=ANY($1::uuid[]) AND closed_reason=$2
	AND (SELECT count(*) FROM job_reports WHERE job_id=jobs.id) < $3`

// ReportJob records that user u reports job id as no longer available, and
// returns how many people have reported it. Reporting twice counts once.
func (s *Store) ReportJob(ctx context.Context, u, id string) (int, error) {
	if _, err := s.DB.Exec(ctx, `INSERT INTO job_reports(job_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, id, u); err != nil {
		return 0, err
	}
	var reporters int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM job_reports WHERE job_id=$1`, id).Scan(&reporters)
	return reporters, err
}

// WithdrawReport takes back u's report. A job closed with reportedReason,
// on reports alone, reopens once fewer than ReportsToClose remain; a job its
// link check closed stays closed.
func (s *Store) WithdrawReport(ctx context.Context, u, id, reportedReason string) error {
	return s.onLockedJob(ctx, id, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM job_reports WHERE job_id=$1 AND user_id=$2`, id, u); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, reopenReportedSQL, []string{id}, reportedReason, ReportsToClose)
		return err
	})
}

// CloseReported closes job id on reports alone if it still has enough of them,
// and says whether the job is closed now.
func (s *Store) CloseReported(ctx context.Context, id string) (closed bool, err error) {
	err = s.onLockedJob(ctx, id, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE jobs SET closed_at=now(), closed_reason=$2 WHERE id=$1 AND closed_at IS NULL
			AND (SELECT count(*) FROM job_reports WHERE job_id=$1) >= $3`, id, ReasonReported, ReportsToClose); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1 AND closed_at IS NOT NULL)`, id).Scan(&closed)
	})
	return closed, err
}

// onLockedJob runs do with job id locked, so a count of its reports is not
// outdated by a report taken back, or an account deleted, meanwhile.
func (s *Store) onLockedJob(ctx context.Context, id string, do func(pgx.Tx) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err = tx.Exec(ctx, `SELECT 1 FROM jobs WHERE id=$1 FOR NO KEY UPDATE`, id); err != nil {
		return err
	}
	if err = do(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// HasReported reports whether user u reported job id as gone.
func (s *Store) HasReported(ctx context.Context, u, id string) (bool, error) {
	var yes bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM job_reports WHERE job_id=$1 AND user_id=$2)`, id, u).Scan(&yes)
	return yes, err
}

// CloseJob closes an open job for everyone with reason.
func (s *Store) CloseJob(ctx context.Context, id, reason string) error {
	_, err := s.DB.Exec(ctx, `UPDATE jobs SET closed_at=now(), closed_reason=$2 WHERE id=$1 AND closed_at IS NULL`, id, reason)
	return err
}

// JobLinks returns the links a check of job id reads, from the catalog row:
// a user's own view withholds the apply link of a match they cannot apply to.
func (s *Store) JobLinks(ctx context.Context, id string) (LinkToCheck, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+linkToCheckColumns+` FROM jobs j WHERE j.id=$1`, id)
	if err != nil {
		return LinkToCheck{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[LinkToCheck])
}

// CloseUnlisted closes the jobs of an employer board that the board's full
// feed no longer lists. It only applies to providers whose feed is the whole
// board; any user's source for the same board counts, since the catalog is
// shared. An empty listing closes nothing: that is more likely a glitch than
// an employer closing every role at once.
func (s *Store) CloseUnlisted(ctx context.Context, provider, identifier string, listed []string, reason string) (int64, error) {
	if len(listed) == 0 {
		return 0, nil
	}
	tag, err := s.DB.Exec(ctx, `UPDATE jobs SET closed_at=now(), closed_reason=$4
		WHERE closed_at IS NULL AND source_provider=$1 AND external_id<>'' AND NOT (external_id = ANY($3))
		AND source_id IN (SELECT id FROM discovery_sources WHERE provider=$1 AND lower(identifier)=lower($2))`,
		provider, identifier, listed, reason)
	return tag.RowsAffected(), err
}

// MarkSeen records that a feed listed the job just now. A job closed only
// because its board stopped listing it is reopened; one whose link returned
// 404 or 410 stays closed.
func (s *Store) MarkSeen(ctx context.Context, id, unlistedReason string) error {
	_, err := s.DB.Exec(ctx, `UPDATE jobs SET last_seen_at=now(),
		closed_at=CASE WHEN closed_reason=$2 THEN NULL ELSE closed_at END,
		closed_reason=CASE WHEN closed_reason=$2 THEN '' ELSE closed_reason END WHERE id=$1`, id, unlistedReason)
	return err
}

// RewriteMarkedUpDescriptions passes every stored description that still holds
// HTML tags or entities through rewrite, and reports how many changed. It
// walks the table once by id, so a text rewrite leaves marked up cannot make
// it loop.
func (s *Store) RewriteMarkedUpDescriptions(ctx context.Context, rewrite func(string) string) (int, error) {
	changed, after := 0, "00000000-0000-0000-0000-000000000000"
	for {
		rows, err := s.DB.Query(ctx, `SELECT id,description FROM jobs WHERE id>$1 AND (description ~ '<[a-zA-Z/!][^>]*>' OR description ~ '&([a-zA-Z]+|#[0-9]+);') ORDER BY id LIMIT 500`, after)
		if err != nil {
			return changed, err
		}
		batch, seen := &pgx.Batch{}, 0
		for rows.Next() {
			var id, description string
			if err = rows.Scan(&id, &description); err != nil {
				rows.Close()
				return changed, err
			}
			after, seen = id, seen+1
			if clean := rewrite(description); clean != description {
				batch.Queue(`UPDATE jobs SET description=$2 WHERE id=$1`, id, clean)
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return changed, err
		}
		if batch.Len() > 0 {
			if err = s.DB.SendBatch(ctx, batch).Close(); err != nil {
				return changed, err
			}
			changed += batch.Len()
		}
		if seen < 500 {
			return changed, nil
		}
	}
}

// nameJobSQL gives a job the first free name of: the slug, the slug with the
// start of the job's id, the slug with the whole id. The last contains the
// job's own id, so it is always free.
const nameJobSQL = `UPDATE jobs SET slug=(SELECT c FROM unnest(ARRAY[$2, $2||'-'||left($1::text,8), $2||'-'||$1::text]) WITH ORDINALITY AS t(c,n) WHERE NOT EXISTS(SELECT 1 FROM jobs WHERE slug=t.c AND id<>$1) ORDER BY n LIMIT 1) WHERE id=$1 RETURNING slug`

// nameJob names a job inside the transaction that stores it. Another
// transaction can take the same name between the check and the write; the
// savepoint lets this one fall back to the id-bearing name instead of failing
// the whole insert.
func nameJob(ctx context.Context, tx pgx.Tx, id, candidate string) (string, error) {
	savepoint, err := tx.Begin(ctx)
	if err != nil {
		return "", err
	}
	var name string
	if err = savepoint.QueryRow(ctx, nameJobSQL, id, candidate).Scan(&name); err == nil {
		return name, savepoint.Commit(ctx)
	}
	_ = savepoint.Rollback(ctx)
	if !isUniqueViolation(err) {
		return "", err
	}
	name = candidate + "-" + id
	_, err = tx.Exec(ctx, `UPDATE jobs SET slug=$2 WHERE id=$1`, id, name)
	return name, err
}

// NameUnnamedJobs gives a slug to every job stored before slugs existed, in
// batches, and reports how many it named. It runs at startup; once every job
// is named it costs one empty query.
func (s *Store) NameUnnamedJobs(ctx context.Context) (int, error) {
	named := 0
	for {
		rows, err := s.DB.Query(ctx, `SELECT id,apply_url,source_provider,company,title FROM jobs WHERE slug='' ORDER BY created_at LIMIT 500`)
		if err != nil {
			return named, err
		}
		batch := &pgx.Batch{}
		for rows.Next() {
			var id, applyURL, provider, companyName, title string
			if err = rows.Scan(&id, &applyURL, &provider, &companyName, &title); err != nil {
				rows.Close()
				return named, err
			}
			batch.Queue(nameJobSQL, id, slug.Job(applyURL, provider, companyName, title))
		}
		rows.Close()
		if err = rows.Err(); err != nil || batch.Len() == 0 {
			return named, err
		}
		// One implicit transaction per batch, so each name sees the ones
		// given before it and a duplicate gets its id suffix.
		if err = s.DB.SendBatch(ctx, batch).Close(); err != nil {
			return named, err
		}
		named += batch.Len()
	}
}

// Scoring writes the base match; history is applied when it is read.
const upsertJobMatch = `INSERT INTO job_matches(user_id,job_id,filter_id,rejected,score,rejection_reasons,warnings,reasons,matched_skills,missing_skills,red_flags,breakdown,shadow_evaluation,posted_at,description_key) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) ON CONFLICT(user_id,job_id) DO UPDATE SET filter_id=EXCLUDED.filter_id,rejected=EXCLUDED.rejected,score=EXCLUDED.score,rejection_reasons=EXCLUDED.rejection_reasons,warnings=EXCLUDED.warnings,reasons=EXCLUDED.reasons,matched_skills=EXCLUDED.matched_skills,missing_skills=EXCLUDED.missing_skills,red_flags=EXCLUDED.red_flags,breakdown=EXCLUDED.breakdown,shadow_evaluation=EXCLUDED.shadow_evaluation,posted_at=EXCLUDED.posted_at,description_key=EXCLUDED.description_key,created_at=now() RETURNING id`

func jobMatchArgs(u, filterID string, item JobEvaluation) []any {
	e := item.Evaluation
	rej, _ := json.Marshal(e.RejectionReasons)
	warn, _ := json.Marshal(e.Warnings)
	reasons, _ := json.Marshal(e.Reasons)
	matched, _ := json.Marshal(e.MatchedSkills)
	missing, _ := json.Marshal(e.MissingSkills)
	red, _ := json.Marshal(e.RedFlags)
	breakdown, _ := json.Marshal(e.Breakdown)
	var fid any
	if filterID != "" {
		fid = filterID
	}
	return []any{u, item.JobID, fid, e.Rejected, e.Score, rej, warn, reasons, matched, missing, red, breakdown, shadowValue(item.Shadow), e.PostedAt, e.TextKey}
}

func (s *Store) SaveJobMatch(ctx context.Context, u, jobID string, e models.Evaluation, filterID string) (string, error) {
	return s.SaveJobEvaluation(ctx, u, filterID, JobEvaluation{JobID: jobID, Evaluation: e})
}

// SaveJobEvaluation stores one match with what its extraction would have scored, or without.
func (s *Store) SaveJobEvaluation(ctx context.Context, u, filterID string, item JobEvaluation) (string, error) {
	return saveJobEvaluation(ctx, s.DB, u, filterID, item)
}

func saveJobEvaluation(ctx context.Context, db extractionDB, u, filterID string, item JobEvaluation) (string, error) {
	var id string
	err := db.QueryRow(ctx, upsertJobMatch, jobMatchArgs(u, filterID, item)...).Scan(&id)
	return id, err
}

// IsJobGone reports a match that was not saved because its job was deleted
// since it was read.
func IsJobGone(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "job_matches_job_id_fkey"
}

// IsJobStored reports a job that was not created because someone else stored
// the same posting since it was looked up.
func IsJobStored(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "jobs_fingerprint_unique"
}

// JobEvaluation pairs a job with the evaluation to store for it.
type JobEvaluation struct {
	JobID      string
	Evaluation models.Evaluation
	Shadow     *models.ShadowEvaluation
}

// SaveJobMatches stores many evaluations in one round trip. Re-scoring after a
// profile change rewrites every match the user has, and a statement per job
// made adding one skill take seconds once a user had a few thousand matches.
// A batch runs as one implicit transaction, so the scores change together.
// It holds every row until it commits, so rows are written in job id order:
// two re-scores of one user then queue behind each other instead of each
// holding a row the other needs.
func (s *Store) SaveJobMatches(ctx context.Context, u, filterID string, evaluations []JobEvaluation) error {
	sort.Slice(evaluations, func(i, j int) bool { return evaluations[i].JobID < evaluations[j].JobID })
	batch := &pgx.Batch{}
	for _, item := range evaluations {
		batch.Queue(upsertJobMatch, jobMatchArgs(u, filterID, item)...)
	}
	return s.DB.SendBatch(ctx, batch).Close()
}

// JobQuery narrows a user's job list. The zero value is the whole list, as
// it always was; a client that pages sets Limit.
type JobQuery struct {
	State    string // "accepted", "rejected", or "" and "all" for both
	MinScore int
	OpenOnly bool // leave out closed postings, and ones this user reported gone
	Limit    int  // 0 for no limit
	Offset   int
	Summary  bool // leave descriptions out, which are most of a job's size
	// Search keeps jobs whose title, description or skills contain it as a
	// whole word, ignoring case.
	Search string
	// Applied is "only" for the jobs the user applied to, "hide" for the
	// others, or "" for both.
	Applied string
}

// searchPattern is a whole-word, lower-case POSIX pattern for term. Plus and
// hash belong to a word, so "c" is not "c#", and so does a leading dot, so
// "net" is not ".net"; a final dot is a full stop, so "go" is found at the end
// of a sentence.
func searchPattern(term string) string {
	return `(^|[^a-z0-9+#.])` + regexp.QuoteMeta(strings.ToLower(term)) + `([^a-z0-9+#]|$)`
}

// appliedHereColumn is whether this user has an application here that counts
// as made; the history report leaves that one out as the job's own.
const appliedHereColumn = `EXISTS(SELECT 1 FROM application_history_recorded r WHERE r.user_id=m.user_id AND r.job_id=j.id)`

// appliedCondition is a job applied to here, or one whose history has an
// entry inside the lookback, which is what the job card's chip shows.
const appliedCondition = `(` + appliedHereColumn + ` OR EXISTS(SELECT 1 FROM jsonb_array_elements(coalesce(m.application_history->'entries','[]'::jsonb)) e WHERE e->>'in_window'='true'))`

const (
	jobMatchColumns        = `j.id,j.title,j.company,j.company_normalized,j.company_domain,j.location,j.remote_type,j.salary_min,j.salary_max,j.currency,j.employment_type,j.industry,j.description,j.apply_url,j.posted_at,j.created_at,COALESCE(j.source_id::text,''),j.external_id,j.discovered_at,j.referral_partner,j.referral_disclosure,j.source_name,j.source_provider,m.id,m.rejected,m.score,m.rejection_reasons,m.warnings,m.reasons,m.matched_skills,m.missing_skills,m.red_flags,m.breakdown,j.slug,j.closed_at,j.closed_reason,j.employer_url,m.application_history,` + appliedHereColumn + `,j.last_checked_at,j.verified_at,j.check_problem,` + closedByListingSQL + ``
	jobMatchSummaryColumns = `j.id,j.title,j.company,j.company_normalized,j.company_domain,j.location,j.remote_type,j.salary_min,j.salary_max,j.currency,j.employment_type,j.industry,'',j.apply_url,j.posted_at,j.created_at,COALESCE(j.source_id::text,''),j.external_id,j.discovered_at,j.referral_partner,j.referral_disclosure,j.source_name,j.source_provider,m.id,m.rejected,m.score,m.rejection_reasons,m.warnings,m.reasons,m.matched_skills,m.missing_skills,m.red_flags,m.breakdown,j.slug,j.closed_at,j.closed_reason,j.employer_url,m.application_history,` + appliedHereColumn + `,j.last_checked_at,j.verified_at,j.check_problem,` + closedByListingSQL + ``
)

// Jobs returns the user's evaluated jobs that match q, and how many match
// before Limit and Offset apply.
func (s *Store) Jobs(ctx context.Context, u string, q JobQuery) ([]models.JobWithMatch, int, error) {
	where, args := ` FROM jobs j JOIN effective_job_matches m ON m.job_id=j.id WHERE m.user_id=$1`, []any{u}
	switch q.State {
	case "accepted":
		where += ` AND m.rejected=false`
	case "rejected":
		where += ` AND m.rejected=true`
	}
	if q.MinScore > 0 {
		args = append(args, q.MinScore)
		where += fmt.Sprintf(` AND m.score>=$%d`, len(args))
	}
	if q.Search != "" {
		args = append(args, searchPattern(q.Search))
		n := len(args)
		where += fmt.Sprintf(` AND (lower(j.title) ~ $%d OR lower(j.description) ~ $%d OR lower(m.matched_skills::text) ~ $%d OR lower(m.missing_skills::text) ~ $%d)`, n, n, n, n)
	}
	if q.OpenOnly {
		// Open for this user: not closed, and not reported gone by them.
		where += ` AND j.closed_at IS NULL AND NOT EXISTS(SELECT 1 FROM job_reports r WHERE r.job_id=j.id AND r.user_id=$1)`
	}
	switch q.Applied {
	case "only":
		where += ` AND ` + appliedCondition
	case "hide":
		where += ` AND NOT ` + appliedCondition
	}
	columns := jobMatchColumns
	if q.Summary {
		columns = jobMatchSummaryColumns
	}
	// Closed postings sink to the bottom: they stay visible for the record but
	// can no longer be applied to. The id breaks ties, so pages do not overlap.
	query := `SELECT ` + columns + where + ` ORDER BY (j.closed_at IS NOT NULL) ASC,m.rejected ASC,m.score DESC,j.created_at DESC,j.id`
	if q.Limit > 0 {
		query += fmt.Sprintf(` LIMIT %d OFFSET %d`, q.Limit, q.Offset)
	}
	rows, err := s.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []models.JobWithMatch{}
	for rows.Next() {
		x, err := scanJobMatch(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, x)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	total := len(out)
	if q.Limit > 0 {
		if err = s.DB.QueryRow(ctx, `SELECT count(*)`+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	return out, total, nil
}

// uuidPattern tells a job id from a slug in a URL; ids keep working so older
// links and bookmarks still open.
var uuidPattern = regexp.MustCompile(`^(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// jobRefColumn is the column a job reference from a URL is looked up by.
func jobRefColumn(ref string) string {
	if uuidPattern.MatchString(ref) {
		return "j.id"
	}
	return "j.slug"
}

// Job finds one of the user's jobs by id or by slug.
func (s *Store) Job(ctx context.Context, u, ref string) (models.JobWithMatch, error) {
	return jobByRef(ctx, s.DB, u, ref)
}

func jobByRef(ctx context.Context, db extractionDB, u, ref string) (models.JobWithMatch, error) {
	row := db.QueryRow(ctx, `SELECT `+jobMatchColumns+` FROM jobs j JOIN effective_job_matches m ON m.job_id=j.id WHERE m.user_id=$1 AND `+jobRefColumn(ref)+`=$2`, u, ref)
	return scanJobMatch(row)
}

func (s *Store) Match(ctx context.Context, u, id string) (models.JobWithMatch, error) {
	row := s.DB.QueryRow(ctx, `SELECT j.id,j.title,j.company,j.company_normalized,j.company_domain,j.location,j.remote_type,j.salary_min,j.salary_max,j.currency,j.employment_type,j.industry,j.description,j.apply_url,j.posted_at,j.created_at,COALESCE(j.source_id::text,''),j.external_id,j.discovered_at,j.referral_partner,j.referral_disclosure,j.source_name,j.source_provider,m.id,m.rejected,m.score,m.rejection_reasons,m.warnings,m.reasons,m.matched_skills,m.missing_skills,m.red_flags,m.breakdown,j.slug,j.closed_at,j.closed_reason,j.employer_url,m.application_history,`+appliedHereColumn+`,j.last_checked_at,j.verified_at,j.check_problem,`+closedByListingSQL+` FROM jobs j JOIN effective_job_matches m ON m.job_id=j.id WHERE m.user_id=$1 AND m.id=$2`, u, id)
	return scanJobMatch(row)
}

type scanner interface{ Scan(...any) error }

func scanJobMatch(row scanner) (models.JobWithMatch, error) {
	var x models.JobWithMatch
	var rejection, warnings, reasons, matched, missing, red, breakdown, history []byte
	err := row.Scan(&x.Job.ID, &x.Job.Title, &x.Job.Company, &x.Job.CompanyNormalized, &x.Job.CompanyDomain, &x.Job.Location, &x.Job.RemoteType, &x.Job.SalaryMin, &x.Job.SalaryMax, &x.Job.Currency, &x.Job.EmploymentType, &x.Job.Industry, &x.Job.Description, &x.Job.ApplyURL, &x.Job.PostedAt, &x.Job.CreatedAt, &x.Job.SourceID, &x.Job.ExternalID, &x.Job.DiscoveredAt, &x.Job.ReferralPartner, &x.Job.ReferralDisclosure, &x.Job.SourceName, &x.Job.SourceProvider, &x.MatchID, &x.Match.Rejected, &x.Match.Score, &rejection, &warnings, &reasons, &matched, &missing, &red, &breakdown, &x.Job.Slug, &x.Job.ClosedAt, &x.Job.ClosedReason, &x.Job.EmployerURL, &history, &x.Job.AppliedHere, &x.Job.LastCheckedAt, &x.Job.VerifiedAt, &x.Job.CheckProblem, &x.Job.ClosedByListing)
	if err != nil {
		return x, err
	}
	if len(history) > 0 {
		if err := json.Unmarshal(history, &x.Job.ApplicationHistory); err != nil {
			return x, err
		}
	}
	json.Unmarshal(rejection, &x.Match.RejectionReasons)
	json.Unmarshal(warnings, &x.Match.Warnings)
	json.Unmarshal(reasons, &x.Match.Reasons)
	json.Unmarshal(matched, &x.Match.MatchedSkills)
	json.Unmarshal(missing, &x.Match.MissingSkills)
	json.Unmarshal(red, &x.Match.RedFlags)
	json.Unmarshal(breakdown, &x.Match.Breakdown)
	// Matches scored before the matcher stopped producing nil lists hold JSON
	// null, which decodes to nil and would be served as null again.
	for _, list := range []*[]string{&x.Match.RejectionReasons, &x.Match.Warnings, &x.Match.Reasons,
		&x.Match.MatchedSkills, &x.Match.MissingSkills, &x.Match.RedFlags} {
		if *list == nil {
			*list = []string{}
		}
	}
	// A rejected match cannot be applied to, so its apply links are withheld
	// here rather than in each client. The value returned by this helper is
	// therefore a read model: never write it back to the catalog row.
	if x.Match.Rejected {
		x.Job.ApplyURL, x.Job.EmployerURL, x.Job.PartnerApplyURL = "", "", ""
		// The slug is made from the end of that URL, so it goes too; the job
		// stays reachable by id.
		x.Job.Slug = ""
	}
	return x, nil
}

func (s *Store) Applications(ctx context.Context, u string) ([]models.Application, error) {
	rows, err := s.DB.Query(ctx, `SELECT a.id,a.job_id,a.status,a.notes,a.created_at,a.updated_at,j.id,j.title,j.company,j.company_normalized,j.company_domain,j.location,j.remote_type,j.salary_min,j.salary_max,j.currency,j.employment_type,j.industry,j.description,j.apply_url,j.posted_at,j.created_at,COALESCE(m.rejected,false),j.employer_url,j.closed_at,j.closed_reason,m.application_history,j.source_name,j.last_checked_at,j.verified_at,j.check_problem,`+closedByListingSQL+` FROM applications a JOIN jobs j ON j.id=a.job_id LEFT JOIN effective_job_matches m ON m.job_id=a.job_id AND m.user_id=a.user_id WHERE a.user_id=$1 ORDER BY a.updated_at DESC`, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.Application{}
	for rows.Next() {
		x, err := scanApplication(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *Store) Application(ctx context.Context, u, id string) (models.Application, error) {
	return scanApplication(s.DB.QueryRow(ctx, `SELECT a.id,a.job_id,a.status,a.notes,a.created_at,a.updated_at,j.id,j.title,j.company,j.company_normalized,j.company_domain,j.location,j.remote_type,j.salary_min,j.salary_max,j.currency,j.employment_type,j.industry,j.description,j.apply_url,j.posted_at,j.created_at,COALESCE(m.rejected,false),j.employer_url,j.closed_at,j.closed_reason,m.application_history,j.source_name,j.last_checked_at,j.verified_at,j.check_problem,`+closedByListingSQL+` FROM applications a JOIN jobs j ON j.id=a.job_id LEFT JOIN effective_job_matches m ON m.job_id=a.job_id AND m.user_id=a.user_id WHERE a.user_id=$1 AND a.id=$2`, u, id))
}
func scanApplication(row scanner) (models.Application, error) {
	var a models.Application
	var j models.Job
	var rejected bool
	var history []byte
	err := row.Scan(&a.ID, &a.JobID, &a.Status, &a.Notes, &a.CreatedAt, &a.UpdatedAt, &j.ID, &j.Title, &j.Company, &j.CompanyNormalized, &j.CompanyDomain, &j.Location, &j.RemoteType, &j.SalaryMin, &j.SalaryMax, &j.Currency, &j.EmploymentType, &j.Industry, &j.Description, &j.ApplyURL, &j.PostedAt, &j.CreatedAt, &rejected, &j.EmployerURL, &j.ClosedAt, &j.ClosedReason, &history, &j.SourceName, &j.LastCheckedAt, &j.VerifiedAt, &j.CheckProblem, &j.ClosedByListing)
	if err != nil {
		return a, err
	}
	if len(history) > 0 {
		if err := json.Unmarshal(history, &j.ApplicationHistory); err != nil {
			return a, err
		}
	}
	if rejected {
		j.ApplyURL, j.EmployerURL = "", ""
	}
	a.Job = &j
	return a, err
}
func (s *Store) CreateApplication(ctx context.Context, u, jobID string) (models.Application, error) {
	var a models.Application
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return a, err
	}
	defer tx.Rollback(ctx)
	var added bool
	err = tx.QueryRow(ctx, `INSERT INTO applications(user_id,job_id,status) SELECT $1,$2,'draft' WHERE EXISTS(SELECT 1 FROM effective_job_matches WHERE job_id=$2 AND user_id=$1 AND rejected=false) ON CONFLICT(user_id,job_id) DO UPDATE SET updated_at=applications.updated_at RETURNING id,job_id,status,notes,created_at,updated_at,xmax=0`, u, jobID).Scan(&a.ID, &a.JobID, &a.Status, &a.Notes, &a.CreatedAt, &a.UpdatedAt, &added)
	if errors.Is(err, pgx.ErrNoRows) {
		var rejected bool
		checkErr := tx.QueryRow(ctx, `SELECT rejected FROM effective_job_matches WHERE user_id=$1 AND job_id=$2`, u, jobID).Scan(&rejected)
		if checkErr == nil && rejected {
			return a, ErrApplicationBlocked
		}
		return a, pgx.ErrNoRows
	}
	if err == nil && added {
		_, err = tx.Exec(ctx, `INSERT INTO application_events(user_id,application_id,event_type,to_status,metadata)
			VALUES($1,$2,'created','draft',jsonb_strip_nulls(jsonb_build_object('actor',nullif($3::text,''))))`, u, a.ID, actorOf(ctx))
	}
	if err != nil {
		return models.Application{}, err
	}
	return a, tx.Commit(ctx)
}

// MarkPrepared makes a draft ready with a note, unless the user moved it or
// applied to the posting since it was read; then it changes nothing.
func (s *Store) MarkPrepared(ctx context.Context, u, id, note string) (bool, error) {
	tag, err := s.DB.Exec(ctx, `WITH prepared AS (
			UPDATE applications a SET status='ready',notes=$3,updated_at=now() WHERE id=$1 AND user_id=$2 AND status='draft'
				AND NOT EXISTS (SELECT 1 FROM earlier_application(a.user_id, a.job_id)) RETURNING id,user_id)
		INSERT INTO application_events(user_id,application_id,event_type,from_status,to_status,metadata)
		SELECT user_id,id,'status_changed','draft','ready',jsonb_strip_nulls(jsonb_build_object('actor',nullif($4::text,''))) FROM prepared`, id, u, note, actorOf(ctx))
	return tag.RowsAffected() == 1, err
}

// UpdateApplication changes an application's status and, when notes is
// non-nil, replaces its notes. A nil notes keeps the stored text, so a caller
// that only moves the status cannot silently erase what the user wrote.
func (s *Store) UpdateApplication(ctx context.Context, u, id, status string, notes *string) (models.Application, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.Application{}, err
	}
	defer tx.Rollback(ctx)
	var old string
	if err = tx.QueryRow(ctx, `SELECT status FROM applications WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, u).Scan(&old); err != nil {
		return models.Application{}, err
	}
	if status == "" {
		status = old
	}
	if status == "applied" && old != "applied" {
		var eligible bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM applications a JOIN effective_job_matches m ON m.job_id=a.job_id AND m.user_id=a.user_id WHERE a.id=$1 AND a.user_id=$2 AND m.rejected=false)`, id, u).Scan(&eligible); err != nil {
			return models.Application{}, err
		}
		if !eligible {
			return models.Application{}, ErrApplicationBlocked
		}
	}
	var a models.Application
	err = tx.QueryRow(ctx, `UPDATE applications SET status=$3,notes=COALESCE($4,notes),updated_at=now() WHERE id=$1 AND user_id=$2 RETURNING id,job_id,status,notes,created_at,updated_at`, id, u, status, notes).Scan(&a.ID, &a.JobID, &a.Status, &a.Notes, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return a, err
	}
	if old != status {
		_, err = tx.Exec(ctx, `INSERT INTO application_events(user_id,application_id,event_type,from_status,to_status,metadata)
			VALUES($1,$2,'status_changed',$3,$4,jsonb_strip_nulls(jsonb_build_object('actor',nullif($5::text,''))))`, u, id, old, status, actorOf(ctx))
	}
	if err != nil {
		return a, err
	}
	return a, tx.Commit(ctx)
}

func (s *Store) SaveDocuments(ctx context.Context, u, jobID string, d models.Documents) error {
	all := map[string]string{"recruiter_message": d.RecruiterMessage, "cover_letter": d.CoverLetter, "candidate_summary": d.CandidateSummary}
	answers, _ := json.Marshal(d.Answers)
	all["common_answers"] = string(answers)
	for typ, content := range all {
		_, err := s.DB.Exec(ctx, `INSERT INTO application_documents(user_id,application_id,job_id,document_type,content) VALUES($1,(SELECT id FROM applications WHERE user_id=$1 AND job_id=$2),$2,$3,$4) ON CONFLICT(user_id,job_id,document_type) DO UPDATE SET content=EXCLUDED.content,application_id=EXCLUDED.application_id,updated_at=now()`, u, jobID, typ, content)
		if err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) Documents(ctx context.Context, u, jobID string) (models.Documents, error) {
	rows, err := s.DB.Query(ctx, `SELECT document_type,content FROM application_documents WHERE user_id=$1 AND job_id=$2`, u, jobID)
	if err != nil {
		return models.Documents{}, err
	}
	defer rows.Close()
	d := models.Documents{Answers: map[string]string{}}
	for rows.Next() {
		var typ, content string
		if err = rows.Scan(&typ, &content); err != nil {
			return d, err
		}
		switch typ {
		case "recruiter_message":
			d.RecruiterMessage = content
		case "cover_letter":
			d.CoverLetter = content
		case "candidate_summary":
			d.CandidateSummary = content
		case "common_answers":
			json.Unmarshal([]byte(content), &d.Answers)
		}
	}
	return d, rows.Err()
}

func (s *Store) RecordOutbound(ctx context.Context, u, jobID string) (string, string, string, error) {
	var job models.Job
	err := s.DB.QueryRow(ctx, `SELECT j.partner_apply_url,j.employer_url,j.apply_url,j.referral_partner,j.referral_disclosure FROM jobs j JOIN effective_job_matches m ON m.job_id=j.id WHERE j.id=$1 AND m.user_id=$2 AND m.rejected=false`, jobID, u).Scan(&job.PartnerApplyURL, &job.EmployerURL, &job.ApplyURL, &job.ReferralPartner, &job.ReferralDisclosure)
	if errors.Is(err, pgx.ErrNoRows) {
		var rejected bool
		checkErr := s.DB.QueryRow(ctx, `SELECT rejected FROM effective_job_matches WHERE user_id=$1 AND job_id=$2`, u, jobID).Scan(&rejected)
		if checkErr == nil && rejected {
			return "", "", "", ErrApplicationBlocked
		}
	}
	if err != nil {
		return "", "", "", err
	}
	destination, partner, disclosure := job.ApplyTarget(), job.ReferralPartner, job.ReferralDisclosure
	if destination == "" {
		return "", "", "", errors.New("this job has no apply URL")
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO outbound_clicks(user_id,job_id,application_id,destination_url,referral_partner) VALUES($1,$2,(SELECT id FROM applications WHERE user_id=$1 AND job_id=$2),$3,$4)`, u, jobID, destination, partner)
	return destination, partner, disclosure, err
}

func (s *Store) DiscoverySettings(ctx context.Context, u string) (models.DiscoverySettings, error) {
	return discoverySettings(ctx, s.DB, u)
}

func discoverySettings(ctx context.Context, db extractionDB, u string) (models.DiscoverySettings, error) {
	var x models.DiscoverySettings
	err := db.QueryRow(ctx, `SELECT enabled,interval_minutes,auto_prepare,min_score,max_jobs_per_run,last_run_at,next_run_at,version FROM discovery_settings WHERE user_id=$1`, u).Scan(&x.Enabled, &x.IntervalMinutes, &x.AutoPrepare, &x.MinScore, &x.MaxJobsPerRun, &x.LastRunAt, &x.NextRunAt, &x.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		x = models.DiscoverySettings{Enabled: false, IntervalMinutes: 360, AutoPrepare: true, MinScore: 75, MaxJobsPerRun: 100, Version: 1}
		err = nil
	}
	return x, err
}

// SaveDiscoverySettings returns ErrDiscoverySettingsChanged, saving nothing,
// when x.Version is set and is not the stored one. An account without a row
// reads as version 1, so its first save stores 2.
func (s *Store) SaveDiscoverySettings(ctx context.Context, u string, x models.DiscoverySettings) (models.DiscoverySettings, error) {
	err := s.DB.QueryRow(ctx, `INSERT INTO discovery_settings(user_id,enabled,interval_minutes,auto_prepare,min_score,max_jobs_per_run,next_run_at,version) SELECT $1::uuid,$2::boolean,$3::integer,$4::boolean,$5::integer,$6::integer,CASE WHEN $2 THEN now() ELSE NULL END,2 WHERE $7::bigint IN (0,1) OR EXISTS(SELECT 1 FROM discovery_settings WHERE user_id=$1) ON CONFLICT(user_id) DO UPDATE SET enabled=EXCLUDED.enabled,interval_minutes=EXCLUDED.interval_minutes,auto_prepare=EXCLUDED.auto_prepare,min_score=EXCLUDED.min_score,max_jobs_per_run=EXCLUDED.max_jobs_per_run,next_run_at=CASE WHEN EXCLUDED.enabled THEN COALESCE(discovery_settings.next_run_at,now()) ELSE NULL END,updated_at=now(),version=discovery_settings.version+1 WHERE $7=0 OR discovery_settings.version=$7 RETURNING enabled,interval_minutes,auto_prepare,min_score,max_jobs_per_run,last_run_at,next_run_at,version`, u, x.Enabled, x.IntervalMinutes, x.AutoPrepare, x.MinScore, x.MaxJobsPerRun, x.Version).Scan(&x.Enabled, &x.IntervalMinutes, &x.AutoPrepare, &x.MinScore, &x.MaxJobsPerRun, &x.LastRunAt, &x.NextRunAt, &x.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, ErrDiscoverySettingsChanged
	}
	return x, err
}

// ClaimDueDiscoveryUsers claims up to limit users whose scheduled discovery
// is due. With verifiedOnly, accounts whose email is not verified are left
// unclaimed, so their schedule waits until they verify. onlyUser limits the
// claim to one user, so a test never takes another's; the scheduler passes "".
func (s *Store) ClaimDueDiscoveryUsers(ctx context.Context, limit int, verifiedOnly bool, onlyUser string) ([]string, error) {
	rows, err := s.DB.Query(ctx, `WITH due AS (SELECT d.user_id FROM discovery_settings d JOIN users u ON u.id=d.user_id WHERE d.enabled=true AND COALESCE(d.next_run_at,now())<=now() AND (NOT $2 OR u.email_verified_at IS NOT NULL) AND ($3='' OR d.user_id::text=$3) ORDER BY d.next_run_at NULLS FIRST FOR UPDATE OF d SKIP LOCKED LIMIT $1) UPDATE discovery_settings s SET next_run_at=now()+(s.interval_minutes||' minutes')::interval FROM due WHERE s.user_id=due.user_id RETURNING s.user_id`, limit, verifiedOnly, onlyUser)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
func (s *Store) TouchDiscoverySchedule(ctx context.Context, u string) error {
	_, err := s.DB.Exec(ctx, `UPDATE discovery_settings SET last_run_at=now(),next_run_at=CASE WHEN enabled THEN now()+(interval_minutes||' minutes')::interval ELSE NULL END,updated_at=now() WHERE user_id=$1`, u)
	return err
}
func (s *Store) DiscoverySources(ctx context.Context, u string, activeOnly bool) ([]models.DiscoverySource, error) {
	q := `SELECT id,provider,name,identifier,search_query,excluded_search_query,active,last_crawled_at,last_error,created_at,version FROM discovery_sources WHERE user_id=$1`
	if activeOnly {
		q += ` AND active=true`
	}
	q += ` ORDER BY created_at`
	rows, err := s.DB.Query(ctx, q, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.DiscoverySource{}
	for rows.Next() {
		var x models.DiscoverySource
		if err = rows.Scan(&x.ID, &x.Provider, &x.Name, &x.Identifier, &x.SearchQuery, &x.ExcludedSearchQuery, &x.Active, &x.LastCrawledAt, &x.LastError, &x.CreatedAt, &x.Version); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// raiseSourceVersion is for an upsert that lands on a stored source: only one
// that changes it is an edit.
const raiseSourceVersion = `version=discovery_sources.version+CASE WHEN (discovery_sources.name,discovery_sources.active) IS DISTINCT FROM (EXCLUDED.name,EXCLUDED.active) THEN 1 ELSE 0 END`

func (s *Store) AddDiscoverySource(ctx context.Context, u string, x models.DiscoverySource) (models.DiscoverySource, error) {
	err := s.DB.QueryRow(ctx, `INSERT INTO discovery_sources(user_id,provider,name,identifier,search_query,excluded_search_query,active) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(user_id,provider,identifier,search_query,excluded_search_query) DO UPDATE SET name=EXCLUDED.name,active=EXCLUDED.active,`+raiseSourceVersion+` RETURNING id,provider,name,identifier,search_query,excluded_search_query,active,last_crawled_at,last_error,created_at,version`, u, x.Provider, x.Name, x.Identifier, x.SearchQuery, x.ExcludedSearchQuery, x.Active).Scan(&x.ID, &x.Provider, &x.Name, &x.Identifier, &x.SearchQuery, &x.ExcludedSearchQuery, &x.Active, &x.LastCrawledAt, &x.LastError, &x.CreatedAt, &x.Version)
	if isUniqueViolation(err) {
		return x, ErrDuplicateDiscoverySource
	}
	return x, err
}

// UpdateDiscoverySource returns ErrDiscoverySourceChanged, saving nothing,
// when x.Version is set and is not the stored one. The last crawl's error
// stays unless the edit changes what is crawled.
func (s *Store) UpdateDiscoverySource(ctx context.Context, u, id string, x models.DiscoverySource) (models.DiscoverySource, error) {
	err := s.DB.QueryRow(ctx, `UPDATE discovery_sources SET provider=$3,name=$4,identifier=$5,search_query=$6,excluded_search_query=$7,active=$8,version=version+1,last_error=CASE WHEN (provider,identifier,search_query,excluded_search_query)=($3,$5,$6,$7) THEN last_error ELSE '' END WHERE id=$1 AND user_id=$2 AND ($9::bigint=0 OR version=$9) RETURNING id,provider,name,identifier,search_query,excluded_search_query,active,last_crawled_at,last_error,created_at,version`, id, u, x.Provider, x.Name, x.Identifier, x.SearchQuery, x.ExcludedSearchQuery, x.Active, x.Version).Scan(&x.ID, &x.Provider, &x.Name, &x.Identifier, &x.SearchQuery, &x.ExcludedSearchQuery, &x.Active, &x.LastCrawledAt, &x.LastError, &x.CreatedAt, &x.Version)
	if isUniqueViolation(err) {
		return x, ErrDuplicateDiscoverySource
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// Nothing matched: the source is gone, or its version is another.
		var exists bool
		if e := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM discovery_sources WHERE id=$1 AND user_id=$2)`, id, u).Scan(&exists); e != nil {
			return x, e
		}
		if exists {
			return x, ErrDiscoverySourceChanged
		}
	}
	return x, err
}
func (s *Store) EnsureRecommendedSource(ctx context.Context, u, query string) (models.DiscoverySource, error) {
	x := models.DiscoverySource{Provider: "remotive", Name: "Profile search: " + query, SearchQuery: query, Active: true}
	err := s.DB.QueryRow(ctx, `INSERT INTO discovery_sources(user_id,provider,name,identifier,search_query,excluded_search_query,active) VALUES($1,'remotive',$2,'',$3,'',true) ON CONFLICT(user_id,provider,identifier,search_query,excluded_search_query) DO UPDATE SET name=EXCLUDED.name,active=true,`+raiseSourceVersion+` RETURNING id,provider,name,identifier,search_query,excluded_search_query,active,last_crawled_at,last_error,created_at,version`, u, x.Name, query).Scan(&x.ID, &x.Provider, &x.Name, &x.Identifier, &x.SearchQuery, &x.ExcludedSearchQuery, &x.Active, &x.LastCrawledAt, &x.LastError, &x.CreatedAt, &x.Version)
	return x, err
}
func (s *Store) DeleteDiscoverySource(ctx context.Context, u, id string) error {
	tag, err := s.DB.Exec(ctx, `DELETE FROM discovery_sources WHERE id=$1 AND user_id=$2`, id, u)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}
func (s *Store) UpdateDiscoverySourceResult(ctx context.Context, u, id, message string) error {
	_, err := s.DB.Exec(ctx, `UPDATE discovery_sources SET last_crawled_at=now(),last_error=$3 WHERE id=$1 AND user_id=$2`, id, u, message)
	return err
}
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
func (s *Store) StartDiscoveryRun(ctx context.Context, u string) (models.DiscoveryRun, error) {
	var x models.DiscoveryRun
	err := s.DB.QueryRow(ctx, `INSERT INTO discovery_runs(user_id,status) VALUES($1,'running') RETURNING id,status,jobs_seen,jobs_added,jobs_rejected,applications_prepared,duplicates_skipped,error_message,started_at,completed_at`, u).Scan(&x.ID, &x.Status, &x.JobsSeen, &x.JobsAdded, &x.JobsRejected, &x.ApplicationsPrepared, &x.DuplicatesSkipped, &x.ErrorMessage, &x.StartedAt, &x.CompletedAt)
	return x, err
}
func (s *Store) FinishDiscoveryRun(ctx context.Context, u string, x models.DiscoveryRun, runErr error) (models.DiscoveryRun, error) {
	status := "completed"
	message := ""
	if runErr != nil {
		status = "failed"
		message = runErr.Error()
	}
	err := s.DB.QueryRow(ctx, `UPDATE discovery_runs SET status=$3,jobs_seen=$4,jobs_added=$5,jobs_rejected=$6,applications_prepared=$7,duplicates_skipped=$8,error_message=$9,completed_at=now() WHERE id=$1 AND user_id=$2 RETURNING status,error_message,completed_at`, x.ID, u, status, x.JobsSeen, x.JobsAdded, x.JobsRejected, x.ApplicationsPrepared, x.DuplicatesSkipped, message).Scan(&x.Status, &x.ErrorMessage, &x.CompletedAt)
	return x, err
}
func (s *Store) DiscoveryRuns(ctx context.Context, u string) ([]models.DiscoveryRun, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,status,jobs_seen,jobs_added,jobs_rejected,applications_prepared,duplicates_skipped,error_message,started_at,completed_at FROM discovery_runs WHERE user_id=$1 ORDER BY started_at DESC LIMIT 20`, u)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.DiscoveryRun{}
	for rows.Next() {
		var x models.DiscoveryRun
		if err = rows.Scan(&x.ID, &x.Status, &x.JobsSeen, &x.JobsAdded, &x.JobsRejected, &x.ApplicationsPrepared, &x.DuplicatesSkipped, &x.ErrorMessage, &x.StartedAt, &x.CompletedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// profileChecklist is the fields a complete profile has, each named as the
// dashboard asks for it.
var profileChecklist = []struct {
	name   string
	filled func(models.Profile) bool
}{
	{"your name", func(p models.Profile) bool { return p.Name != "" }},
	{"an email address", func(p models.Profile) bool { return p.Email != "" }},
	{"a phone number", func(p models.Profile) bool { return p.Phone != "" }},
	{"a location", func(p models.Profile) bool { return p.Location != "" }},
	{"a current title", func(p models.Profile) bool { return p.CurrentTitle != "" }},
	{"desired titles", func(p models.Profile) bool { return len(p.DesiredTitles) > 0 }},
	{"seniority levels", func(p models.Profile) bool { return len(p.Seniorities) > 0 }},
	{"years of experience", func(p models.Profile) bool { return p.YearsExperience > 0 }},
	{"skills", func(p models.Profile) bool { return len(p.Skills) > 0 }},
	{"work experience", func(p models.Profile) bool { return len(p.Experiences) > 0 }},
	{"work authorization", func(p models.Profile) bool { return p.WorkAuthorization != "" }},
	{"a notice period", func(p models.Profile) bool { return p.NoticePeriod != "" }},
}

// profileCompleteness counts the profile's filled fields out of all of them.
func profileCompleteness(p models.Profile) (filled, all int) {
	for _, field := range profileChecklist {
		if field.filled(p) {
			filled++
		}
	}
	return filled, len(profileChecklist)
}

// profileAction names what a profile is missing, so the dashboard says what
// to add rather than only that something is missing. Empty when complete.
func profileAction(p models.Profile) string {
	var missing []string
	for _, field := range profileChecklist {
		if !field.filled(p) {
			missing = append(missing, field.name)
		}
	}
	switch len(missing) {
	case 0:
		return ""
	case 1:
		return "Complete your candidate profile: add " + missing[0]
	}
	return "Complete your candidate profile: add " + strings.Join(missing[:len(missing)-1], ", ") + " and " + missing[len(missing)-1]
}

func (s *Store) Dashboard(ctx context.Context, u string) (map[string]any, error) {
	out := map[string]any{}
	var profileFields, total, blacklistRejected, filterRejected, good, draft, applied int
	err := s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM effective_job_matches WHERE user_id=$1),(SELECT count(*) FROM effective_job_matches WHERE user_id=$1 AND rejected=true AND EXISTS(SELECT 1 FROM jsonb_array_elements_text(rejection_reasons) x WHERE x NOT LIKE 'Active filter rejects %' AND (x ILIKE '%employer%' OR x ILIKE '%blacklist%' OR x ILIKE '%domain%'))),(SELECT count(*) FROM effective_job_matches WHERE user_id=$1 AND rejected=true AND NOT EXISTS(SELECT 1 FROM jsonb_array_elements_text(rejection_reasons) x WHERE x NOT LIKE 'Active filter rejects %' AND (x ILIKE '%employer%' OR x ILIKE '%blacklist%' OR x ILIKE '%domain%'))),(SELECT count(*) FROM effective_job_matches m JOIN jobs j ON j.id=m.job_id WHERE m.user_id=$1 AND m.rejected=false AND m.score>=70 AND j.closed_at IS NULL AND NOT EXISTS(SELECT 1 FROM job_reports r WHERE r.job_id=j.id AND r.user_id=$1)),(SELECT count(*) FROM applications WHERE user_id=$1 AND status IN ('draft','ready')),(SELECT count(*) FROM applications WHERE user_id=$1 AND status IN ('applied','interview','offer','rejected'))`, u).Scan(&total, &blacklistRejected, &filterRejected, &good, &draft, &applied)
	if err != nil {
		return nil, err
	}
	p, err := s.Profile(ctx, u)
	if err != nil {
		return nil, err
	}
	profileFields, profileChecks := profileCompleteness(p)
	// Recommendations are for jobs that can still be applied to, and that
	// this user has not reported gone.
	jobs, _, err := s.Jobs(ctx, u, JobQuery{State: "accepted", OpenOnly: true, Limit: 5})
	if err != nil {
		return nil, err
	}
	out["profile_completeness"] = profileFields * 100 / profileChecks
	out["jobs_imported"] = total
	out["jobs_rejected_blacklist"] = blacklistRejected
	out["jobs_rejected_filters"] = filterRejected
	out["good_matches"] = good
	out["applications_drafted"] = draft
	out["applications_applied"] = applied
	out["top_jobs"] = jobs
	actions := []string{}
	if action := profileAction(p); action != "" {
		actions = append(actions, action)
	}
	if total == 0 {
		actions = append(actions, "Import your first job")
	}
	if good > 0 {
		actions = append(actions, "Review your strongest job matches")
	}
	if draft > 0 {
		actions = append(actions, "Finish and submit drafted applications")
	}
	if len(actions) == 0 {
		actions = append(actions, "Import another role to keep your pipeline moving")
	}
	out["next_actions"] = actions
	return out, nil
}

func (s *Store) SeedFirstUser(ctx context.Context) error {
	var u string
	if err := s.DB.QueryRow(ctx, `SELECT id FROM users ORDER BY created_at LIMIT 1`).Scan(&u); err != nil {
		return fmt.Errorf("register a user before seeding: %w", err)
	}
	return s.writeProfile(ctx, u, func(ps *profileStore) error {
		_, err := ps.DB.Exec(ctx, `INSERT INTO user_profiles(user_id,name,email,current_title,desired_titles,seniority,years_experience,currency,work_preference,preferred_countries,work_authorization,notice_period) SELECT id,'Demo Candidate',email,'Backend Engineer',ARRAY['Backend Engineer','Go Developer'],'senior',7,'EUR',ARRAY['remote'],ARRAY['Romania','Germany'],'EU citizen','30 days' FROM users WHERE id=$1 ON CONFLICT(user_id) DO NOTHING`, u)
		if err != nil {
			return err
		}
		_, err = ps.DB.Exec(ctx, `INSERT INTO skills(user_id,name,level,years) VALUES($1,'Go','advanced',5),($1,'PostgreSQL','advanced',5),($1,'TypeScript','intermediate',3) ON CONFLICT DO NOTHING`, u)
		if err != nil {
			return err
		}
		_, err = ps.DB.Exec(ctx, `INSERT INTO work_experiences(user_id,company,title,current,description) SELECT $1,'CurrentCo','Senior Backend Engineer',true,'Built reliable backend services.' WHERE NOT EXISTS(SELECT 1 FROM work_experiences WHERE user_id=$1)`, u)
		return err
	})
}

// LookupCompletion implements llm.Cache. A miss is not an error.
func (s *Store) LookupCompletion(ctx context.Context, key string) (string, bool, error) {
	var response string
	err := s.DB.QueryRow(ctx, `UPDATE llm_cache SET hits=hits+1,last_used_at=now() WHERE cache_key=$1 RETURNING response`, key).Scan(&response)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return response, true, nil
}

// StoreCompletion implements llm.Cache. The row belongs to user, and is
// deleted with that account; an answer for no account is not kept.
func (s *Store) StoreCompletion(ctx context.Context, key, user, task, provider, model, response string) error {
	if user == "" {
		return nil
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO llm_cache(cache_key,user_id,task,provider,model,response,hits) VALUES($1,$2,$3,$4,$5,$6,1)
		ON CONFLICT (cache_key) DO UPDATE SET response=EXCLUDED.response,last_used_at=now()`, key, user, task, provider, model, response)
	return err
}
