package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/generator"
	"jobpilot/core/api/internal/llm"
	mailer "jobpilot/core/api/internal/mail"
	"jobpilot/core/api/internal/matching"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// Contract is the version of the behaviour a client may rely on, reported by
// GET /api/health so a client built for a newer API can notice an older one
// instead of failing quietly. Raise it when a change alters what an existing
// request does, not when a route is added.
//
//	1: a status-only PATCH on an application keeps its notes; apply_url is
//	   withheld for rejected matches; agent tokens with read and write scopes.
//	2: composing an application refuses a closed posting with 409; jobs carry
//	   closed_at and closed_reason.
//	3: approving an outbox entry needs a browser session (403 for agent
//	   tokens), and re-checks the entry's status, its CV and its required
//	   drafted answers at that moment, refusing with 409.
//	4: detecting a board resolves a careers-site link to a Greenhouse job
//	   (gh_jid) by asking Greenhouse, instead of refusing it with 422.
//	5: outbox entries carry cv, the summary of the CV they carry as it is now
//	   (absent when it was deleted), and the web app relies on it.
//	6: answers carry scope (global, role_family or job) and job_id, which
//	   POST and PATCH /api/answers honour; resolving prefers the narrowest
//	   scope. An older API ignores them and keeps every answer per role family.
//	7: where the server sends (health reports sending: true), an approved
//	   outbox entry goes to the employer's form and ends sent or failed, with
//	   the reason in error; while it is sending, composing it, approving it
//	   and cancelling it are refused with 409.
//	8: registering needs an invite unless the server allows open sign-up
//	   (403 otherwise); login and registration answer 429 with Retry-After
//	   when rate-limited.
//	9: with ADMIN_EMAILS set, discovery and the AI status answer 403 to
//	   other accounts, which also draft without the AI provider and hold
//	   agent tokens only as USER_AGENT_TOKENS allows; GET /api/me says which
//	   applies to the caller.
//	10: users carry email_verified, and GET /api/me says whether the
//	   caller's address is verified and whether this server requires it;
//	   while the server sends email, an unverified account is refused with
//	   403 on running discovery,
//	   generating, composing or tailoring documents, resolving a job's
//	   answers, creating agent tokens, and linking a Google identity.
//	11: tailored CVs carry PDF text layer findings in parsed; contact and
//	   reading-order blockers refuse CV approval with 409.
//	12: filter presets carry reject_eligibility_requirements and reject_unlisted_languages, which POST and PUT honour.
//	13: PUT keeps stored eligibility and language rules when their fields are absent.
//	14: POST /api/cv/{id}/import writes the profile fields and the added roles
//	   and skills in one transaction, so a failed import changes nothing.
//	15: a match is also rejected when the active filter's history_mode excludes a
//	   company or role the user already applied to (documents, applications, the applied
//	   status and sending are refused as for any rejection); jobs carry application_history;
//	   filter presets carry history_mode, history_lookback and history_since, which POST
//	   and PUT honour, and PUT keeps the stored values when they are absent.
//	16: backup-generated drafts carry ai_backup and require the same approval as ai.
//	17: job lists take applied=only or applied=hide (422 otherwise): only or
//	   without the jobs applied to, here or in history inside the lookback;
//	   jobs in lists and on their pages carry applied_here when an
//	   application here counts as made.
//	18: a newly parsed CV reports years_experience as null when it states no
//	   overall years, never a technology's years or zero, and warns about it.
//	19: a completed password reset ends every browser session signed in
//	   before it (401 afterwards); a session or agent token that cannot be
//	   checked answers 503 with an error, not 401.
//	20: while the server sends email, POST /api/auth/register takes no
//	   password and answers 202 with a status and no session, the same for a
//	   new and a taken email; the account is created, verified, by POST
//	   /api/auth/register/confirm with the emailed link's token and the
//	   password chosen there, and GET /api/auth/registration says which
//	   applies (confirm_by_email). Without email it answers as before.
//	21: saving, editing, withdrawing the approval of, or deleting an answer
//	   bank entry sends an approved outbox entry back to needs_review, with
//	   a notice, when a required drafted answer it carries from that entry no
//	   longer stands reviewed.
//	22: PUT /api/profile changes only the fields its body names, applied to
//	   the profile as saved at that moment, and answers with the saved
//	   profile; a field left out keeps its value, and null keeps a text or
//	   number field's value but empties a list. seniority sent without seniorities
//	   replaces the list with that one level.
//	23: filter presets carry version, raised by every change to the preset
//	   (also when another preset's activation turns it off); a PUT naming a
//	   version older than the stored one changes nothing and answers 409 with
//	   code filter_changed. A PUT without version saves as before.
//	24: approving an outbox entry, and the sender taking it, also check every
//	   answer it reuses from the answer bank (source bank or bank_similar),
//	   required or not: its bank entry must still exist, be approved, apply
//	   to the entry's job and give the wording the entry carries; otherwise
//	   approval is refused and the sender fails the entry. A change to that
//	   bank entry sends an approved entry back to needs_review, as for 21.
//	   A required drafted answer whose bank entry is narrowed to another kind
//	   of role no longer counts as approved for the entry's job either.
//	25: GET /api/auth/google/start and /api/auth/google/callback are limited
//	   per client address (the callback before it exchanges the code with
//	   Google), and a Google sign-in that would create an account counts
//	   against the sign-up limit per address. Past a limit the browser is
//	   sent to the login page with error=google_rate_limited.
//	26: POST /api/jobs/find runs once per account in 30 seconds; a call
//	   inside that window scores nothing and answers 429 with Retry-After.
//	27: GET /api/profile gives every list as [], never null, also for an
//	   account that has saved nothing.
//	28: withdrawing a CV's approval, and the answer changes of 21 and 24,
//	   also send an entry being sent back to needs_review until its post
//	   begins; the sender checks the approval once more as it records the
//	   post.
//	29: POST /api/outbox/{id}/approve takes the version the entry was shown
//	   at (422 without one) and answers 409 with code outbox_changed when the
//	   entry was prepared again since; outbox entries carry version.
//	30: a discovery run scores each job by the profile, exclusions and filter
//	   as they are at that moment, not as they were when it started, and goes
//	   on when preparing an application is refused instead of failing.
//	31: adding an excluded company or a role, importing a CV and applying or
//	   restoring a profile repair reject the matches of the companies that are
//	   then refused in the same transaction, also when the re-score after it
//	   fails (500 not_rescored). They wait for a scoring pass of that account
//	   already under way before they save.
//	32: POST /api/cv takes the file as file_unless_approved too; sent so, the
//	   file of a CV that is already approved changes nothing and answers 409
//	   with code cv_approved. Sent as file it clears the approval as before.
//	33: while the server sends email, POST /api/outbox/{id}/approve answers
//	   403 for an account whose address is not verified, and the sender marks
//	   such an account's approved entries failed instead of sending them.
//	34: POST /api/answers stores the approval it was sent also for wording
//	   already in the bank, and POST and PATCH /api/answers keep the source
//	   of wording they do not change.
//	35: answering a job's questions or preparing an application never
//	   replaces an approved answer with a draft: a draft for a form an
//	   approved answer does not fit is stored for that job only.
//	36: answering a job's questions or preparing an application answers a
//	   work authorization or sponsorship question from the profile only when
//	   the whole question is one of a closed set of templates that ask that
//	   alone and name no place, and its options, if any, are each exactly
//	   yes or no. Any other question the authorization or sponsorship rule
//	   reads, and any question holding a trigger word (authorization,
//	   sponsorship, visa, permit, eligibility, citizenship, nationality,
//	   immigration, right to work, permanent residence), comes back
//	   unanswered for review whichever rule reads it, with no profile fact
//	   (a skill's years included), similar answer, provider draft or
//	   template wording, unless the user approved an answer to that very
//	   text, which is reused only as approved. Country, city and location
//	   questions are answered from the stored location only when they ask
//	   where the candidate lives or is based, and the current title only by
//	   a whole label or question asking for it. A question one of those
//	   rules reads only in part is left unread, not handed to a later rule,
//	   and takes a saved answer only for its very text, as written.
//	   Without one it comes back unanswered, as a location gate does,
//	   with no provider draft or template wording.
//	   A location gate is answered only when the whole question is a list
//	   of places the software knows or the candidate's own city or country,
//	   where a comma beside a city narrows ("Paris, France" is one place),
//	   "and" joins nothing and an empty part makes it no list ("Portland,
//	   OR"), and only when reading it place by place gives the same answer;
//	   it never takes an answer approved for another gate. Approving, taking
//	   for sending or posting an application prepared earlier is refused
//	   when it answers a question that is the user's to answer any other
//	   way, carries a similar answer to a location gate, or carries, to any
//	   question, a profile answer other than the one the profile gives
//	   today: prepare it again. Approving and posting wait for a profile
//	   write in progress; the sender leaves that user's entries for a later
//	   round and takes the next user's.
//	37: a question is answered from the profile, and filed under such a
//	   fact's question_key, only when the whole of it is a label for that
//	   fact ("E-mail address") or asks for the candidate's own value; one
//	   that only shares words with it, in any language, has no key and is
//	   left for review as a question no rule reads is, and the remote-work
//	   preference follows the same rule. Work
//	   authorization, sponsorship, residence and current title questions
//	   are read as at contract 36, and none is answered from the profile
//	   when it holds letters outside ASCII, a location gate apart.
//	   Approving an outbox entry is refused (409) while it carries a
//	   profile answer to a question no longer read that way, or an answer
//	   reused by kind (bank_similar) to a question that lost its key to
//	   this rule, and the sender sends neither.
//	38: the discovery settings and each source carry version, raised by every
//	   edit; a PUT naming another version than the stored one changes nothing
//	   and answers 409 with code discovery_changed. A PUT without version
//	   saves as before. An edit of a source keeps the last crawl's error
//	   unless it changes the provider, identifier or queries.
//	39: POST /api/account/verification answers 503 when the email cannot be
//	   queued, and the earlier link keeps working. It used to answer 202 and
//	   retire that link.
//	40: POST /api/outbox/{id}/cv (a browser session only) attaches the CV the
//	   user chooses, named with the version of the entry they saw (409 with
//	   code outbox_changed when it changed since), and withdraws an approval
//	   given with another CV. Preparing the application again keeps a chosen
//	   CV (cv_decision "chosen"), and says so in a notice when it replaces
//	   any other. A job whose kind of role is unknown blocks approval until
//	   the user chooses its CV, for entries prepared before too. GET /api/cv
//	   takes offset, to read past its first 100. cv also carries label,
//	   role_family and fingerprint (the file's SHA-256), a sent entry carries
//	   sent_cv, the file it was sent with (empty fields: the form took no
//	   CV), and an application history entry's
//	   cv carries that file's fingerprint; both outlast the CV itself.
//	41: a rejected answer sent to POST /api/extractions no longer replaces
//	   an accepted one for the same text. It also takes a failure, with the
//	   model and prompt_version it happened with, in place of the answer (409
//	   when either changed since), and GET /api/extractions/pending leaves
//	   that posting out for seven days, or until its text, the model or the
//	   prompt changes. The list takes after, from the next of the page before.
//	42: the current employer's name is answered from the profile only when
//	   the roles marked current name one company; otherwise only from an
//	   answer the user approved for it, in this wording or another, and
//	   never by a provider. Any other question that mentions the current
//	   company, employer or organisation, its notice period apart, has no
//	   question_key and takes only the user's approved answer to its very
//	   text: no profile fact, no answer to another question, no draft and
//	   no template wording, and its answer is given to no other question.
//	   An outbox entry prepared earlier that carries another answer to
//	   such a question, optional ones included, is refused (409) as at 36.
//	   Neither the CV nor the cover letter fills such a question, and the
//	   employer's name takes only an option with the same text.
//	43: an answer to a "select all that apply" question lists the options
//	   it selects in selections, one by one, and answer is their text for
//	   reading. An option is selected by its own text, case and spacing
//	   apart; an answer that names one the form does not offer, or that
//	   can be read as more than one set of options, and any answer when
//	   the options are not known, is left to the user, never shortened.
//	   An outbox entry prepared earlier that keeps such an answer only
//	   as text is refused (409) as at 36. The current employer's name is
//	   always one option, so neither rule touches it.
//	44: applying or restoring a profile repair that replaces facts holds back
//	   the applications not sent yet: they go back to needs_review with a
//	   blocker until they are prepared again, and an approval is withdrawn.
//	   A tailored CV from before it is not picked for an application by
//	   itself. POST /api/profile/repairs also takes changes instead of a
//	   source CV, and a decision to apply may name the fields to apply.
//	45: preparing an application keeps a cover letter and answers whose
//	   corrected wording the user accepted, and writes no letter, with a
//	   blocker saying why, from a profile whose name or titles are a CV
//	   section's heading, dates or no words; POST /api/jobs/{id}/generate
//	   answers 409 with that reason. POST /api/outbox/{id}/corrections
//	   proposes such wording for an entry at its version (409 with code
//	   outbox_changed when it changed since), and changes nothing else; only
//	   a browser session accepts or declines it. Entries carry corrections,
//	   and correction as the source of a letter or an answer.
//	46: the employer's page decides over the aggregator that listed a
//	   posting: preparing an application, or reporting the posting gone,
//	   no longer closes it for the aggregator's 404 while that page
//	   answers, and neither takes a sign-in page or a bot check for the
//	   posting.
//	47: a job already applied to, here or by an earlier application to the
//	   same posting on a known employer board, is not composed, approved or
//	   sent (409); GET /api/jobs/{id} says why in earlier_application.
//	48: an application of a job the user's rules refuse takes no other CV
//	   (409), as it takes no approval.
//	49: POST /api/cv/{id}/approve refuses (409) a tailored CV that states
//	   what neither the profile nor the CV it was written from does, or whose
//	   dates or years they contradict, or whose parts were not stored;
//	   approving and sending an application that carries such a CV is
//	   refused too, it is not reused, and preparing an application with it
//	   names the reason in blockers. GET /api/cv/{id} says of a tailored CV
//	   what it changed, line by line with the evidence, in changes. A
//	   drafted summary keeps only the sentences the facts back.
//	50: a question in one of a closed set of German wordings has a key: a
//	   language at a level (language_level, "Sprichst du Deutsch auf B2/C1
//	   Niveau?"), a location gate (located_in, "Hast du einen festen
//	   Wohnsitz in Deutschland?") and how the user found the employer
//	   (referral_source). The first is answered yes or no from a level the
//	   profile states for that language, or from the answer approved for its
//	   very text. A stored yes or no to a German question is worded "Ja" or
//	   "Nein", and an approved "Yes" or "No" takes the option "Ja" or "Nein",
//	   and the other way round. An answer reused by kind for free text comes
//	   from a question in the same language, English or German.
//	51: the stored work authorization statement answers "Yes" to an
//	   authorization question, and "No" to a sponsorship question, only
//	   when nothing else in it denies or limits that, or is a word the
//	   software does not know there: "Not authorized to work" answered
//	   "Yes". Such a statement leaves a question with options to the user or
//	   to their approved answer to its very text, and an outbox entry
//	   prepared earlier with that answer is refused (409) as at 36.
//	52: a work authorization statement that denies or limits anything leaves
//	   the sponsorship question to the user too ("Requires sponsorship"),
//	   and one about the present ("Currently, no sponsorship required") says
//	   nothing of the future. An outbox entry that carries an answer to a
//	   similar question is refused (409) while the statement leaves its
//	   question open, and a draft to an authorization or sponsorship
//	   question is approved for its very text only.
//
// Additions at contract 48: GET /api/outbox/{id} carries review: the status
// recorded for the application, whether the job is rejected now, every reason
// beside its blockers and a closed posting an approval would be refused for,
// the fields that take only the user's saved answer, how each stored draft
// stands and when it was last changed, and whether a failed application may
// have reached the employer. earlier_application is said of an open entry too.
// PATCH /api/answers/{id} takes updated_at, and is a 409 when the answer
// changed since; and outbox, the id, version and field of the application a
// draft is approved from, and is a 409 with code outbox_changed when that
// application no longer carries it so.
//
// Additions at contract 47: GET /api/jobs/{id} names the user's other open
// listings of the same posting in other_listings.
//
// Additions at contract 46: jobs carry last_checked_at, verified_at and
// check_problem: the latest check of the posting's link, the last one that got
// an answer, and why the latest got none. closed_by_listing marks a job that
// only the site that listed it says is gone. GET /api/jobs/{id} lists
// earlier_closures, the times the posting had closed and reopened. Preparing
// an application for a closed posting is refused with code job_closed.
//
// Additions at contract 44: GET /api/applications/{id}/timeline lists what
// happened to an application, the newest limit (1 to 200) events of total.
//
// Additions at contract 44: the CV of an application_history entry says in state
// whether it can be used again, its role_family and a newer version. POST
// /api/outbox/{id}/cv takes earlier_application, the history entry whose CV to use
// again, and is a 409 unless it was sent with that CV, unchanged and approved.
//
// Additions at contract 44: POST /api/application-history/{id}/outcomes adds
// what later became of an imported application. The list shows the import as
// it was, its outcomes and the latest one (latest_status, latest_outcome_at,
// outcome_unclear), which application_history entries of a job carry too.
//
// Additions at contract 43: GET /api/privacy (no sign-in) says who runs the
// server, what it stores and who receives it; GET /api/account/export and
// DELETE /api/account (a browser session only) download everything stored for
// the account and delete it, the latter once the body repeats its email (422).
//
// Additions at contract 43: GET /api/cv/{id}/import lists what importing the CV
// would write, each item new, a change, likely a duplicate or there already,
// with a fingerprint. POST takes the keys of the chosen items with it, writes
// only those, and is a 409 when the profile or the CV changed since (400 for a
// key the review does not have). Without items it works as before.
//
// Additions at contract 40: the notification feed also carries the kind
// handed_back, an application the sender gave back to the user; and GET
// /api/answers names the job (id, slug, title, company) a job-only answer is
// for; and DELETE /api/profile/repairs/{id} (a browser session only)
// deletes a rejected or restored repair, 409 for any other.
//
// Additions at contract 13: reading the notification feed opens due quiet
// reminders; POST /api/applications/{id}/follow-up (403 for an unverified
// account where verification is required) saves a draft, and POST
// /api/applications/{id}/dismiss-follow-up dismisses the reminder. GET
// /api/applications/{id} includes follow_ups; GET/PUT /api/account/settings
// expose quiet_application_days. GET /api/application-history and POST
// /api/application-history/import read and add private external history.
// These routes and fields do not raise Contract.
const Contract = 52

