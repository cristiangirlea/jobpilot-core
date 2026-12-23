# JobPilot Core

Self-hosted job search assistant: discovers jobs from public APIs and employer boards, scores each
one against the user's profile and filters, drafts factual application material, and tracks
applications. A Go API on PostgreSQL, a Next.js web app, and an MCP server.

This is the project's repository since 2026-12-04. The history before that date was carried over
from an earlier repository with personal details replaced by invented ones; numbers such as `#128`
in that history, and in text written before that date, refer to the earlier repository's issues and
pull requests, not to this one's. Everything here is public: no personal details, real-use notes or
CV text anywhere, and a security weakness is never filed as a public issue before its fix.

`README.md` is the canonical design document: read its "Resume work" reading order, the section
for the area you touch, and "Contributor invariants" before changing behaviour. It is long; read
the part you need.

## Layout

| Path | Holds |
|---|---|
| `apps/api` | Go module `jobpilot/core/api`. `cmd/api` (server), `cmd/seed`, `cmd/extract` (the extraction batch for the admin's PC); `internal/httpapi/server.go` (every route), `store` (SQL, user isolation), `matching`, `discovery`, `generator`, `ats` (employer form readers), `cv`, `answers`, `llm`, `auth` (JWT, `jpat_` agent tokens). |
| `apps/mcp` | Separate Go module `jobpilot/core/mcp`: MCP server over stdio, or Streamable HTTP on loopback (`--http`). A client of the REST API only; tools in `internal/jobpilot/tools*.go`. |
| `apps/web` | Next.js App Router, React, Tailwind. `lib/api.ts` is the client, `lib/types.ts` mirrors `apps/api/internal/models`. |
| `migrations/` | Numbered SQL files, `migrate.sh` (each file once, advisory lock) and its image. |
| `scripts/` | PowerShell smoke tests (`smoke.ps1`, `seniority-filter-smoke.ps1`, `discovery-live.ps1`) and `agent-token.ps1`, tested by `agent-token-test.ps1`; `infra-bump.sh`, which opens a deploy pull request in a private infra repository (README, "Kubernetes"), tested by `infra-bump-test.sh`; `check-integration.sh`, `/check`'s integration step on a stack of its own; `staging.sh` (`make staging-up REF=...`, `staging-down`), staging on demand, tested by `staging-test.sh`. |
| `deploy/base/` | Kustomize base for the API and web. The lab overlay lives in the private `infra` repo (`apps/jobpilot`). |
| `Makefile`, `docker-compose.yml` | Local stack and dev commands (`make dev`, `make test`, `make mcp`, smoke targets). |

## Build and test

CI (`.github/workflows/ci.yml`) runs, per Go module (`apps/api`, `apps/mcp`):

```bash
test -z "$(gofmt -l .)"   # LF line endings are pinned in .gitattributes
go mod tidy -diff
go vet ./...
go test -race ./...       # -race needs cgo: on Windows without gcc run it in a golang container, or drop -race locally
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...   # nothing reachable; `make vulncheck`
```

Both modules name the same Go release in `go.mod` (1.27.5), which CI installs; `apps/api/Dockerfile`
builds on `golang:1.27.5-alpine` (the golang images run only their own release). Move them together. Every `FROM` names
`image:tag@sha256:...` (`sh scripts/base-images-test.sh`, in CI's images job); README says how to update one.

then `npm ci && npm run lint && npm run typecheck && npm test` in `apps/web` (the lint is ESLint
with `apps/web/eslint.config.mjs`, and a warning fails it); `docker build` of `apps/api`, `apps/web`
(`--build-arg NEXT_PUBLIC_API_URL=...`) and `migrations`; kustomize + kubeconform on `deploy/base`
and `sh scripts/infra-bump-test.sh` (git and jq), `pwsh -NoProfile -File scripts/agent-token-test.ps1`;
and an integration job: fresh Postgres, `migrations/migrate.sh` (twice, and concurrently), the
`...Postgres` Go tests, the API, both smoke scripts, and the MCP stdio end-to-end test.
`make test` covers the Go tests and the web lint, typecheck and tests; `/check` runs the CI steps in order.

- Tests whose subject is SQL are named `...Postgres` and skip unless `JOBPILOT_TEST_DATABASE_URL`
  names a migrated database. A new SQL query gets one. A test of everything stored for an account
  gets a database of its own (`internal/db/dbtest`): packages run at once on the shared one.
- The MCP end-to-end test needs `-api <origin>` (or `JOBPILOT_E2E_API_URL`); its employer-form
  section also needs `JOBPILOT_E2E_ATS_PORT` with the API's `ATS_GREENHOUSE_URL`, `ATS_ASHBY_URL`
  and `ATS_RECRUITEE_URL` pointing at it.
- `make smoke-live` hits real job APIs and is deliberately not in CI.

## Real data

A stack someone uses (a production server, or Compose on 5432 and 8080 when running) holds that
person's real profile, CV, applications and tokens.
Staging (`make staging-up`, 127.0.0.1:13000 and 18081) holds only the seed's invented profile. There
is one per clone, shared by every worktree: check `make staging-status` before `staging-up` or
`staging-down`, since another session may be using it.

- Never read, query or print real data or the profile, in tests or while debugging. Tests use
  fakes or a throwaway `postgres:16-alpine` container. Local integration runs
  (`scripts/check-integration.sh`) use a uniquely named container and free random ports, never
  5432/8080 and never fixed ports: other sessions run them at the same time.
- The smoke scripts, `make seed`, `make migrate` and the MCP end-to-end test write to whatever API
  or database they point at, and their defaults are a used stack's (`localhost:8080`, and the API's
  `DATABASE_URL` defaults to `localhost:5432`): always set the target to a throwaway stack.
- Never commit `.env`, `.mcp.json` (git-ignored; it may hold a token), CV files, exports or
  anything copied from a real database. `.env.example` and `.mcp.json.example` hold placeholders only.
- Names, employers, phone numbers and addresses in test fixtures are invented; the CV fixtures
  follow the layout of a real CV. The question labels and posting addresses in the form-reader
  tests were read from public job boards.

## Product rules the code enforces (keep them true)

- Only the outbox sender (`apps/api/internal/sender`, off unless `OUTBOX_SENDER_ENABLED=true`)
  submits anything, and only entries the user approved in the web app, through the employer's own
  form over plain HTTP: no browser, no CAPTCHA solving, and an entry that may have reached the
  employer is never sent again. Composing fills the outbox; approving an outbox entry is consent to
  send, so the MCP server has no `approve_outbox`, send, upload or delete tool (a test checks).
  The one exception, a maintainer's choice (2026-10-16), is `upload_cv`: it stores a CV in the user's
  own JobPilot, unapproved, sends nothing to an employer, and is off unless `JOBPILOT_CV_DIR` names
  the single folder it may read (README, "Deliberately absent").
- Hard-rule rejections (current or previous employer, excluded company, an active filter) are
  final: documents, applications and the applied status are refused with 409, and `apply_url` /
  `employer_url` are withheld centrally in the store scanners. Never weaken this to the frontend.
- Drafts use only facts from the stored profile and CV, never invented ones. Every AI path has a
  deterministic fallback and works with `LLM_PROVIDER=none` (the default, and the setting for tests).
- No CAPTCHA bypass, stealth automation, or LinkedIn/Indeed form submission.

## Working rules

- One branch per change, one PR against `master`. **Everything is tested before a merge**: the
  full local checks (`/check`), tests for every behaviour the change adds or alters, and CI
  green. Only then may an agent merge its PR, and only through the PR (`gh pr
  merge <n> --merge --delete-branch --match-head-commit <sha>`), when an independent review ran
  and its findings are fixed, a security read of the diff has nothing open, and the head being
  merged is the commit all of that ran on. What could not be tested is said in the PR and waits
  for a maintainer. Never auto-merge (`--auto`) or `--admin`, never push to `master`, never tag or
  deploy. Each merge needs a maintainer's yes first.
- Commit messages and PR text: plain sentences, optionally an area first (`Migrations: ...`,
  `CI: ...`). No conventional-commit prefixes, no emoji, no AI attribution lines. Commit under
  a GitHub no-reply address (check `git config user.email`).
- CI runs on GitHub's runners (`ubuntu-latest`). It builds the images but publishes nothing; a
  production server builds its own images from a checkout (`docker compose build`).
- Keep the Makefile and `ci.yml` in step (the workflow's header says so).
- Other sessions merge concurrently: migration and PR numbers can be taken between branch and merge.
  Check `ls migrations` and merge `master` into the branch before the checks that precede a merge.
- Secrets (`JWT_SECRET`, tokens, database passwords beyond Compose's dev ones) are never read,
  printed or committed.
- Small diffs: don't restyle what you didn't change. Not sure? Ask, with one proposal.
- **Changelog and releases.** `CHANGELOG.md` follows Keep a Changelog, without groups. A change
  users get has its line under `## [Unreleased]`, added in one Markdown-only changelog PR after the
  code PRs merge (one per batch; CI-, test- and internal-docs-only changes skip it). A release, only
  when a maintainer asks, is a prep PR that moves those lines under `## [X.Y.Z] - YYYY-MM-DD`,
  leaves Unreleased empty, updates the compare links and every place naming the version, and says
  "Part of #N", never a closing keyword; after it merges with CI green, a maintainer tags `vX.Y.Z`
  on the commit the section describes (that merge, or the deployed commit when other code merged
  after it) and the GitHub release notes are that section. The deploy stays a
  maintainer's merge of the bump PR in the private `infra` repo. A line reads
  `- Area: what changed (#N)`.
