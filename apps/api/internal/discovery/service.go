package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/company"
	"jobpilot/core/api/internal/generator"
	"jobpilot/core/api/internal/matching"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

type Service struct {
	Store   *store.Store
	Fetcher *Fetcher
	Links   *LinkChecker
	// ExtractionModel names whose answers count as current; empty means none.
	ExtractionModel string
	// ShadowScoring stores an evaluation with the current extraction beside the rules' match.
	ShadowScoring bool
	// UseExtraction shows that evaluation instead of the rules' one; it needs ShadowScoring.
	UseExtraction bool
	// VerifiedOnly skips scheduled runs for accounts whose email is not
	// verified; it is set while the API sends email.
	VerifiedOnly bool
	// MayDiscover, when set, says whose schedule may run: accounts it refuses
	// keep their sources but are skipped by the scheduler (#128).
	MayDiscover func(ctx context.Context, userID string) bool
	// onlyUser keeps a test's scheduled runs to its own user's schedule.
	onlyUser string
	mu       sync.Mutex
	// matching holds a chan struct{} per account, full while locked; see LockMatching.
	matching sync.Map
}

// LockMatching serializes, for one account, evaluating jobs against its
// profile and exclusions with re-evaluating them after those change. Without
// it, a pass that read the exclusions just before the account excluded a
// company could save an accepted match after the re-evaluation, and a hard
// rejection must always win. It returns the unlock. A nil Service locks
// nothing, for servers built without discovery.
func (s *Service) LockMatching(userID string) (unlock func()) {
	unlock, _ = s.lockMatching(context.Background(), userID)
	return unlock
}