// FilterChangedCode is the code of the 409 a filter save gets when the preset
// changed after the version it names.
const FilterChangedCode = "filter_changed"

// DiscoveryChangedCode is the code of the 409 an edit of the discovery
// settings or a source gets when they changed after the version it names.
const DiscoveryChangedCode = "discovery_changed"

// OutboxChangedCode is the code of the 409 an approval gets when the entry was
// prepared again after the version it names.
const OutboxChangedCode = "outbox_changed"

// CVApprovedCode is the code of the 409 an upload as file_unless_approved
// gets for the file of a CV the user already approved.
const CVApprovedCode = "cv_approved"

// NotRescored is the answer when a profile, exclusion or filter change was
// saved but scoring the matches again failed or could not be confirmed, and
// NotRescoredCode is its code in the answer, for a client that words it itself.
const (
	NotRescored     = "The change was saved, but your matches may not be re-scored. Save your profile again to re-score them."
	NotRescoredCode = "not_rescored"
)

// errNotRescored marks that failure, so every route answers it the same way.
var errNotRescored = errors.New("matches not re-scored")

// ApprovalNeedsSession is the refusal an agent token gets from the approve route.
const ApprovalNeedsSession = "Approve applications in the web app: approving one is your consent to send it, which an agent token cannot give."

