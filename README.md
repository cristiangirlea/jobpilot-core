# JobPilot Core

JobPilot Core is a self-hosted job discovery, matching, application-writing, and application-tracking MVP. It discovers jobs from supported public APIs, stores each vacancy once in a shared catalog, evaluates that vacancy independently for every user, blocks applications to excluded employers, generates factual application materials without an LLM, and tracks the application lifecycle.

Since 2026-12-04 this is the project's repository. Its earlier history was carried over from a previous repository with personal details replaced by invented ones; numbers such as `#128` in that history and in text written before that date refer to the previous repository's issues and pull requests. Names, employers and contact details in the test fixtures are invented, and the CV fixtures follow the layout of a real CV; the question labels and posting addresses in the form-reader tests were read from public job boards.

This README is the canonical continuation document for the project. A future developer or Codex session should be able to read this file, inspect only the files named here, and resume work without rediscovering the architecture.

Last verified: **2026-09-22**, by CI on every merge (see Verification).

## Current status

The full local stack is implemented and usable:

- Registration and login with protected, user-isolated data.
- Manual profile, experience, skills, projects, and company exclusions.
- Multiple desired seniority levels.
- Reusable filters with positive (OR) and negative (NOT) title and technology rules.
- Shared job discovery through Remotive, Arbeitnow, Greenhouse, Lever, Ashby, and SmartRecruiters.
- Curated starter employer boards, pasted careers URL detection, source validation, editing, and pause/resume controls.
- Per-user filtering, rejection explanations, warnings, skill gaps, and 0-100 scoring.
- Existing matches are re-evaluated when the main profile, experience, skills, projects, filters, or company exclusions change.
- Deterministic recruiter messages, cover letters, candidate summaries, and common-question answers.
- Application creation, status changes, event history, and outbound-click attribution.
- Strict application lockout for rejected jobs.
- Dashboard metrics and recommended jobs.
- Docker Compose, migrations, seed command, unit tests, and end-to-end smoke scripts.
- An MCP server (`apps/mcp`) that lets agent hosts such as Claude Code read matches, generate documents, and track applications through the same API locks.
- Optional, pluggable AI adapter with a completion cache; disabled by default.
- Reusable answer bank that resolves application questions deterministically first.
- CV upload with deterministic PDF/DOCX parsing, user approval, and profile import.
- CV tailoring per posting, with approve-once-reuse-many for similar roles.
- Reading the employer's published application form (Greenhouse) and resolving it.
- An outbox that composes a whole application and holds it for approval.
- Closed-posting detection: links returning 404/410 and jobs dropped from a full employer board are marked closed, leave job lists and recommendations for everyone, and cannot be composed; an application keeps its closed job as history.
- Curated employer boards and board-token extraction from a pasted careers URL.
- Web pages for CVs, the answer bank, and the outbox.
- A public privacy page, and a download and a deletion of everything stored for an account.

The product works without Redis and without an LLM API key. Manual job import remains available as a fallback, but discovery is the primary workflow.

## Product boundaries

JobPilot Core is an application assistant and tracker, not a job-board attack bot.

It intentionally does **not**:

- Submit forms on LinkedIn, Indeed, or other job boards.
- Run stealth browser automation.
- Bypass CAPTCHA or anti-bot systems.
- Scrape arbitrary HTML pages.
- Invent experience, achievements, skills, or qualifications.
- Append fabricated referral codes to employer links.
- Guarantee referral revenue merely because an outbound click was recorded.

The one submission path is the outbox sender (see "Sending approved applications"): it sends only an application the user approved in the web app, through the employer's own Greenhouse form, over plain HTTP that says what it is, and hands back anything behind a CAPTCHA unsent. Everything else is prepared here and applied to by the user on the employer's page.

## Quick start

### Requirements

- Docker Desktop with Docker Compose v2.20.2 or later.
- Make, or the ability to run the equivalent commands from `Makefile`.
- Ports `3000`, `8080`, and `5432` available.

### Run the stack

```bash
cp .env.example .env
# Replace JWT_SECRET in .env with a long random value.
make dev
```

On PowerShell, if `cp` or `make` is unavailable:

```powershell
Copy-Item .env.example .env
docker compose up --build
```

Open:

- Web UI: [http://localhost:3000](http://localhost:3000)
- API health: [http://localhost:8080/api/health](http://localhost:8080/api/health)
- PostgreSQL: `localhost:5432`

On first startup, Compose builds the API and web images, waits for PostgreSQL, applies the migrations not applied yet, and starts the services. PostgreSQL data persists in the `jobpilot_postgres` Docker volume.

### Staging on demand

Before a deploy, try the exact commit in a throwaway copy with invented data:

```bash
make staging-up REF=master    # or a branch on origin, pr/123, or a commit
make staging-status
make staging-down
```

`staging-up` checks the commit out in `.git/jobpilot-staging/src`, builds it as the Compose project `jobpilot-staging` with `deploy/staging/compose.override.yml`, creates `staging@jobpilot.test` with a random password, adds the sample profile (`cmd/seed`), restarts the API with that account as its only admin (it starts without one, since an open server refuses an admin address no account has), and prints the URL ([http://localhost:13000](http://localhost:13000)) and where the login is kept (`.git/jobpilot-staging/login.txt`; it is never printed). A branch name means the branch on origin when origin has it. It listens on loopback only, never on 3000, 8080 or 5432 (`STAGING_WEB_PORT` and `STAGING_API_PORT` change 13000 and 18081). Compose runs with a stripped environment and the override turns off outbox sending, email, Google sign-in and the AI provider, so nothing in the shell or a `.env` reaches staging. `staging-down` deletes its containers, database and built images and the checkout. There is one staging per clone: every worktree sees the same one in `make staging-status`. It needs Docker Compose 2.24 or later, and stages commits whose `docker-compose.yml` has the `postgres`, `api` and `web` services.

### First-use workflow

1. Register a user. The Compose stack allows open sign-up; before anyone else can reach the server, name your account in `ADMIN_EMAILS`, set `REGISTRATION=invite` and restart (see "Accounts and sign-up").
2. Complete **Profile > Basics**, including desired titles and one or more seniority levels.
3. Add current and previous employers under **Experience**. These employers are automatically excluded.
4. Add skills and projects. These are used for scoring and generated text.
5. Add any extra excluded companies under **Ignored companies**.
6. Create one active filter preset.
7. Open **Discovery** and select **Find jobs for my profile**, or configure employer-specific sources.
8. Review accepted and rejected jobs, score details, warnings, matched skills, and missing skills.
9. Generate or review application materials.
10. Create an application, manually open the apply URL, submit it yourself, and update its status.

## Resume work in a future session

Give a new coding session this prompt:

```text
Continue JobPilot Core from the existing repository. Read README.md first; it is the canonical architecture and continuation document. Preserve the shared-job/per-user-match model, exclusion safety rules, deterministic generation, and no-job-board-automation boundary. Inspect git status before editing, implement the requested change, and run the relevant commands from the Verification section.
```

Recommended reading order:

1. `README.md` - product contract and current state.
2. `apps/api/internal/models/models.go` - API/domain data shapes.
3. `apps/api/internal/httpapi/server.go` - all REST routes and handlers.
4. `apps/api/internal/store/store.go` - PostgreSQL queries and user isolation.
5. `apps/api/internal/matching/matching.go` - rejection and scoring rules.
6. `apps/api/internal/discovery/service.go` - discovery orchestration and scheduler.
7. `apps/api/internal/discovery/fetcher.go` - supported provider adapters.
8. `apps/web/lib/api.ts`, `apps/web/components`, and the affected page.
9. `apps/mcp/internal/jobpilot/tools.go` - the agent-facing tool set over the REST API.
10. The latest SQL migration plus any migration touching the relevant entity.

Before changing anything, run:

```bash
git status --short
make test
```

Do not assume uncommitted changes are disposable. They may belong to the user.

## Architecture

```text
Browser (Next.js + React + Tailwind)     Agent host (Claude Code)
              |                                    |
              |                          stdio MCP |
              |                                    v
              |                          jobpilot-mcp (Go, apps/mcp)
              |                                    |
              | JSON REST + bearer JWT             | JSON REST + bearer JWT
              v                                    v
Go API (net/http)
  |-- auth and validation
  |-- profile/filter/application services
  |-- matching and deterministic generation
  |-- discovery scheduler and provider adapters
              |
              | pgx
              v
PostgreSQL
  |-- global companies and jobs
  |-- per-user profiles, matches, filters, applications, and documents
```

Redis is not used. Discovery jobs are intentionally small and run in the API process. PostgreSQL is the only required stateful service. The MCP server is a second client of the API, not a second back end: it holds no state and never touches the database.

### Repository map

```text
apps/
  api/
    cmd/api/main.go                    API startup and graceful shutdown
    cmd/seed/main.go                   sample-data seed command
    cmd/extract/                       extraction batch for the admin's PC
    internal/auth/                     bcrypt and JWT
    internal/company/normalize.go      company names, aliases, and domains
    internal/answers/                  question classification and answer reuse
    internal/ats/                      reads employers' published application forms
    internal/boards/                   curated employer boards and URL token extraction
    internal/config/config.go          environment configuration
    internal/cv/                       CV text extraction and deterministic parsing
    internal/db/db.go                  PostgreSQL connection
    internal/discovery/fetcher.go      provider adapters
    internal/discovery/service.go      runs, scheduler, dedup, auto-prepare
    internal/generator/generator.go    deterministic application text
    internal/httpapi/server.go         REST router and handlers
    internal/llm/                      optional AI providers, cache, call budget
    internal/matching/matching.go      hard filters and weighted score
    internal/models/models.go          shared domain models
    internal/store/store.go            SQL persistence and isolation
    internal/technology/               the technology vocabulary shared by scoring, answers and CVs
  web/
    app/                               Next.js App Router pages
    components/                        navigation, forms, chips, UI helpers
    lib/api.ts                         authenticated API client
    lib/types.ts                       frontend data types
  mcp/                                 separate Go module
    main.go                            MCP server entrypoint (stdio, or --http)
    http.go                            Streamable HTTP on loopback, behind a bearer token
    internal/jobpilot/client.go        REST client: bearer token or login
    internal/jobpilot/tools.go         tool set and host instructions
    internal/jobpilot/types.go         wire mirrors and agent-facing summaries
    e2e_test.go                        stdio test against a running API
migrations/                            idempotent PostgreSQL migrations, migrate.sh and its image
scripts/                               PowerShell smoke and regression tests
docker-compose.yml                     local PostgreSQL, migrations, API, web
deploy/base/                           Kubernetes manifests for the API and web (an overlay adds the rest)
Makefile                               common developer commands
.env.example                           required local secret template
```

## Data ownership and isolation

Jobs are deliberately **not** owned by one user. Two users may match and apply to the same job without duplicating the global vacancy.

### Global catalog data

- `companies`
- `jobs`
- `job_extractions` stores verified readings of discovered postings and records rejected answers.

A SHA-256 fingerprint deduplicates a job using normalized company, normalized title, location, and the apply URL host/path. Boards repost an opening under a new link, which changes the fingerprint, so a discovered posting with an unknown fingerprint is first compared with the same provider's jobs at that company: the same title and location with a description at least 80% alike, by shared words, is the same opening. Its fingerprint is recorded against the stored job (`job_fingerprint_aliases`), and when the repost is dated later, or the stored posting is gone, its link, external id, date and text replace the stored ones. Openings stored once per posting before this existed are tidied once at startup: of each opening's open copies, all but the newest posting are closed with the reason "a later posting of the same opening replaces it", except a copy someone has an application or outbox entry for. `jobs.user_id` is nullable and retained only as a legacy creator/import field.

### Private per-user data

- `user_profiles`
- `work_experiences`
- `skills`
- `projects`
- `company_blacklist`
- `filter_presets`
- `job_matches`
- `applications`
- `application_documents`
- `application_events`
- `discovery_settings`
- `discovery_sources`
- `discovery_runs`
- `outbound_clicks`
- `notifications`

Every job visible to a user is reached through that user's `job_matches` row. Profiles, filters, match explanations, documents, applications, and history are always scoped by `user_id` in the store layer.

## Implemented pages

| Route | Purpose |
|---|---|
| `/register` | Create an account |
| `/login` | Authenticate |
| `/dashboard` | Completeness, catalog and application metrics, top recommendations, next actions |
| `/notifications` | Everything waiting for the user's decision, with a badge in the navigation that counts again after every saved change and when the window is returned to; history of what was resolved |
| `/profile` | Profile overview |
| `/profile/setup` | Contact, job preferences, seniorities, authorization, compensation, notice |
| `/profile/experience` | Current and previous employers and work history |
| `/profile/skills` | Candidate skills |
| `/profile/projects` | Candidate projects |
| `/profile/blacklist` | Extra excluded companies |
| `/filters` | Active filters, include/exclude titles and technologies, company exclusions |
| `/discovery` | Discovery settings, sources, validation, manual runs, recommended search |
| `/jobs` | All matched jobs, including visibly rejected jobs |
| `/jobs/import` | Manual import fallback |
| `/jobs/[id]` | Job details, match explanation, safety state, generated documents |
| `/matches` | Accepted recommendations only |
| `/matches/[id]` | Detailed match breakdown |
| `/applications` | Application pipeline, searchable and by status; imported records are listed apart |
| `/applications/[id]` | The job's description to read beside the application, documents, outbound apply action, status, and history |
| `/cv` | Upload a CV, review the parse, import it, approve it for sending, delete any CV from its row; `/cv?open=<id>` opens one, also when the list leaves it out |
| `/answers` | The answer bank: review, edit and approve reusable answers |
| `/outbox` | Composed applications, searchable and by status. An open one keeps the job, the CV's version, what is left to fix and the next step in view, over sections for the job, the CV, the cover letter, the questions (each answered in place) and its activity. The address names the application, section and filter |
| `/settings` | Account and product settings; "Your data" downloads or deletes the account |
| `/privacy` | Public: who runs this server, what it stores and why, who receives it, how long it is kept |

Authentication tokens are stored in browser `localStorage`. The API client sends them as bearer tokens; a `401` clears the token and redirects to login.

## Candidate profile

The profile can be filled by hand or imported from an uploaded CV (PDF or DOCX). Parsing is deterministic and never invents a value: a field it cannot find stays empty and earns a warning. It reads sidebar layouts ("Go 5 years"), "Skills: a, b" lines, "Category: a, b (c, d), e / f" skills sections that wrap across lines, pipe-separated headlines and contact lines, and role headers written "Company | Title | Location | Dates" even when the PDF wraps them. A line such as "Go 5 years" is read as a skill with its years only in a skills section (Skills, Key Skills, Programming Languages and similar) and in a sidebar before the first heading or under Contact or Languages, not in the headline or an unheaded introduction. Such a sidebar is not read when it comes after the main column without a heading of its own, or after the summary under a heading the parser does not know ("Tools" and "Technologies" alone are not skills headings, since a role often labels its stack that way). Without a summary heading, prose between the contact lines and the first section is read as the summary. Overall years come only from what the summary or headline states, never from a technology's or a skill's years, and stay null with a warning when the CV states none. Page numbers that run as a page sequence are ignored, and a combined Education and Languages section is split on its Languages label and on language-with-level lines.

Supported data includes:

- Name, email, phone, location.
- LinkedIn, GitHub, and portfolio URLs.
- Current title and desired job titles.
- Multiple desired seniority levels.
- Years of experience.
- Skills, work experience, projects, certifications, and languages.
- Salary or rate expectations and currency.
- Remote, hybrid, or onsite preference.
- Preferred countries and time zones.
- Work authorization and notice period.
- Current employer, previous employers, and additional ignored companies.

The profile model still accepts the legacy singular `seniority` field for compatibility, but new UI and matching logic use `seniorities[]`.

## Company exclusion and application safety

Company exclusion is a safety invariant, not merely a search preference.

A job is hard-rejected when its company exactly matches:

- The user's current employer.
- Any previous employer.
- A manually blacklisted company.

The normalizer:

- Lowercases and trims.
- Removes punctuation.
- Removes common legal suffixes: `ltd`, `limited`, `llc`, `inc`, `incorporated`, `gmbh`, `srl`, `s.r.l`, `sa`, `s.a`, `bv`, `plc`, `ag`.
- Collapses whitespace.
- Compares recognized aliases such as AKA, DBA, and formerly-known-as forms.
- Compares normalized domains when domains are available.

An exact normalized name, alias, or domain match rejects. Fuzzy similarity at or above the high threshold (currently `0.88`) produces a warning for human review; fuzzy matching alone does not hard-reject.

Rejected jobs remain visible in `/jobs` so the user can understand the decision, but they are removed from `/matches` and all application actions are locked:

- No outbound apply URL. `apply_url` (and `employer_url`) is withheld from every response that carries a rejected match, so a client cannot show an apply link the backend would refuse. `scanJobMatch` and `scanApplication` do this centrally; hiding the button in the UI is not relied upon.
- No generated documents.
- No new application record.
- No transition of an existing draft to `applied` after the job becomes rejected.

Already-applied historical records and existing documents are retained for audit history. The backend is authoritative and returns HTTP `409 Conflict` for a blocked application action; hiding a UI button is not considered sufficient enforcement.

Saving the profile or adding/removing a blacklist entry re-evaluates existing jobs immediately.
The re-evaluation scores the jobs on every core and has one minute. Its matches are written
together, all or none. If it fails, the change stays saved and the request answers `500` with
the code `not_rescored`, saying the matches may not be re-scored; saving the profile again
re-scores them. A company that was excluded, or that a saved role, a CV import or an applied
profile repair names as an employer, does not wait for that: its matches are rejected in the same
transaction, after any scoring pass already under way has saved, so its apply link, documents, application and applied status are refused from then on
(`store.refuseKnownCompanies`). A filter's rejections and everything that opens a match again
come with the re-score.

## Filters

Filter presets support:

- Included job titles: **OR** semantics; at least one should match.
- Excluded title terms: **NOT** semantics; any match rejects.
- Required skills.
- Included technologies: **OR** semantics; any listed technology is enough.
- Excluded technologies: **NOT** semantics; any match rejects.
- Allowed locations.
- Allowed remote types.
- Minimum known salary/rate and currency.
- Allowed employment types.
- Excluded industries.
- Maximum posting age.

Two rules that look like filters are deliberately not in presets, so switching presets leaves them alone:

- **Seniority** belongs to the profile (**Profile > Setup**, several levels allowed). It adds to the score and never rejects a job.
- **A minimum score** is chosen where it is used: `min_score` on the job lists and in `list_jobs`, and the discovery setting that decides which jobs get automatic drafts. No job is rejected for a low score.

| Opt-in filter rule | Default | Rejection |
|---|---|---|
| `reject_eligibility_requirements` | `false` | Detected citizenship, permanent-residency or security-clearance requirement, with the posting's sentence quoted |
| `reject_unlisted_languages` | `false` | Detected required language absent from the profile, with the posting's sentence quoted; a lower stated level only warns |

Hard rejection occurs for an excluded title, excluded technology, incompatible location or remote policy, known compensation below the minimum, incompatible employment type, excluded industry, or an over-age posting. The two opt-in rules above also hard-reject when enabled.

Unknown job metadata usually produces a warning rather than a false rejection. A remote role with a permitted remote policy but ambiguous geographic eligibility also warns rather than rejecting only from text mismatch.

Saving or deleting a filter preset re-evaluates existing jobs. Each preset carries a `version` that every change raises, including being turned off when another preset becomes active; a save that names an older version than the stored one changes nothing and is refused with `409` and code `filter_changed`, so two saves started from the same preset (two tabs, or the web app and an agent) cannot silently undo each other. The web app then lists the presets again and keeps the unsaved edits in the form; `set_filters` reads the preset again and reapplies its own changes, three tries in all. A save without a version, as older clients send, saves as before. The discovery settings and each discovery source work the same way, with code `discovery_changed`, `set_discovery_settings` and `update_discovery_source`; a crawl or a scheduled run raises no version. An account has at most one active preset, which the database enforces, and the re-score after a save scores with the filter as it stands when the re-score runs, so a save that lands meanwhile is never undone by an earlier one's re-score (the lock that orders re-scores is per process, and the API runs as one). The frontend represents include/OR rules as positive chips and exclude/NOT rules as negative chips.

## Job discovery

Discovery is the primary ingestion method. Manual import exists for sources not yet supported.

### Supported providers

| Provider | Configuration | Behavior and limits |
|---|---|---|
| Remotive | Optional focused search query | Public remote-jobs API; up to 100 jobs per request |
| Arbeitnow | Optional OR query and NOT query | Public Europe-focused feed; currently processes the first page and filters title, description, and tags locally |
| Greenhouse | Employer board token; optional title OR and NOT terms | Public board API; token is the part after `job-boards.greenhouse.io/` or `boards.greenhouse.io/` |
| Lever | Employer site slug; optional title OR and NOT terms | Public postings API for one employer |
| Ashby | Employer board name; optional title OR and NOT terms | Public posting API for one employer |
| SmartRecruiters | Employer/company identifier; optional title OR and NOT terms | Public company postings API; currently capped at 25 plus detail requests |

Employer-direct sources tend to have cleaner provenance and less aggregation churn, and their postings link straight to application forms JobPilot can read, which aggregator pages do not. A board lists every open role, so an employer-direct source can also carry title terms: only titles containing one of its OR terms are taken, and none containing one of its NOT terms. Unlisted jobs are still judged against the whole board. Source validation fetches a small sample before saving so a board token or company identifier can be checked, and counts only the titles the terms keep. The Discovery page also exposes curated starter boards and can extract a supported board identifier from a pasted careers or posting URL.

There is no generic HTML crawler. New providers should be implemented as explicit adapters in `apps/api/internal/discovery/fetcher.go`, use documented/public endpoints, have bounded timeouts and result counts, and include tests.

### OR and NOT discovery terms

Discovery sources have two independent query fields:

- `search_query`: positive OR terms, shown as green chips.
- `excluded_search_query`: negative NOT terms, shown as red chips.

For example, positive terms `Go`, `Golang`, `Backend` allow a job matching any of them. Negative terms `PHP`, `WordPress` discard a job matching either. Provider capabilities differ, so adapters may apply some filtering locally after fetching bounded results.

### Recommended discovery

**Find jobs for my profile** derives a focused search from the first desired title, or the current title if no desired title exists. It ensures that a Remotive source exists, then runs every active source. This is a convenience action; matching still applies the full profile, blacklist, and active filter to every returned job.

In the UI, **Related to me** means an accepted match with score at least `70`.

### Scheduler and run behavior

- The scheduler runs inside the Go API process.
- It checks for due users once per minute.
- It claims at most 10 due users with PostgreSQL `FOR UPDATE SKIP LOCKED`.
- The minimum supported schedule interval is six hours (`360` minutes).
- A run takes at most its configured number of postings (1 to 500, default 100), shared across sources: one posting from each source in turn, so every active source is read on every run. Within a source, postings not yet in the catalog come first, so a small share still reaches new jobs. A source with fewer postings than its share leaves the rest to the others.
- A run counts postings **seen**; jobs **added** to the catalog; how many of those added jobs were **rejected**; and **known** postings (`duplicates_skipped`), which were already in the catalog and are re-scored. Runs recorded before 2026-09-27 also counted re-scored known postings as rejected.
- A process-local mutex permits only one discovery run at a time.
- A run scores each job by the profile, exclusions and filter as they are at that moment, under the account's matching lock. What the user saves during a run counts for the jobs not scored yet, and the save's own re-score covers the ones already scored. A job whose automatic preparation is refused is left out and the run goes on (contract 30).
- Source failures are stored on the run; a run fails completely only when every active source fails.
- Global fingerprints deduplicate jobs across users, providers, and repeated runs.
- Every discovered job gets a private match evaluation for the requesting user.

### Closed postings

The scheduler's loop also checks posting links: every 5 minutes it takes up to 25 open jobs that someone still matches, least recently checked first, and checks each at most once a day. A `404` or `410`, Greenhouse sending a posting back to its board with `error=true`, or Personio sending a career site to its own home page closes the job for everyone; `403`, `429`, `5xx` and network errors say nothing about the posting and leave it open. The form readers close a job on the same evidence (`ats/gone.go`). An Arbeitnow posting is checked at the employer's page too, once known. Jobs nobody matches are not checked.

A closed job is never deleted. It leaves the job lists the web app shows (`open=true`), the dashboard's recommendations and good-match count, and the MCP `list_jobs` default, and composing an application for it is a `409`. An application for it stays, as the candidate's history, and says the posting closed and why.

A page that says a role is filled but still answers `200` is invisible to the check, so anyone can report a posting as no longer available from its job page (`POST /api/jobs/{id}/report`). The report checks the link at once, and a definite answer closes the job for everyone. Otherwise the job leaves the reporter's lists, recommendations and good-match count, and closes for everyone when a second person reports it: the catalog is shared, and one mistaken report must not hide a live job from others. `DELETE` on the same path takes a report back; a job that closed on reports alone reopens when fewer than two remain, while one its link closed stays closed.

This is intentionally low-resource architecture for one local API instance. The process-local mutex is not sufficient for a horizontally scaled multi-instance deployment; use a PostgreSQL advisory lock or a real work queue before scaling out.

### Auto-prepare

When enabled, accepted jobs at or above the configured minimum score automatically receive:

- A new application record.
- Deterministic application documents.
- Application status `ready`.

Auto-prepare never opens a browser or submits an external application.

## Matching and scoring

Each user receives an independent evaluation for a shared job.

### Eligibility and language warnings

Before scoring, deterministic, standard-library detectors read the title and description for explicit citizenship, permanent-residency, security-clearance, sponsorship and right-to-work phrases, including work permits, eligibility to work, positive sponsorship and international-applicant signals. Findings quote one original sentence, using a window of at most 200 runes around the match for long sentences. A nationality or work-authorization statement never implies eligibility for a jurisdiction, and positive signals never override a rejection. Citizenship with a green-card or permanent-resident alternative only warns.

Required languages are detected by capitalised names and requirement phrases; company descriptions and optional languages do not count. Profile names are case-insensitive. When no `profile.languages` entry is recognised, comparison is skipped entirely; when only some entries are recognised, missing languages only warn. Otherwise, a missing language warns, as does a lower explicitly stated level (CEFR A1-C2, basic, intermediate, business-level, professional, fluent, advanced or native). An unstated profile level is not guessed. An `or` or `and/or` group, including a comma list ending in either joiner, is met if any member is listed; if none is listed, it only warns. Chinese and Mandarin share one family; common European native names are recognised in postings and profiles. Detection uses English requirement phrases; it is not a translation or legal-eligibility service.

Both new filter rules default off, including for existing presets: findings change warnings only, preserving scores and existing rejections. With a rule enabled, its quoted reason is an ordinary final filter rejection, visible among rejected jobs and subject to the existing application blocks. Sponsorship and right-to-work signals remain warnings.

Warnings remain broad, with optional and negated wording checked within each requirement's own window. Rejection needs a separate strict citizenship, residency, clearance or language template and a clean sentence (no negation or question), with no alternative touching the requirement, no preference in its own window and no negative key-value answer.

Comma-separated eligibility alternatives and conditional or limited-scope requirements only warn. A strict `for` tail must name this/the role, position or job; `Only ... citizens can/may` must continue with `apply`. For rejection, wrapped lines starting with a lowercase letter, a parenthesis, a conjunction or a condition/alternative word (such as `Unless`, `Except`, `Either` or `Alternatively`) are read together, including punctuated `or,` and `and/or`; bullets (including `o `), paragraph breaks and other capitalised lines stay separate. Warnings also read the posting as written, restoring any requirement missed after joining without duplicating a joined-reading warning for the same occurrence. Conditions anywhere in the clause and scope limits after the requirement prevent rejection, even when another eligibility term or language follows.

PUT preserves either rule's stored value when an older client omits its field; an explicit `false` still disables it (API contract 13).

### Score weights

| Component | Maximum points |
|---|---:|
| Title match | 25 |
| Skill match | 30 |
| Seniority match | 15 |
| Location and remote match | 10 |
| Salary or rate match | 10 |
| Domain or industry match | 5 |
| Freshness | 5 |
| **Total** | **100** |

Multiple desired seniorities use the best matching seniority; the score is not diluted by averaging several choices.

The skill match is the share of what a job asks for that the profile holds. What it asks for is every technology from JobPilot's vocabulary (`apps/api/internal/technology`) that the title or description mentions, weighted by how often it is mentioned, plus any skill the active filter lists or the profile holds that the job names. A skill of several words is named only where its words stand together, in the title or in the description; accented letters are part of their word. Ways of working such as agile, REST or TDD are not counted, and neither is a word in an everyday phrase: "go-to-market" or "go live" asks for no Go. A framework a posting names three times and the profile lacks costs more than a tool it names once. Matched skills keep the profile's own spelling; missing skills are what the job asks for that the profile lacks. A job that names nothing to go on scores a neutral 15.

### Evaluation output

Every match stores:

- Accepted or rejected state.
- Total score and component breakdown.
- Human-readable match reasons.
- Rejection reasons.
- Matched skills.
- Missing skills.
- Red flags and warnings.

Rejected jobs retain their calculated score for diagnosis and audit, but a high score never overrides a hard rejection.

The main matching implementation is `apps/api/internal/matching/matching.go`. Company normalization is isolated in `apps/api/internal/company/normalize.go`.

### Shadow scoring

In `shadow` mode, a match stores the extraction's evaluation, the extraction's ID, its text hash and when its answer was stored,
and the rules' score calculated at the same time because freshness points depend on the day, with the rules' skill part,
seniority part and number of matched skills, which the summary compares.
An extraction is used only for the exact text being scored. After the extraction route responds,
the API refreshes each account's shadow evaluation in the background under its matching lock.
A failure is logged and the stored answer stands. Discovery runs and manual imports take the same
lock when scoring a job. A match created while an answer is being stored
can lack a comparison until the next scoring pass, and the summary counts only shadows made
from the job's current answer. The background write changes only the shadow column and prepares
nothing. No trigger reads `job_matches`, so it opens, resolves and changes no notification.

With an extraction, the skill match is the share of the posting's required entries (weight 2),
nice-to-have entries and the team's stack (weight 1 each) that the profile holds, where an entry
is met by any of its alternatives. A general entry that names no technology itself, such as
"cloud providers such as AWS", is also met by a vocabulary technology its quote gives as an
example: after "such as", "e.g.", "for example", "for instance", "including", "like" or an
opening parenthesis that follows the entry's own words in the same list item (no comma,
semicolon, line break, "and" or "or" in between, except a comma right before the marker), up to
the end of the clause, the sentence or the parentheses. When another entry with the same quote names one of those technologies, the
model split that list into entries and the general entry takes no examples, so a list is never
credited to its neighbours. As with the rules, the
share counts entries that name a technology from the vocabulary, general entries with such
examples, and entries the profile holds; ways of working are left out. Any other requirement,
such as years of pre-sales work or communication skills, is listed among the missing skills when
it is required, but it does not lower the score. A posting with nothing left to count scores the
neutral 15. A stored comparison keeps the formula it was made with: after an upgrade that changes
how the extraction scores, saving the profile, an exclusion or the active filter re-scores every
match of that account before its summary is read.

### Scoring with the extraction

In `on` mode, a job with a current extraction is scored with it, and the user sees that
evaluation: the skill match above, the extracted seniority level, and the extraction's warnings
(years of experience, conditions). The comparison with the rules is still stored beside the match,
so the summary keeps working. A job without a current extraction (new since the last batch, a
changed description, a rejected answer, a server without a model) is scored by the rules as
before. What changes for a posting is that a profile skill it only names in passing no longer
counts: a sales posting that says "go farther" asks for no Go. Rejections do not change: the
filters, exclusions and eligibility gates read the posting either way, and an evaluation that
disagrees with the rules about a rejection is never shown. Storing an answer re-scores the
visible match of every account that has one, in the background under its matching lock, and
prepares nothing. The job page and `get_job` show the entries the score read, the seniority, the
years and the conditions, each with the posting's own words as its quote, as the employer's text;
they show them only for a match that was scored with that answer. Matches stored before the
switch keep the rules' result until they are re-scored: saving the profile, an exclusion or the
active filter once re-scores every match of that account.

## Application generation

Generation is deterministic and requires no API key. It produces:

1. A short recruiter message.
2. A cover letter.
3. A custom candidate summary.
4. Answers to:
   - Tell us about yourself.
   - Why are you interested in this role?
   - Why are you a good fit?
   - Salary expectation.
   - Notice period.
   - Work authorization.
   - Remote work preference.

The generator may only use data already present in the profile, skills, projects, work experience, and computed match. It must never infer or invent experience. Copy buttons are available in the UI.

An optional LLM adapter now exists, but deterministic generation remains the default and the fallback. See **Optional AI adapter** and **Answer bank** below. The factuality boundary is unchanged: a provider is only ever given stored candidate facts, and anything it writes is stored unapproved until the user reviews it.

## Optional AI adapter

AI is off by default and the product must keep working with it off. A disabled client returns `ErrUnavailable`, which callers treat as "fall back", never as an error.

Providers:

| Provider | Behaviour |
|---|---|
| `none` | No AI. Every feature uses its deterministic path. |
| `cli` | Runs an installed agent CLI (`claude`, `codex`) as a subprocess. Billed against a subscription rather than per token. |
| `ollama` | A local Ollama server. Private, but output quality depends on local hardware. |

Every completion is cached in `llm_cache`, keyed on the account, provider, model, task, system prompt, and prompt, so no account is served an answer written for another. A rolling per-hour call budget charges one unit per primary cache miss.

With `LLM_PROVIDER=cli`, set `LLM_BACKUP_PROVIDER=ollama` and choose a model with `LLM_BACKUP_MODEL` to enable the backup. It uses `LLM_OLLAMA_URL` and its own `LLM_BACKUP_TIMEOUT_SECONDS` (default 180). Only a failed or empty primary response on an active request triggers the backup, which checks its own cache first. Its drafts carry the source `ai_backup` and always need the user's review and approval.

`GET /api/ai/status` reports what is actually wired up.

## Answer bank

Application questions resolve in a fixed order, and that order is the cost model. Only step four can cost anything.

1. **Stored profile facts** - name, phone, notice period, authorization, salary, links. Pure lookups; no review needed. First and last name come from the profile's given and family names; until those are filled, a split of the full name is offered for review, because which word is the surname cannot be told from the name alone. A salary is stated with its period, "85,000 EUR per year" (yearly, as matching compares it with job salary ranges; a contract rate is per day), and is offered for review, because an employer will hold the candidate to a period the candidate did not write. A notice period of `0` reads "Available immediately"; a bare number, whose unit is unknown, is offered for review.
2. **Exact reuse** - this same question, previously approved for this job, this role family, or every job, the narrowest first.
3. **Similar reuse** - the same canonical question, approved for this job, for a sufficiently similar role and stack, or for every job.
4. **Provider** - only on a genuine miss. Stored unapproved.
5. **Deterministic wording** - the existing generator output.

The reuse keys are all deterministic and computed locally:

- **Canonical question key** from a local pattern table, so "Why are you a good fit?" and "What makes you the right candidate?" resolve to the same stored answer. A pattern matches a fragment of the question; a key a stored fact answers needs the whole question (see "Where the deterministic boundary sits").
- **Role family** from the job title, matched on whole words.
- **Technology signature** from a closed vocabulary, ranked by how often each technology is mentioned and then sorted, so the stored signature is stable and comparable across postings.

Each answer has a **scope**, chosen when it is saved or approved (web, MCP `save_answer` and `approve_answer`): `global` (every job), `role_family` (jobs of its role family, the default, and what every answer was before scopes), or `job` (one job only). A draft remembers the job it was written for, so approving it can narrow it to that job. For an answer without a job, the Answers page offers a search over your own open jobs to pick one, and a job's page opens a new answer for that job. Resolution prefers the narrowest scope: this job, then this role family, then an answer filed under the `general` family, then every job. A job-only answer is never offered to another job. The Answers page names its job, with a link, and says so when that job no longer exists: the answer is then used for no job.

Safety rules:

- A generated answer is stored **unapproved** and is never served until the user approves it. Approving it unchanged keeps its source, so it still reads as drafted by AI; only new wording makes the user its author. Saving wording that is already stored, approved or not, sets the approval that save asks for (contract 34); a draft generated again leaves the approval as it was. A draft never replaces an approved answer of other wording: when an approved answer to the exact question does not fit a form's options (the saved "Maybe" against a Yes/No select), the draft for that form is stored for that job only, and the approved answer, and the approved applications carrying it, stay as they were (contract 35).
- An approval of an application covers its required drafted answers, and every answer it reuses from the bank, as the bank held them then: editing, withdrawing, narrowing or deleting the bank answer behind one sends the approved applications carrying it back to review, and the sender checks them again when it takes one and as its post begins.
- A question with no supporting fact is left unanswered rather than guessed. Consent and data-policy questions are always left to a human.
- The rejected-job application lock applies here too: resolving answers for a rejected job returns `409`.

## CV upload, parsing, and approval

CV handling is deterministic. CV formats are machine-readable, so no model is involved in reading one, and a field the file does not contain stays empty and earns a warning rather than being invented.

Supported uploads: PDF, DOCX, Markdown, and plain text, up to 12 MB. Format is detected from the file's own bytes, so a mislabelled extension is still read correctly. A scanned image CV is reported as such; there is no OCR.

An uploaded PDF is read in a child process of the API's own binary (`api read-pdf`, started with an empty environment), because the PDF library puts no limit on the work a file can ask for: a stream of a few kilobytes can unpack to gigabytes, and arrays nested deeply enough overflow the stack, which ends a Go process without a chance to recover. One child runs at a time. It has 10 seconds and a 32 MB stack, may return 8 MB of text, and ends itself when it holds more than 128 MB; that is sampled every few milliseconds, not enforced by the kernel, so the peak can be higher, and the figure is chosen to leave room under the 512 Mi limit of the API container in `deploy/base`. A file that goes past a limit, or ends the child some other way, is refused with a 400 like any unreadable file, with the first line of the reader's reason. Another upload waits its turn for up to 10 seconds and is then answered 503, so someone who keeps uploading such files can delay other people's PDF uploads but nothing else. Tools that read a file of your own choosing (`cmd/cvdump`) and the read-back of a CV this server rendered stay in-process.

PDF text needs genuine reconstruction, because a PDF stores glyphs at coordinates rather than words in reading order:

- Text runs are placed by walking the page's content stream with the full text state (`cm`, `Td`, `TL`/`T*`, `TJ` offsets, and glyph widths from the font, including composite fonts), because the PDF library's row reader ignores everything but `Tm` and reports no widths: ReportLab paragraphs fused into one line and Word's separately drawn hyphens read as word breaks (#144). Runs that touch on a line are joined back into words.
- Columns are separated by locating the vertical gutter that almost no text crosses (a name or contact line running across it is allowed), so a sidebar does not interleave with the main column.
- Word breaks come from the document's own spaces where it has them; a space drawn as a run of its own is folded into the run it follows. Where a generator emits no spaces, breaks are inferred from the blank between runs, against a threshold that adapts to whether the font gives widths.
- A final repair pass fixes only unambiguous over-splits.

The location is the place named on the contact line ("Lisbon | Remote | +351 ... | me@example.com") when there is one, since a wrapped skills line can read like "City, Country"; a "City, Country" line near the top is used otherwise, or when it spells out the contact line's place in full. The headline is never the place ("VP Engineering, Payments"), as a line or as a part of the contact line: where it would have been, the place is the contact line's place when it names one, even where a fuller "City, Country" line follows ("Lisbon" stays over "Lisbon, Portugal", since "Berlin, Acme Ltd" under "Berlin" is an employer in Berlin and no layout rule tells the two apart); when the contact line names none, it is the first other "City, Country" line above the first section heading (a contact heading aside), and with neither there is none, with a warning. A line with a comma that is not read as the headline ("Senior Accountant, Tax") is still taken as the place.

Work experience is read from the whole document rather than the experience section alone, because a two-column CV places a page-two sidebar heading in the middle of the role list. A dated line must also carry a title to start a role, which is what keeps education entries from becoming jobs.

The approval gate:

1. Upload. The CV is stored **unapproved**, with the original bytes, the extracted text, and the parse.
2. Review the parse and its warnings.
3. **Import into profile** opens a review, `GET /api/cv/{id}/import`: every field, role and skill read from the CV, marked as new, a change to an existing entry (with both values), likely a duplicate (another spelling of a skill, or a role that shares two of employer, title and start date), or there already. What the CV lists twice is one item. Nothing is written yet. `POST /api/cv/{id}/import` with the review's `fingerprint` and the keys of the ticked `items` writes only those, and is refused with `409` when the profile or the CV changed since the review was opened. A change to a role or skill keeps what the CV leaves out. Only non-empty values are offered, so a field the parser missed can never blank out something entered by hand. The answer reports which employers were just added, because those employers become hard exclusions. Without `items` the request writes the named `fields` (all when none are named), and adds roles and skills only when `import_experiences` and `import_skills` ask for it. Projects are not read from a CV, and the profile has no field for education.
4. `POST /api/cv/{id}/approve` marks the CV as sendable.

The original bytes are kept so the file the user approved is the file that gets sent, never a re-render of it. Re-uploading a byte-identical file updates the existing record and clears approval, since the parse may now differ. Sent under the field name `file_unless_approved`, the file of an approved CV changes nothing and is refused with `409` `cv_approved`, decided in the same transaction as the save (contract 32). The MCP server's `upload_cv` always sends it that way, so an agent's copy cannot quietly send the applications using it back to review.

### Reviewed profile repair

A profile filled from a CV that parsed badly keeps the damage: the import above only adds, so it never removes a broken skill or a merged role. `/profile/repairs` replaces them from **the stored parse of one base CV the user chooses**. It does not read the file again, call a model, approve the CV or send anything. If that CV's stored parse is wrong, upload a corrected CV first. A proposal can also be made field by field, without a CV: see "Proposed changes" below.

What a proposal holds. Creating one changes nothing. The record keeps who asked for it (the browser or an agent token, shown on the review page), the source CV's record and parsed facts as they were with the SHA-256 of its file (not the CV's text: the record outlives the CV), the whole profile before (fields, roles, skills, projects and excluded companies), the profile as proposed, the list of fields that differ with both values, and the parser's warnings plus one for each role with unknown dates or no employer. It is the user's private data, kept even when the source CV is deleted later. Once it is rejected or restored nothing more can be done with it, and the user can delete it on the review page (a browser session only; no agent tool does it). A pending or applied one stays: it waits for a decision, or is what a restore needs.

What is replaced. Only facts the CV states: name, email, phone, location, links, current title, summary, certifications, languages, and overall years when the parse has a positive value (null means the CV states none, and parses stored before contract 18 used zero for that). The role list and the skill list are each replaced whole when the CV has one, and kept whole when it has none. Given and family name, desired titles, seniorities, salary, rate, currency, work preference, countries, time zones, authorization, notice period, industries and projects are never touched. An employer that leaves the role list is added to the excluded companies, by its name and domain (by its domain alone when the role had no company name), so a repair never lets a previous employer back into the matches; the user's own exclusions stay.

Proposed changes. `POST /api/profile/repairs` with `changes` instead of `source_cv_id` proposes new values for the profile fields it names (contract 44), so an agent can suggest a correction the user asked for. Roles, skills and projects are lists of rows: a stored row's `id` with the values to change or `"remove": true`, or a new row without an id; a skill is also known by its name, and rows not named stay as they are. The values follow the rules of the profile page, an unknown field is refused, and so is a proposal that changes nothing. Excluded companies cannot be proposed, except that an employer leaving the role list is added to them as above.

Who decides. `POST /api/profile/repairs/{id}/decision` takes `apply`, `reject` or `restore` from a browser session only; an agent token gets 403 whatever its scope. Each decision names the fingerprint the page showed (`expected_fingerprint`), and apply is refused with 409 when the profile, the excluded companies or the source CV (file, parse or text) differ from what the proposal was built from; approving or relabelling that CV in between does not. Restore puts back the whole state before the repair, with the rows' original ids, and is refused when the profile was edited after the apply, so it never overwrites later work. Apply and restore run the usual re-scoring of stored jobs; neither approves a CV or releases an outbox entry. On the review page each change has a tick, and `fields` names the ones to apply; without it all are applied. Exclusions follow the roles.

What a correction does to prepared applications. When an apply or a restore replaces, clears or removes facts, every application not sent yet goes back to review with a blocker and a notice naming the fields, and loses its approval; preparing it again with the corrected facts lifts it. A correction made while an application is being prepared holds that one back too. An addition holds back nothing, and neither do desired titles, preferred countries and industries, which only choose jobs. A tailored CV made before the correction is not attached by itself any more; one the user chose stays, with a notice. An edit on the profile page does none of this.

Limits and locking. A proposal is refused, with a message saying which limit, beyond 200 roles or 500 skills (in the CV or in the profile), beyond 2 MiB for the stored record, and when 20 proposals already wait for review; the cheap checks run in SQL before the snapshots are read. The list returns the newest 100; older ones stay readable by id. Every write to one user's profile (the fields, roles, skills, projects and excluded companies, a repair and `POST /api/cv/{id}/import` included) runs in a transaction that holds that user's advisory lock, so no profile edit can slip between a repair's comparison and its write, and an import that fails leaves nothing half written (contract 14). The lock is per user: one account's repair never makes another account wait. Requests for the same user queue inside the API process before they take a database connection, so many of them cannot use up the pool. Applying or restoring a repair and an import first wait for a scoring pass of that account already under way (contract 31). Then a repair or an import has 10 seconds in all, each statement 5 and the wait for the lock 5; one that runs out is rolled back and answered with 503. Each list of a snapshot is written with one statement, so a long profile is no slower to apply.

The CV's text is untrusted input. Nothing in it is interpreted: the review page shows it as text, the API stores it as JSON values, and the MCP tools return only a summary of a proposal (changed text fields, and roles, skills and exclusions as added and removed names), never the CV text or the snapshots.

Tests, all on invented data: `TestRepairCandidateKeepsAbsentFactsAndLogistics`, `TestRetainedExclusions`, `TestProfileRepairsPostgres`, `TestProfileRepairImportSerializationPostgres`, `TestProfileLockIsPerUserPostgres`, `TestProfileRepairLongListsPostgres`, `TestProfileTransactionBoundsPostgres`, `TestProfileRepairRoutesPostgres`, `TestDeleteProfileRepairPostgres`, `TestProfileUpdateIsAcceptedFieldByFieldPostgres`, `TestATailoredCVFromBeforeACorrectionPostgres` and `TestACorrectionDuringPreparationPostgres` in the API (the `...Postgres` ones need a migrated throwaway database), `TestProfileRepairTools` and `TestProfileRepairView` in the MCP server, and `components/ProfileRepairReview.test.cjs` and `app/profile/repairs/page.test.cjs` and `delete.test.cjs` (what each button sends) in the web app.

## CV tailoring and reuse

`POST /api/jobs/{id}/cv` decides which CV an application should carry, and returns one of three decisions:

| Decision | Meaning |
|---|---|
| `base` | The approved base CV already covers enough of the posting's technologies |
| `reused` | A tailored CV already approved for this kind of role covers this one too |
| `generated` | A new tailored CV was built. It is stored **unapproved** and cannot be sent until reviewed |

Tailoring re-emphasises what the candidate already has. It never adds and never removes:

- Every role, employer, title and date is carried through unchanged. Dropping an employer for relevance, or letting a gap close, would be a lie told on the candidate's behalf.
- Bullets are **selected and reordered** from the ones already written, never rewritten, so no achievement can drift.
- Skills are reordered so the posting's technologies lead. A technology the posting wants and the candidate lacks is reported as `missing`, never listed as a skill.
- Only the summary is newly put together, and only from stored facts. A drafted sentence stays when it is one of the candidate's own lines word for word (an "I" in front is allowed), or states nothing but the title with the stored years or with stored skills ("Backend Engineer with experience in Go and Kafka."). Any other is left out; when none is left, and with no provider configured, it falls back to deterministic wording.

**What changed.** `GET /api/cv/{id}` answers for a tailored CV with `changes`: a comparison of its text with the CV it was written from and the profile, both as they are now. `base` and `proposed` name the two documents (id, label, filename, fingerprint; `base` is the profile when no CV is stored). Each section is `unchanged`, `reordered`, `changed` or `left_out`, and each line `kept`, `moved`, `reworded` (with the wording it replaced in `before`), `added` (in the profile, not in the CV), `dropped` or `unsupported`, with the exact texts it rests on in `evidence`, each with its `source` (`cv` or `profile`). Whether other words still say the same is never guessed: a line is one of the candidate's own or a sentence of the title, years and skills as above, and anything else is `unsupported`. Case, quotes and a final `.` or `!` do not count; any other sign does, a comma too, as "Azure, DevOps" is not "Azure DevOps". The posting is not an input at all. `warnings` name skills, roles and lines left out, and `stale` says when a newer CV was uploaded or facts were corrected since. `blockers` prevent approval with 409, apart from the findings in the PDF below: a statement that is in neither source, more years of experience than stored in the summary or the headline, years of experience stated there or years of a skill that the profile and the CV contradict each other on (by more than rounding and the time since the upload), and a role whose dates they give differently, by year or by month where both name one. Where one title at one employer is given more than once within a year, which contract is which can stay a guess, so there other dates, and a line given for another of those contracts, are a warning; a line that no contract has still blocks. A line of a role may count somebody else's years ("Hired an engineer with 12 years of experience."), and whose they are is not guessed: more years than stored, or years the two sources contradict each other on, are a warning there. The comparison is deterministic. A CV's file never changes, so an approval is of exactly the wording shown; preparing different wording stores another CV, unapproved. The same comparison runs when an application is approved and again before it is sent, and a CV is not reused for another job when it finds a blocker, so an approval from before the sources changed, or from before contract 49, carries no unsupported statement to an employer. Preparing an application whose CV is approved but fails the comparison holds that application back with the reason among its `blockers`; the CV's approval and the other applications that carry it stay as they are, each checked when it is approved or sent. A CV whose parts were not kept with it, cannot be read or say nothing cannot be compared, which is a blocker too; preparing its application again stores the parts when the file comes out the same. The comparison and the approval hold the user's profile lock, which uploading or deleting a CV and changing a CV's approval take as well.

Reuse mirrors the answer bank: an approved tailored CV is reused for a later posting in the same role family whose technology signature overlaps by at least 60%. That floor is stricter than the answer bank's, because a CV emphasising the wrong stack undermines a whole application. Regenerating a byte-identical approved CV reuses the existing approval and original job's review instead of resetting them. Regenerating an unapproved identical CV replaces its job-specific review with the new posting's findings; reuse never revokes an existing approval or moves its outbox entries. Re-uploading a tailored PDF retains its stored findings so it cannot bypass its blockers.

### Rendering

Tailored CVs render as a single column, and the font is embedded.

After rendering, the PDF is read back through the same text extractor used for uploads. The review checks that the stored name, email and phone remain intact on a line, and that section headings and each experience's title, company and dates appear in reading order. Findings are stored in `parsed.text_layer`, with contact and reading-order failures in `parsed.blockers`; those failures prevent approval with 409. The web review shows blockers and keyword findings before approval, and `get_cv` returns them. `parsed.warnings` contains failures and keyword concerns; covered keywords stay in `text_layer` only.

Keyword coverage uses the shared technology vocabulary on the posting and extracted text: `covered` means present and supported by stored profile or CV facts, `missing` means supported but absent from the PDF text, and `gap` means unsupported and absent. `unsupported_present` warns that a term appears in the PDF but no stored fact supports it; review the summary. Certifications and education count as stored facts. A gap is reported, never inserted into the CV, and keyword findings do not block approval. These are findings, with no ATS pass percentage. All checks are deterministic and work with `LLM_PROVIDER=none`.

Both choices are load-bearing rather than aesthetic. A two-column CV interleaves its sidebar with the main text when a machine reads it - the failure this project's own parser had to be taught around - and the machine reading a submitted CV is usually the employer's ATS. The embedded font exists because the first renderer written here emitted an identity ToUnicode map, which silently turned "București" into a control character for every reader, including an ATS. Any replacement renderer must be verified by reading its own output back; `TestRenderedPDFIsMachineReadable` does exactly that.

## Reading employer application forms

`internal/ats` reads the form an employer's ATS publishes for a job, using read-only public endpoints. Nothing in that package submits anything.

Every reader connects only to public addresses, checked on the address being dialled, after DNS, and never through a proxy: a board's host that resolves to a loopback, private or link-local address is refused. The Greenhouse, Ashby and recruitee.com readers follow a redirect only within the origin they first asked (same scheme, host and port, no user info), checked before the hop is requested; anything else leaves the form unread for now, never the job closed. Personio has its own boundary, below. An origin set through `ATS_GREENHOUSE_URL`, `ATS_ASHBY_URL` or `ATS_RECRUITEE_URL` is the operator's choice and may be local, which is how a test stack serves the boards itself; a Recruitee posting on an employer's own domain stays on the guarded client even then.

Greenhouse publishes a complete form schema: every question, its type, whether it is required, and the full option list for each select. Reading it up front is what makes automated applying tractable, because each question can be resolved against the answer bank before anything is submitted, and a select is answered with one of its own options rather than by guessing at a page's DOM.

Some employers host their Greenhouse board on their own careers site, so a posting links to `careers.example.com/?gh_jid=123`: the job id, but not the board the API needs. Greenhouse's original board host, asked for that job id alone (`boards.greenhouse.io/embed/job_app?token=123`), answers with a redirect naming the board. The reader makes that one request, reads the redirect without following it, and then reads the form from the board API like any other Greenhouse job. Greenhouse answers 404 for a job id it no longer has, and since the request names the job, that closes it; any other answer leaves the form unread rather than the job closed. The background link check asks the same address instead of the careers page, which looks the same whether the job is open or not. Greenhouse's own embed link carrying only a job token (`boards.greenhouse.io/embed/job_app?token=123`) is looked up the same way.

Ashby has no documented form API, but its public job page loads the form from `jobs.ashbyhq.com/api/non-user-graphql` (`ApiJobPosting`), and the reader asks that endpoint for the same data: sections of fields with a title, a type and a required flag, and the options of each select. It needs no account and returns only what any visitor to the posting sees. Types map onto the same fields as Greenhouse's (a yes/no question becomes a Yes/No select), the resume upload is recognised by Ashby's `_systemfield_resume`, any other upload stays a question for the user, deactivated fields are left out, and a type the reader does not know is kept as text rather than dropped, so a required question is never silently lost. Ashby answers a posting it no longer has with `jobPosting: null`, which closes the job like a 404. Equal-opportunity survey forms are counted as skipped and never answered.

Recruitee serves every careers site, on `<company>.recruitee.com` or on the employer's own domain, with a public JSON API beside its pages: `/api/offers/<slug>` describes an offer and its form. The reader lays it out as the applicant sees it: the standard fields the employer switched on (phone, CV, cover letter, photo, academic title), the location question when it is shown, then the employer's own questions in order, with Recruitee's HTML-escaped text unescaped. A salutation states gender, so an optional one is skipped and a required one is left to the applicant; a photo, like any upload other than the CV and letter, is theirs to add. On recruitee.com a 404 means the offer is gone. A posting on another domain at a `/o/<slug>` path is only read once the API there answers, and a 404 closes it only when that host's offer list shows it is a Recruitee site. An answer that is not Recruitee's JSON means the site is something else, applied to by hand; a timeout or server error leaves the form unread for now, never written off. The API is always asked over https. Those employer domains are reached through a client that refuses private addresses, shared with the link checker, since the host comes from a job link.

Personio publishes no form API for applicants. Its careers pages (`<company>.jobs.personio.de/job/<id>`) are a Next.js site, and the page at `/job/<id>/apply` carries the job's whole form in the data it streams to the browser: each field's label, type, required flag and options, and the document slots. The reader decodes that data, read-only and only on Personio's hosts. Options arrive as an id-to-label object and are read in the page's order; the terse standard labels ("First", "Last") are named the way the answer resolver knows them; the CV and cover-letter slots are attached, and any other document is the applicant's to upload. A 404 or 410 for the job means it is gone, and so does being sent to Personio's home page, which is where Personio sends a company it no longer hosts. Redirects are checked before each hop: only hops to a Personio career site over HTTPS on the default port (an ASCII host, no user info) are followed, the home page over HTTPS is judged from the redirect without being requested, and any other target is never requested and leaves the form unread, as does a 3xx status the client never follows. A page that stops carrying the form leaves it unread, never the job closed.

Lever and SmartRecruiters are detected so the composer can name the ATS, but their forms are not read yet, so those jobs report `ErrUnsupported` and are applied to by hand.

Two kinds of question are never answered automatically, and both are matched on the **label** rather than on where the question sits:

- **Protected characteristics** - gender, race, ethnicity, nationality, disability, veteran status and the like. These are dropped from the form entirely and reported as skipped. Greenhouse has dedicated compliance and demographic blocks, but employers are free to put the same questions in the ordinary list instead, and some do: Canonical asks for gender, nationality and race as regular *required* fields. Trusting the block alone let exactly those questions become answerable, which is why labels are checked.
- **Declarations** - undertakings the applicant makes personally, such as confirming the wording is their own or accepting a policy. These stay on the form but are marked, and the composer leaves them. Ticking one would be making a statement in the user's name, which is a particularly poor thing for a tool that drafts text to do.

### Finding boards

A board token is the company slug in a careers URL, which is a poor thing to have to know. `GET /api/discovery/suggestions` returns employer boards checked against the live API, and `POST /api/discovery/detect` reads the provider and token out of any posting or board link the user pastes. A careers-site link to a Greenhouse posting (`careers.example.com/?gh_jid=123`) names no board, so detection then makes the same single lookup the form reader makes (see above), at Greenhouse only and with a five-second limit; the pasted link is never fetched, and a failed lookup leaves the answer as it was. The Discovery page offers both, and the MCP `detect_board` tool uses detection too.

### Where the deterministic boundary sits

Application questions fall into three kinds, and the split is asserted by tests rather than left to judgement:

| Kind | Example | Handling |
|---|---|---|
| A stored fact answers it | country of residence, previous employer, sponsorship, a location gate | Resolved locally. A provider must never be consulted |
| Only the candidate can answer | high-school results, post-employment restrictions, accessibility needs, how they heard about the role | Left unanswered and flagged. Nothing is invented |
| It needs writing | why this role, describe your experience with X | A provider is legitimate; without one it falls back to deterministic wording, always flagged |

`internal/answers/corpus_test.go` holds 50 question labels read from live Greenhouse boards (Canonical, Grafana Labs, GitLab, Mozilla, Datadog), each tagged with its kind. Three tests enforce the boundary in both directions: stored facts must resolve with no provider configured, personal questions must **not** resolve from stored facts, and writing questions must always ask for review. `TestDeterministicCoverage` is a ratchet - it fails both when coverage drops and when *more* questions resolve than are declared as facts, so neither erosion nor over-reach passes silently.

Measured on GitLab's real 17-field form: 13 fields resolve with no model call, and blockers fall from 10 to 3.

Six rules earn their own note, because the failure modes are not symmetric:

- **Whole labels.** A stored fact fills a question only when the whole of it is a label for that fact ("E-mail address", "LinkedIn profile URL", "Current company") or asks for the candidate's own value ("What is your notice period?", "How many years of professional experience do you have?"); the remote-work preference is read the same way. Sharing words with such a label is not enough, and there is no language test: "E-Mail-Adresse (Referenzperson)", "Phone number of your current manager", "Email and phone" and "Remote-Erfahrung (Jahre)" get no key, no stored fact and no answer reused by kind, and are left for review like any question nothing recognises. Marks and markup around a label ("Email *", "Email (required)", `<b>Email</b>`) do not count; text in brackets does, and so do letters outside ASCII, which comparing drops, so a question holding any is never a whole label. A question ends in free text only where it names a place, an employer, or the skill or kind of experience its years are asked for. `wholeForms` in `internal/answers/classify.go` holds one anchored form per key, beside the fragment rules it narrows: a question's key is the fragment rules' key or none, never another one. The keys of the three notes below have no form there: a work authorization or sponsorship question keeps its key and is answered only through the closed templates, and the residence, title and location-gate keys follow the whole-question patterns in `narrowed`; a question holding letters outside ASCII is not answered from the profile under those either, a location gate apart, which reads its place names itself (contract 37).

- **The current employer** is the one company of the roles marked current. With no such role, with two companies, or with a current role that names none, "Current employer" is answered only from an answer the candidate approved for the name, in that wording or another, never by a provider. Any other question that mentions the current employer ("How many years have you worked at your current company?", "Current employer email address", "Why do you want to leave your current company?") is the candidate's own, the notice period apart ("What is your notice period at your current company?"): what it asks about the employer is not guessed. It has no key, so it gets no stored fact, no answer to another question, no provider draft and no template wording, only the candidate's approved answer to that very text, and that answer is never reused for another question. A mention is "current", "currently", "present" or "presently" and "company", "employer" or "organisation" anywhere in the question, or "your company", "your employer" or "your organisation" (`AboutCurrentEmployer` in `internal/answers/classify.go`), so "Which companies are you currently interviewing with?" is left for the candidate too; "current job" and "current team" are no mention. A name is chosen in a list only as the option with the same text, never by what an option posts, and neither the CV nor the cover letter fills a text box that mentions the current employer (contract 42). A letter prepared as an upload is never put in a text box.
- **Select all that apply.** An answer selects options by their own text, case and spacing apart: no alias, no part of a word, no letter dropped, so "USA" does not select "United States" nor "Eng" "English". A stored list (languages, work preference) is matched item by item. A saved or drafted answer is one text, read as whole options with ", " between them, since an option may hold a comma too ("English, fluent"); it needs exactly one such reading. When an item matches no option, or the text can be read two ways, the whole answer is left for the candidate, never shortened to what did match, and no similar answer, draft or template wording takes its place; so is a question whose options are not known. The options chosen travel as a list (`selections`) through the outbox to the sender, which never splits the text again and chooses each by the option's own text: one a browser would show as something else is not chosen. A checkbox or radio button goes by its value, since its label on the page is not read, so a form whose values are codes is handed back. So is an application whose option is gone, stands in a disabled group or posts the same value as an option with another text, or whose field takes no choices any more; the outbox page shows them one by one, and an application prepared before the list existed has to be prepared again. The current employer's name is always one option, so it is given where the options are not known, and an older application that holds it as text stands (contract 43).
- **Location gates** ("Are you currently located in Bangalore?") resolve Yes for a place the candidate is in, and No for a specific place they are plainly not in. A grouping with no membership test - "the Nordics", "the Balkans" - is left unanswered, because it might contain them. Claiming to live somewhere they do not would be a false statement to an employer; failing to answer only costs a click.
- **German questions.** Three kinds are read in a closed set of German wordings (`internal/answers/german.go`), formal and informal, and only when the wording is the whole question: a language at a level ("Sprichst du Deutsch auf B2/C1 Niveau?"), a location gate ("Hast du einen festen Wohnsitz in Deutschland?"), and how the candidate found the employer ("Wo bist du auf uns aufmerksam geworden?"). The gate follows the location rules above, with German country names. A language question is answered yes or no from the level the profile states for that language ("German (C1)"); a language without a level, "fluent", or a level on neither side settles nothing, nor does a form that offers anything but a yes and a no (in a list of levels "None" is a level), and only the answer approved for that very text answers it, never one about English or another level. Where the candidate found the employer comes from the answer bank, as in English. "Yes" and "Ja" are one answer: a select gets its own option, and a yes or no from the profile to a German free-text question is written in German, while an approved answer is sent as it was written. An answer about where the candidate found the employer serves another wording of that question only, and a German form's option only when it is that answer word for word; in the other language it serves only as such an option. A question that holds more than one of these wordings ("Wie hast du von uns und der Konkurrenz erfahren?") takes only the answer saved for its very text. Other German questions are left for review.
- **Eligibility and sponsorship** resolve only from an explicit authorization statement, and only when nothing else in it denies or limits what it says: "Not authorized to work", "Right to work pending" and "Authorized to work in Portugal only" give no "Yes" or "No" and leave the choice to the candidate, with no similar answer, provider draft or template wording in its place, while "no sponsorship required" denies a need and still answers. No list of denials is complete, so beside the phrase only known plain words, countries, and a capitalised name where a place or a nationality stands may appear (`internal/answers/work_statement.go`); any other word leaves the question to the candidate too (contract 51). A statement that denies or limits something without any of these phrases ("Requires sponsorship") settles neither question and keeps a similar answer from doing so, "Currently, no sponsorship required" says nothing of the future, and an application prepared earlier with an answer to a similar question is refused while the statement leaves that question open; a draft to either kind of question is approved for its very text only (contract 52). A citizenship alone is never enough: an EU citizen still needs sponsorship for a role based in the US, so inferring from it would answer for the wrong jurisdiction. For the same reason the statement answers only a question proven to ask that one thing and to name no place. The proof (`namesNoPlace` in `internal/answers/places.go`) never recognises places, and it is no list of allowed words, since a second question or a country code can be built from allowed words: the whole question must be one of a closed set of templates built from a few parts, with nothing before, inside or after it. The text, its spaces collapsed, is letters and single spaces with at most one question mark at the end, and no word has two capitals. Authorization as a state: "are you" or "will you be", then optionally "legally", "currently" or "lawfully", then "authorized", "authorised", "eligible" or "permitted", then "to work", then optionally "legally" or "lawfully", optionally "full time" (or "full-time", the one hyphen read) and optionally a place that names none. Authorization as a right: "do you (currently) have (the) (legal) right to work" and optionally such a place. The labels "work authorization", "work authorisation" and "work authorization status". Sponsorship as a need: "will you", "do you" or "would you", then "require" or "need", optionally "visa", "employment" or "work", then "sponsorship", optionally "for a visa", "for an employment visa", "for employment visa status" or "for a work visa", and optionally "to work", "to continue working" or "to remain" in such a place; it says when once at most, before the need or at the end: "now", "currently", "in the future", "now or in the future", "now or in future" or "currently or in the future". A place that names none is "here", "in the/this country/location", "in the country/location where/in which this/the job/role/position is based/located", "in the country to which you are applying", "in your (current) country/location" or "in your country of residence". The options, when the form has any, are each exactly "yes" or "no", whatever their case. So "Are you legally authorised to work full-time in the country where this job is based?" and "Will you now or in the future require sponsorship for a visa?" are answered, while "Do you require sponsorship or a work permit?", "Are you authorized to work here / currently employed full time?", the labels "be-work-authorization" and "Visa sponsorship" (a yes to a bare noun may mean having it), a question with "(required)" or "*" after it, and options such as "No, I will not require sponsorship" are left for the candidate. "Allowed to work" and "entitled to work" are in no template and no rule reads them, so "Are you entitled to work here?" is left for the candidate too. A wording outside the set costs a click, while a place or a second question the software failed to recognise would be a false statement to an employer. Every other question the authorization or sponsorship rule reads is the candidate's own, and so is any question holding a trigger word, whichever rule reads it: a word starting with `authoriz`, `authoris`, `sponsor`, `visa`, `permit`, `eligib`, `entitle`, `allowed`, `legally`, `lawfully`, `citizen`, `nationalit` or `immigra`, or the phrases "right to work", "permanent resident", "green card" and "work status", or "allowed to work" or "entitled to work" inside any word ("disallowed to work") ("Do you have authorization to work remotely in Canada?", "Are you a US citizen?", "Nationality"). Such a question gets no profile fact (the recorded years of a skill it names included), no similar answer, no provider draft and no template wording. Only the candidate's own approved answer to that very text is reused (the same characters, whatever their case and spacing, so "in 日本" is not "in 中国" and "(required)" after it makes another question), and only as they approved it: an approved "Yes" is not fitted onto "Yes - US citizen". An application prepared earlier keeps the answers it was given, so approving it, taking it for sending or posting it is refused until it is prepared again when it answers such a question any other way, or carries, to any question, a profile answer other than the one the profile gives today, case and spacing aside: every profile answer is looked up again, so after a profile edit that changes a prepared answer the application asks to be prepared again. Those checks hold the profile lock shared, taken before any row: approving and posting wait for a profile write in progress and then see it, and a profile write waits for a check in progress. The sender never waits: it leaves the entries of a user whose profile is being written approved for a later round and takes the next user's oldest due entry in the same claim, passing over at most four such users before it leaves the rest for the next round (contract 36).
- **Country, city and location** questions are answered from the stored location only when the whole label or question asks where the candidate lives or is based ("Country of residence", "Which country do you live in?", "What country are you in?", "Where are you based?", "Are you located in Germany?"). The country of a degree, a citizenship, a birth or an employer, "Location of previous employer", "Are you working in Berlin?" and a time zone question about someone else are left for review. A question one of these rules, or the title, authorization or remote preference rule, reads only in part is left unread: it is never handed to a later rule, which would answer it from another fact ("Do you work in a hybrid setup?" gets no remote preference). Such a question takes an answer from the bank only when it was saved for that very text, and only as written: not one saved with "(optional)" after it, and not a "Yes" fitted onto an option that says more. Like a location gate nothing stored answers, it is otherwise left unanswered, with no provider draft and no template wording: a draft would be saved under the question's own text, where a later look would take it for the answer the user approved for other text. A location gate is answered only when the whole question, its spaces collapsed, is a list of places and nothing else, and onto an option that says yes or no and nothing more. "Or" and "/" separate alternatives, and every part must be a country or region the software knows or the candidate's own city or country. A list with an empty part is no list: something stood there or was cut, as in "Portland, OR", "Germany, or Spain" and "Portugal or". Countries and regions alone are a list to choose from ("Germany, Spain or the UK"); beside any other name a comma narrows, so "Paris, France" is one place and is answered only when every part is the candidate's: for someone in "Paris, Texas, United States" it is left for review. "And" joins nothing ("Germany and Spain" is no place the software knows). "Are you based in Lisbon and a US citizen?", "... or willing to relocate?", a city other than the candidate's ("Bangalore"), a grouping without a membership test ("the Nordics") and a name that may mean two places ("Georgia", or "England" for someone whose location says only "United Kingdom") are left for review, and a "No" also needs the candidate's own country to be one the software knows. The gate is read a second time place by place, as it was before the list reading (`anyPlace`), and answered only when both readings give the same answer: for a stored location in three parts ("Munich, Bavaria, Germany") the country, alone or beside the city, answers, while "Munich", "Bavaria" or "Paris, Texas" alone is left for review, and so are a country with "and" in its name and a question with two spaces between "are" and "you". Every gate is the same kind of question whatever place it names, so a gate never takes an answer approved for another one: only the candidate's own answer to that very gate is reused, and an application carrying a similar answer to a gate is refused when it is approved, taken for sending or posted. The current title likewise answers only the whole labels and questions "Current title", "Current job title", "(What is) (your) current role" and "(What is) your present (job) title", not a question that mentions "your current role"; "Current position" and "What is your current job title?" are read by no rule (contract 36).

## The outbox

`POST /api/jobs/{id}/compose` assembles a whole application - the CV, the cover letter, and every form answer - and queues it. **Composition never sends.** The user reviews exactly what an employer would receive. A closed posting is refused with 409; an open job's link is checked again first, because postings close between the background checks.

A background check revisits the links of jobs somebody still matches, at most once a day each, 25 every five minutes with a pause between requests and at most ten with a link on one site, the aggregator's or the employer's. Postings of the last two weeks and those with an application prepared and not sent come first. Only 404, 410, Greenhouse's `error=true` redirect to a named board and Personio's redirect to its home page close a job. A Personio career site is asked as the form reader asks it, so a redirect to any other site is not followed and closes nothing. The check goes by the posting's own page; preparing an application goes by the form, which is read first and proves the posting open. Timeouts, 403, 429, 5xx, a form that could not be read, and a page that asks to sign in or for proof of being human, unless it names the job beside that, say nothing about the posting and leave it as it was: `last_checked_at` is the latest attempt, `check_problem` says why it got no answer, and `verified_at` is the last one that did. The pages show such a job as "Unable to verify", with the time. The checker refuses loopback, private and link-local addresses (checked after DNS), since the links come from feeds and users. A Greenhouse, Lever or Ashby job that its board's full feed stops listing is closed too, and reopened if the board lists it again. Each closing is kept, and the job page lists the earlier ones.

An Arbeitnow posting links to Arbeitnow's own page, whose `<posting>/apply` redirects to the employer's application page. The check reads that redirect once, without following it, and stores the target as `employer_url` when it is an http or https page off the aggregator. A posting that names no such page is asked again after 30 days, or when an application for it is prepared; a lookup that failed is made again with the next check. Postings never asked yet are checked first, without waiting a day. Composing reads the form there, so a posting Arbeitnow found on Greenhouse is answered like any Greenhouse job, and the job page's apply button opens the employer's page directly. The redirect still answers after a posting closes, so it never decides liveness itself; once the employer's page is known, the check visits both, and the employer's page alone decides: where it gives no answer the posting stays open, and the check says when it is gone from Arbeitnow. A posting gone from Arbeitnow or Remotive while the employer's page is unknown is closed too, but shown as "No longer listed" (`closed_by_listing`) instead of "No longer available". A Remotive posting is checked for being open like any other, but JobPilot never looks for the employer's page behind it: Remotive's API names none, `<posting>/apply` answers 404, and its terms ask for links to go to Remotive. It keeps Remotive's link, and such an application is made by hand.

Which CV goes out is shown and stays put. An entry names its CV by file: `cv` carries the id, label, filename, role family and `fingerprint`, the file's SHA-256, whose first eight characters the page shows as the version. A stored CV's file never changes; a new file is a new CV. `POST /api/outbox/{id}/cv` attaches the CV the user chooses, from a browser session only, and `cv_decision` is then `chosen`: preparing the application again keeps that CV, approved or not, until the user chooses another or deletes it. Choosing another CV withdraws an approval of the application. Without a choice, preparing again picks as described under tailoring, keeps an approved tailored CV built from the latest upload, and leaves a notice naming the earlier CV whenever the pick is another one. When the job's title fits no known kind of role, the application is blocked until the user chooses its CV, whichever one was picked or written for it; at start-up the API puts the same blocker on unsent applications prepared before contract 40. Once sent, `sent_cv` (document id, filename, fingerprint) records the file the employer got, and the application history shows it, also after the CV is deleted. The three are empty when the employer's form took no CV, and `sent_cv` is absent for an application sent before contract 40.

The CV sent with an earlier application to the same company can be used again. Where one job or application is read, and in the outbox, the `cv` of an `application_history` entry says in `state` what became of that file: `available` (still stored, the same file, approved), `withdrawn`, `changed`, `deleted`, or `unverified` when it was sent before JobPilot recorded files. Only an available one has "Preview previous CV", and "Use this CV" while an application is reviewed; the others are named for information. The page names a newer version and the kind of role each was written for: a later upload, or a later approved tailored CV for the same kind of role. Using one is the same choice as above, with `earlier_application`, the `id` of the history entry: the server compares the stored bytes with what that application was sent with, refuses with 409 when they differ or the CV is not approved, and approves nothing itself. An entry without any CV identity says "CV used: Unknown" and still counts.

**Reviewing one.** An open question is answered where it stands, in two steps. "Propose for this application" stores a correction, which the user then accepts with "Use this wording"; "Save to my answers" stores an unapproved answer for this job only, which is approved by a button of its own and used once the application is prepared again. Neither approves or sends the application, and a refused save keeps what was typed. A question only the user's own saved answer may answer offers no proposal. What is shown and approved is the application as it was last read by itself, and a draft is approved only as it was read, for the application that carried it then. Until it was read, the application can only be removed: its CV, its wording and preparing it again wait too. Approve is disabled until that reading says nothing holds it back, once the posting has closed, was applied to before or the job is rejected, once the user recorded the application as applied, and until a required email address is confirmed. A closed, rejected or already applied to one can only be removed. A failed one that may have arrived says to check with the employer first. Every status is counted by itself: approved is not sent, and one the user applied to by hand is not called sent.

**Corrections.** The cover letter and each answer of a prepared application can be corrected without sending anything. `POST /api/outbox/{id}/corrections` stores a proposal: the exact wording, what it rests on (`basis`), and the entry's `version` it was written against. It changes nothing, not even an approval, and shows on the entry under `corrections`. Only the user accepts one, in the web app: the wording then goes into the entry with the source `correction`, an approval is withdrawn, and the version moves on, so an approval given for the earlier text is refused. One proposal waits per text; another replaces it only by naming it in `replaces`. Not open to a correction are an upload, a declaration, a question that takes only the applicant's own saved answer (work authorization, the current employer, whether they live in a named place, one a rule reads only in part), an option the form does not offer, and an application that is being sent, was sent, failed or was cancelled. Preparing the application again keeps an accepted wording, unless the question changed, the form no longer asks it, or the profile was corrected since; a notice then says what was left out. "Stop using it" takes an accepted wording back and blocks approval until the application is prepared again. JobPilot does not check a proposal against the profile: the page says so, shows its basis and asks the user to. A proposal made through MCP is an agent's, also when the MCP server signed in with the user's password. When a wording was accepted stays on record after it is replaced or taken back, and each step names the proposal on the timeline. The form's voluntary personal questions, which JobPilot never answers, are listed under the answers (`form.skipped`, and `left_blank` in MCP).

A profile read wrongly from a CV can hold a section heading, an address or dates where the name, the current title or the latest role belongs. No cover letter is then written, by preparing an application, by `POST /api/jobs/{id}/generate` (409) or by discovery, and the blocker or refusal names the field to correct.

An entry records two separate things:

- **Blockers** stop approval: a CV that is not approved, a job whose kind of role JobPilot cannot tell until its CV is chosen, a required question with no answer, a missing profile email. Approval is refused while any stands, and that check lives in the store rather than the handler, because it is a safety rule rather than a UI concern.

Approval is the user's consent to send exactly what the entry says, so it is checked again at that moment, not taken from compose time: only an entry waiting for approval (`ready`, or `needs_review` with its blockers cleared) can be approved, and one already approved stays as it is; its CV must still exist and be approved; every required answer a model or the template drafted must have been reviewed (an AI draft approved in the answer bank with the wording the entry carries, and not narrowed to another job or kind of role; template wording never counts, so the user saves their own answer and prepares the entry again); every answer reused from the bank (`bank`, `bank_similar`), required or not, must still come from an approved bank answer the resolver could still reuse for this job (not narrowed to another job or to another kind of role), giving the wording the entry carries (for a select, the option it was fitted to); every answer filled in from the profile, required or not, must be to a question still read as asking for that fact, going by its label, and an answer reused by kind (`bank_similar`) must not be to a question the whole-label rule has left without its key (an application prepared before contract 37 may carry either, and is prepared again); and the posting must still be open. The entry stays locked from the checks to the approval. Only a signed-in browser session can approve: the route refuses agent tokens, whatever their scopes, because the consent cannot come from an agent.
- **Notices** inform without blocking: voluntary demographic questions left blank, or a cover letter that fell back to the template. Treating these as blockers would make an application permanently unapprovable, since there is nothing for the user to fix.

Statuses are `needs_review`, `ready`, `approved`, `sending`, `sent`, `failed`, and `cancelled`. Recomposing an entry the user already approved resets it to await approval again: a prior approval was given for what the entry said then, not for whatever it says now. An approval names the `version` the page showed, so one given on a page opened before the application was prepared again is refused, and the page shows the new content instead (an address still to be verified while the server sends email gets its 403 first). For the same reason an approved entry goes back to `needs_review`, with a notice, when its CV loses approval or is deleted, and when an answer bank entry behind one of its required drafted answers or reused answers is edited, withdrawn, narrowed to another job or another kind of role, or deleted; approving that answer again lets the entry be approved again without preparing it anew. An entry already `sending` goes back the same way until its post begins (`submit_attempted_at`). A sent entry is never overwritten, and one being sent can be neither composed, approved nor cancelled (409).

### Sending approved applications

With `OUTBOX_SENDER_ENABLED=true`, the API sends approved entries through the employer's own form (`internal/sender`). It is off by default, so an instance whose approvals predate sending never sends them on upgrade.

- **Which entries.** Only `approved` ones, oldest first, once `OUTBOX_SEND_DELAY_SECONDS` (default 120) have passed since the approval, so the user can still remove one. An approval wakes the sender for that moment; otherwise it sweeps every minute, ten entries at most, two seconds apart. Taking an entry moves it to `sending` in the same transaction that checks the approval again: the CV still approved, the reviewed and reused answers unchanged, the posting open, and the job not excluded by the user's rules. An entry that fails a check is marked `failed` with the reason. The same checks run once more in the transaction that records the post, since the employer's form is fetched in between: an entry whose CV or answer no longer stands approved goes back to `needs_review`, one whose job was excluded or closed is `failed`, and neither is posted.
- **How a form is filled.** Greenhouse only, for now: the board API's form schema is not a way to submit (that needs the employer's key), so the sender reads the job's hosted form page (`job-boards.greenhouse.io/<board>/jobs/<id>`; under a fake `ATS_GREENHOUSE_URL`, that origin) and fills it as an applicant would. Each answer goes into the field the form schema named at compose time, a select gets the option whose label matches, the approved CV is uploaded as the file, the cover letter goes into its box (or as a text file), and the page's hidden values are sent as the page set them. Declarations, personal choices and other uploads are never filled, and neither is an optional answer a model or the template drafted that the user has not approved. A form page over 4 MiB is handed back rather than read in part. The post goes only to the page's own origin, with a `User-Agent` that names JobPilot; nothing pretends to be a browser.
- **What comes back to the user.** Anything the sender may not or cannot fill is never forced, and nothing is posted: a page that loads a CAPTCHA or bot check (reCAPTCHA, hCaptcha, Turnstile and the like; every live Greenhouse and Lever form checked on 2026-10-15 has one), a form built by script rather than plain HTML, a field the entry carries that the form no longer has, a required field it does not carry, an answer the form does not offer as a choice, a page that moved off Greenhouse. The entry is marked `failed` with the reason in `error`, and the web app shows it as a task: open the employer's form, apply, and record it with "I applied". Other ATS forms (Ashby, Recruitee, Personio) are handed back the same way; Lever is not read yet (jobpilot#105).
- **What the page shows.** While an application is approved or being sent, the outbox page reads the list again every five seconds, so it shows the outcome without a reload. It asks nothing when no application is on its way, on a server that does not send, while the page is hidden, or once another tab has signed in as someone else. An application still in review is not replaced while the user reads it: the list shows its new status, and approving it names the version on screen.
- **Never twice.** Just before the post, the entry records `submit_attempted_at`, which nothing clears, not even composing it again: an entry posted once is never posted again. A refusal from the form (4xx), or the form answering with itself again, is a hand-back; a server error, no answer, or an answer that confirms nothing (a redirect back to the form or to nowhere, a challenge, a page too large to read) is `failed` with a reason saying it may have arrived. Only a page that is not the form again, or a redirect onward, counts as sent. An entry left `sending` for ten minutes (a stopped API) is written off the same way, saying whether it was posted. A sent entry is `sent` with `sent_at`, and its application moves to `applied` unless it has moved on already.

Measured against a real Greenhouse posting with a 17-field form, 14 fields resolved without a single model call: 10 from stored profile facts, 2 from the answer bank, plus the CV and the cover letter.

## Notifications

One list per user of everything that waits for the user's decision: unapproved answers (`answer`), unapproved CVs (`cv`), outbox entries in `needs_review` or `ready` (`outbox`), applications the sender handed back (`handed_back`), and applications in `applied` or `interview` with no status change for the user's `quiet_application_days` (default 10, `quiet_application`). A row opens when an item starts waiting and is resolved, not deleted, once it stops, so the list keeps a history; an item that waits again opens a new row. The web app shows the open count as a badge and the list at `/notifications`; agents read it with `list_pending_decisions` and the `review_pending_decisions` prompt.

Triggers on `answer_bank`, `cv_documents` and `application_outbox` keep these kinds current in the same transaction as every write, so no code path that changes an approval or an outbox status can leave the list wrong, and each transition is recorded when it happens. A `handed_back` item opens when an entry becomes `failed`, carries the reason, and resolves when the application is prepared again, cancelled, deleted, or recorded as applied or further along; none opens for an application already made. The feed neither lists nor counts one while its posting is closed or its match rejected, and shows it again when that is over. The employer's link is looked up as the feed is read and never stored, so a rejected job's link is not shown. `kind` is free text and `subject_id` names the item in its own table, so a new kind needs no schema change: the code that owns the item calls `store.OpenNotification` and `store.ResolveNotification` (the SQL functions `notification_open` and `notification_resolve`) inside its own transaction. Reading the feed first opens due quiet-application reminders, once per status period; a dismissed reminder stays resolved until a later status change starts another period. A status change resolves the reminder in the same transaction; the application page can dismiss it without changing status, and dismissal keeps it resolved for that period. Notes edits and saving the same status do not restart the clock. Terminal statuses do not surface. Reminders open only during the 60 days after the configured quiet-day threshold is reached; applications whose match is rejected open no reminder. There is no daily background pass; the API has no daily loop. Pages follow on with `after`, the previous page's `next`. `detail.href` is the web page where an item is resolved; the web app follows it only to its own paths. The one link that leaves the app is a `handed_back` item's `detail.employer_url`, and only when it is an http or https address.

## External application history

An application made elsewhere belongs in a private ledger, not the shared job catalog.
`POST /api/application-history/import` accepts `{record, mode, preview_token,
allow_possible_duplicates}`. `mode` defaults to `preview`, which writes nothing. The record needs
`external_key` (a stable source identifier), `employer`, `status`, `source`, `evidence_ref`, and
`evidence_kind`; optional fields are `title`, `requisition`, `canonical_url`, `applied_at`,
`outcome_at`, and `cv_version`. Use only reference identifiers, never email bodies, credentials
or verification codes. No posting text is required. Dates stay empty when unknown; known dates
are `YYYY-MM-DD` or RFC3339, preserved exactly. `imported_at` is separate from the original dates.
An outcome dated before the application is refused only when the two values establish that
order: a bare date beside a timestamp names a whole day in no zone. `canonical_url` is an
`http(s)` URL without credentials or a `#` fragment.

Status is `unknown`, `applied`, `interview`, `rejected`, `offer` or `withdrawn`. Evidence kinds are
`application_receipt`, `rejection`, `interview`, `offer`, `user_confirmation`, `generic_receipt`
or `alert`. Outcome evidence must agree with status; generic receipts and alerts require
`unknown` and empty application/outcome dates. A supplied reference is a historical assertion,
not independent verification. `cv_version` is an opaque historical label/hash, not a live CV
selection, and conveys no approval.

Review the preview's `action` and `candidates`, then commit the identical record with
`mode: "commit"` and its `preview_token`. The API recomputes the preview under a tenant lock:
a changed record or changed candidate set needs a fresh preview. The token is signed with the
server's secret, so only a preview this server answered can be committed. Same key and identical facts
returns `unchanged`, including a retry after a successful commit. Different facts for that key,
an identical canonical URL, or the same normalized employer plus requisition is a conflict:
nothing is overwritten or merged. Same employer alone is only a possible duplicate; saving a
distinct role requires a fresh preview token and explicit `allow_possible_duplicates: true`.
More than 100 candidates requires reconciliation outside this first slice. Conflicting evidence
also requires reconciliation; there is deliberately no edit/merge endpoint yet. Keys are unique
per user across sources, so namespace them (for example `archive:receipt:123`). Canonical URLs
and requisitions must be supplied consistently; this slice does not infer ATS/aggregator aliases
or compare against live catalog applications (#171).

What later became of an imported application is added beside it, never into it.
`POST /api/application-history/{id}/outcomes` (MCP: `add_external_outcome`) takes
`{outcome, mode, preview_token, reviewed}`; the outcome holds `event_key`, unique per user and piece
of evidence, `status` (`interview`, `rejected`, `offer` or `withdrawn`), `source`, `evidence_ref`,
`evidence_kind` (`interview`, `rejection`, `offer` or `user_confirmation`; a receipt or an alert
proves no outcome) and `occurred_at`, empty when unknown. `recorded_at` is separate. It is previewed and
committed like an import: a repeat is `unchanged`, the same key with other facts is a `conflict`, and a
preview from before another outcome was recorded no longer commits. When dates disagree or the
evidence does not settle which outcome is the last, the preview says `review` with its reasons, and
the commit needs `reviewed: true`. One application holds at most 50 outcomes.

The list keeps the import and every outcome as recorded, and adds what they amount to:
`latest_status`, `latest_outcome_at` and `outcome_unclear`. Dates decide which outcome is the last,
whatever order they were recorded in; without dates a decision follows an interview; what still
leaves two different answers is marked unclear. Job pages and the history filter use the latest
outcome, and an import that proved no application counts once an outcome does.

Read back through `GET /api/application-history`, `list_external_applications` in MCP, or the
External application history section on `/applications`. MCP imports use
`import_external_application` with the same body. Historical URLs are text references, with no
apply action. Closed/excluded employers are valid historical facts; live rejection locks remain
unchanged. Import never creates a job, live application, outbox item, discovery run or outbound
click, and never calls an employer or sender. The [application history filter](#application-history-filter) can warn or exclude new jobs using these records.
Deploy migration `028_external_application_history.sql`, the API, web and rebuilt MCP together
before using it; a local implementation does not change the running service.

## Application history filter

Filter presets carry `history_mode`, `history_lookback` and `history_since` (API contract 15).
`warn` is the default: it shows earlier applications without hiding a job. `company` excludes
new jobs at a company you applied to; `role` excludes only the same role. A job you already
applied to is never excluded by this rule.
History combines imported records asserting an application (never alerts or generic receipts)
and applications recorded here that reached applied. Companies match by normalized name,
including every name stated in an imported employer such as "A aka B". A role is exactly the
same posting on a known employer board: Greenhouse, Lever, Ashby, SmartRecruiters or Recruitee;
a title never establishes the same role.
Whatever the mode, JobPilot applies to a job once (API contract 47): preparing, approving and
sending are refused when you already applied to it, or to exactly the same posting on such a
board, found through another source or imported. A Greenhouse posting shown on the employer's own
site is recognised once its form has been read. A send that may have reached the employer counts
too. `GET /api/jobs/{id}` says why in `earlier_application`, and the job's page shows it; an outbox
entry stopped this way carries it too and is not handed back to finish by hand. A job marked
applied by mistake can be applied to again once its application is back at draft or ready; the
`company` and `role` modes still count it for other jobs, and a send the employer confirmed
counts whatever its application says later. An imported application or one to
another listing counts only inside the lookback.
Lookback is `all` (default), `three_months`, or `since` with `history_since` as `YYYY-MM-DD`.
Three months means calendar months in UTC, clamped at month ends. An unknown date keeps
warning and excludes only with "all history". The rule is read when a match is read, so imports
and the passing of time need no re-score. JobPilot checks no mailbox: entries are imported or
recorded here. Previewing and reusing a previous CV is tracked in issue #231.

An exclusion is a rejection like any other: documents, applications, the applied status,
approval and sending are refused, and the links are withheld, also for a draft or an outbox
entry composed before the history arrived. The company of a job is its normalized name only;
state the other names on the imported record (a record imported before those names were kept
gets them when the API next starts). A warning and a job card say whether the earlier
application was to this role or only to this company. The views apply the rule to each job that shares
a company with the history, which the planner prices high enough to start its JIT compiler, so
the API's connections turn JIT off.

## Applications and referral attribution

Application statuses are:

- `draft`
- `ready`
- `applied`
- `interview`
- `rejected`
- `offer`
- `withdrawn`

Every status change creates an `application_events` history row, and so does every other step of an application: prepared (with its CV), another CV chosen, held back by a corrected fact, approved, an approval withdrawn (with the reason), removed, an attempt to send, and how it ended. `GET /api/applications/{id}/timeline` puts them in order together with the imported records of the same posting, their outcomes, and the profile corrections proposed while the application was being prepared, with what was decided about them. It shows no text from outside, since an import, a file name or a form's question may hold a sign-in link or a code: a CV is named by its id and fingerprint, the evidence of an imported record by its kind, and a reason only in JobPilot's own words. The rest stays on the CV, the imported record and the outbox entry. The application page and the outbox show it, and MCP's `get_application` returns its newest events.

An event has the time it happened, `occurred_at`, and the time it was recorded, `recorded_at`. A date nobody knows stays empty and such an event comes first; a date without a time stands at the end of its day. `actor` is `user`, `agent`, `sender`, `jobpilot` or `external`, or empty when it was not recorded. `certainty` says what the event proves: `recorded` (done here), `reported` (someone said so: an import, or a status set by hand), `attempted`, `accepted` (the employer's form took it), `unconfirmed` (no answer settled it, so it may have reached the employer) or `failed` (it did not). An unconfirmed attempt is never sent again. Migration 050 gave older applications events for the times that were stored, and for nothing else.

`GET /api/applications/{id}/interview-prep` (MCP: `prepare_interview`) reads a deterministic preparation pack for an application in `interview` status; every other status gets 409, and another user's application gets 404. It returns the stored posting and match (strengths, gaps and warnings), available sent CV text, cover letter and form answers, STAR prompts mapped to relevant profile experiences and projects, an honest bridge prompt per gap, and questions grounded in the posting. The user fills in situation, task, action and result with real examples; results and missing skills are never invented. It works with `LLM_PROVIDER=none`, writes nothing and fetches nothing from the web.

Only a confirmed `sent` outbox entry linked to this application supplies sent documents, with its stored wording preserved; draft documents and the current answer bank are never substituted. CV text and a nonempty cover letter appear only when the sent form had their respective fields. Optional unreviewed drafts and personal/declaration/upload fields the sender omits are left out of the answers. A missing CV or any change to the CV after sending, including a change to its approval, makes the sent text unavailable even if its bytes and extracted text are unchanged. For manually recorded applications without a sent outbox entry, sent documents are unavailable. Notices explain these limits: the schema retains the current posting, match and profile, not application-time snapshots, so the pack does not claim to reconstruct those historical versions.

`POST /api/applications/{id}/follow-up` saves a short follow-up draft for an `applied` or `interview` application; it sends nothing. At most two drafts are stored per application, enforced in SQL even for concurrent requests; the third request returns 409. Rejected jobs remain locked. `GET /api/applications/{id}` includes `follow_ups`, shown with copy buttons on the application page. Drafting does not resolve a quiet reminder: a status change or dismissal does.

The generator uses the profile and that application's sent outbox CV, cover letter and answers, never a different CV or the job posting as candidate facts. It names the job title and company as application context and quotes only sentence-length narrative answers sourced from `bank`, `bank_similar`, `ai` or `template`, excluding placeholders, contact fields, salary and Yes/No answers. A CV changed after sending is excluded. Without an unchanged sent outbox record, including manually recorded submissions, the follow-up uses generic wording and the profile name: prepared documents and an `applied` status cannot prove which materials reached the employer. Deleted or overwritten submission materials cannot be reconstructed. The deterministic template is the default (`LLM_PROVIDER=none`); only accounts permitted to use the configured AI client reach it, and output outside verified wording falls back to the template. Every result remains a draft for review.

`quiet_application_days` is a per-user integer from 1 to 365, default 10, under **Settings > Quiet application reminders**, via member-reachable `GET`/`PUT /api/account/settings`. Omitting it preserves the stored value. Discovery settings remain admin-only; their updates preserve this account preference. `POST /api/applications/{id}/dismiss-follow-up` resolves only that user's quiet reminder for the current status period.

Apply buttons use the protected `POST /api/jobs/{id}/outbound` endpoint. It records user, job, and optional application attribution. The endpoint applies at the authorized partner link first, when one is configured; otherwise at the employer's own page (`employer_url`) when known, else the apply URL. It is blocked for rejected jobs. That order is decided in one place, `models.Job.ApplyTarget`. Composing and the MCP server use a different order with no partner link: the employer's page, else the apply URL. Composing reads the form at `models.Job.FormTarget` (a partner link is attribution, never a form), and the MCP server's `applyLinkOrder` sentence tells agents to give the user the `employer_url`, else the `apply_url` (it never sees a partner link).

Click attribution alone does not create revenue. Monetization requires a real employer, affiliate, CPA, recruiting, or hiring-partner agreement plus suitable user disclosure. Do not create or guess third-party referral codes.

## REST API

All request and response bodies are JSON. Protected endpoints require:

```http
Authorization: Bearer <token>
```

### Public endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/health` | Health check; reports the API `contract` version a client may rely on |
| `GET` | `/api/privacy` | What the privacy page shows: `operator`, `contact`, `retention`, `backups`, `minimum_age` (`""` when not set), what is `stored` (`key`, `description`), its `recipients` (`name`, `receives`) and the operator's `other_recipients` |
| `POST` | `/api/auth/register` | Sign up; needs `invite` unless `REGISTRATION=open`. While the server sends email: only `email` (and `invite`), 202 with a status, the same for a taken email, and the account waits for the emailed link; without email: also `password`, create the user and return a token |
| `POST` | `/api/auth/register/confirm` | Create the account a sign-up link was sent for, with the link's `token` and the `password` chosen there; it starts verified |
| `POST` | `/api/auth/login` | Authenticate and return token |
| `GET` | `/api/auth/registration` | The sign-up mode (`invite`, `open` or `closed`), and `confirm_by_email`: whether the password is chosen at an emailed link |
| `GET` | `/api/auth/providers` | Which other sign-in methods are on (`{"google": true}`) |
| `GET` | `/api/auth/google/start` | Redirect to Google (404 when Google is off) |
| `GET` | `/api/auth/google/callback` | Google's redirect back; ends on the web app's `/login/google?code=...` (with a binding cookie) or `/login?error=...` |
| `POST` | `/api/auth/google/exchange` | Exchange the single-use code from the callback for a token; needs the binding cookie |
| `POST` | `/api/auth/google/link` | Link the Google account from a `?link=1` flow to the signed-in account (browser session only; needs the binding cookie) |
| `POST` | `/api/auth/verify-email` | Verify an address with the emailed link's `token` |
| `POST` | `/api/auth/password-reset` | Email a reset link; answers 202 alike whether or not the email has an account |
| `POST` | `/api/auth/password-reset/confirm` | Set a new `password` with the emailed link's `token` |

### Account endpoints

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/api/account/verification` | Send a new verification link; earlier links stop working. 503 when the email cannot be queued, and then they keep working (contract 39) |
| `GET` | `/api/account/export` | Everything stored for the account as one JSON file (browser session only): `exported_at`, and in `data` a list of rows for each key of `/api/privacy`'s `stored`. A failure part way breaks the connection. 429 while another download of the account runs, or two of other accounts |
| `DELETE` | `/api/account` | Delete the account and everything stored for it (browser session only); the body's `email` must repeat the account's address, else 422. 503 when the account is busy, 409 for an admin named in `ADMIN_EMAILS` whose address could then be signed up with unconfirmed; nothing is deleted then |

### Invite endpoints

Browser sessions of the accounts in `ADMIN_EMAILS` only; agent tokens are refused.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/invites` | List the invites you created; never returns codes |
| `POST` | `/api/invites` | Create a single-use code (`note`, `expires_in_days` 1-90, default 14) and return it once |
| `DELETE` | `/api/invites/{id}` | Withdraw an unused invite |

### Profile endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET`, `PUT` | `/api/profile` | Read the main profile, or save the fields the body names; a field left out keeps its saved value (contract 22); every list is `[]` when empty, never `null` (contract 27) |
| `GET`, `POST` | `/api/profile/repairs` | List the newest 100 repair proposals, or propose one from a stored base CV (`source_cv_id`) or field by field (`changes`); proposing changes nothing |
| `GET` | `/api/profile/repairs/{id}` | One proposal: the source CV, both profile snapshots, the changes and the warnings |
| `POST` | `/api/profile/repairs/{id}/decision` | `apply` (all changes, or the `fields` named), `reject` or `restore` with `expected_fingerprint`; browser sessions only, 409 when the profile or the source CV changed |
| `DELETE` | `/api/profile/repairs/{id}` | Delete a rejected or restored repair; browser sessions only, 409 for a pending or applied one |
| `GET`, `POST` | `/api/experiences` | List or add work experience |
| `DELETE` | `/api/experiences/{id}` | Remove work experience |
| `GET`, `POST` | `/api/skills` | List or add skills |
| `GET` | `/api/skills/suggestions` | Known technologies the profile lacks, ranked by the CV and by how many of the best matches ask for them |
| `DELETE` | `/api/skills/{id}` | Remove a skill |
| `GET`, `POST` | `/api/projects` | List or add projects |
| `DELETE` | `/api/projects/{id}` | Remove a project |
| `GET`, `POST` | `/api/blacklist` | List or add excluded companies |
| `DELETE` | `/api/blacklist/{id}` | Remove an excluded company |

### Filter, job, and match endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET`, `POST` | `/api/filters` | List or create filter presets |
| `PUT`, `DELETE` | `/api/filters/{id}` | Save or delete a filter preset; a save naming an older `version` than the stored one is refused with `409` `filter_changed` (contract 23) |
| `GET`, `POST` | `/api/jobs` | List matched jobs or manually import one |
| `POST`, `DELETE` | `/api/jobs/{id}/report` | Report a posting as no longer available, or take the report back |
| `GET` | `/api/jobs/{id}` | Job and user-specific match details; `{id}` may also be the job's slug, such as `arbeitnow-remote-python-backend-engineer-berlin-100001` |
| `POST` | `/api/jobs/{id}/generate` | Generate factual application documents. 409, naming the field, when the profile's name or a title cannot be right (contract 45) |
| `POST` | `/api/jobs/{id}/outbound` | Record attribution and return allowed apply URL |
| `GET` | `/api/matches` | List accepted matches |
| `GET` | `/api/matches/{id}` | Read one match |

Both job lists take optional parameters: `state` (`accepted`, `rejected` or `all`; `/api/matches` is accepted only), `min_score` (0 to 100), `open=true` to leave out closed postings and ones the user reported gone, `q` (up to 60 characters) to keep jobs whose title, description or skills contain it as a whole word, ignoring case (plus and hash belong to a word, so `c` is not `c#`; a final dot is a full stop), `applied=only` or `applied=hide` to keep or leave out the jobs the user applied to (an application made here, or an application-history entry inside the filter's lookback), `fields=summary` to leave descriptions out, and `limit` (1 to 500) with `offset`. Jobs in the lists and on their pages carry `applied_here` when the user's application to that job here counts as made (contract 17). A bad value is a `422` naming the parameter. Without any, the list is whole, as clients built before the parameters expect. Every response carries `X-Total-Count`, the number of jobs matching before `limit` and `offset`. A whole list is large: it was 14.4 MB on a full account, mostly descriptions, so a client that pages should ask for the summary and read one job for its text.

### Discovery endpoints

With `ADMIN_EMAILS` set, these and `/api/ai/status` are for admins (signed in or through their agent tokens); members get 403. `/api/jobs/find` and `/api/catalog/summary` are for every account.

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/api/jobs/find` | Score the catalog's open jobs the caller has no match for yet, or whose posting date or text changed since, against their profile and filters; fetches nothing; once per account in 30 seconds, 429 with `Retry-After` inside that window (contract 26) |
| `GET` | `/api/catalog/summary` | When jobs last arrived, how many in 24 hours and 7 days, open jobs, and the caller's open matches |
| `GET` | `/api/me` | Whether the caller is an admin, whether roles are on, the caller's agent token policy, `email`, `email_verified`, and whether this server requires verification |
| `GET`, `PUT` | `/api/discovery/settings` | Read or save scheduler and auto-prepare settings; a save naming another `version` than the stored one is refused with `409` `discovery_changed` (contract 38) |
| `GET`, `POST` | `/api/discovery/sources` | List or create sources |
| `PUT`, `DELETE` | `/api/discovery/sources/{id}` | Edit, pause/resume, or remove a source; an edit naming another `version` than the stored one is refused with `409` `discovery_changed` (contract 38), and one that leaves the provider, identifier and queries alone keeps the last crawl's error |
| `POST` | `/api/discovery/validate` | Test a provider configuration and return sample jobs |
| `GET` | `/api/discovery/suggestions` | Curated starter employer boards |
| `POST` | `/api/discovery/detect` | Extract a source identifier from a supported careers URL |
| `GET` | `/api/discovery/runs` | Run history and provider errors |
| `POST` | `/api/discovery/run` | Run all active sources now |
| `POST` | `/api/discovery/recommended` | Derive a profile-focused search and run active sources |

### Extraction endpoints

The routes are restricted to admins when `ADMIN_EMAILS` is set. An admin can run a batch on their PC and send the model's answers back for verification against the stored postings. With `EXTRACTION_MODEL` unset, the pending list is empty and submissions return 409.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/extractions/pending` | List open discovered postings that need an answer for the configured model and prompt version. `limit` defaults to 50 and accepts 1 through 200; a full page names `next`, which `after` takes for the page that follows. A posting the model gave no answer for is left out for seven days, or until its text, the model or the prompt version changes. |
| `GET` | `/api/extractions/summary` | Admin only. Counts open jobs with a current extraction, rejected answers by reason, answers whose seniority was dropped, and open jobs by single-line or other descriptions. For the signed-in account, it counts matches by score difference (extraction minus rules) and how many would reach or fall below its minimum score. `difference_parts` splits each range of differences into the parts of the score: the summed difference of the skill part, of the seniority part and of the rest, the summed number of matched profile skills on each side, and how many matches have a matched skill under the rules and none under the extraction. A match is split from the rules' skill part, seniority part and number of matched skills kept in its comparison; a comparison stored before those were kept is counted and not split until the match is scored again. `failed_postings`, left out when there are none, counts by reason the open jobs without an answer that are not asked about yet. It returns no posting text, no skill names and no data from another account. |
| `POST` | `/api/extractions` | Verify and store an answer using `job_id`, `text_hash`, and either the model's raw `answer` as a JSON string or, when there was none, `failure` (`timeout`, `cut_off`, `bad_response` or `status`) with the `model` and `prompt_version` the list named. A rejected answer never replaces an accepted one for the same text. Requires write scope and returns 409 if the posting, or a named model or prompt version, changed (contract 41). |

#### Run the extraction batch

Run `cmd/extract` on the admin's PC. It fetches pending postings and sends posting text only to
the model server on this computer. The command returns the raw answers to the API for verification
and storage. Create an admin's agent token with the write scope in the web app.

Set `JOBPILOT_API_URL` to the API's HTTPS origin. HTTP is allowed for `localhost` and loopback IP
literals. Set either `JOBPILOT_TOKEN` or `JOBPILOT_TOKEN_FILE`, which names a file containing the
token. In PowerShell, for example:

```powershell
$env:JOBPILOT_API_URL = 'https://<api-host>'
$env:JOBPILOT_TOKEN = '<admin-agent-token>'
cd apps/api
go run ./cmd/extract --dry-run
```

- `--model-url` defaults to `http://127.0.0.1:8081` and accepts HTTP with `localhost` or a loopback IP literal. Both origins allow an optional port and trailing slash. Use origins without credentials, paths, queries, or fragments.
- `--concurrency` defaults to 4 and accepts 1 through 8. `--timeout` defaults to `2m` and accepts `10s` through `15m` per model request.
- `--max` caps how many postings the command asks the model about. The default `0` means no cap.
- `--dry-run` asks the model without posting anything, so the next run asks about the same postings again.
- A posting the model gives no answer for (it ran out of time, was cut off, could not be read or was refused) is recorded and not asked about again for seven days, unless its text, the model or the prompt changes. Raising `--timeout` does not bring it back sooner. When the model server itself looks to be in trouble, which is three requests without an answer and none with one in the run, or cannot be reached, nothing is recorded.
- `--summary` prints only the extraction summary counts, and per range of score differences the mean of each part of the difference. It cannot be combined with `--dry-run` or a positive `--max`.
- A run reads the pending postings 200 at a time, newest first, asks each posting once, and starts again from the newest until nothing new has come in. It prints counts and timings only, never posting text.

### AI, answer bank, and CV endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/ai/status` | Whether an AI provider is configured, and which |
| `GET` | `/api/answers` | List the answer bank; `?status=pending` or `approved` |
| `POST` | `/api/answers` | Store a hand-written answer |
| `PATCH` | `/api/answers/{id}` | Edit and/or approve an answer. With `updated_at`, as it was read, only if the answer has not changed since; with `outbox`, the `id`, `version` and `field` of the application a draft is approved from, only if that application still carries it so (409 otherwise, for the application with code `outbox_changed`; contract 48) |
| `DELETE` | `/api/answers/{id}` | Remove an answer |
| `POST` | `/api/jobs/{id}/answers` | Resolve application questions for one job |
| `POST` | `/api/cv` | Upload a CV (multipart, field `file`, optional `label`); sent as `file_unless_approved` instead, the file of an approved CV is refused with `409` `cv_approved` and keeps its approval (contract 32) |
| `GET` | `/api/cv` | List stored CVs, approved ones first, at most 100; `?offset=` reads on from there |
| `GET` | `/api/cv/{id}` | CV detail, extracted text, and parse; for a tailored CV also `changes`, what it says differently and the evidence |
| `GET` | `/api/cv/{id}/file` | Download the original bytes |
| `POST` | `/api/cv/{id}/approve` | Approve or unapprove a CV for sending; 409 for a tailored CV with PDF failures or statements nothing supports |
| `GET` | `/api/cv/{id}/import` | List what importing the CV would write, without writing it |
| `POST` | `/api/cv/{id}/import` | Write the selected items into the profile |
| `POST` | `/api/jobs/{id}/cv` | Decide which CV this job should carry: base, reused, or newly tailored |
| `POST` | `/api/jobs/{id}/compose` | Compose a full application and queue it for approval; 409 with code `job_closed` for a closed posting, 409 for one already applied to |
| `GET` | `/api/outbox` | The approval queue; `?status=` filters. Each entry carries `cv`, a summary of its CV as it is now (id, label, filename, kind, role family, `fingerprint`, approval, and a tailored CV's `alignment` and `missing`), absent once the CV is deleted; a sent entry carries `sent_cv`, the file it was sent with |
| `GET` | `/api/outbox/{id}` | One composed application in full. `review` says what stands between it and its approval beside its `blockers` and a closed posting: `refusals`, every reason the approval would be refused with now; `rejected`, when your rules refuse the job; `application_status`, what you recorded of the application; `own_answers`, the fields that take only your saved answer; `drafts`, of each drafted answer its `state` in your answers (`waiting`, `approved` or `changed`) and `updated_at`; and `may_have_arrived`, when nobody confirmed or refused a failed one. An open or failed one whose posting was already applied to says so in `earlier_application` (contract 48) |
| `POST` | `/api/outbox/{id}/approve` | Release an application for sending, naming the `version` it was shown at (422 without one); a browser session only (403 for agent tokens, and for an unverified address while the server sends email), and 409 with the reason while anything holds it back, or with code `outbox_changed` when it was prepared again since (contract 29) |
| `POST` | `/api/outbox/{id}/cv` | Choose the application's CV: `cv_document_id` and the `version` it was shown at; with `earlier_application`, the `id` of an entry of the job's `application_history`, only if that application was sent with this CV, unchanged since and approved (409 otherwise). A browser session only. Withdraws an approval given with another CV. 409 with code `outbox_changed` when the application changed since, and 409 once it is being sent, sent, failed or cancelled, or while your rules refuse the job (contract 48) |
| `POST` | `/api/outbox/{id}/corrections` | Propose wording: `version`, `basis`, and either `cover_letter` or `field` with `answer`; `replaces` names a waiting proposal it takes the place of, and `proposed_by`: `agent` marks one an agent wrote in a user's session. Returns the entry (201). 422 for wording that cannot be used, 409 with code `outbox_changed` for another version, 409 while another proposal waits or the application is past correcting. Requires write scope (contract 45) |
| `POST` | `/api/outbox/{id}/corrections/{correction}/accept` | Put a proposed wording into the application, naming the `version` it was shown at; withdraws an approval. A browser session only. 409 with code `outbox_changed` for another version |
| `POST` | `/api/outbox/{id}/corrections/{correction}/decline` | Decline a waiting proposal, or take an accepted one back, which blocks approval until the application is prepared again. A browser session only |
| `POST` | `/api/outbox/{id}/cancel` | Drop an application from the queue |
| `GET` | `/api/discovery/suggestions` | Curated employer boards worth following |
| `POST` | `/api/discovery/detect` | Read a board token out of a pasted careers URL |
| `DELETE` | `/api/cv/{id}` | Remove a CV |

### Application and dashboard endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/application-history` | Private external history; `limit` 1–100 (default 50), follow `next` with `after`; a page of very large records ends early |
| `POST` | `/api/application-history/import` | Preview or commit immutable external history; write scope required |
| `POST` | `/api/application-history/{id}/outcomes` | Preview or commit a later outcome of an imported application, which stays as it is; write scope required |
| `GET`, `POST` | `/api/applications` | List or create applications |
| `GET` | `/api/applications/{id}` | Application, documents, and follow-up drafts |
| `GET` | `/api/applications/{id}/timeline` | What happened to the application: the newest `limit` (1–200, default 200) `events`, oldest first, and the `total` |
| `POST` | `/api/applications/{id}/follow-up` | Save a follow-up draft, never send; at most two (409 after two) |
| `GET`, `PUT` | `/api/account/settings` | Read or save the account's quiet-application reminder threshold |
| `POST` | `/api/applications/{id}/dismiss-follow-up` | Dismiss the quiet reminder for the current status period |
| `PATCH` | `/api/applications/{id}` | Update status and application data |

`PATCH /api/applications/{id}` treats `notes` as optional: omit the field to keep the stored notes, send a string to replace them, and send `""` to clear them. A client that only moves the status therefore cannot erase what the user wrote.
| `GET` | `/api/dashboard` | User-specific metrics and recommendations |
| `GET` | `/api/notifications` | What waits for the user (`state=open`, the default, oldest first, or `all` with the history, newest first; `limit` 1 to 200, default 50; `after`, the previous page's `next`) and `open`, the count of open items |

### Agent token endpoints

These are refused for agent tokens themselves, so a leaked token cannot mint siblings or revoke itself.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/tokens` | List agent tokens; never returns token values |
| `POST` | `/api/tokens` | Mint a token and return it once |
| `DELETE` | `/api/tokens/{id}` | Revoke a token, effective on the next request |

The HTTP layer uses strict JSON decoding with unknown fields rejected and a 2 MiB request-body limit. See `apps/api/internal/httpapi/server.go` for exact payload structs and validation messages.

## MCP server

`apps/mcp` is a Model Context Protocol server that lets an agent host such as Claude Code work with JobPilot through typed tools. It is a client of the REST API and nothing more: every call carries the user's bearer token, so user isolation, the rejection locks, and the no-submission boundary are enforced by the API exactly as they are for the web UI.

It is its own Go module because the MCP SDK brings dependencies the API does not need. Both modules name the same Go release (1.27.5).

### Build and register

```bash
make mcp
```

For your first connector in Claude Code, fill in both parts in angle brackets, the path as an absolute one. A shell refuses the line until the path is filled in:

```text
claude mcp add --scope user jobpilot -e JOBPILOT_TOKEN=<token> -- <path to jobpilot-mcp>
```

For a server that is not at `http://localhost:8080`, add `-e JOBPILOT_API_URL=<its address>` before the `--`; the command the web app shows for a new token has it already.

`--scope user` makes the connector available in every folder; without it, it exists only in the folder the terminal is in, where it also hides a user-scoped one of the same name. With a `jobpilot` connector already registered, replace the token in it instead: `claude mcp get jobpilot` shows its scope, command and variables and the command that removes it; then add it again with the line above, those values and the new token.

Register the built binary with `claude mcp add`, as above, for day-to-day use. The repository does not ship a project-scoped `.mcp.json`, because a project server overrides a user's server of the same name: a checked-in `jobpilot` entry replaced the registered binary, and its token, in every session opened in the repository, and every tool answered "not configured". To run the server straight from source instead, with `go run` and no build step, copy `.mcp.json.example` to `.mcp.json`, which git ignores, and set `JOBPILOT_TOKEN` in your environment; the host expands it. It runs from whichever checkout the session is in, so a worktree on an older branch runs older code. Either way the server starts without credentials rather than exiting, and every tool answers with what is missing and how to fix it, instead of the host reporting only a closed connection.

To mint an agent token without the web app, run the script below. It asks for your email and password in the terminal, never echoes or stores them, and prints the token once with the `claude mcp add` command above, ready to run when `make mcp` has built the server in that checkout:

```bash
pwsh -File scripts/agent-token.ps1 -Write
```

Drop `-Write` for a read-only token, and pass `-ExpiresInDays 90` for one that lapses. Otherwise, get a token from `POST /api/auth/login`, or let the server log in for you:

| Variable | Purpose |
|---|---|
| `JOBPILOT_API_URL` | API origin, default `http://localhost:8080`; a trailing `/api` is accepted |
| `JOBPILOT_TOKEN_FILE`, `JOBPILOT_PASSWORD_FILE` | File alternatives to `JOBPILOT_TOKEN` and `JOBPILOT_PASSWORD`; see [API environment](#api-environment) for the shared secret-file rules |
| `JOBPILOT_TOKEN` | An agent token created under **Settings > Agent tokens**, or a short-lived login token |
| `JOBPILOT_EMAIL`, `JOBPILOT_PASSWORD` | Fallback when no token is set; the server logs in on first use and once more after a `401`. Prefer an agent token: it is revocable and can be read-only, while a password is not and gives away the account |
| `JOBPILOT_CV_DIR` | The one folder `upload_cv` may read a CV from, as an absolute path (`~` is not expanded, and a relative path is refused). Unset, the default, turns the tool off. Point it at a folder holding only CV files, never your home folder |

The binary logs to stderr only, over either transport. Each tool call is logged with its name, duration and whether it failed; arguments are never logged, because they carry profile facts and application text. `make mcp` stamps the build with `git describe`, which `--version` prints.

### One server for every session (`--http`)

Over stdio every host session starts its own `jobpilot-mcp`. With many sessions open on one machine, `--http` runs a single server that all of them reach over MCP Streamable HTTP:

```bash
jobpilot-mcp --http 127.0.0.1:8746 --http-token-file /path/to/jobpilot-mcp-http.token
claude mcp add --transport http jobpilot http://127.0.0.1:8746/mcp --header "Authorization: Bearer <http token>"
```

- The address must be loopback (`127.0.0.1`, `::1` or `localhost`); anything else is refused at start, as is a misspelt or unknown argument. `localhost` is bound as `127.0.0.1`.
- The token file holds one token of 32 to 4,096 visible ASCII characters; a trailing line break is allowed. Every request must send `Authorization: Bearer <token>`, or it gets 401. Keep the file readable by your account only. This token only opens the MCP endpoint: it is not the API token, which the server never hands out.
- A `Host` or `Origin` other than loopback gets 403, so a web page cannot reach the server through a DNS name that points at 127.0.0.1.
- The configuration (`JOBPILOT_API_URL`, the API token or login, `JOBPILOT_CV_DIR`) comes from the server's own environment, exactly as over stdio; a client's settings do not reach it. Every session acts as the one account whose token the server holds, so run one server per account.
- Sessions idle for 24 hours end. On an interrupt or `SIGTERM` the server stops taking connections and gives open requests five seconds to finish, then closes them.

On startup the server reads `GET /api/health`, and reads it again before a contract-dependent call once the last read is five minutes old, since one `--http` server outlives upgrades and rollbacks of the API. An unreachable API is a warning, not an exit, since it may simply not be up yet. An API whose `contract` is older than the oldest one the server works with safely is also a warning, and the one tool where that would lose data, a status-only `update_application_status`, is refused with instructions to pass the notes explicitly. Against an API that is only older than some tools, those tools say so when they are called: that the API must be updated.

The catalog an agent host downloads at the start of every session is 40,955 bytes for 50 tools. Results are typed and returned as structured content, but per-field output schemas are deliberately not advertised: they were two thirds of a 60 KB catalog, and the semantics that mattered now live in the tool descriptions. `TestCatalogStaysWithinBudget` keeps it that way, with a 40 KB budget (raised from 30 KB in #156 to take the tools of #143).

### Tools

| Tool | Kind | Purpose |
|---|---|---|
| `get_profile` | read | Candidate facts the agent may use when writing |
| `propose_profile_repair` | write | Propose refreshing the profile from one stored base CV, or changes to the fields named. Changes nothing until the user applies it in the web app; returns the warnings and a summary of the changes |
| `get_profile_repairs` | read | The newest 100 repair proposals with their status, or one proposal's warnings and changes by `proposal_id` |
| `list_jobs` | read | Accepted (default), rejected, or all evaluated jobs as summaries, with `min_score` and `limit`; one page is fetched from the API. Closed postings only with `include_closed`, marked closed. `applied` (`only` or `hide`) keeps or leaves out the jobs applied to, refused against an API below contract 17; summaries carry `applied_here` |
| `get_job` | read | Full posting plus score breakdown, reasons, warnings, and rejection reasons; with extraction scoring on, the requirements the score read, with their quotes |
| `list_pending_decisions` | read | Everything waiting for the user, oldest first, each with `how_to_resolve`; `include_resolved` adds the history, and `after` the following page |
| `report_job_unavailable` | write | Report a posting as no longer available when the user says so; the link is checked at once, and the result says whether it closed for everyone or is hidden from this user until a second report. Taking a report back is web-only |
| `get_filters` | read | Filter presets, so the agent can explain exactly why a job was rejected |
| `list_blacklist` | read | The user's excluded companies and reasons |
| `add_to_blacklist` | write | Exclude a company and re-score the user's jobs; removal stays in the web app |
| `set_filters` | write | Create a filter preset or change one by id: only the named rules change, including `history_mode`, `history_lookback`, `history_since`, and opt-in `reject_eligibility_requirements` and `reject_unlisted_languages` (both default off); `active` makes it the only active one, and every save re-scores the user's jobs; if another save changed the preset meanwhile, it reads it again and reapplies only its own changes |
| `import_external_application` | write | Preview external history, then commit with the returned token; no catalog job or sending |
| `add_external_outcome` | write | Preview, then commit, what later became of an imported application; the import and earlier outcomes stay |
| `list_external_applications` | read | Private external history with original dates, evidence and CV reference, later outcomes and the latest one; paginated |
| `list_applications` | read | Applications with their job, optionally filtered by status |
| `get_application` | read | One application with its generated documents, blocked state and the newest events of its timeline (`timeline`, default 20) |
| `get_dashboard` | read | Pipeline metrics, top matches, and next actions |
| `list_discovery_runs` | read | Recent run history |
| `list_discovery_sources` | read | Configured sources with their queries and last crawl error |
| `get_discovery_settings` | read | Admin only: discovery schedule, limits and automatic draft settings |
| `set_discovery_settings` | write | Admin only: change the supplied settings, preserving omitted fields |
| `update_discovery_source` | write | Admin only: pause, resume, rename or change queries by id, preserving omitted fields |
| `find_jobs_for_profile` | write | Score open shared-catalog jobs with no match yet, or a changed posting date or text, for the user's profile; returns scored count and freshness; members need a write token |
| `get_catalog_summary` | read | Catalog freshness and the user's open-match count without scoring; available to members |
| `validate_discovery_source` | read | Sample-fetch a provider to check a board token before saving it |
| `generate_documents` | write | Deterministic documents for a job; refused for rejected jobs |
| `create_application` | write | Draft application record; idempotent; refused for rejected jobs |
| `update_application_status` | write | Status change with history; keeps existing notes unless new notes are passed |
| `draft_follow_up` | write | Save a short follow-up from sent application materials and profile, never send; at most two per application |
| `import_job` | write | Add one posting by hand; a rejected import still returns with its reasons |
| `add_discovery_source` | write | Save a source for the scheduler; validate it first |
| `run_discovery` | write | Run every active source now, reporting progress when the host asks for it |

Apply engine:

| Tool | Kind | Purpose |
|---|---|---|
| `get_ai_status` | read | Whether an AI provider is configured at all |
| `list_answers` | read | The answer bank; pending answers are drafts awaiting approval |
| `list_cvs`, `get_cv` | read | CVs and their extracted text, parse warnings, tailored PDF text-layer blockers and keyword findings, and what a tailored CV changed with its evidence; no ATS pass percentage |
| `list_outbox`, `get_outbox_entry` | read | Composed applications, their blockers and every answer's provenance; `get_outbox_entry` names the exact CV, and the one a sent application went out with, as the web app does |
| `prepare_interview` | read | Interview-stage prep from the stored posting and available sent documents; STAR and gap prompts for the user to fill with real examples |
| `detect_board` | read | Work out the provider and identifier behind a careers URL |
| `list_board_suggestions` | read | Curated employer boards known to work as sources |
| `resolve_screening_answers` | write | Answer a job's questions; drafts are persisted unapproved |
| `save_answer` | write | Add an answer to the bank, unapproved unless the user confirmed the wording, for every job, a role family or one job |
| `approve_answer` | write | Approve a saved answer, optionally replacing its text and choosing its scope |
| `upload_cv` | write | Upload a `.pdf` or `.docx` from the `JOBPILOT_CV_DIR` folder; stored unapproved, returns the parse and its warnings. The file of an approved CV is refused, as is an API below contract 32, which cannot keep its approval |
| `approve_cv` | write | Approve a CV for reuse |
| `tailor_cv_for_job` | write | Keep, reuse, or write a CV for a posting |
| `propose_outbox_correction` | write | Propose wording for a composed application's cover letter or one answer; the user accepts it in the web app |
| `compose_application` | write | Assemble a whole application into the outbox for review |
| `cancel_outbox_entry` | write | Withdraw a composed application; reversible |

List tools return summaries without the job description so a page of matches stays small in the agent's context; `get_job` returns the full text. The `apply_url` is blanked for rejected jobs and blocked applications, as the API itself now does, and so is `employer_url`, the employer's own page behind an aggregator's posting, which agents are told to give the user in preference to `apply_url`. Server instructions tell the host that rejected jobs are locked, that nothing here submits or records an apply click, and that generated text may only use stored facts. A `409` carrying the rejection-lock message is returned as a tool error with that hint; other conflicts, such as a duplicate discovery source, are passed through unchanged.

**Deliberately absent, and worth keeping absent:**

- `approve_outbox_entry`. Approving a composed application is consent to send it, and the product's boundary is that the user releases their own applications. Approving an answer or a CV is different: the agent can show the exact text it is asking about, so the user approves something they have read. Approval is what lets the sender send an application, so the gate belongs with the user, and the REST route enforces it too: it refuses agent tokens.
- Accepting or declining an outbox correction. `propose_outbox_correction` only proposes; what an employer reads is the user's decision, and the routes refuse agent tokens.
- `POST /api/outbox/{id}/cv`. Which CV an employer gets is the user's decision; `get_outbox_entry` shows it, and the route refuses agent tokens.
- `POST /api/jobs/{id}/outbound`, because an agent must not fire attribution clicks.
- Any other upload, send or delete tool. `upload_cv` is the one exception, chosen by the owner on 2026-10-16: it puts a CV into the user's own JobPilot, where it waits unapproved like a web upload, and sends nothing to an employer. Because the server holds the user's token on their machine, it is off unless `JOBPILOT_CV_DIR` names a folder, and it reads only a `.pdf` or `.docx` within the API's 12 MB limit from inside that folder. The file is opened through Go's `os.Root`, which refuses `..`, symbolic links and Windows junctions that lead out of the folder as it opens, so nothing can be swapped in between a check and the read; a link inside the folder must be relative, since `os.Root` refuses every absolute one. Anything but a regular file (a named pipe, a device) is refused before it is opened, and the file's first bytes must match its extension. A prompt-injected agent can therefore send at most a PDF or DOCX that is in that folder, never an arbitrary file it can name. The host's own file tools are outside this server's reach, so the folder should be one the agent is not also allowed to write to.
- Registration, deletes, and profile edits. `propose_profile_repair` only creates a proposal; applying, rejecting and restoring one stay in the web app, and the REST route refuses agent tokens.

Server instructions tell the host that composing does not send, that blockers and anything marked `needs_review` must be shown to the user verbatim, and that an application must never be described as approved or sent. Protected-characteristic questions are never answered and declarations the user must make personally are left blank; both are enforced by the API, not by the model.

### Prompts

| Prompt | Argument | Purpose |
|---|---|---|
| `prepare_application` | `job_id` (required) | Walk one job from its match explanation to a tracked application, stopping at a rejection and leaving the submission to the user |
| `weekly_review` | none | Summarise pipeline health, what has stalled, and what to do next; reads the filter to name the rule behind the strongest rejections |
| `review_pending_decisions` | none | Go through what waits for the user one item at a time, show each in the exact words returned, and approve an answer or CV only on the user's word; applications are approved in the web app |

All three encode the rules that matter at the point of use: stop at a rejected job and explain which rule applied, never claim an application was submitted, and write only from stored facts.

### Verification

```bash
cd apps/mcp && go test ./...   # unit tests against a fake API; no stack needed
make smoke-mcp                 # builds the binary and drives it over stdio against http://localhost:8080
```

The end-to-end flow has an optional section that serves a fake Greenhouse form itself and imports a job whose apply URL points at it. Composing prepares a tailored CV, since the test user has none, and holds the entry until that CV is approved; the flow approves it with `approve_cv`, composes again to get an entry with no blockers, approves that entry through the API as the user would in the web app, and proves that rebuilding it withdraws the approval and says so. The same server, told apart by path, fakes an Ashby and a Recruitee board: on each, composing reads the form, answers it from the profile, reports the required question nothing stored answers as a blocker, and refuses a posting the board says is gone. It runs when `JOBPILOT_E2E_ATS_PORT` is set and the API under test has `ATS_GREENHOUSE_URL`, `ATS_ASHBY_URL` and `ATS_RECRUITEE_URL` pointing at that port; CI always does this. Locally, set all three to `http://host.docker.internal:18999` in `.env` before `make dev` and run:

```bash
cd apps/mcp && JOBPILOT_E2E_ATS_PORT=18999 go test -count=1 -run TestEndToEnd . -args -api http://localhost:8080
```

## Agent tokens

A browser login returns a token that expires after `TOKEN_TTL_HOURS` and cannot be revoked on its own. That is the wrong shape for the MCP server or a script, which needs a credential that lasts, can be limited, and can be withdrawn. **Settings > Agent tokens** mints one.

- The value is shown once at creation and never stored; only its SHA-256 digest is, so a copy of the database cannot be replayed against the API.
- For your first connector, put it in the template under [Build and register](#build-and-register); with a `jobpilot` connector already registered, replace the token in it instead. A script needs no connector: save the token to a file and name that file in `JOBPILOT_TOKEN_FILE`.
- Tokens carry the `jpat_` prefix, which makes them recognisable in a config file or a log and lets the middleware route them without a lookup.
- Scopes are `read` (every `GET`, plus `POST /api/discovery/validate` and `POST /api/discovery/detect`, which change nothing) or `read` and `write`. Write implies read.
- Revocation takes effect on the next request. Expiry is optional, from 30 to 365 days, and defaults to never because a revocable token that stops working on a forgotten date is worse than one the user retires deliberately.
- Twenty live tokens per user; `last_used_at` is recorded at most once a minute.
- Agent tokens cannot reach `/api/tokens` at all. Token management requires a browser session.

A browser session holds both scopes and no token id, which is exactly what those two rules key on.

## Accounts and sign-up

JobPilot's own login is the only gate in front of it, so sign-up and login are guarded in the API.

- **Sign-up mode.** `REGISTRATION=invite` (the default) needs a single-use invite code; `open` lets anyone register; `closed` refuses every sign-up. An unknown value stops the API at startup. A new server has no admin and no invites yet: start it with `open`, register the owner's account, name it in `ADMIN_EMAILS`, then restart with `invite`. Every way of creating an account goes through one gate, `checkSignUp` (then `createAccount` for the form) in `internal/httpapi/accounts.go`; Google sign-up asks it without an invite, so it creates accounts only while sign-up is open.
- **Invites.** An account listed in `ADMIN_EMAILS` creates them under **Settings > Invites**, or with `POST /api/invites`. A code (`jpi_` prefix) is shown once, stored only as its SHA-256 digest, lasts 1 to 90 days (14 by default), and is claimed in the same transaction that creates the account, so it works once and a refused sign-up does not spend it. While the server sends email, that is when the emailed link is opened, and the mode in force then applies. A missing, unknown, used or expired code all get the same 403. Fifty open invites per admin. The register page reads `?invite=` from its address, so a link can carry the code.
- **Roles** (#128). With `ADMIN_EMAILS` set, the accounts it names are admins and every other account is a member. A member works with its own data (profile, CV, filters, jobs, matches, applications, answers, outbox), as every account always has. What is shared or spends the server owner's resources belongs to the admins:
  - **Discovery:** sources, boards, settings, runs and the scheduler. Member requests get 403, and the scheduler skips members' schedules. Every new job an admin's run stores is scored for every account against its own profile and filters. A member's jobs page shows how fresh the catalog is, with **Find jobs for my profile** to score anything new; nothing is fetched on their behalf. Only discovered jobs are shared this way: a job someone imports by link stays with them, so no account can place a posting in another's inbox.
  - **The AI provider:** members draft with the deterministic templates, and the web app tells them so where drafts appear (the outbox, answers, CV, application and settings pages), with the way to an AI of their own: an assistant they connect through the MCP server. `/api/ai/status` is for admins. Each admin's calls count against `LLM_USER_CALLS_PER_HOUR` as well as the server's `LLM_CALLS_PER_HOUR`; the share is the whole budget unless set, so set it lower to keep one admin from spending what the others need.
  - **Agent tokens:** members hold and use them only as `USER_AGENT_TOKENS` allows (`off` by default, `read` or `write`). This is checked at use as well as at creation, so lowering it applies to tokens already issued. While it is `off`, Settings shows a member only the tokens they made before, to revoke them. Admins' tokens reach discovery too, for an admin's MCP server.
  Without `ADMIN_EMAILS` there are no roles and every account has full access, as a single-user install always had. Admin is decided by email. While the server sends email, an account counts as admin (and may manage invites) only once its address is verified; without email nothing is verified, so register each admin account before naming it in `ADMIN_EMAILS`, or someone who signs up first with that address on an open server becomes admin. The API checks this at startup: without email, it refuses to start while sign-up is open and an address in `ADMIN_EMAILS` has no account, and logs a warning when sign-up needs an invite (whoever is given one could take that address). Open sign-up without `ADMIN_EMAILS` (the Compose default, where every account has full access) also starts with a warning. `GET /api/me` tells the web app which applies, and it hides what a member cannot use.
- **Rate limits.** Login: 30 attempts per client address and 10 per email in 15 minutes; a successful login clears the email's count. Sign-up: 10 per address and 5 per email an hour; a Google sign-in that would create an account counts against the same per-address limit, once Google has named the account and none has it. Sign-in with Google: 30 starts and 30 returns from Google per address in 15 minutes, the return counted before its code is exchanged with Google. Find jobs for my profile (`POST /api/jobs/find`): once per account in 30 seconds, since an account's first pass scores the whole catalog; it is counted after sign-in is checked and before any scoring, and the count stands even if that pass fails. Past a limit the answer is 429 with `Retry-After`, before any database or bcrypt work (the Google sign-up count aside); the Google routes, which the browser opens as pages, send it back to the login page with a message instead. Emails are counted by their SHA-256 digest, so the table's size does not depend on what a caller sends. Counts are kept in memory (`internal/ratelimit`), which suits the single API replica; a restart forgets them. The address is the connection's unless `CLIENT_IP_HEADER` names a header the proxy in front overwrites (`CF-Connecting-IP` behind a Cloudflare Tunnel); IPv6 addresses count by their /64.
- **Equal answers.** A login for an unknown email runs a bcrypt comparison against a fixed hash of the same cost and gets the same 401 text as a wrong password, so neither the time nor the text tells whether an account exists. While the server sends email, sign-up answers the same way too: it takes only the email (and an invite) and answers 202 at once, the same for a new and a taken email, and spends no invite. Afterwards a new address gets a link, valid for 24 hours, where its owner chooses the password and the account is created, and a taken one gets a notice that someone tried, which changes nothing. Until the link is opened no account exists, so a sign-in cannot tell the two apart either, and whoever asked for the sign-up never knows the account's password. Pending sign-ups (`pending_signups`) hold the email and digests of the link and the invite until the first sign-up after they expire deletes them. Without email there is no private way to reach the address's owner, so sign-up still answers 409 for a taken email: on a server that sends no email, keep sign-up closed or on invites.
- **Email.** Verification and reset emails go through an SMTP relay over TLS (`SMTP_HOST` and friends; the relay is the operator's choice, Brevo's free one works). Without `SMTP_HOST` no email is prepared or sent and verification is not required, which is how tests, CI and local runs work; the startup log says `email=false`. Email work (the lookup for a reset, minting the link, sending) runs on up to four workers fed by a queue of 64; when the queue is full a job is dropped and logged (asking for a new verification link then says to try again, and the earlier link keeps working). On shutdown, queued emails get up to 10 seconds to go out once open requests have finished; what is left is dropped and logged. Failures are logged with the recipient and subject, never the link. Links point at `FRONTEND_URL` and carry their token in the fragment, so it never reaches a server log; only a token's SHA-256 digest is stored.
- **Verification.** While email is on, an account created by the sign-up form is verified by the link that creates it. An account created while the server sent no email is unverified once it does, until it opens a link sent from Settings: it can sign in and use the app, but running discovery, generating, tailoring or composing documents, resolving a job's form answers, approving an application for sending, creating agent tokens, and linking a Google identity (which a password reset would not undo) answer 403, and its scheduled discovery waits. An application it approved earlier is not sent: the sender marks it failed with the reason, and it can be prepared again once the address is verified (contract 33). A new link (Settings banner, `POST /api/account/verification`, three an hour) retires the earlier ones. Accounts that existed before verification count as verified.
- **Password reset.** `POST /api/auth/password-reset` answers 202 with the same text at once whether or not the email has an account; the lookup and the email happen afterwards. The link works once, for one hour, and a newer link or a completed reset retires the others. Opening it also verifies the address, and a completed reset ends every browser session of the account, Google ones included: each session carries the account's session generation, which a reset raises, and the API checks it on every request (a database that cannot be reached answers 503, not 401, so the web app does not sign out). Agent tokens are not ended by a reset; revoke them in Settings. Requests: 10 per address and 3 per email an hour; the three link pages (verify, reset, sign-up): 20 per address an hour, together.

## Privacy, export and deletion

Whoever runs a server with other people's accounts on it answers for their data. The web app's `/privacy` page, open to everyone and linked from login, sign-up and Settings, tells them what the server knows of itself: what it stores, and who its configuration sends data to. Only the operator can say the rest, in `PRIVACY_OPERATOR`, `PRIVACY_CONTACT`, `PRIVACY_RETENTION`, `PRIVACY_BACKUPS`, `PRIVACY_RECIPIENTS` and `PRIVACY_MINIMUM_AGE`. None has a default: unset, the page says that the operator has not given it, and the API logs a warning at startup while anyone else can sign up and the operator or contact is missing.

- **One list.** `accountSections` in `internal/store/account_data.go` names everything stored for an account. The page's descriptions and the export's rows both come from it, and tests that read the database's own catalog fail when a table or column with a user's data is missing from it.
- **Export.** Settings, Your data: Download my data. Every row of the account as it was at one moment, with CV files in base64. Left out: password and token hashes, internal keys, other accounts' ids, and the note an admin wrote on the invite the account signed up with, which only its author sees. A rejected job goes without its links wherever it is named, in the form its prepared application was read from and in the server's messages about it too; what the user or the employer wrote, such as a letter or a question, stays word for word. A posting another account pasted in first is not among the pasted jobs: the match names it, by title, company and links. At most two downloads run at once on the server (one with a pool of two database connections or fewer), so slow readers cannot hold all of its database connections. With a pool of a single connection a download has the server to itself until it ends, after ten minutes at the latest.
- **Deletion.** Settings, Your data: Delete my account, once the account's email is typed. One transaction removes every row that names the account or its address, model answers and waiting sign-ups included. What other accounts use stays: jobs an admin's discovery found remain in the shared catalog without an owner, labelled with the provider instead of the name the admin gave the source (on an employer's own board that name is also the jobs' company, and stays there), and a pasted-in job another account also uses becomes that account's. The invite the account used stays with the admin who created it, still used, with its note emptied. A job closed only because the account and others reported it opens again when too few reports are left. An application being sent at that moment does not hold the deletion up; it is not sent, or not sent again.
- **Deleting one item** is not the same: an answer stays in applications prepared with it and in its notification, and what was read from a CV in profile corrections, tailored CVs and the profile. They go with the account.
- **What deletion cannot reach:** applications already sent, emails already delivered, database backups, the server's log, and whatever an AI provider keeps, a CLI's own session files on the server included.
- An admin named in `ADMIN_EMAILS` cannot delete their account while others can sign up (`REGISTRATION=open` or `invite`) and the server sends no email: whoever signed up with the address next would become an admin. Take it out of `ADMIN_EMAILS` and restart the server first.

## Database and migrations

PostgreSQL 16 is used in Compose. Migrations are plain, idempotent SQL. `migrations/migrate.sh` (the `migrate` service, and the `jobpilot-migrate` image built from `migrations/`) applies each file once, in order. It runs in one psql session behind an advisory lock, so runners started together take turns, and it records applied files in `schema_migrations` in the same transaction as the file. A file that fails is rolled back and retried on the next run. `MIGRATE_LOCK_TIMEOUT` (default 30s) bounds how long a migration waits on a busy table, and so how long queries queue behind it, before it fails and is retried. It connects directly to PostgreSQL, never through a transaction-mode pooler, which would hand the advisory lock's connection to other clients. A migration file must not `BEGIN` or `COMMIT` itself; the script rejects one that does. A database migrated before `schema_migrations` existed gets every file once more on its first run, then only new files.

| Migration | Purpose |
|---|---|
| `001_init.sql` | Authentication, profile, companies, jobs, matches, applications, documents, and events |
| `002_seed_demo.sql` | Seed documentation/placeholder; no shared default account |
| `003_discovery.sql` | Global job catalog, discovery settings/sources/runs, fingerprints, outbound attribution |
| `004_boards_and_technology_filters.sql` | Additional board providers and include/exclude technology filters |
| `005_profile_seniorities.sql` | Multiple profile seniorities and legacy migration |
| `006_discovery_exclusions.sql` | Source-level NOT queries and source uniqueness rules |
| `007_llm.sql` | Completion cache for the optional AI adapter |
| `008_answer_bank.sql` | Reusable, approval-gated application answers |
| `009_cv_documents.sql` | Uploaded and generated CVs, extracted text, parse result, approval |
| `010_outbox.sql` | Composed applications held for approval, with blockers and notices |
| `011_agent_tokens.sql` | Revocable, scoped tokens for agents and scripts |
| `012_match_lists_never_null.sql` | Repairs stored match lists saved as JSON null |
| `013_job_slugs.sql` | Readable job names for URLs |
| `014_job_liveness.sql` | Closed postings and the background link check |
| `015_profile_name_parts.sql` | Given and family names for a form's first and last name fields |
| `016_job_reposts.sql` | Fingerprints of reposts, recorded against the job they repost |
| `017_employer_links.sql` | The employer's own application page behind an aggregator's posting |
| `018_job_reports.sql` | Reports that a posting is no longer available, one per person per job |
| `019_answer_scope.sql` | Where an answer is reused: every job, its role family (existing answers), or one job |
| `020_notifications.sql` | The per-user notification feed (what waits for the user, open or resolved), the triggers that keep it current, and a backfill of what already waits |
| `021_outbox_sending.sql` | When an outbox entry was posted to the employer, so it is never sent twice |
| `022_user_identities.sql` | Sign-in identities from Google, found again by the provider's subject |
| `023_invites.sql` | Single-use sign-up invite codes, stored as digests |
| `024_email_tokens.sql` | Verified addresses (existing accounts count as verified) and single-use verify and reset links, stored as digests |
| `025_filter_eligibility_language.sql` | Opt-in eligibility and unlisted-language rejection rules, both off for existing presets |
| `026_quiet_applications.sql` | Per-user quiet-day threshold, status clock and resolve trigger, and follow-up drafts limited to two per application |
| `027_sent_cv_version.sql` | The CV version read by the sender, so later edits are not reported as sent |
| `028_external_application_history.sql` | Private immutable external application history, separate from catalog jobs |
| `029_profile_repairs.sql` | Retained source-bound profile repair proposals and reversible snapshots |
| `030_application_history_policy.sql` | The application-history rule on filter presets, the names an imported employer was stated under, and the views that apply the rule when a match is read |
| `031_job_extractions.sql` | Stores extraction results for discovered postings by model and prompt version. |
| `032_match_shadow_evaluation.sql` | Adds nullable `job_matches.shadow_evaluation` to store what the job's extraction would have scored. The API never returns the stored evaluation itself; in `on` mode it also names the extraction the visible score used. |
| `033_session_generation.sql` | Adds `users.session_generation` (default 0), raised by a password reset; a browser session carries the generation it was signed for, and an earlier one is refused. |
| `034_pending_signups.sql` | Sign-ups waiting for their emailed link while the server sends email; only digests of the link's token and of the invite are stored. |
| `035_filter_preset_version.sql` | Adds `filter_presets.version` (default 1), raised by every change to a preset, so a save from an older version can be refused. |
| `036_one_active_filter_preset.sql` | Allows one active filter preset per account: an account left with several keeps its newest (on a tie, the lowest id), and a unique index refuses a second. |
| `037_outbox_version.sql` | Adds `application_outbox.version` (default 1), raised each time an application is prepared again, so an approval given for an older version can be refused. |
| `038_discovery_versions.sql` | Adds `discovery_settings.version` and `discovery_sources.version` (default 1), raised by every edit, so an edit from an older version can be refused. |
| `039_cv_notification_link.sql` | A waiting CV's notification links to that CV (`/cv?open=<id>`), the ones already open too |
| `040_sent_cv_file.sql` | Adds `application_outbox.sent_cv`, the file a sent application carried, and shows it in the application history |
| `041_handed_back_notification.sql` | Opens a notification for an application the sender handed back |
| `042_extraction_failures.sql` | Records the postings the extraction model gave no answer for |
| `043_llm_cache_owner.sql` | Gives each cached model answer the account it was written for, and deletes the ones from before, whose account is unknown. None can be stored without an account any more |
| `046_employer_lookup.sql` | Adds `jobs.employer_lookup_after`: when an aggregator that named no employer page may be asked again |
| `047_profile_facts_corrected.sql` | Records when a correction last replaced facts of the profile (`facts_corrected_at`) and, on a tailored CV, the correction it was written after (`facts_as_of`), so an older one is not picked by itself |
| `049_external_outcomes.sql` | Later outcomes of imported applications (`external_application_outcomes`), the latest one worked out from them, and the history rule's view of the import reading it |
| `050_application_timeline.sql` | The times stored on `application_outbox` as `application_events`, a trigger that records every withdrawn approval with its reason, and when a proposed profile correction was decided (`applied_at`, `closed_at`). Stop an older API first: what it does after this migration is not on the timeline |
| `051_outbox_corrections.sql` | `outbox_corrections`: wording proposed for the cover letter or one answer of a prepared application, what it is based on, and what the user decided |
| `052_job_availability.sql` | Keeps the last check of a posting that got an answer (`verified_at`), why the latest got none (`check_problem`), and every time a posting closed (`job_closures`) |
| `053_earlier_application.sql` | Adds `earlier_application(user, job)`, the application already made to a job or to the same posting listed elsewhere, keeps on an outbox entry the posting it was sent to (`attempted_posting`) and on an application the posting it was marked as made to (`applied_postings`; both candidates for one from before), and leaves such a posting out of the notifications to finish an application by hand |
| `054_greenhouse_posting_dates.sql` | Clears the dates of Greenhouse jobs, which were the postings' last edits. The next discovery run of each board stores the day every listed posting was first published. Keeps on each match the posting date it was scored with (`job_matches.posted_at`) and the digest of the text (`description_key`, beside the one on `jobs`), so a job whose date or text changed is scored again |

Core entities:

```text
users
user_profiles
work_experiences
skills
projects
company_blacklist
filter_presets
companies
jobs
job_matches
applications
application_documents
application_events
discovery_settings
discovery_sources
discovery_runs
outbound_clicks
agent_tokens
user_identities
```

When changing schema:

1. Add a new numbered migration; do not rewrite a migration already applied to persistent environments unless correcting a development-only mistake deliberately.
2. Make it safe to rerun where practical (`IF NOT EXISTS`, guarded constraints, conflict handling).
3. Update Go models and store queries together.
4. Update frontend types and forms.
5. Run `make migrate`, `make test`, and the relevant smoke script.

## Configuration

### API environment

`DATABASE_URL`, `JWT_SECRET`, `GOOGLE_CLIENT_SECRET` and `SMTP_PASSWORD` also accept `NAME_FILE`, a path to a regular file whose content is the value; MCP supports `JOBPILOT_TOKEN_FILE` and `JOBPILOT_PASSWORD_FILE` in the same way.
Set either the value or its file path, never both; files must be non-empty and at most 64 KiB, and exactly one trailing LF or CRLF is removed.

| Variable | Compose/default behavior |
|---|---|
| `API_ADDR` | Defaults to `:8080` |
| `DATABASE_URL` | Defaults to a local PostgreSQL connection in native development; Compose supplies its service URL |
| `JWT_SECRET` | Required secret; set it in `.env` |
| `FRONTEND_URL` | Allowed CORS origin; Compose uses `http://localhost:3000` |
| `TOKEN_TTL_HOURS` | Defaults to `168` (7 days) |
| `REGISTRATION` | `invite` (default), `open` or `closed`; Compose defaults to `open` for local development. See "Accounts and sign-up" |
| `ADMIN_EMAILS` | Comma-separated accounts that may create invites. Set, it also turns on roles: other accounts are members, without discovery or the AI provider (see "Accounts and sign-up") |
| `USER_AGENT_TOKENS` | `off` (default), `read` or `write`: the agent tokens members may hold and use. Admins are unaffected; without `ADMIN_EMAILS` it has no effect |
| `CLIENT_IP_HEADER` | Header holding the caller's address, set by the proxy in front (`CF-Connecting-IP` behind a Cloudflare Tunnel); empty uses the connection's address |
| `PRIVACY_OPERATOR`, `PRIVACY_CONTACT` | Who runs this server, and where data requests go (an email address or an `https://` page becomes a link). Unset, the privacy page says so. See "Privacy, export and deletion" |
| `PRIVACY_RETENTION`, `PRIVACY_BACKUPS`, `PRIVACY_MINIMUM_AGE` | How long data is kept (accounts nobody uses included), how long deleted data stays in backups, and the minimum age for signing up, each shown as given |
| `PRIVACY_RECIPIENTS` | Others who receive data, separated by `;`, such as your hosting, your tunnel, or the service you set the AI's command-line tool up to use in place of its maker's |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `MAIL_FROM` | SMTP relay for verification and reset emails (port 587 by default, TLS required); unset sends nothing. In Kubernetes they come from the optional `jobpilot-smtp` Secret. See "Accounts and sign-up" |
| `ATS_GREENHOUSE_URL` | Greenhouse board API origin; defaults to the public service. Point it at a fake to exercise composed applications without the network |
| `ATS_ASHBY_URL` | Origin of Ashby's public job pages, whose posting query the form reader calls; defaults to `https://jobs.ashbyhq.com`. Point it at a fake as above |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL` | Sign-in with Google; off while `GOOGLE_CLIENT_ID` is unset; with it set, the API refuses to start without the other two. The redirect URL is the API's `/api/auth/google/callback`, registered in the Google OAuth client. The web app and the API must be on the same site (the same host, or subdomains of one domain; `localhost` ports count as one site), because the handoff's binding cookie is `SameSite=Lax` |
| `GOOGLE_ALLOW_SIGNUP` | `true` lets a Google account create a JobPilot account when no account has its email and `REGISTRATION=open`; unset, Google signs in only accounts it was linked to under Settings |
| `ATS_RECRUITEE_URL` | One origin for every Recruitee careers site's offer API; unset, each site's own host is used. Point it at a fake as above |
| `EXTRACTION_MODEL` | Model name for posting extraction. Empty by default, which turns extraction off. |
| `EXTRACTION_SCORING` | Empty or `off` (the default) stores extractions without reading them for scoring. In `shadow`, each scoring pass also scores the job with its current extraction and stores that evaluation beside the match. Users still see the rules' score, warnings and rejections. In `on`, users see the extraction's evaluation where a job has a current one ("Scoring with the extraction"), and the comparison is still stored. The API refuses any other value at startup. |
| `OUTBOX_SENDER_ENABLED` | `true` sends approved outbox entries through the employer's form ("Sending approved applications"); anything else, the default, leaves them queued. `GET /api/health` reports it as `sending` |
| `OUTBOX_SEND_DELAY_SECONDS` | How long an approval waits before it is sent, so it can still be removed; defaults to `120` |

### AI environment

All optional. `LLM_PROVIDER=none` is the default and keeps the API fully deterministic. A request spends at most `LLM_TIMEOUT_SECONDS` plus `LLM_BACKUP_TIMEOUT_SECONDS` (when the Ollama backup is enabled) on the model in total. Once that time runs out, the remaining drafts use templates. Keep the sum under about five minutes for MCP's six-minute calls.

| Variable | Purpose |
|---|---|
| `LLM_PROVIDER` | `none`, `cli`, or `ollama` |
| `LLM_CLI_COMMAND` | Command for the `cli` provider, e.g. `claude` or `codex` |
| `LLM_CLI_ARGS` | Arguments for it, e.g. `-p --output-format text --tools "" --strict-mcp-config --no-session-persistence` (every claude tool off). The prompt goes to stdin unless an argument contains `{{prompt}}`; quotes keep an argument together and `""` passes an empty one |
| `LLM_CLI_DIR` | An existing, writable folder under which each call gets a new empty folder of its own; empty (default) means the system's temporary folder |
| `CLAUDE_CODE_OAUTH_TOKEN` | Claude Code's sign-in, from `claude setup-token`; set in `.env`, never in the image |
| `API_IMAGE_TARGET` | Compose only: `runtime` (default) or `ai`, the API image with the claude and codex CLIs |
| `LLM_BACKUP_PROVIDER` | `none` (default) or `ollama`, used only when the primary fails; needs a primary that is not Ollama |
| `LLM_BACKUP_MODEL` | The backup's Ollama model, e.g. `llama3.2:3b` |
| `LLM_BACKUP_TIMEOUT_SECONDS` | Per-call timeout for the backup, default `180` |
| `COMPOSE_PROFILES` | Compose only: `ollama` starts the bundled Ollama server and pulls `LLM_BACKUP_MODEL` before the API starts |
| `LLM_OLLAMA_URL` | Base URL for the `ollama` provider and the backup; `http://ollama:11434` for the bundled server |
| `LLM_MODEL` | Model name; optional for the CLI provider |
| `LLM_TIMEOUT_SECONDS` | Per-call timeout, default `90` |
| `LLM_CALLS_PER_HOUR` | Rolling call budget for the server, default `120`; `0` for no limit |
| `LLM_USER_CALLS_PER_HOUR` | Each account's own share of that budget, the same number unless set; `0` for no share of its own |

For both, anything but a whole number of zero or more stops the API at startup, so a typo never lifts the limit. Only calls that reach the provider count: a cached answer is free, and a call refused by either budget spends neither.

The `cli` provider bills against an existing subscription instead of per token, which makes it the cheapest option. It needs the CLI in the same environment as the API: in Compose, build the `ai` target of `apps/api/Dockerfile` (`API_IMAGE_TARGET=ai`), which adds pinned claude and codex CLIs to the same non-root image; natively, install the CLI yourself. The CLI runs in an empty folder and receives only the environment variables it needs, never the API's secrets such as `JWT_SECRET` or `DATABASE_URL`.

The Ollama backup in Compose stands behind a working primary (`LLM_PROVIDER=cli` as above; the API refuses to start with a backup and no primary). Add `COMPOSE_PROFILES=ollama`, `LLM_BACKUP_PROVIDER=ollama`, `LLM_BACKUP_MODEL` and `LLM_OLLAMA_URL=http://ollama:11434`. The `ollama` service runs on the CPU, keeps its models in the `jobpilot_ollama` volume and publishes no port; `ollama-pull` downloads the model on the first start (a few GB) and the API starts after it, while later starts reuse the model without the network. If the pull fails (no `LLM_BACKUP_MODEL`, a wrong name, or no network on the first start), `ollama-pull` logs a warning (`docker compose logs ollama-pull`) and the API starts anyway, so `up --wait` and a release still succeed: the primary keeps working, and while the backup's model is missing, the drafts it would have written use the templates. A 3B model such as `llama3.2:3b` fits a CPU-only host with 8 GB of memory or more.

### Frontend environment

| Variable | Compose/default behavior |
|---|---|
| `NEXT_PUBLIC_API_URL` | API base URL; Compose uses `http://localhost:8080` |

No LLM, Redis, Kafka, Elasticsearch, or Kubernetes configuration is required.

## Kubernetes

`deploy/base/` holds the manifests that belong with the code:
- the API Deployment and Service. One replica, replaced with `Recreate`, because discovery's scheduler runs in-process. `jobpilot-migrate` is its init container.
- the web Deployment and Service.

Both run as non-root numeric users with read-only root filesystems. An overlay supplies the rest:
- the namespace;
- a CloudNativePG `Cluster` named `jobpilot-db`, whose `jobpilot-db-app` secret's `uri` becomes `DATABASE_URL`, directly to the primary, never through a pooler;
- a `jobpilot-jwt` secret with key `secret` (required);
- an Ingress sending `/api` to `jobpilot-api` without stripping the prefix, and the rest to `jobpilot-web`;
- the images, pinned by digest.

This repository's workflow stops at building the images. The rest of this section describes the lab deploy the previous repository ran: its workflow had two more jobs, `publish` and `infra bump PR`, and `scripts/infra-bump.sh` is the second one's script, still tested here.

The lab cluster's overlay lives in the infra repository (`apps/jobpilot`). For that single origin, the web image is built with `NEXT_PUBLIC_API_URL=/api`. CI renders `deploy/base` and validates it with kubeconform.

What the lab runs is pinned in infra's `clusters/local/jobpilot.yaml`: the commit `deploy/base` is read from, and the three images by digest. On `master`, after `publish` pushes the images, CI's `infra bump PR` job (`scripts/infra-bump.sh`) moves one rolling PR in infra, branch `bump/jobpilot`, to that commit and its digests. It skips commits that change nothing deployed (`apps/api`, `apps/web`, `migrations`, `deploy`), never moves the PR back to an older commit, and lists the jobpilot PRs the bump carries. Each run also makes the PR's description match what its branch proposes, whatever an earlier run left half done or someone pushed there, and closes the PR once infra's `main` runs that commit or a newer one. A run whose PR fails to open after its branch was pushed fails; rerunning it, or the next commit that deploys something, opens the PR. Merging that PR is the deploy: Flux applies infra's `main` within a minute. Nothing merges it automatically.

The job authenticates as a GitHub App of its own, and is skipped until the App is set up. To set it up (once, by the owner):

1. Create a GitHub App (Settings, Developer settings, GitHub Apps): no webhook; repository permissions Contents read and write, and Pull requests read and write; installable only on this account.
2. Install it on the `infra` repository only.
3. Generate a private key, then in this repository's Actions settings set the variable `INFRA_BUMP_CLIENT_ID` to the App's client ID and the secret `INFRA_BUMP_APP_KEY` to the key file's contents. Delete the downloaded key afterwards.

The job mints a token for `infra` alone, with only those two permissions, revoked when the job ends (closing its own PR is a pull request write). The script only ever pushes `bump/jobpilot`. Treat the key like a deploy key: anyone who can change this repository's workflows can read it.

## Development commands

```bash
make dev              # build and run PostgreSQL, migrations, API, and web
make test             # Go tests (API and MCP), frontend lint, TypeScript typecheck and tests
make migrate          # apply SQL migrations not applied yet
make seed             # add sample data to the first registered user
make smoke            # full local API workflow
make smoke-live       # capped live Remotive discovery and auto-prepare flow
make smoke-regression # seniority, reevaluation, OR/NOT, blacklist, and lockout checks
make smoke-mcp        # drive the MCP server over stdio against the running API
make mcp              # build apps/mcp/jobpilot-mcp
make build            # build production containers
make logs             # follow API and web logs
make down              # stop services without deleting persistent data
```

Run `make seed` only after registering at least one user. The seed command deliberately does not create a known default password.

### Native backend

Requires Go 1.27.5 (the `go` line in `go.mod`) and PostgreSQL:

```bash
cd apps/api
go mod download
go test ./...
go run ./cmd/api
```

### Native MCP server

Requires Go 1.27.5. The unit tests run against a fake API; only the binary itself needs a running API:

```bash
cd apps/mcp
go test ./...
go build -o jobpilot-mcp .
```

### Native frontend

The container uses Node.js 22. For local development:

```bash
cd apps/web
npm install
npm run dev
```

Useful frontend checks:

```bash
npm run lint
npm run typecheck
npm run build
```

`npm run lint` is ESLint with the Next.js rules (`apps/web/eslint.config.mjs`). A warning fails it, and
CI runs it; the rules turned off there each carry their reason.

## Verification

The minimum check for ordinary changes is:

```bash
make test
```

For backend behavior changes with the stack running:

```bash
make smoke
make smoke-regression
```

For discovery/provider changes:

```bash
make smoke-live
```

For MCP server changes with the stack running:

```bash
make smoke-mcp
```

### Continuous integration

GitHub Actions (`.github/workflows/ci.yml`) runs on every pull request and on pushes to `master`: `gofmt`, `go vet`, and `go test` for `apps/api` and `apps/mcp`, the web lint, typecheck and tests, and an integration job that starts PostgreSQL, applies the migrations, runs the Postgres-backed Go tests (named `...Postgres`, skipped unless `JOBPILOT_TEST_DATABASE_URL` names a migrated database), runs the API, and executes `scripts/smoke.ps1`, `scripts/seniority-filter-smoke.ps1`, and the MCP stdio end-to-end test. The live Remotive smoke (`make smoke-live`) is deliberately not run in CI. Jobs run on GitHub's runners; the workflow installs PowerShell itself where a runner lacks it. The images are built and checked, never pushed.

The test suites cover:

- JWT/password behavior.
- Company normalization, aliases, domains, and fuzzy warnings.
- Matching weights and score bounds.
- Hard filter and blacklist behavior.
- Multiple seniority choices.
- Discovery parsing and query inclusion/exclusion behavior.
- Discovery source editing, pause state, curated suggestions, and board URL detection.
- Deterministic generation without invented profile data.
- Full authentication/profile/filter/job/document/application/outbound API flow.
- Shared catalog behavior across users.
- Re-evaluation after profile, experience, skill, project, filter, and blacklist changes.
- Application action lockout for rejected companies/jobs.
- MCP tool catalog, summaries, filters, blocked-action errors, and notes preservation against a fake API, plus a stdio end-to-end flow against a live API.

CI runs all of the above on every pull request and every merge to master, plus the Docker image builds and the MCP stdio end-to-end test; a green `master` is the verification point.

## Security and reliability notes

Implemented safeguards:

- bcrypt password hashing.
- Optional sign-in with Google through OpenID Connect: the authorization-code flow with PKCE, state and nonce held in a signed, HttpOnly, ten-minute cookie, and an ID token checked for signature, issuer, audience, expiry and a verified email before it is trusted. A Google identity is never joined to an existing account by email, because an account's address may never have been verified, so it may have been registered by someone else: the account's owner links Google from Settings while signed in. Google creates an account only when `GOOGLE_ALLOW_SIGNUP=true`, sign-up is open (`REGISTRATION=open`; the callback cannot carry an invite, so with invites an invited person registers with the code and then links Google), and no account has its email; an account created that way has no password. The callback hands the web app a single-use code that lasts a minute instead of the token, so a session token never appears in a URL, and the code works only with a binding cookie set in the browser that finished the flow, so a code sent to someone else cannot sign them into the sender's account. The codes are held in memory, which assumes one API instance like the scheduler lock. Each call to Google, the code exchange and each fetch of its signing keys, gives up after 10 seconds, and a callback after 20, so a slow answer fails that sign-in instead of holding up the ones after it.
- Signed, expiring JWT bearer tokens.
- Protected routes and user-scoped SQL access.
- Strict JSON parsing and request size limits.
- Exact configured CORS origin.
- Bounded provider requests and per-run limits.
- PostgreSQL transactions and constraints for core state changes.
- Backend-enforced rejection/apply locks.
- Graceful API shutdown and startup database retries.

Local-MVP limitations:

- Browser tokens are stored in `localStorage`, not secure HTTP-only cookies, and cannot be revoked individually; rotating `JWT_SECRET` invalidates all of them. Agent tokens are revocable one by one and can be limited to read access.
- Local Compose uses HTTP and a development database password.
- There is no MFA. Login and sign-up rate limits are kept in memory, for one API instance; email verification and password reset need an SMTP relay (see "Accounts and sign-up"), and without one sign-up tells whether an email already has an account. A browser session can be ended only all at once, by a password reset.
- The scheduler lock is process-local and is intended for one API instance.
- Discovery APIs can change or rate-limit without notice.
- This deployment is not hardened for an internet-facing production environment.

Before public production use, add secure cookies or another hardened token strategy, TLS, secret management, audit/observability, backups, provider terms review, and a cross-instance scheduler lock.

## Known limitations and best next tasks

These are known gaps, not hidden surprises:

1. **Provider pagination:** Arbeitnow currently uses the first page, SmartRecruiters is capped at 25, and Remotive at 100. Add bounded pagination only with clear per-run limits and cancellation.
2. **Source management depth:** sources can be added, edited, validated, paused/resumed, and deleted. Per-source schedules and richer per-provider diagnostics can still be improved.
3. **Catalog scale:** the job lists search, filter and page on the server, and both the web job list (50 summaries at a time, with Load more) and the MCP server use that.
4. **Automated submission:** the sender sends approved entries through Greenhouse's hosted form when `OUTBOX_SENDER_ENABLED` is on, but every live Greenhouse and Lever form checked carries a CAPTCHA, so real entries mostly come back as one-click tasks. Lever forms are not read yet (jobpilot#105). Nothing may bypass CAPTCHA or automate job-board portals.
5. **Aggregator coverage:** measured on live feeds, only 1 of 18 Remotive postings and 0 of 175 Arbeitnow postings expose an apply email, and both keep the applicant on their own domain rather than reaching the employer. Employer-direct ATS boards are the viable path; email apply is a small supplementary slice.
6. **Referral operations:** outbound attribution exists, but there is no partner administration, agreement workflow, payout ledger, or disclosure management UI.
7. **Production auth and operations:** see the security section above.
8. **Official application APIs:** external submission is intentionally absent. Add only authorized ATS/employer integrations, never generic stealth automation.

Suggested priority order:

1. Add integration tests around store/HTTP authorization and rejected-job locks.
2. Improve provider diagnostics and add per-source schedules.
3. Add bounded pagination plus job archival/expiration.
4. Harden authentication and operations for deployment.
5. Add partner administration only after a real commercial agreement exists.

## Contributor invariants

Preserve these rules when extending the product:

- A job is global; a match is per user.
- Every private query is scoped by authenticated `user_id`.
- A profile save applies only the fields it sends, to the profile read under that user's profile lock; a client sends only what the user changed, so a CV import or another tab is never overwritten with a stale copy.
- A hard rejection always wins over score.
- Rejected jobs may be visible for explanation but cannot be applied to.
- Backend authorization and safety checks must not depend on the frontend.
- Current employers, previous employers, and manual blacklist entries are hard exclusions.
- Positive title/technology selections use OR; negative selections use NOT.
- Generated claims come only from stored candidate facts.
- The application must continue to work with no LLM key; every AI path needs a deterministic fallback.
- A generated answer or CV is never reused or sent before the user approves it.
- Composition never sends. Only an explicit approval may release an application.
- Protected-characteristic and demographic questions are never auto-answered.
- Tailoring may reorder and select, never add, rewrite, or drop a role.
- Simple facts (name, contact, city, country, employer, eligibility) are derived once, deterministically, and reused; a model is never asked to re-derive them.
- A question only the candidate can answer is left unanswered, never guessed from stored facts.
- A CV parser must leave a field it cannot read empty and warn, never guess.
- Provider fetches are explicit, bounded, cancellable, and terms-conscious.
- Do not add CAPTCHA bypass, stealth submission, LinkedIn/Indeed automation, Kafka, Kubernetes, or Elasticsearch to this MVP.
- Keep PostgreSQL as the source of truth; introduce another service only for a demonstrated need.
- The MCP server is a client of the REST API: it never reads the database, never bypasses the API's authorization, and never exposes outbound attribution or any submission action.
- Every mutating route is registered with the `w(` wrapper so it requires the write scope; `apps/api/internal/httpapi/routes_test.go` reads the router and fails otherwise. Only `validate` and `detect` are reachable with `read`, because they change nothing.
- Every way of creating an account asks `checkSignUp` first, so the registration mode and invites apply to all of them: the sign-up form then creates the account with `createAccount` or, while the server sends email, stores a pending sign-up whose link (`confirmSignUp`) checks the mode in force when it is opened and creates the account and claims the invite in one transaction (`CompleteSignUp`), and Google, which cannot carry an invite, creates one only when the gate passes without one. A login for an unknown email, or for an account without a password, does the same bcrypt work and gets the same answer as a wrong password.
- Raise `httpapi.Contract` when a change alters what an existing request does, and say what the new number guarantees in its comment. The MCP server's `minimumContract` is the oldest version it works with safely; a tool that needs a later behaviour checks for it with a constant of its own, and a tool whose route the API lacks says that the API must be updated.
- Adding an MCP tool means three edits: the registration, the expected-name set in `apps/mcp/e2e_test.go`, and the tools table in this README. Register it through `addTool`, never `mcp.AddTool` directly, so the output-schema policy applies.
- The MCP server's `blockedMessage` copies `store.ErrApplicationBlocked` word for word because the modules cannot import each other; a test pins them and both must change together.

## Troubleshooting

### Check service state and logs

```bash
docker compose ps
make logs
```

### Re-run migrations

```bash
make migrate
```

Only files not yet recorded in `schema_migrations` run. A normal restart should not require deleting data. To run a file again, delete its row from `schema_migrations` first.

### Make says `No rule to make target`

Some Windows GNU Make builds may fail to auto-discover `Makefile` even when it is present. Use the explicit form:

```bash
make -f Makefile test
make -f Makefile smoke-regression
```

### Rebuild after dependency or Dockerfile changes

```bash
docker compose up --build
```

### Update a pinned base image

Every `FROM` line names its base image by tag and digest (`image:tag@sha256:...`), so an image is built from the same bytes until the pin changes. Each week `.github/dependabot.yml` opens a pull request with the digests their tags have moved to, usually rebuilds with security fixes. It also proposes newer `alpine` tags. The `golang`, `node` and `postgres` tags are changed by hand, together with what must match them: `go.mod` in both modules, CI's Node version, and the PostgreSQL version in `docker-compose.yml` and CI.

To update a pin by hand, read the digest the tag has now:

```bash
docker buildx imagetools inspect golang:1.27.5-alpine --format '{{.Manifest.Digest}}'
```

Put it after the tag in every `FROM` line that names the image, run `sh scripts/base-images-test.sh`, and build the images. This digest covers all platforms; the one in a single platform's `docker images` listing may not.

### API is healthy but the browser cannot call it

Check that `NEXT_PUBLIC_API_URL` points to a URL reachable by the browser, normally `http://localhost:8080`, and that `FRONTEND_URL` exactly matches the browser origin, normally `http://localhost:3000`.

### Login unexpectedly returns to `/login`

Inspect the API response and browser storage. A `401` intentionally clears the stored token. Tokens expire after `TOKEN_TTL_HOURS`, changing `JWT_SECRET` invalidates existing tokens, and a password reset ends that account's browser sessions.

### Discovery returns no jobs

- Validate the source on the Discovery page.
- Check the provider identifier or board token.
- Review positive OR and negative NOT terms.
- Inspect the latest discovery run for per-source errors.
- Check whether filters or company exclusions rejected the fetched jobs.
- Remember that a source can be healthy while a very narrow query returns zero results.

### Job is visible but cannot be applied to

Open the job detail and inspect rejection reasons. This is expected for current/previous employers, blacklisted companies, and any active hard filter failure. The server intentionally blocks documents, outbound URLs, and application creation for such jobs.

### Completely reset local data

This is destructive and should only be done deliberately:

```bash
docker compose down -v
docker compose up --build
```

The `-v` removes the PostgreSQL volume and all accounts, profiles, jobs, matches, and applications.

## License

No license has been selected yet. All rights are reserved until a license file is added.