// lockMatching is LockMatching that gives up once ctx is done.
func (s *Service) lockMatching(ctx context.Context, userID string) (unlock func(), err error) {
	if s == nil {
		return func() {}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m, _ := s.matching.LoadOrStore(userID, make(chan struct{}, 1))
	held := m.(chan struct{})
	select {
	case held <- struct{}{}:
		return sync.OnceFunc(func() { <-held }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var ErrMissingDesiredTitle = errors.New("add a desired job title to your profile first")

func NewService(s *store.Store) *Service {
	return &Service{Store: s, Fetcher: NewFetcher(), Links: NewLinkChecker(false)}
}

// goneReasons are the closures a repost undoes: the old posting is no longer
// listed or its link went dead, and the repost is the one now listed.
var goneReasons = []string{ReasonUnlisted, ReasonGone, ReasonNotFound, ReasonBoard}

// fullBoard lists the providers whose feed is every open job on the board, so
// a job missing from it has been taken down. Aggregator and search feeds are
// partial, and SmartRecruiters is fetched a page at a time.
var fullBoard = map[string]bool{"greenhouse": true, "lever": true, "ashby": true}

// employerBoard lists the providers whose source is one employer's board,
// which lists every open role there. Their terms apply to titles, here, while
// the feeds apply theirs to whole postings as they are fetched.
var employerBoard = map[string]bool{"greenhouse": true, "lever": true, "ashby": true, "smartrecruiters": true}

// keepWanted keeps the postings on an employer board whose title contains one
// of the source's search terms, if it has any, and none of its excluded terms.
// A board lists every open role, and one of Grafana's brought 148, sales
// included, into a run whose budget is small once it is shared.
func keepWanted(source models.DiscoverySource, jobs []models.DiscoveredJob) []models.DiscoveredJob {
	if !employerBoard[source.Provider] {
		return jobs
	}
	terms, excluded := splitOrTerms(source.SearchQuery), splitOrTerms(source.ExcludedSearchQuery)
	if len(terms) == 0 && len(excluded) == 0 {
		return jobs
	}
	out := make([]models.DiscoveredJob, 0, len(jobs))
	for _, candidate := range jobs {
		title := strings.ToLower(candidate.Input.Title)
		if (len(terms) == 0 || containsAny(title, terms)) && !containsAny(title, excluded) {
			out = append(out, candidate)
		}
	}
	return out
}

func containsAny(text string, terms []string) bool {
	for _, term := range terms {
		if strings.Contains(text, term) {
			return true
		}
	}
	return false
}

func (s *Service) ValidateSource(ctx context.Context, source models.DiscoverySource) (int, string, error) {
	jobs, err := s.Fetcher.Fetch(ctx, source)
	if err != nil {
		return 0, "", err
	}
	jobs = keepWanted(source, jobs)
	sample := ""
	if len(jobs) > 0 {
		sample = jobs[0].Input.Title
	}
	return len(jobs), sample, nil
}

func (s *Service) RunRecommended(ctx context.Context, userID string) (models.DiscoveryRun, error) {
	profile, err := s.Store.Profile(ctx, userID)
	if err != nil {
		return models.DiscoveryRun{}, err
	}
	query := ""
	for _, title := range profile.DesiredTitles {
		if strings.TrimSpace(title) != "" {
			query = strings.TrimSpace(title)
			break
		}
	}
	if query == "" {
		query = strings.TrimSpace(profile.CurrentTitle)
	}
	if query == "" {
		return models.DiscoveryRun{}, ErrMissingDesiredTitle
	}
	if _, err = s.Store.EnsureRecommendedSource(ctx, userID, query); err != nil {
		return models.DiscoveryRun{}, err
	}
	return s.RunUser(ctx, userID)
}

// RunUser runs discovery for one account, and then scores what it changed for
// every account.
func (s *Service) RunUser(ctx context.Context, userID string) (models.DiscoveryRun, error) {
	run, err := s.run(ctx, userID)
	s.scoreAfter(ctx, run)
	return run, err
}

// run is a discovery run without the scoring for other accounts, which must
// not hold back the next run.
func (s *Service) run(ctx context.Context, userID string) (models.DiscoveryRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, err := s.Store.StartDiscoveryRun(ctx, userID)
	if err != nil {
		return run, err
	}
	settings, err := s.Store.DiscoverySettings(ctx, userID)
	if err != nil {
		return s.finish(ctx, userID, run, err)
	}
	sources, err := s.Store.DiscoverySources(ctx, userID, true)
	if err != nil {
		return s.finish(ctx, userID, run, err)
	}
	if len(sources) == 0 {
		return s.finish(ctx, userID, run, errors.New("add at least one active discovery source"))
	}
	succeeded := 0
	var sourceErrors []string
	fetched := make([][]models.DiscoveredJob, len(sources))
	for i, source := range sources {
		jobs, fetchErr := s.Fetcher.Fetch(ctx, source)
		if fetchErr != nil {
			message := fetchErr.Error()
			_ = s.Store.UpdateDiscoverySourceResult(ctx, userID, source.ID, message)
			sourceErrors = append(sourceErrors, source.Name+": "+message)
			continue
		}
		succeeded++
		_ = s.Store.UpdateDiscoverySourceResult(ctx, userID, source.ID, "")
		if fullBoard[source.Provider] {
			listed := make([]string, 0, len(jobs))
			for _, candidate := range jobs {
				listed = append(listed, candidate.ExternalID)
			}
			if closed, err := s.Store.CloseUnlisted(ctx, source.Provider, source.Identifier, listed, ReasonUnlisted); err != nil {
				return s.finish(ctx, userID, run, err)
			} else if closed > 0 {
				slog.Info("closed jobs no longer listed", "provider", source.Provider, "board", source.Identifier, "count", closed)
			}
		}
		// Of every posting listed, not only those this run has room for.
		if err := s.Store.CorrectPostedDates(ctx, source.Provider, jobs); err != nil {
			return s.finish(ctx, userID, run, err)
		}
		// Unlisted jobs are judged against the whole board above; the
		// source's terms only choose which postings this run takes.
		fetched[i] = keepWanted(source, jobs)
	}
	var fingerprints []string
	for _, jobs := range fetched {
		for _, candidate := range jobs {
			fingerprints = append(fingerprints, Fingerprint(candidate.Input))
		}
	}
	known, err := s.Store.KnownFingerprints(ctx, fingerprints)
	if err != nil {
		return s.finish(ctx, userID, run, err)
	}
	for i := range fetched {
		fetched[i] = newFirst(fetched[i], known)
	}
	for _, next := range shareBudget(sources, fetched, settings.MaxJobsPerRun) {
		source, candidate := next.source, next.candidate
		run.JobsSeen++
		if strings.TrimSpace(candidate.Input.Title) == "" || strings.TrimSpace(candidate.Input.Company) == "" || strings.TrimSpace(candidate.Input.Description) == "" {
			continue
		}
		fingerprint := Fingerprint(candidate.Input)
		job, getErr := s.Store.CatalogJobByFingerprint(ctx, fingerprint)
		duplicate := getErr == nil
		if getErr != nil && !errors.Is(getErr, pgx.ErrNoRows) {
			return s.finish(ctx, userID, run, getErr)
		}
		// A board reposts an opening under a new link, which gives it a new
		// fingerprint. It is still the stored job, not another one. A known
		// repost is looked at again once the posting its job leads to is gone.
		var stored []models.Job
		if !duplicate {
			if stored, err = s.Store.RepostCandidates(ctx, source.Provider, company.Normalize(candidate.Input.Company)); err != nil {
				return s.finish(ctx, userID, run, err)
			}
		} else if job.ClosedAt != nil && job.SourceProvider == source.Provider && job.ExternalID != candidate.ExternalID {
			stored = []models.Job{job}
		}
		if original, ok := repostOf(candidate.Input, stored); ok {
			if err = s.Store.AttachRepost(ctx, original.ID, fingerprint, candidate.ExternalID, candidate.Input, goneReasons); err != nil {
				return s.finish(ctx, userID, run, err)
			}
			// With the date it has now.
			if job, err = s.Store.CatalogJobByFingerprint(ctx, fingerprint); err != nil {
				return s.finish(ctx, userID, run, err)
			}
			duplicate = true
		} else if duplicate && len(stored) > 0 {
			// Another opening under the same fingerprint: the job it names is still gone.
			run.DuplicatesSkipped++
			continue
		}
		if !duplicate {
			job, getErr = s.Store.CreateDiscoveredJob(ctx, userID, source.ID, source.Provider, source.Name, candidate.ExternalID, fingerprint, candidate.Input)
			if getErr != nil {
				job, getErr = s.Store.CatalogJobByFingerprint(ctx, fingerprint)
				if getErr != nil {
					return s.finish(ctx, userID, run, getErr)
				}
				duplicate = true
			} else {
				run.JobsAdded++
			}
		}
		if err = s.Store.MarkSeen(ctx, job.ID, ReasonUnlisted); err != nil {
			return s.finish(ctx, userID, run, err)
		}
		if duplicate {
			run.DuplicatesSkipped++
			// Keep a known posting's text current: providers edit postings,
			// and text stored before Readable kept paragraphs was flattened.
			// Only text this provider stored is replaced, so a description a
			// user pasted into a manual import stays theirs, and only the
			// posting the job leads to speaks for it.
			if job.SourceProvider == source.Provider && job.ExternalID == candidate.ExternalID && job.Description != candidate.Input.Description {
				if err = s.Store.RefreshDescription(ctx, job.ID, candidate.Input.Description); err != nil {
					return s.finish(ctx, userID, run, err)
				}
				job.Description = candidate.Input.Description
			}
		}
		evaluation, err := s.saveRunMatch(ctx, userID, job, duplicate)
		if store.IsJobGone(err) {
			// The account that pasted it in was deleted since the lookup; the next run stores the posting again.
			continue
		}
		if err != nil {
			return s.finish(ctx, userID, run, err)
		}
		if evaluation.Rejected {
			// Rejections count among the jobs this run added. A known
			// posting is re-scored too, but counting it here made a run
			// that added 6 jobs report 100 rejected.
			if !duplicate {
				run.JobsRejected++
			}
			continue
		}
		if settings.AutoPrepare && evaluation.Score >= settings.MinScore && job.ClosedAt == nil {
			prepared, prepErr := s.prepare(ctx, userID, job, evaluation)
			// The user excluded the company after it was scored; go on with the rest.
			if prepErr != nil && !errors.Is(prepErr, store.ErrApplicationBlocked) {
				return s.finish(ctx, userID, run, prepErr)
			}
			if prepared {
				run.ApplicationsPrepared++
			}
		}
	}
	var runErr error
	if succeeded == 0 {
		runErr = fmt.Errorf("all discovery sources failed: %s", strings.Join(sourceErrors, "; "))
	}
	return s.finish(ctx, userID, run, runErr)
}

// sourceJob is one fetched posting and the source it came from.
type sourceJob struct {
	source    models.DiscoverySource
	candidate models.DiscoveredJob
}

// newFirst puts the postings the catalog does not hold yet ahead of known
// ones, keeping each group's order. Once the budget is shared a source's share
// is small, and a board that lists known postings first would otherwise spend
// it re-scoring them every run and never reach a new one.
func newFirst(jobs []models.DiscoveredJob, known map[string]bool) []models.DiscoveredJob {
	out := make([]models.DiscoveredJob, 0, len(jobs))
	var seen []models.DiscoveredJob
	for _, candidate := range jobs {
		if known[Fingerprint(candidate.Input)] {
			seen = append(seen, candidate)
		} else {
			out = append(out, candidate)
		}
	}
	return append(out, seen...)
}

// shareBudget takes one posting from each source in turn until the run's
// budget is spent. Spent source by source, the budget went to the first
// sources every run and a later source was never read. A source with fewer
// postings than its share leaves the rest to the others, and each source's
// own order is kept.
func shareBudget(sources []models.DiscoverySource, fetched [][]models.DiscoveredJob, budget int) []sourceJob {
	var out []sourceJob
	for i := 0; len(out) < budget; i++ {
		took := false
		for s := range fetched {
			if i < len(fetched[s]) && len(out) < budget {
				out = append(out, sourceJob{source: sources[s], candidate: fetched[s][i]})
				took = true
			}
		}
		if !took {
			break
		}
	}
	return out
}

func (s *Service) prepare(ctx context.Context, userID string, job models.Job, evaluation models.Evaluation) (bool, error) {
	if earlier, err := s.Store.EarlierApplication(ctx, userID, job.ID, nil); err != nil || earlier != "" {
		return false, err
	}
	application, err := s.Store.CreateApplication(ctx, userID, job.ID)
	if err != nil {
		return false, err
	}
	if application.Status != "draft" {
		return false, nil
	}
	profile, err := s.Store.Profile(ctx, userID)
	if err != nil {
		return false, err
	}
	// The draft stays one, and preparing it says what to correct.
	if len(generator.ProfileProblems(profile)) > 0 {
		return false, nil
	}
	docs := generator.Generate(profile, job, evaluation)
	if err = s.Store.SaveDocuments(ctx, userID, job.ID, docs); err != nil {
		return false, err
	}
	return s.Store.MarkPrepared(ctx, userID, application.ID, "Automatically prepared from a discovered match. Review before submitting.")
}

// finish stores how a run ended, also when whoever started it went away.
func (s *Service) finish(ctx context.Context, userID string, run models.DiscoveryRun, runErr error) (models.DiscoveryRun, error) {
	storing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	finished, err := s.Store.FinishDiscoveryRun(storing, userID, run, runErr)
	_ = s.Store.TouchDiscoverySchedule(ctx, userID)
	return finished, err
}

// scoreAfter scores for every account the jobs a stored run added or dated
// anew. It must not stop because whoever started the run went away. A run whose
// end could not be stored leaves its jobs to the next that adds any: nothing tells them
// from a later run's.
func (s *Service) scoreAfter(ctx context.Context, run models.DiscoveryRun) {
	if run.CompletedAt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), catalogFanOutTimeout)
	defer cancel()
	outdated, err := s.Store.HasOutdatedMatches(ctx)
	if err != nil {
		slog.Error("look for matches scored with another posting date or text", "error", err)
	}
	if run.JobsAdded > 0 || outdated {
		// A later run may still change the jobs it added; it has them scored itself.
		s.scoreCatalogForEveryone(ctx, run.CompletedAt)
	}
}

// Catalog scoring: a job is global and a match is per user, so the jobs one
// account's discovery brings in are scored for every other account too.
// Nothing here fetches; it only evaluates jobs already stored.
const (
	// catalogBatch bounds one read of unscored jobs; a pass reads batches,
	// newest first, until none are left.
	catalogBatch = 2000
	// catalogFanOutTimeout bounds scoring for every account after a run.
	catalogFanOutTimeout = 5 * time.Minute
)

// ScoreCatalog scores the open catalog jobs the user has no current match for
// against their profile, exclusions and active filter, and returns how many
// it scored.
func (s *Service) ScoreCatalog(ctx context.Context, userID string) (int, error) {
	return s.scoreCatalog(ctx, userID, nil)
}

// scoreCatalog is ScoreCatalog without the jobs added after until, if any.
func (s *Service) scoreCatalog(ctx context.Context, userID string, until *time.Time) (int, error) {
	unlock, err := s.lockMatching(ctx, userID)
	if err != nil {
		return 0, err
	}
	defer unlock()
	profile, err := s.Store.Profile(ctx, userID)
	if err != nil {
		return 0, err
	}
	blacklist, err := s.Store.Blacklist(ctx, userID)
	if err != nil {
		return 0, err
	}
	filter, err := s.Store.ActiveFilter(ctx, userID)
	if err != nil {
		return 0, err
	}
	filterID := ""
	if filter != nil {
		filterID = filter.ID
	}
	scored := map[string]bool{}
	for {
		jobs, err := s.Store.UnscoredJobsUntil(ctx, userID, until, catalogBatch)
		if err != nil || len(jobs) == 0 {
			return len(scored), err
		}
		now := time.Now()
		ids := make([]string, 0, len(jobs))
		for _, job := range jobs {
			ids = append(ids, job.ID)
		}
		answers, err := s.CurrentExtractions(ctx, ids...)
		if err != nil {
			return len(scored), err
		}
		evaluations := make([]store.JobEvaluation, 0, len(jobs))
		for _, job := range jobs {
			rules := matching.Evaluate(profile, blacklist, filter, job.JobInput, now)
			shadow := matching.Shadow(profile, blacklist, filter, job.JobInput, rules, answers[job.ID], now)
			evaluations = append(evaluations, store.JobEvaluation{
				JobID: job.ID, Evaluation: matching.Visible(rules, shadow, s.UseExtraction), Shadow: shadow,
			})
		}
		// Saving gives each job a match, so the next read moves on. A date or
		// text changed since the last read brings its job back.
		if err := s.Store.SaveJobMatches(ctx, userID, filterID, evaluations); err != nil {
			return len(scored), err
		}
		for _, id := range ids {
			scored[id] = true
		}
	}
}

// scoreCatalogForEveryone runs scoreCatalog for each account. A failure for
// one account is logged and the others still get their matches; once ctx is
// done, the accounts left are scored after the next run that starts a pass.
func (s *Service) scoreCatalogForEveryone(ctx context.Context, until *time.Time) {
	users, err := s.Store.UserIDs(ctx)
	if err != nil {
		slog.Error("list accounts to score the catalog for", "error", err)
		return
	}
	for i, id := range users {
		if ctx.Err() != nil {
			slog.Error("score the catalog for every account", "accounts_left", len(users)-i, "error", ctx.Err())
			return
		}
		if _, err := s.scoreCatalog(ctx, id, until); err != nil {
			slog.Error("score the catalog for an account", "error", err)
		}
	}
}

func (s *Service) Start(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	// Link checks share this loop, so they never overlap a discovery run.
	links := time.NewTicker(linkCheckEvery)
	defer links.Stop()
	s.runDue(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runDue(ctx)
		case <-links.C:
			s.checkLinks(ctx)
		}
	}
}

// Link checking is paced to stay polite to the sites being asked: a small
// batch every few minutes, a pause between requests, and each job at most
// once a day. That is about 7,000 checks a day, well above what a catalog of
// jobs people still match needs.
const (
	linkCheckEvery = 5 * time.Minute
	linkCheckBatch = 25
	linkCheckAgain = 24 * time.Hour
	linkCheckPause = 2 * time.Second
	// linkCheckTimeout bounds one check, so a batch of slow sites holds the
	// discovery loop for at most about five minutes.
	linkCheckTimeout = 10 * time.Second
	// employerLookupAgain is how long an aggregator's answer that it names no
	// employer page counts. A lookup that failed is made again with the next check.
	employerLookupAgain = 30 * 24 * time.Hour
)

func (s *Service) checkLinks(ctx context.Context) {
	due, err := s.Store.LinksToCheck(ctx, linkCheckAgain, linkCheckBatch, redirecting())
	if err != nil {
		slog.Error("list links to check", "error", err)
		return
	}
	closed := 0
	for i, link := range due {
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(linkCheckPause):
			}
		}
		if s.CheckJob(ctx, link, linkCheckTimeout).Closed {
			closed++
		}
	}
	if closed > 0 {
		slog.Info("closed jobs whose links are gone", "checked", len(due), "closed", closed)
	}
}