// CVChoiceNeedsSession is the refusal an agent token gets from the CV choice route.
const CVChoiceNeedsSession = "Choose an application's CV in the web app: which CV an employer gets is your decision, which an agent token cannot make."

// RepairNeedsSession is the refusal an agent token gets from the routes that decide on a repair or delete one.
const RepairNeedsSession = "Review profile repairs in the web app: applying, rejecting, restoring or deleting one is your decision, which an agent token cannot make."

type Server struct {
	Store       *store.Store
	Discovery   *discovery.Service
	LLM         *llm.Client
	ModelBudget time.Duration
	ATS         *ats.Reader
	Secret      string
	TokenTTL    time.Duration
	FrontendURL string
	// ExtractionModel is empty when posting extraction is off.
	ExtractionModel string
	// ExtractionScoring is shadow, on or empty.
	ExtractionScoring string
	// rescoreTimeout replaces the one minute a re-score may take, in tests.
	rescoreTimeout time.Duration
	// pendingJobs replaces the store's pending list in tests.
	pendingJobs func(ctx context.Context, model, promptVersion, after string, limit int) (jobs []models.PendingExtraction, next string, err error)
	// extractionShown replaces reading the extraction a match was scored with, in tests.
	extractionShown func(ctx context.Context, userID, jobID string) (*models.Extraction, error)
	// extractionCounts replaces the store's summary in tests.
	extractionCounts func(ctx context.Context, userID, model, promptVersion string) (models.ExtractionSummary, error)
	// Google is nil unless sign-in with Google is configured. GoogleSignup
	// lets it create an account for someone who has none.
	Google       *auth.OIDC
	GoogleSignup bool
	handoff      *auth.Handoff
	// Sender sends approved outbox entries; nil when sending is off.
	Sender interface{ Kick() }

	// Registration is config.RegistrationInvite (also when empty), Open or
	// Closed; AdminEmails may manage invites; ClientIPHeader is
	// config.Config's, the proxy header rate limits read the address from.
	Registration string
	AdminEmails  []string
	// UserAgentTokens is what agent tokens members may hold and use:
	// TokensOff (the default), TokensRead or TokensWrite. Admins hold any.
	UserAgentTokens string
	ClientIPHeader  string
	// Mailer sends verification and reset emails; nil sends nothing, and
	// then no account has to verify its address.
	Mailer mailer.Sender
	// Privacy is what the operator says about itself on the privacy page.
	Privacy config.PrivacyConfig
	// AIRecipients is who the AI client sends text to, for the same page.
	AIRecipients []llm.Recipient

	limits *authLimits
	// exporting holds the accounts with a download of their data running.
	exportMu  sync.Mutex
	exporting map[string]bool
	// exportData replaces the store's export in tests.
	exportData func(ctx context.Context, userID string, w io.Writer) error

	mailJobs   chan mailJob
	mailCtx    context.Context
	cancelMail context.CancelFunc
	mailDone   sync.WaitGroup
	// mailMu guards the two below, and taking a job together with them.
	mailMu      sync.Mutex
	mailBusy    int
	mailStopped bool

	// Tests wait on background work that outlives its request.
	background sync.WaitGroup
}

func (s *Server) Handler() http.Handler {
	if s.limits == nil {
		s.limits = newAuthLimits()
	}
	if s.mailJobs == nil {
		s.startMail()
	}
	auth.PrepareLogin()
	m := http.NewServeMux()
	m.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, map[string]any{"status": "ok", "contract": Contract, "sending": s.Sender != nil})
	})
	m.HandleFunc("GET /api/privacy", s.privacy)
	m.HandleFunc("POST /api/auth/register", s.register)
	m.HandleFunc("POST /api/auth/login", s.login)
	m.HandleFunc("GET /api/auth/registration", s.registration)
	s.handoff = auth.NewHandoff()
	m.HandleFunc("GET /api/auth/providers", s.authProviders)
	m.HandleFunc("GET /api/auth/google/start", s.googleStart)
	m.HandleFunc("GET /api/auth/google/callback", s.googleCallback)
	m.HandleFunc("POST /api/auth/google/exchange", s.googleExchange)
	m.HandleFunc("POST /api/auth/verify-email", s.verifyEmail)
	m.HandleFunc("POST /api/auth/register/confirm", s.confirmSignUp)
	m.HandleFunc("POST /api/auth/password-reset", s.requestPasswordReset)
	m.HandleFunc("POST /api/auth/password-reset/confirm", s.confirmPasswordReset)
	// p: any authenticated caller. w: agent tokens need the write scope.
	// session: browser logins only, so a leaked agent token cannot mint
	// siblings or revoke itself. consent: browser logins only too, because
	// approving an application is the user's consent to send it, which no
	// agent gives, whatever its scopes.
	// A Server without a store (some tests) checks signatures only.
	var accounts auth.TokenVerifier
	if s.Store != nil {
		accounts = s.Store
	}
	p := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, s.agentPolicy(false, h))
	}
	w := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, auth.RequireScope(auth.ScopeWrite, s.agentPolicy(true, h)))
	}
	// ap and aw: admins only (#128), signed in or through their agent tokens,
	// so an admin's MCP server keeps running discovery; aw also needs the
	// write scope. With no ADMIN_EMAILS every account passes.
	ap := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, s.adminOnly(needsAdmin, h))
	}
	aw := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, auth.RequireScope(auth.ScopeWrite, s.adminOnly(needsAdmin, h)))
	}
	session := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, auth.RequireSession("Use the web app to manage agent tokens.", h))
	}
	consent := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, auth.RequireSession(ApprovalNeedsSession, h))
	}
	// repair: browser logins only. An agent may propose a profile repair, but
	// applying, rejecting, restoring or deleting one is the user's own decision.
	repair := func(h http.HandlerFunc) http.Handler {
		return w(auth.RequireSession(RepairNeedsSession, h).ServeHTTP)
	}
	// wording: browser logins only. An agent may propose what an employer reads;
	// using it is the user's own decision.
	wording := func(h http.HandlerFunc) http.Handler {
		return w(auth.RequireSession(CorrectionNeedsSession, h).ServeHTTP)
	}
	// admin: browser logins of the accounts ADMIN_EMAILS names, for invites.
	admin := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, auth.RequireSession("Use the web app to manage invites.", s.requireAdmin(h)))
	}
	// account: browser logins only, so a leaked agent token can neither take
	// everything the account holds nor delete it.
	account := func(h http.HandlerFunc) http.Handler {
		return auth.Middleware(s.Secret, accounts, auth.RequireSession(AccountNeedsSession, h))
	}
	m.Handle("GET /api/account/export", account(s.exportAccount))
	m.Handle("DELETE /api/account", account(s.deleteAccount))
	m.Handle("POST /api/account/verification", w(s.resendVerification))
	m.Handle("GET /api/ai/status", ap(s.aiStatus))
	m.Handle("GET /api/me", p(s.me))
	m.Handle("GET /api/answers", p(s.listAnswers))
	m.Handle("POST /api/answers", w(s.saveAnswer))
	m.Handle("PATCH /api/answers/{id}", w(s.updateAnswer))
	m.Handle("DELETE /api/answers/{id}", w(s.deleteAnswer))
	m.Handle("POST /api/jobs/{id}/answers", w(s.requireVerified(s.resolveJobAnswers)))
	m.Handle("POST /api/cv", w(s.uploadCV))
	m.Handle("GET /api/cv", p(s.listCVs))
	m.Handle("GET /api/cv/{id}", p(s.getCV))
	m.Handle("GET /api/cv/{id}/file", p(s.downloadCV))
	m.Handle("POST /api/cv/{id}/approve", w(s.approveCV))
	m.Handle("GET /api/cv/{id}/import", p(s.reviewCVImport))
	m.Handle("POST /api/cv/{id}/import", w(s.importCV))
	m.Handle("DELETE /api/cv/{id}", w(s.deleteCV))
	m.Handle("POST /api/jobs/{id}/cv", w(s.requireVerified(s.cvForJob)))
	m.Handle("POST /api/jobs/{id}/compose", w(s.requireVerified(s.compose)))
	m.Handle("GET /api/outbox", p(s.listOutbox))
	m.Handle("GET /api/outbox/{id}", p(s.getOutboxEntry))
	m.Handle("POST /api/outbox/{id}/approve", consent(s.requireVerified(s.approveOutboxEntry)))
	m.Handle("POST /api/outbox/{id}/cv", w(auth.RequireSession(CVChoiceNeedsSession, http.HandlerFunc(s.chooseOutboxCV)).ServeHTTP))
	m.Handle("POST /api/outbox/{id}/cancel", w(s.cancelOutboxEntry))
	m.Handle("POST /api/outbox/{id}/corrections", w(s.proposeCorrection))
	m.Handle("POST /api/outbox/{id}/corrections/{correction}/accept", wording(s.acceptCorrection))
	m.Handle("POST /api/outbox/{id}/corrections/{correction}/decline", wording(s.declineCorrection))
	m.Handle("POST /api/profile/repairs", w(s.proposeProfileRepair))
	m.Handle("GET /api/profile/repairs", p(s.listProfileRepairs))
	m.Handle("GET /api/profile/repairs/{id}", p(s.getProfileRepair))
	m.Handle("POST /api/profile/repairs/{id}/decision", repair(s.decideProfileRepair))
	m.Handle("DELETE /api/profile/repairs/{id}", repair(s.deleteProfileRepair))
	m.Handle("GET /api/profile", p(s.getProfile))
	m.Handle("PUT /api/profile", w(s.putProfile))
	m.Handle("GET /api/experiences", p(s.listExperiences))
	m.Handle("POST /api/experiences", w(s.addExperience))
	m.Handle("DELETE /api/experiences/{id}", w(s.deleteExperience))
	m.Handle("GET /api/skills", p(s.listSkills))
	m.Handle("GET /api/skills/suggestions", p(s.skillSuggestions))
	m.Handle("POST /api/skills", w(s.addSkill))
	m.Handle("DELETE /api/skills/{id}", w(s.deleteSkill))
	m.Handle("GET /api/projects", p(s.listProjects))
	m.Handle("POST /api/projects", w(s.addProject))
	m.Handle("DELETE /api/projects/{id}", w(s.deleteProject))
	m.Handle("GET /api/blacklist", p(s.listBlacklist))
	m.Handle("POST /api/blacklist", w(s.addBlacklist))
	m.Handle("DELETE /api/blacklist/{id}", w(s.deleteBlacklist))
	m.Handle("GET /api/filters", p(s.listFilters))
	m.Handle("POST /api/filters", w(s.saveFilter))
	m.Handle("PUT /api/filters/{id}", w(s.saveFilter))
	m.Handle("DELETE /api/filters/{id}", w(s.deleteFilter))
	m.Handle("GET /api/jobs", p(s.listJobs))
	m.Handle("POST /api/jobs/find", w(s.findJobs))
	m.Handle("GET /api/catalog/summary", p(s.catalogSummary))
	m.Handle("POST /api/jobs", w(s.importJob))
	m.Handle("GET /api/jobs/{id}", p(s.getJob))
	m.Handle("POST /api/jobs/{id}/report", w(s.reportJob))
	m.Handle("DELETE /api/jobs/{id}/report", w(s.withdrawReport))
	m.Handle("POST /api/jobs/{id}/generate", w(s.requireVerified(s.generate)))
	m.Handle("GET /api/matches", p(s.listMatches))
	m.Handle("GET /api/matches/{id}", p(s.getMatch))
	m.Handle("GET /api/application-history", p(s.listExternalHistory))
	m.Handle("POST /api/application-history/import", w(s.importExternalHistory))
	m.Handle("POST /api/application-history/{id}/outcomes", w(s.addExternalOutcome))
	m.Handle("GET /api/applications", p(s.listApplications))
	m.Handle("POST /api/applications", w(s.createApplication))
	m.Handle("GET /api/applications/{id}", p(s.getApplication))
	m.Handle("GET /api/applications/{id}/interview-prep", p(s.prepareInterview))
	m.Handle("GET /api/applications/{id}/timeline", p(s.applicationTimeline))
	m.Handle("PATCH /api/applications/{id}", w(s.updateApplication))
	m.Handle("POST /api/applications/{id}/follow-up", w(s.requireVerified(s.draftFollowUp)))
	m.Handle("POST /api/applications/{id}/dismiss-follow-up", w(s.dismissQuietApplication))
	m.Handle("GET /api/dashboard", p(s.dashboard))
	m.Handle("GET /api/notifications", p(s.listNotifications))
	m.Handle("GET /api/account/settings", p(s.accountSettings))
	m.Handle("PUT /api/account/settings", w(s.saveAccountSettings))
	m.Handle("GET /api/discovery/settings", ap(s.discoverySettings))
	m.Handle("PUT /api/discovery/settings", aw(s.saveDiscoverySettings))
	m.Handle("GET /api/discovery/sources", ap(s.discoverySources))
	m.Handle("POST /api/discovery/sources", aw(s.addDiscoverySource))
	m.Handle("PUT /api/discovery/sources/{id}", aw(s.updateDiscoverySource))
	m.Handle("POST /api/discovery/validate", ap(s.validateDiscoverySource))
	m.Handle("DELETE /api/discovery/sources/{id}", aw(s.deleteDiscoverySource))
	m.Handle("GET /api/discovery/runs", ap(s.discoveryRuns))
	m.Handle("POST /api/discovery/run", aw(s.requireVerified(s.runDiscovery)))
	m.Handle("POST /api/discovery/recommended", aw(s.requireVerified(s.runRecommendedDiscovery)))
	m.Handle("GET /api/discovery/suggestions", ap(s.boardSuggestions))
	m.Handle("POST /api/discovery/detect", ap(s.detectBoard))
	m.Handle("GET /api/extractions/pending", ap(s.pendingExtractions))
	m.Handle("GET /api/extractions/summary", ap(s.extractionSummary))
	m.Handle("POST /api/extractions", aw(s.saveExtraction))
	m.Handle("POST /api/jobs/{id}/outbound", w(s.outbound))
	m.Handle("GET /api/tokens", session(s.listTokens))
	m.Handle("POST /api/tokens", session(s.requireVerified(s.createToken)))
	m.Handle("DELETE /api/tokens/{id}", session(s.revokeToken))
	// Linking adds a lasting way in, which a password reset does not remove,
	// so it waits for a verified address.
	m.Handle("POST /api/auth/google/link", session(s.requireVerified(s.googleLink)))
	m.Handle("GET /api/invites", admin(s.listInvites))
	m.Handle("POST /api/invites", admin(s.createInvite))
	m.Handle("DELETE /api/invites/{id}", admin(s.deleteInvite))
	handler := s.cors(m)
	if s.ModelBudget <= 0 {
		return handler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := llm.WithDeadline(r.Context(), time.Now().Add(s.ModelBudget))
		handler.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", s.FrontendURL)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
		// The web job list reads how many jobs match from this header.
		w.Header().Set("Access-Control-Expose-Headers", "X-Total-Count")
		w.Header().Set("Vary", "Origin")
		// Redeeming a Google handoff code needs its binding cookie, so the
		// web app sends these two with credentials. No other route reads a
		// cookie.
		if r.URL.Path == "/api/auth/google/exchange" || r.URL.Path == "/api/auth/google/link" {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	// Invite is the sign-up code; login ignores it.
	Invite string `json:"invite"`
}

// register and login are rate-limited by client address before the body is
// read and by email after, both before any bcrypt work.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if limited(w, s.limits.registerIP, s.clientIP(r)) {
		return
	}
	var x credentials
	if !decode(w, r, &x) {
		return
	}
	x.Email = strings.TrimSpace(strings.ToLower(x.Email))
	// A bare address only: "Name <a@b>" would count, and be stored, apart
	// from the same mailbox.
	byEmail := s.verificationRequired()
	if a, err := mail.ParseAddress(x.Email); err != nil || a.Address != x.Email || (!byEmail && len(x.Password) < 8) {
		if byEmail {
			problem(w, 422, "Enter a valid email.")
		} else {
			problem(w, 422, "Enter a valid email and a password of at least 8 characters.")
		}
		return
	}
	if limited(w, s.limits.registerEmail, emailKey(x.Email)) {
		return
	}
	if err := s.checkSignUp(r.Context(), x.Invite); err != nil {
		if !signUpRefused(w, err) {
			internal(w, err)
		}
		return
	}
	// While the server sends email, the emailed link creates the account,
	// with the password chosen there, and a taken address gets a notice
	// instead, both after this answer: the answer, its timing and a sign-in
	// before the link are alike either way, and a password given here is
	// ignored.
	if byEmail {
		email, invite := x.Email, ""
		if s.registrationMode() == config.RegistrationInvite {
			invite = x.Invite
		}
		s.enqueue(func(ctx context.Context) { s.sendSignUp(ctx, email, invite) })
		write(w, 202, map[string]string{"status": signUpRequested})
		return
	}
	hash, err := auth.Hash(x.Password)
	if err != nil {
		problem(w, 422, passwordTooLong)
		return
	}
	u, err := s.createAccount(r.Context(), x.Email, hash, x.Invite)
	if signUpRefused(w, err) {
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	tok, _ := auth.Token(u.ID, u.Email, s.Secret, s.TokenTTL)
	write(w, 201, map[string]any{"token": tok, "user": u})
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if limited(w, s.limits.loginIP, s.clientIP(r)) {
		return
	}
	var x credentials
	if !decode(w, r, &x) {
		return
	}
	email := strings.TrimSpace(strings.ToLower(x.Email))
	if limited(w, s.limits.loginEmail, emailKey(email)) {
		return
	}
	// An unknown email runs bcrypt too and gets the same answer, so neither
	// the time nor the text tells whether it has an account.
	// The generation comes from the same read as the hash, so a reset that
	// lands after the password check still ends this session.
	u, hash, generation, err := s.Store.Credentials(r.Context(), email)
	if !auth.CheckLogin(hash, err == nil, x.Password) {
		problem(w, 401, "Invalid email or password.")
		return
	}
	s.limits.loginEmail.Reset(emailKey(email))
	tok, _ := auth.SessionToken(u.ID, u.Email, generation, s.Secret, s.TokenTTL)
	write(w, 200, map[string]any{"token": tok, "user": u})
}

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	x, err := s.Store.Profile(r.Context(), auth.UserID(r.Context()))
	respond(w, x, err)
}