// LinkResult is what one check of a job's link found.
type LinkResult struct {
	store.LinkAnswer
	// EmployerURL is where the posting applies, when this check found it.
	EmployerURL string
	// Stale means that the job's links changed during the check, so that it
	// says nothing of the posting there now.
	Stale bool
}

// CheckJob checks one job's links now, giving each request at most timeout,
// and records the answer, or why there was none. A failed check counts as
// open, so an unreachable site never hides a job.
//
// The employer's page, where the application would go, decides for a posting
// found through an aggregator. Only while that page is not known does the
// aggregator having removed the posting close it.
// While the employer's page is not known, an open posting from an aggregator
// that hands over by redirect asks where it is; an answer naming none counts
// for employerLookupAgain.
func (s *Service) CheckJob(ctx context.Context, job store.LinkToCheck, timeout time.Duration) LinkResult {
	var result LinkResult
	if job.ApplyURL == "" && job.EmployerURL == "" {
		return result
	}
	var askAgain *time.Duration
	for _, link := range []string{job.ApplyURL, job.EmployerURL} {
		if link == "" {
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		closed, reason, problem, _ := s.Links.Check(checkCtx, link, job.Title)
		cancel()
		// The employer's page comes second and decides, also by giving no answer.
		if problem != "" && result.Closed {
			problem = "it is no longer on the site that listed it, and at the employer's address " + problem
		}
		result.LinkAnswer = store.LinkAnswer{Closed: closed, Reason: reason, Problem: problem}
	}
	if !result.Closed && job.EmployerURL == "" && !job.EmployerAsked && RedirectsToEmployer(job.SourceProvider) {
		lookupCtx, cancel := context.WithTimeout(ctx, timeout)
		employer, err := s.Links.EmployerURL(lookupCtx, job.SourceProvider, job.ApplyURL)
		cancel()
		result.EmployerURL = employer
		if employer == "" {
			again := employerLookupAgain
			if err != nil {
				again = 0
			}
			askAgain = &again
		}
	}
	current, err := s.Store.RecordLinkResult(ctx, job, result.LinkAnswer, result.EmployerURL, askAgain)
	if err != nil {
		slog.Error("record link check", "job_id", job.ID, "error", err)
	} else if !current {
		return LinkResult{Stale: true}
	}
	return result
}
func (s *Service) runDue(ctx context.Context) {
	ids, err := s.Store.ClaimDueDiscoveryUsers(ctx, 10, s.VerifiedOnly, s.onlyUser)
	if err != nil {
		slog.Error("claim discovery schedules", "error", err)
		return
	}
	for _, id := range ids {
		if s.MayDiscover != nil && !s.MayDiscover(ctx, id) {
			continue
		}
		run, runErr := s.run(ctx, id)
		// In the background: the next runs and link checks do not wait for it.
		go s.scoreAfter(ctx, run)
		if runErr != nil {
			slog.Error("scheduled discovery failed", "user_id", id, "error", runErr)
		} else {
			slog.Info("scheduled discovery completed", "user_id", id, "status", run.Status, "jobs_added", run.JobsAdded)
		}
	}
}

func Fingerprint(j models.JobInput) string {
	apply := ""
	if u, err := url.Parse(j.ApplyURL); err == nil {
		apply = strings.ToLower(u.Host + u.Path)
	}
	raw := strings.Join([]string{company.Normalize(j.Company), strings.ToLower(strings.Join(strings.Fields(j.Title), " ")), strings.ToLower(strings.Join(strings.Fields(j.Location), " ")), apply}, "|")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