// profileInvalid is a profile save refused with 422; nothing is saved.
type profileInvalid string

func (e profileInvalid) Error() string { return string(e) }

func validEmail(email string) error {
	if email == "" {
		return nil
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return profileInvalid("Profile email is invalid.")
	}
	return nil
}

func validNumbers(x *models.Profile) error {
	if x.YearsExperience < 0 || x.SalaryExpectation < 0 || x.RateExpectation < 0 {
		return profileInvalid("Experience and compensation values cannot be negative.")
	}
	return nil
}

func normalizeSeniorities(x *models.Profile) error {
	if len(x.Seniorities) == 0 && strings.TrimSpace(x.Seniority) != "" {
		x.Seniorities = []string{x.Seniority}
	}
	allowedSeniorities := map[string]bool{"intern": true, "junior": true, "mid": true, "senior": true, "lead": true, "staff": true, "principal": true, "manager": true, "director": true}
	seenSeniorities := map[string]bool{}
	normalizedSeniorities := make([]string, 0, len(x.Seniorities))
	for _, value := range x.Seniorities {
		value = strings.ToLower(strings.TrimSpace(value))
		if !allowedSeniorities[value] {
			return profileInvalid("Choose one or more valid seniority levels.")
		}
		if !seenSeniorities[value] {
			seenSeniorities[value] = true
			normalizedSeniorities = append(normalizedSeniorities, value)
		}
	}
	x.Seniorities = normalizedSeniorities
	x.Seniority = ""
	if len(x.Seniorities) > 0 {
		x.Seniority = x.Seniorities[0]
	}
	return nil
}

// decodeProfile reads a profile body the way decode does: one JSON value of
// known fields, decoded onto whatever v already holds.
func decodeProfile(body []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// putProfile changes only the fields its body names, on top of the profile as
// it stands under the profile lock, so a page loaded before a CV import or
// another save keeps what they wrote. A whole profile replaces every field.
func (s *Server) putProfile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	body, err := io.ReadAll(r.Body)
	if err == nil {
		err = decodeProfile(body, &models.Profile{})
	}
	if err != nil {
		problem(w, 400, "Invalid JSON request: "+err.Error())
		return
	}
	// Which fields the body sent with a value, matched as the decoder matches
	// keys; null leaves a text field as it is, so it counts as not sent.
	var sent struct {
		Email       json.RawMessage `json:"email"`
		Seniority   json.RawMessage `json:"seniority"`
		Seniorities json.RawMessage `json:"seniorities"`
	}
	_ = json.NewDecoder(bytes.NewReader(body)).Decode(&sent)
	given := func(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
	saved, err := s.Store.UpdateProfile(r.Context(), auth.UserID(r.Context()), func(x *models.Profile) error {
		email := x.Email
		if err := decodeProfile(body, x); err != nil {
			return err
		}
		// Checked when sent or changed: a repeated key can change it and still end in null.
		if x.Email != "" && (given(sent.Email) || x.Email != email) {
			if err := validEmail(x.Email); err != nil {
				return err
			}
		}
		if err := validNumbers(x); err != nil {
			return err
		}
		x.DesiredTitles = nonNil(x.DesiredTitles)
		switch {
		case len(sent.Seniorities) > 0 && !given(sent.Seniority):
			x.Seniority = "" // the list alone decides
		case len(sent.Seniorities) == 0 && given(sent.Seniority):
			x.Seniorities = nil // a single level alone replaces the list
		}
		if err := normalizeSeniorities(x); err != nil {
			return err
		}
		x.Certifications = nonNil(x.Certifications)
		x.Languages = nonNil(x.Languages)
		x.WorkPreference = nonNil(x.WorkPreference)
		x.PreferredCountries = nonNil(x.PreferredCountries)
		x.PreferredTimezones = nonNil(x.PreferredTimezones)
		x.IndustryPreferences = nonNil(x.IndustryPreferences)
		return nil
	})
	var invalid profileInvalid
	if errors.As(err, &invalid) {
		problem(w, 422, string(invalid))
		return
	}
	if err == nil {
		err = s.reevaluateJobs(r)
	}
	if err == nil {
		write(w, 200, saved)
	} else {
		internal(w, err)
	}
}
func (s *Server) listExperiences(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Experiences(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) addExperience(w http.ResponseWriter, r *http.Request) {
	var x models.WorkExperience
	if !decode(w, r, &x) {
		return
	}
	if strings.TrimSpace(x.Company) == "" || strings.TrimSpace(x.Title) == "" {
		problem(w, 422, "Company and title are required.")
		return
	}
	e := s.saveCompanies(r, func(ctx context.Context, uid string) (e error) {
		x, e = s.Store.AddExperience(ctx, uid, x)
		return e
	})
	if e == nil {
		e = s.reevaluateJobs(r)
	}
	respondCreated(w, x, e)
}
func (s *Server) deleteExperience(w http.ResponseWriter, r *http.Request) {
	s.deleteAndReevaluate(w, r, "work_experiences", "Experience not found.")
}
func (s *Server) listSkills(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Skills(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}

// suggestionSample is how many of the user's best matches are read to count
// which technologies postings ask for. Enough to rank by demand, small enough
// to answer while the user is typing.
const suggestionSample = 150

func (s *Server) skillSuggestions(w http.ResponseWriter, r *http.Request) {
	ctx, uid := r.Context(), auth.UserID(r.Context())
	skills, err := s.Store.Skills(ctx, uid)
	if err != nil {
		respond(w, nil, err)
		return
	}
	held := make([]string, 0, len(skills))
	for _, skill := range skills {
		held = append(held, skill.Name)
	}
	fromCV, err := s.Store.BaseCVTechnologies(ctx, uid)
	if err != nil {
		respond(w, nil, err)
		return
	}
	texts, err := s.Store.MatchTexts(ctx, uid, suggestionSample)
	respond(w, answers.SuggestSkills(held, fromCV, texts), err)
}
func (s *Server) addSkill(w http.ResponseWriter, r *http.Request) {
	var x models.Skill
	if !decode(w, r, &x) {
		return
	}
	if strings.TrimSpace(x.Name) == "" || x.Years < 0 {
		problem(w, 422, "Skill name is required and years cannot be negative.")
		return
	}
	x, e := s.Store.AddSkill(r.Context(), auth.UserID(r.Context()), x)
	if e == nil {
		e = s.reevaluateJobs(r)
	}
	respondCreated(w, x, e)
}
func (s *Server) deleteSkill(w http.ResponseWriter, r *http.Request) {
	s.deleteAndReevaluate(w, r, "skills", "Skill not found.")
}
func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Projects(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) addProject(w http.ResponseWriter, r *http.Request) {
	var x models.Project
	if !decode(w, r, &x) {
		return
	}
	if strings.TrimSpace(x.Name) == "" {
		problem(w, 422, "Project name is required.")
		return
	}
	x.Skills = nonNil(x.Skills)
	x, e := s.Store.AddProject(r.Context(), auth.UserID(r.Context()), x)
	if e == nil {
		e = s.reevaluateJobs(r)
	}
	respondCreated(w, x, e)
}
func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	s.deleteAndReevaluate(w, r, "projects", "Project not found.")
}
func (s *Server) listBlacklist(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Blacklist(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) addBlacklist(w http.ResponseWriter, r *http.Request) {
	var x models.BlacklistEntry
	if !decode(w, r, &x) {
		return
	}
	if strings.TrimSpace(x.CompanyName) == "" {
		problem(w, 422, "Company name is required.")
		return
	}
	e := s.saveCompanies(r, func(ctx context.Context, uid string) (e error) {
		x, e = s.Store.AddBlacklist(ctx, uid, x)
		return e
	})
	if e == nil {
		e = s.reevaluateJobs(r)
	}
	respondCreated(w, x, e)
}
func (s *Server) deleteBlacklist(w http.ResponseWriter, r *http.Request) {
	s.deleteAndReevaluate(w, r, "company_blacklist", "Excluded company not found.")
}
func (s *Server) deleteAndReevaluate(w http.ResponseWriter, r *http.Request, table, notFoundMessage string) {
	err := s.Store.DeleteOwned(r.Context(), table, auth.UserID(r.Context()), r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		problem(w, 404, notFoundMessage)
		return
	}
	if err == nil {
		err = s.reevaluateJobs(r)
	}
	if err != nil {
		internal(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) listFilters(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Filters(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) saveFilter(w http.ResponseWriter, r *http.Request) {
	var input struct {
		models.FilterPreset
		RejectEligibilityRequirements *bool   `json:"reject_eligibility_requirements"`
		RejectUnlistedLanguages       *bool   `json:"reject_unlisted_languages"`
		HistoryMode                   *string `json:"history_mode"`
		HistoryLookback               *string `json:"history_lookback"`
		HistorySince                  *string `json:"history_since"`
	}
	if !decode(w, r, &input) {
		return
	}
	x := input.FilterPreset
	x.ID = r.PathValue("id")
	if strings.TrimSpace(x.Name) == "" || x.MinSalary < 0 || x.MaxAgeDays < 0 {
		problem(w, 422, "Filter name is required and numeric limits cannot be negative.")
		return
	}
	// Older clients omit rules they cannot represent.
	if r.Method == http.MethodPut && (input.RejectEligibilityRequirements == nil || input.RejectUnlistedLanguages == nil || input.HistoryMode == nil || input.HistoryLookback == nil || input.HistorySince == nil) {
		presets, err := s.Store.Filters(r.Context(), auth.UserID(r.Context()))
		if err != nil {
			internal(w, err)
			return
		}
		found := false
		for _, stored := range presets {
			if stored.ID == x.ID {
				x.RejectEligibilityRequirements = stored.RejectEligibilityRequirements
				x.RejectUnlistedLanguages = stored.RejectUnlistedLanguages
				x.HistoryMode, x.HistoryLookback, x.HistorySince = stored.HistoryMode, stored.HistoryLookback, stored.HistorySince
				found = true
				break
			}
		}
		if !found {
			problem(w, http.StatusNotFound, "Filter not found.")
			return
		}
	}
	if input.RejectEligibilityRequirements != nil {
		x.RejectEligibilityRequirements = *input.RejectEligibilityRequirements
	}
	if input.RejectUnlistedLanguages != nil {
		x.RejectUnlistedLanguages = *input.RejectUnlistedLanguages
	}
	if input.HistoryMode != nil {
		x.HistoryMode = *input.HistoryMode
	}
	if input.HistoryLookback != nil {
		x.HistoryLookback = *input.HistoryLookback
	}
	if input.HistorySince != nil {
		x.HistorySince = *input.HistorySince
	}
	if err := store.ValidateHistoryPolicy(&x); err != nil {
		problem(w, 422, err.Error())
		return
	}
	x.IncludedTitles = nonNil(x.IncludedTitles)
	x.ExcludedTitleWords = nonNil(x.ExcludedTitleWords)
	x.Locations = nonNil(x.Locations)
	x.RemoteTypes = nonNil(x.RemoteTypes)
	x.EmploymentTypes = nonNil(x.EmploymentTypes)
	x.ExcludedIndustries = nonNil(x.ExcludedIndustries)
	x.RequiredSkills = nonNil(x.RequiredSkills)
	x.IncludedTechnologies = nonNil(x.IncludedTechnologies)
	x.ExcludedTechnologies = nonNil(x.ExcludedTechnologies)
	x, e := s.Store.SaveFilter(r.Context(), auth.UserID(r.Context()), x)
	if errors.Is(e, store.ErrFilterChanged) {
		write(w, http.StatusConflict, map[string]string{"error": e.Error(), "code": FilterChangedCode})
		return
	}
	if e == nil {
		e = s.reevaluateJobs(r)
	}
	if r.Method == http.MethodPost {
		respondCreated(w, x, e)
	} else {
		respond(w, x, e)
	}
}
func (s *Server) deleteFilter(w http.ResponseWriter, r *http.Request) {
	s.deleteAndReevaluate(w, r, "filter_presets", "Filter not found.")
}

// saveCompanies runs a save that can add a company to refuse, which rejects that
// company's matches with it. It holds the matching lock, so a pass that read the
// older companies has written its matches before the save and cannot open one
// again after it. The wait can be long, and the save still happens if the client
// goes away meanwhile.
func (s *Server) saveCompanies(r *http.Request, save func(ctx context.Context, uid string) error) error {
	uid := auth.UserID(r.Context())
	defer s.Discovery.LockMatching(uid)()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	return save(ctx, uid)
}

// reevaluateJobs re-scores every match after a profile change. The change is
// already saved when this runs, so the re-score must finish even if the client
// goes away: a page reload mid-request would otherwise leave every match scored
// against the old profile.
func (s *Server) reevaluateJobs(r *http.Request) error {
	// After the change is stored and before reading it back, so a catalog
	// pass that read the old exclusions cannot save after this one. The
	// deadline starts once the lock is held, so waiting for a long pass
	// cannot leave this repair without time to run.
	defer s.Discovery.LockMatching(auth.UserID(r.Context()))()
	timeout := s.rescoreTimeout
	if timeout == 0 {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
	defer cancel()
	if err := s.rescore(ctx, auth.UserID(ctx)); err != nil {
		// The change is saved either way, and the caller must say so.
		return fmt.Errorf("%w: %v", errNotRescored, err)
	}
	return nil
}

func (s *Server) rescore(ctx context.Context, uid string) error {
	profile, err := s.Store.Profile(ctx, uid)
	if err != nil {
		return err
	}
	blacklist, err := s.Store.Blacklist(ctx, uid)
	if err != nil {
		return err
	}
	filter, err := s.Store.ActiveFilter(ctx, uid)
	if err != nil {
		return err
	}
	filterID := ""
	if filter != nil {
		filterID = filter.ID
	}
	jobs, _, err := s.Store.Jobs(ctx, uid, store.JobQuery{})
	if err != nil {
		return err
	}
	now := time.Now()
	ids := make([]string, 0, len(jobs))
	for _, item := range jobs {
		ids = append(ids, item.Job.ID)
	}
	answers, err := s.Discovery.CurrentExtractions(ctx, ids...)
	if err != nil {
		return err
	}
	// Scoring reads its inputs and writes one slot each, and is most of what a
	// re-score costs.
	evaluations := make([]store.JobEvaluation, len(jobs))
	err = onEveryCore(ctx, len(jobs), func(i int) {
		job := jobs[i].Job
		rules := matching.Evaluate(profile, blacklist, filter, job.JobInput, now)
		shadow := matching.Shadow(profile, blacklist, filter, job.JobInput, rules, answers[job.ID], now)
		evaluations[i] = store.JobEvaluation{
			JobID: job.ID, Evaluation: matching.Visible(rules, shadow, s.ExtractionScoring == "on"), Shadow: shadow,
		}
	})
	if err != nil {
		return err
	}
	return s.Store.SaveJobMatches(ctx, uid, filterID, evaluations)
}

// onEveryCore calls do(i) for every i below n, spread over the cores. It
// returns ctx's error when ctx ended first, and an error when do panicked: a
// panic in a goroutine of its own would end the process, not the request.
func onEveryCore(ctx context.Context, n int, do func(i int)) error {
	workers := min(runtime.GOMAXPROCS(0), n)
	var wg sync.WaitGroup
	var panicked atomic.Pointer[string]
	for w := range workers {
		wg.Go(func() {
			defer func() {
				if p := recover(); p != nil {
					message := fmt.Sprint(p)
					panicked.CompareAndSwap(nil, &message)
				}
			}()
			for i := w; i < n && ctx.Err() == nil && panicked.Load() == nil; i += workers {
				do(i)
			}
		})
	}
	wg.Wait()
	if message := panicked.Load(); message != nil {
		return fmt.Errorf("scoring panicked: %s", *message)
	}
	return ctx.Err()
}

func (s *Server) importJob(w http.ResponseWriter, r *http.Request) {
	var x models.JobInput
	if !decode(w, r, &x) {
		return
	}
	if strings.TrimSpace(x.Title) == "" || strings.TrimSpace(x.Company) == "" || strings.TrimSpace(x.Description) == "" {
		problem(w, 422, "Title, company, and job description are required.")
		return
	}
	if x.ApplyURL != "" {
		u, e := url.ParseRequestURI(x.ApplyURL)
		if e != nil || !(u.Scheme == "http" || u.Scheme == "https") {
			problem(w, 422, "Apply URL must be an http or https URL.")
			return
		}
	}
	if x.SalaryMin < 0 || x.SalaryMax < 0 || x.SalaryMax > 0 && x.SalaryMin > x.SalaryMax {
		problem(w, 422, "Salary range is invalid.")
		return
	}
	ctx := r.Context()
	uid := auth.UserID(ctx)
	jobID, e := s.scoreImport(ctx, uid, x)
	if e != nil {
		internal(w, e)
		return
	}
	// Read back, so the answer carries the application-history rule and the
	// links a rejection withholds, as every later read of this job will.
	saved, e := s.Store.Job(ctx, uid, jobID)
	respondCreated(w, saved, e)
}

// scoreImport saves the user's match for an imported job. It reads the inputs
// under the account's matching lock, so a re-score running meanwhile cannot be
// overwritten with an evaluation built from what it replaced.
func (s *Server) scoreImport(ctx context.Context, uid string, x models.JobInput) (string, error) {
	defer s.Discovery.LockMatching(uid)()
	p, err := s.Store.Profile(ctx, uid)
	if err != nil {
		return "", err
	}
	black, err := s.Store.Blacklist(ctx, uid)
	if err != nil {
		return "", err
	}
	filter, err := s.Store.ActiveFilter(ctx, uid)
	if err != nil {
		return "", err
	}
	now := time.Now()
	evaluation := matching.Evaluate(p, black, filter, x, now)
	fid := ""
	if filter != nil {
		fid = filter.ID
	}
	fingerprint := discovery.Fingerprint(x)
	save := func() (string, error) {
		job, err := s.Store.CatalogJobByFingerprint(ctx, fingerprint)
		found := err == nil
		if errors.Is(err, pgx.ErrNoRows) {
			job, err = s.Store.CreateDiscoveredJob(ctx, uid, "", "", "", "", fingerprint, x)
		}
		if err != nil {
			return "", err
		}
		item := store.JobEvaluation{JobID: job.ID, Evaluation: evaluation}
		if found && s.comparesExtractions() {
			answers, err := s.Discovery.CurrentExtractions(ctx, job.ID)
			if err != nil {
				return "", err
			}
			item.Shadow = matching.Shadow(p, black, filter, x, evaluation, answers[job.ID], now)
			item.Evaluation = matching.Visible(evaluation, item.Shadow, s.ExtractionScoring == "on")
		}
		_, err = s.Store.SaveJobEvaluation(ctx, uid, fid, item)
		return job.ID, err
	}
	jobID, err := save()
	// Since the lookup, the account that pasted it in first was deleted, and the job with it, or someone else pasted it.
	for retries := 0; retries < 3 && (store.IsJobGone(err) || store.IsJobStored(err)); retries++ {
		jobID, err = save()
	}
	return jobID, err
}
func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	s.respondJobs(w, r, "")
}

// respondJobs serves a job list narrowed by the optional parameters jobQuery
// reads, with the count before paging in X-Total-Count. fixedState is the
// state the route implies, if any.
func (s *Server) respondJobs(w http.ResponseWriter, r *http.Request, fixedState string) {
	q, message := jobQuery(r, fixedState)
	if message != "" {
		problem(w, 422, message)
		return
	}
	jobs, total, err := s.Store.Jobs(r.Context(), auth.UserID(r.Context()), q)
	if err != nil {
		internal(w, err)
		return
	}
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	write(w, 200, jobs)
}

// jobQuery reads a job list's optional parameters: state, min_score, open, q,
// applied, fields=summary, limit and offset. Without any, the list is whole, as it was
// before they existed. A listing of every job was 14.4 MB on a full account,
// most of it descriptions, so a client that pages should also ask for the
// summary and fetch one job for its text.
func jobQuery(r *http.Request, fixedState string) (store.JobQuery, string) {
	values := r.URL.Query()
	q := store.JobQuery{State: fixedState}
	if state := values.Get("state"); state != "" {
		switch {
		case fixedState != "" && state != fixedState:
			return q, "This list holds " + fixedState + " jobs only; use /api/jobs with state for others."
		case state != "accepted" && state != "rejected" && state != "all":
			return q, "state must be accepted, rejected, or all."
		}
		q.State = state
	}
	number := func(name string, min, max int) (int, string) {
		raw := values.Get(name)
		if raw == "" {
			return 0, ""
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < min || n > max {
			return 0, fmt.Sprintf("%s must be a whole number from %d to %d.", name, min, max)
		}
		return n, ""
	}
	var message string
	if q.MinScore, message = number("min_score", 0, 100); message != "" {
		return q, message
	}
	if q.Limit, message = number("limit", 1, 500); message != "" {
		return q, message
	}
	if q.Offset, message = number("offset", 0, 1<<30); message != "" {
		return q, message
	}
	if q.Offset > 0 && q.Limit == 0 {
		return q, "offset needs a limit."
	}
	switch values.Get("fields") {
	case "":
	case "summary":
		q.Summary = true
	default:
		return q, "fields must be summary, or left out for whole jobs."
	}
	if q.Search = strings.TrimSpace(values.Get("q")); len([]rune(q.Search)) > 60 {
		return q, "q must be at most 60 characters."
	}
	switch values.Get("open") {
	case "", "false":
	case "true":
		q.OpenOnly = true
	default:
		return q, "open must be true or false."
	}
	switch q.Applied = values.Get("applied"); q.Applied {
	case "", "only", "hide":
	default:
		return q, "applied must be only or hide, or left out for every job."
	}
	return q, ""
}
func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := auth.UserID(ctx)
	x, e := s.Store.Job(ctx, uid, r.PathValue("id"))
	if e == nil {
		x.Reported, e = s.Store.HasReported(ctx, uid, x.Job.ID)
	}
	if e == nil {
		e = s.Store.DescribeSentCVs(ctx, uid, &x.Job)
	}
	if e == nil {
		x.EarlierClosures, e = s.Store.EarlierClosures(ctx, x.Job.ID)
	}
	if e == nil {
		x.EarlierApplication, e = s.Store.EarlierApplication(ctx, uid, x.Job.ID, nil)
	}
	if e == nil {
		x.OtherListings, e = s.Store.OtherListings(ctx, uid, x.Job.ID)
	}
	if e == nil && s.ExtractionScoring == "on" && s.Discovery != nil {
		shown := s.extractionShown
		if shown == nil {
			shown = s.shownExtraction
		}
		var err error
		// The extraction only explains the score, so the job is served without it when it cannot be read.
		if x.Extraction, err = shown(ctx, uid, x.Job.ID); err != nil {
			slog.Error("read the extraction a match was scored with", "job_id", x.Job.ID, "error", err)
			x.Extraction = nil
		}
	}
	respond(w, x, e)
}

// shownExtraction is the job's current answer when the user's match was scored with it.
func (s *Server) shownExtraction(ctx context.Context, uid, jobID string) (*models.Extraction, error) {
	shown, err := s.Store.ShownExtraction(ctx, uid, jobID)
	if err != nil || shown == nil {
		return nil, err
	}
	answers, err := s.Discovery.CurrentExtractions(ctx, jobID)
	a := answers[jobID]
	if err == nil && a.Status == "ok" && a.ID == shown.ExtractionID && a.TextHash == shown.TextHash && a.CreatedAt.Equal(shown.AnsweredAt) {
		return a.Extraction, nil
	}
	return nil, err
}

// comparesExtractions is true when scoring evaluates jobs with their current extraction, to compare or to show.
func (s *Server) comparesExtractions() bool {
	return s.ExtractionScoring == "shadow" || s.ExtractionScoring == "on"
}
func (s *Server) listMatches(w http.ResponseWriter, r *http.Request) {
	s.respondJobs(w, r, "accepted")
}
func (s *Server) getMatch(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Match(r.Context(), auth.UserID(r.Context()), r.PathValue("id"))
	if e == nil {
		e = s.Store.DescribeSentCVs(r.Context(), auth.UserID(r.Context()), &x.Job)
	}
	respond(w, x, e)
}
func (s *Server) generate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := auth.UserID(ctx)
	x, e := s.Store.Job(ctx, uid, r.PathValue("id"))
	if e != nil {
		respond(w, x, e)
		return
	}
	if x.Match.Rejected {
		problem(w, 409, store.ErrApplicationBlocked.Error())
		return
	}
	p, e := s.Store.Profile(ctx, uid)
	if e != nil {
		internal(w, e)
		return
	}
	if problems := generator.ProfileProblems(p); len(problems) > 0 {
		problem(w, 409, strings.Join(problems, " "))
		return
	}
	d := generator.Generate(p, x.Job, x.Match)
	if e = s.Store.SaveDocuments(ctx, uid, x.Job.ID, d); e != nil {
		internal(w, e)
		return
	}
	write(w, 200, d)
}

type applicationCreate struct {
	JobID string `json:"job_id"`
}

func (s *Server) listApplications(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Applications(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) createApplication(w http.ResponseWriter, r *http.Request) {
	var x applicationCreate
	if !decode(w, r, &x) {
		return
	}
	if x.JobID == "" {
		problem(w, 422, "Job ID is required.")
		return
	}
	a, e := s.Store.CreateApplication(r.Context(), auth.UserID(r.Context()), x.JobID)
	respondCreated(w, a, e)
}
func (s *Server) getApplication(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := auth.UserID(ctx)
	a, e := s.Store.Application(ctx, uid, r.PathValue("id"))
	if e == nil {
		e = s.Store.DescribeSentCVs(ctx, uid, a.Job)
	}
	if e != nil {
		respond(w, a, e)
		return
	}
	d, e := s.Store.Documents(ctx, uid, a.JobID)
	if e != nil {
		internal(w, e)
		return
	}
	job, e := s.Store.Job(ctx, uid, a.JobID)
	if e != nil {
		internal(w, e)
		return
	}
	followUps, e := s.Store.FollowUps(ctx, uid, a.ID)
	if e != nil {
		internal(w, e)
		return
	}
	write(w, 200, map[string]any{"application": a, "documents": d, "follow_ups": followUps, "blocked": job.Match.Rejected, "block_reasons": job.Match.RejectionReasons})
}

func (s *Server) applicationTimeline(w http.ResponseWriter, r *http.Request) {
	limit := store.MaxTimeline
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > store.MaxTimeline {
			problem(w, 400, fmt.Sprintf("limit must be 1 to %d.", store.MaxTimeline))
			return
		}
		limit = n
	}
	timeline, err := s.Store.ApplicationTimeline(r.Context(), auth.UserID(r.Context()), r.PathValue("id"), limit)
	respond(w, timeline, err)
}

type applicationUpdate struct {
	Status string `json:"status"`
	// Notes is a pointer so an omitted field keeps the stored notes while an
	// explicit empty string clears them.
	Notes *string `json:"notes"`
}

func (s *Server) updateApplication(w http.ResponseWriter, r *http.Request) {
	var x applicationUpdate
	if !decode(w, r, &x) {
		return
	}
	allowed := map[string]bool{"": true, "draft": true, "ready": true, "applied": true, "interview": true, "rejected": true, "offer": true, "withdrawn": true}
	if !allowed[x.Status] {
		problem(w, 422, "Invalid application status.")
		return
	}
	// Both fields are optional individually, but a body carrying neither
	// would touch the row and report success without changing anything.
	if x.Status == "" && x.Notes == nil {
		problem(w, 422, "Provide a status, notes, or both.")
		return
	}
	a, e := s.Store.UpdateApplication(r.Context(), auth.UserID(r.Context()), r.PathValue("id"), x.Status, x.Notes)
	respond(w, a, e)
}
func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.Dashboard(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}

func (s *Server) discoverySettings(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.DiscoverySettings(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) saveDiscoverySettings(w http.ResponseWriter, r *http.Request) {
	var x models.DiscoverySettings
	if !decode(w, r, &x) {
		return
	}
	if x.IntervalMinutes < 360 || x.MinScore < 0 || x.MinScore > 100 || x.MaxJobsPerRun < 1 || x.MaxJobsPerRun > 500 {
		problem(w, 422, "Interval must be at least 360 minutes; score 0–100; run limit 1–500.")
		return
	}
	x, e := s.Store.SaveDiscoverySettings(r.Context(), auth.UserID(r.Context()), x)
	if errors.Is(e, store.ErrDiscoverySettingsChanged) {
		write(w, http.StatusConflict, map[string]string{"error": e.Error(), "code": DiscoveryChangedCode})
		return
	}
	respond(w, x, e)
}
func (s *Server) discoverySources(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.DiscoverySources(r.Context(), auth.UserID(r.Context()), false)
	respond(w, x, e)
}
func (s *Server) addDiscoverySource(w http.ResponseWriter, r *http.Request) {
	var x models.DiscoverySource
	if !decode(w, r, &x) {
		return
	}
	if message := normalizeDiscoverySource(&x); message != "" {
		problem(w, 422, message)
		return
	}
	x, e := s.Store.AddDiscoverySource(r.Context(), auth.UserID(r.Context()), x)
	respondDiscoverySource(w, x, e, http.StatusCreated)
}
func (s *Server) updateDiscoverySource(w http.ResponseWriter, r *http.Request) {
	var x models.DiscoverySource
	if !decode(w, r, &x) {
		return
	}
	if message := normalizeDiscoverySource(&x); message != "" {
		problem(w, 422, message)
		return
	}
	x, e := s.Store.UpdateDiscoverySource(r.Context(), auth.UserID(r.Context()), r.PathValue("id"), x)
	respondDiscoverySource(w, x, e, http.StatusOK)
}
func respondDiscoverySource(w http.ResponseWriter, x models.DiscoverySource, err error, status int) {
	if errors.Is(err, store.ErrDiscoverySourceChanged) {
		write(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": DiscoveryChangedCode})
		return
	}
	if errors.Is(err, store.ErrDuplicateDiscoverySource) {
		problem(w, 409, err.Error())
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		problem(w, 404, "Source not found.")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	write(w, status, x)
}
func normalizeDiscoverySource(x *models.DiscoverySource) string {
	x.Provider = strings.ToLower(strings.TrimSpace(x.Provider))
	x.Name = strings.TrimSpace(x.Name)
	x.Identifier = strings.TrimSpace(x.Identifier)
	x.SearchQuery = strings.TrimSpace(x.SearchQuery)
	x.ExcludedSearchQuery = strings.TrimSpace(x.ExcludedSearchQuery)
	// Remotive searches on its own side and has nothing to exclude with.
	if x.Provider == "remotive" {
		x.ExcludedSearchQuery = ""
	}
	allowed := map[string]bool{"remotive": true, "greenhouse": true, "lever": true, "ashby": true, "smartrecruiters": true, "arbeitnow": true}
	if !allowed[x.Provider] || x.Name == "" {
		return "Choose a supported provider and enter a source name."
	}
	if x.Provider == "remotive" && x.SearchQuery == "" {
		return "Remotive sources require a focused search query."
	}
	if x.Provider != "remotive" && x.Provider != "arbeitnow" && x.Identifier == "" {
		return "Employer-direct sources require a board or company identifier."
	}
	return ""
}
func (s *Server) validateDiscoverySource(w http.ResponseWriter, r *http.Request) {
	var x models.DiscoverySource
	if !decode(w, r, &x) {
		return
	}
	if message := normalizeDiscoverySource(&x); message != "" {
		problem(w, 422, message)
		return
	}
	if s.Discovery == nil {
		problem(w, 503, "Discovery service is unavailable.")
		return
	}
	count, sample, err := s.Discovery.ValidateSource(r.Context(), x)
	if err != nil {
		problem(w, 422, "Source could not be read: "+err.Error())
		return
	}
	write(w, 200, map[string]any{"count": count, "sample_title": sample})
}
func (s *Server) deleteDiscoverySource(w http.ResponseWriter, r *http.Request) {
	e := s.Store.DeleteDiscoverySource(r.Context(), auth.UserID(r.Context()), r.PathValue("id"))
	if errors.Is(e, pgx.ErrNoRows) {
		problem(w, 404, "Source not found.")
		return
	}
	if e != nil {
		internal(w, e)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) discoveryRuns(w http.ResponseWriter, r *http.Request) {
	x, e := s.Store.DiscoveryRuns(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) runDiscovery(w http.ResponseWriter, r *http.Request) {
	if s.Discovery == nil {
		problem(w, 503, "Discovery service is unavailable.")
		return
	}
	x, e := s.Discovery.RunUser(r.Context(), auth.UserID(r.Context()))
	respond(w, x, e)
}
func (s *Server) runRecommendedDiscovery(w http.ResponseWriter, r *http.Request) {
	if s.Discovery == nil {
		problem(w, 503, "Discovery service is unavailable.")
		return
	}
	x, e := s.Discovery.RunRecommended(r.Context(), auth.UserID(r.Context()))
	if errors.Is(e, discovery.ErrMissingDesiredTitle) {
		problem(w, 422, e.Error())
		return
	}
	respond(w, x, e)
}
func (s *Server) outbound(w http.ResponseWriter, r *http.Request) {
	destination, partner, disclosure, e := s.Store.RecordOutbound(r.Context(), auth.UserID(r.Context()), r.PathValue("id"))
	if e != nil {
		respond(w, map[string]string{}, e)
		return
	}
	write(w, 200, map[string]string{"url": destination, "partner": partner, "disclosure": disclosure})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		problem(w, 400, "Invalid JSON request: "+err.Error())
		return false
	}
	return true
}
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, status int, message string) {
	write(w, status, map[string]string{"error": message})
}
func internal(w http.ResponseWriter, err error) {
	slog.Error("request failed", "error", err)
	if errors.Is(err, errNotRescored) {
		write(w, 500, map[string]string{"error": NotRescored, "code": NotRescoredCode})
		return
	}
	problem(w, 500, "An internal error occurred.")
}
func respond(w http.ResponseWriter, v any, err error) {
	if errors.Is(err, store.ErrApplicationBlocked) || errors.Is(err, store.ErrCVReviewBlocked) {
		problem(w, 409, err.Error())
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		problem(w, 404, "Record not found.")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	write(w, 200, v)
}
func respondCreated(w http.ResponseWriter, v any, err error) {
	if errors.Is(err, store.ErrApplicationBlocked) {
		problem(w, 409, err.Error())
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		problem(w, 404, "Record not found.")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	write(w, 201, v)
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// aiStatus reports whether an optional AI provider is wired up. Deterministic
// behaviour never depends on this; it exists so a test run can confirm which
// provider, if any, is actually in use.
func (s *Server) aiStatus(w http.ResponseWriter, r *http.Request) {
	enabled, provider, backup := s.LLM.Status()
	write(w, 200, map[string]any{"enabled": enabled, "provider": provider, "backup": backup})
}
