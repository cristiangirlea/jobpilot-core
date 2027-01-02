# Changelog

What each production release changed, newest first, in the
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format, without groups. Each line is a
merged pull request. A release is a `vX.Y.Z` tag with its section `## [X.Y.Z] - YYYY-MM-DD`
(`AGENTS.md`, Working rules); releases before 2026-12-04 were not tagged and are named by the
deployed commit.

## [Unreleased]

## [0.2.0] - 2027-01-02

Update the API, the web app and the MCP server together. Stop the older API first, then back up the
database, then update: 19 migrations run, up to 054. To go back to 0.1.0, stop the API and restore
that backup into an empty database: `pg_restore --clean` over the updated one fails, since new tables
refer to old ones, and leaves a mix of both. The backup does not know of an application sent after
it, and going back could send that one again: leave `OUTBOX_SENDER_ENABLED` off until the update has
proven itself.

- Answers: a work authorization statement in your profile that speaks against an answer, covers only today or your employer, or holds other unfamiliar wording leaves authorization and sponsorship questions to you: no answer to a similar question, draft or template wording fills them, only your own answer to that very question, and an application prepared earlier with an answer to a similar question has to be prepared again; a draft to such a question is approved for exactly the question shown (#214)
- Answers: a work authorization statement such as "Not authorized to work" or "Cannot work without sponsorship" no longer answers an employer's question with an approved "Yes", or with "No" to needing sponsorship; your profile answers only when nothing in the statement denies or limits it, and an application prepared earlier with such an answer has to be prepared again (#213)
- Answers: a German form's questions about a language at a level, about living in a country, and about how you found the employer are read, and answered from your profile or your approved answers as their English equivalents are, with "Ja" or "Nein" where the form asks for it; any other German question still waits for you; a draft written for you no longer takes over the approval of an answer to another question (#205)
- CV: a tailored CV shows line by line what it changed and the stored text each line rests on, also through `get_cv`; one that says what neither your profile nor your CV does, or whose dates or years they contradict, cannot be approved, sent or used again; a drafted summary keeps only what the facts back, so a CV approved earlier may be held back until you prepare its application again; update the API, the web app and the MCP server together (#210)
- Outbox: an application opens as one workspace with its job, CV, cover letter, questions and activity, and what is left to do stays in view; an open question is answered in place, the outbox and the applications list can be searched, and a link opens one application; approving waits for a fresh reading and says what holds it back; a rejected job's application takes no other CV; update the API and the web app together (#209)
- Applications: a job you applied to, or exactly the same posting found through another source, imported or sent before, is not prepared, approved or sent again, and the job page says why; an application you marked as made by mistake can be set back to draft, while a confirmed send keeps counting; before that the job page names other open listings of the same posting and says whose date it shows; a Greenhouse posting has the day it was first published instead of its last edit, unknown until that board's next discovery run; the database needs migrations 053 and 054, and the API, the web app and the MCP server are updated together (#207)
- Jobs: a job says when its posting was last checked, and why a check got no answer, which never opens or closes it; one that is gone only from the site that listed it says so, and once the employer's page is known, that page decides; a closed posting keeps its address for reference, and the job page lists when it had closed before; the database needs migration 052, and the API, the web app and the MCP server are updated together (#206)
- Outbox: you, or an agent through `propose_outbox_correction`, can propose exact wording for the cover letter or an answer of a prepared application, with what it rests on; only you accept it, in the web app, and accepting takes back an approval given before; no cover letter is written while the profile's name, current title or latest role's title is a CV heading or dates; the database needs migration 051, and the API, the web app and the MCP server are updated together (#204)
- Applications: a timeline on the application page and in the outbox shows what happened to an application, in order, and what each event proves: recorded here, reported, attempted, accepted by the employer's form, not confirmed or failed; an attempt without an answer is never called sent, and an unknown date stays unknown; `get_application` returns the newest events; stop the older API before applying migration 050, and update the API, the web app and the MCP server together (#202)
- Application history: an earlier application says whether the CV it was sent with can still be used, and while you review an application you can preview that CV and use it again; choosing it takes back an approval given with another CV; update the API, the web app and the MCP server together (#199)
- External history: later outcomes of an imported application (interview, rejected, offer, withdrawn) are added beside the record, which itself never changes; the latest one is shown, or that the evidence leaves it open; MCP has `add_external_outcome` for it; the database needs migration 049, and the API, the web app and the MCP server are updated together (#198)
- Discovery: scoring new jobs for the other accounts no longer holds up the next run and the link checks (#197)
- Link check: a posting whose aggregator names no employer page is asked about again after 30 days instead of every day, and postings never asked about come first; the database needs migration 046 (#196)
- Profile: an agent, or a call to the API, can propose new values for single fields, roles, skills and projects, and you accept them in the web app field by field, with all role changes as one, and skills and projects likewise; applying a proposal that corrects a fact puts applications not sent yet back to review, and a tailored CV from before it is no longer picked by itself; an edit on the profile page does neither; the database needs migration 047, and the API, the web app and the MCP server are updated together (#195)
- CV: importing a CV into the profile first shows what is new, changed, likely a duplicate or already there, and writes only what you tick; update the API and the web app together (#194)
- Settings: the connector line for a new agent token names this server's address when it is not the connector's own default (#192)
- Answers: an answer can be kept for one job that you pick from your open jobs, also from the job's page (#191)
- Build: the API images are built on Alpine 3.25; the image with the AI command-line tools allows the install script of `@anthropic-ai/claude-code` by name, since npm 12 runs no other; rebuild the images to get it (#188)
- Web: pages no longer scroll sideways on a phone (320 px wide or more) or in a narrower desktop window; long words and links break, and the token and invite tables in Settings scroll inside their card (#187)
- Accounts: a public privacy page says who runs the server, what it stores and why, who receives it and for how long; in Settings you can download your account data as one JSON file, CV files included, and delete the account with everything stored for it; jobs discovery found, and a pasted one that someone else also uses, stay without a link to your account, and a cached AI text belongs to the account it was written for and goes with it; whoever runs a server that others sign up on fills in `PRIVACY_OPERATOR` and the other `PRIVACY_` settings, since the page names what is missing; the database needs migration 043, with the old API stopped first, and it removes the AI texts cached before; the API and the web app are updated together (#185)
- Answers: a "select all that apply" answer is kept as the list of options it selects, matched by their own text; an answer that names an option the form lacks, or that can be read two ways, and any answer but your current employer's name while the options are not known, waits for you and is never shortened; an application whose choices cannot be matched for certain on the employer's form is handed back unsent; an option of a disabled group is no longer chosen; an application prepared before that answers such a question, one for your current employer's name apart, has to be prepared again; update the API, the web app and the MCP server together (#182)
- Answers: your current employer's name is taken from the profile only while exactly one employer is current, otherwise only from an answer you approved, and it is chosen only as the option with the same text; any other question about your current employer, the notice period apart, waits for you unless you approved an answer to that very text; an application prepared before that answers one any other way has to be prepared again (#181)
- Web: your account is read again when the window regains focus, so a change of role or a confirmed email shows without a reload; a late refusal of an old session no longer signs out a newer one (#179)
- Extraction: a posting the model fails to answer no longer keeps older ones waiting: once the failure is recorded it is asked again after a week, or sooner when its text, the model or the prompt changes; a rejected answer no longer replaces an accepted one for the same text; the database needs migration 042, and the API and the extraction command are updated together (#175)
- Build: the images are built from base images pinned by digest, so two builds of one version start from the same bases (#174)
- Profile repairs: a rejected or restored repair, which keeps a copy of the profile and of the CV's facts, can be deleted from its page; update the API and the web app together (#173)
- CV: each CV in the list has its own Delete, and the page fits a phone's screen (#172)
- Answers: an answer kept for one of your jobs names the job and links to it, or says that the job no longer exists; update the API and the web app together (#171)
- Notifications: an application the sender hands back to you appears as a notification with the reason and a link to the employer's form, while the posting is open and no rule rejects it; it goes when you record the application as made; the database needs migration 041, and the API and the web app are updated together (#170)
- Outbox: an approved application's status follows its sending without a reload (#169)
- Outbox: the job description opens next to the application, in the outbox and on an application's page (#168)
- Outbox: an application shows the exact CV file it carries and lets you choose another, which takes back an approval; a job whose kind of role is unknown waits for that choice, applications prepared before included; an application sent with a CV from now on keeps the name and fingerprint of that file, also after the CV is deleted; the database needs migration 040, and the API and the web app are updated together (#166)
- Email: stopping the API gives queued emails up to 10 seconds to go out, then cancels what is left and logs how many never started; when the server cannot queue a new verification email it says so (503) and the link sent earlier keeps working; give the API container 30 seconds to stop, as `docker-compose.yml` now does (#164)
- Web: the badge that counts what waits for you follows every saved change on the page and coming back to the window; it no longer waits for the next page (#163)
- Settings: on a server that turned agent tokens off, members still see the tokens they made before and can revoke them (#162)
- Accounts: two first sign-ins with the same Google account at the same moment both succeed (#161)
- Notifications: the entry for a CV that waits for approval opens that CV, also when the CV page's list of 100 leaves it out; update the web app and apply migration 039 (#160)
- Discovery: an edit of the discovery settings or a source made from an older copy is refused and the page shows what is stored now, while the MCP server makes its own change again on the latest copy; pausing or renaming a source keeps the error of its last crawl; the database needs migration 038, and the API, the web app and the MCP server are updated together; a save that names no version works as before (#159)
- MCP: every tool that needs a route the API does not have yet says to update the API (#158)
- Settings: the connector line shown with a new agent token is a template with the parts to fill in marked, without the token and without a Copy button, and it registers the connector for every folder; `scripts/agent-token.ps1` without `-Write` makes a read-only token again (#157)
- Web: an answer that cannot be read, such as a proxy's own page, shows as an error; it used to crash a page, read as "no jobs" or complete a sign-in without a session; opening a CV and removing a project say when they fail too (#156)
- Answers: a stored fact, such as your email address, fills only a field labelled for it or a question asking for your own value; a question in any language that only shares words with it waits for you unless the answer bank finds an approved match that fits; an application carrying a profile or similar answer this rule no longer allows has to be prepared again (#153)
- Answers: a work authorization or sponsorship question is answered from the profile only when it asks that alone, names no place and any choices offered are plain Yes or No; the others, citizenship, and questions about a place that do not clearly ask where you live wait for you, unless your approved answer to the same text fits; an application that carries an answer this no longer allows has to be prepared again (#154)
- CV: a headline with a comma ("VP Engineering, Payments") is no longer read as the location; the place on the contact line or on a line of its own is (#152)
- CV: a phone number, a place, an email, a link or a labelled handle written between the name and the headline is no longer read as the current title; the headline below it is, and when no short headline follows, the CV has no title and its summary stays the summary (#147)
- Answers: when an approved answer does not fit a form's options (a saved "Maybe" against a Yes/No question), the draft written for that form is kept for that job only; the approved answer keeps its wording and approval, and applications that carry it stay approved (#145)
- Link check: a posting is closed on the same evidence in the background check and when an application is prepared: 404, 410, Greenhouse sending it back to its board with an error, or Personio sending its career site to Personio's home page; a redirect to any other site closes nothing (#142)
- Technologies: a posting with many unclosed markup tags is read in one pass, however long it is (#141)
- Answers: approving a draft without changing it keeps where its wording came from, so an AI draft still reads as one; changing the wording makes it yours; and saving an answer as approved or not approved stores what you asked for (#140)
- Outbox: on a server that sends email, approving an application and sending it need a verified email address; an application approved before that is handed back with the reason and can be prepared again (#143)
- CV: an upload from the MCP server never takes back the approval of a CV that is already stored and approved; it is refused with a message; update the API and the MCP server together (#139)
- Matches: an excluded company, or an employer added to the profile, is refused from the moment it is saved, also when scoring the matches again fails (#138)
- Discovery: a run scores each job by your profile, exclusions and filter as they are at that moment, so a change made during the run counts for the rest of it (#137)
- Outbox: approving an application approves the version the page showed; if it was prepared again since, the approval is refused and the page shows the new content; the web app and the API must be deployed together, and the database needs migration 037 (#136)
- Outbox: an application being sent is checked once more just before it goes to the employer, so a CV or an answer withdrawn in the meantime stops it and returns it to review (#135)
- Profile: the setup page opens right after sign-up, also for an account that has saved nothing yet (#134)
- Accounts: a server that sends no email refuses to start while sign-up is open and an address in `ADMIN_EMAILS` has no account yet, since whoever signed up with it first would become an admin; it warns when sign-up needs an invite instead, and when sign-up is open and no admin is named (#132)
- MCP: `jobpilot-mcp --http 127.0.0.1:PORT --http-token-file FILE` serves every local session from one process over Streamable HTTP, on a loopback address only and behind a bearer token read from a file; the server reads the API's contract again every five minutes, so a long-running one notices an API upgrade or rollback (#131)
- Jobs: Find jobs for my profile runs once per account every 30 seconds, from the web app or an agent; a call sooner is told how long to wait (#128)
- Accounts: sign-in with Google is limited per client address (30 starts and 30 returns from Google in 15 minutes), and an account Google creates counts against the sign-up limit per address like one made with the form; past a limit the login page says so (#126)
- Go: move both modules to Go 1.27.5 and the API to go-jose 4.1.6 and x/net 0.64.0, for the security fixes in those releases; rebuild the images to get them (#125)
- Outbox: approving an application, and sending it, check again every answer it reuses from the answer bank, required or not, so an answer edited, withdrawn, narrowed to another job or kind of role, or deleted after the application was prepared is never sent; the application goes back to review and asks to be prepared again (#123)
- Accounts: an admin's invites are created one at a time, so invites created at the same moment can no longer take an admin past fifty open ones (#120)
- CV: skill years are read only in the skills section and a sidebar, so a headline, a role or a sentence that ends in a length of time ("Backend Engineer 3 years") is no longer stored as a skill; a skills sidebar placed after the main column without a heading, or under a heading the parser does not know, is no longer read for years (#117)
- Filters: an account has one active filter preset, kept by the database; an account left with several keeps its newest, and a filter save is re-scored with the filter as it stands when the re-score runs; the database needs migration 036 (#116)
- Filters: two saves of the same filter preset, from two tabs or from the web app and an agent, no longer silently undo each other: a save made from an older copy is refused with a message, the web app lists the presets again and keeps the unsaved edits, and `set_filters` reapplies its own changes to the preset as it now stands; the database needs migration 035 (#114)
- Accounts: each call a Google sign-in makes to Google gives up after 10 seconds, and the sign-in after 20, so a slow answer from Google fails that sign-in instead of holding up the ones after it (#112)
- AI: each account spends its own share of the call budget as well as the server's (`LLM_USER_CALLS_PER_HOUR`, the whole budget unless set lower); members are told on the drafting pages and in Settings that their drafts come from the templates and how to connect an assistant of their own through the MCP server; a follow-up written by the template says so; the admins' Generation mode card names the provider in use; and a call budget that is not a whole number of zero or more now stops the API at startup, so check `LLM_CALLS_PER_HOUR` before deploying (#110)
- Profile: a save changes only the fields it sends, applied to the profile as saved at that moment, so a profile page opened before a CV import, a profile repair or a save in another tab no longer puts back the values those changed; the web app and the API must be deployed together (#108)
- Outbox: an approved application goes back to review, with a notice, when a drafted answer it carries is edited, withdrawn, narrowed to another job or deleted in the answer bank; approving the answer again lets the application be approved again without preparing it anew (#106)
- Accounts: on a server that sends email, sign-up gives the same answer whether or not the email already has an account; a new address gets a link where its owner chooses the password and the account is created, a taken one gets a notice instead, and the web app and the API must be deployed together; without email, sign-up works as before (#100)
- CV: a skills line that ends in years, such as "Backend: Go, Rust, 5 years", is no longer stored whole as one skill, a length of time on its own is never a skill, and years written as "4–6 years", "5+ years" or "3 yrs" stay with a skill named alone on its line (#103)
- Accounts: a password reset signs out every browser session of the account, Google sign-ins included, and a sign-in that cannot be checked for a moment no longer signs anyone out (#96)
- CV: an uploaded PDF is read in a separate process with time, memory and output limits, so a file that asks for too much work is refused and costs only its own upload (#94)
- ATS: the employer form readers connect only to public addresses, follow a board's redirect only within the origin they asked, and no longer use `HTTP_PROXY` or `HTTPS_PROXY` (#91)
- CV: a skill whose name starts with a full stop keeps it, so ".NET" in a skills section or on a "Skills:" line is no longer stored as "NET" (#88)
- CV: a line break after an opening bracket, or inside what looks like a split year, is kept when a PDF is read, so "Room 101" and "5 years" on two lines are no longer joined (#86)
- CV: a one-letter word such as C or R is no longer joined to the word after it when a PDF is read ("C programming" stays two words), and a letter is never joined to a word on the next line (#84)
- CV: a line break before punctuation is kept when a PDF is read, so "Go" and ".NET" on two lines are no longer joined into "Go.NET" (#80)
- CV: a place that starts with a contact label, such as "Mobile, AL", is read from the contact line as the place (#77)
- Profile: a skill is listed with its years only when they round to one or more, so the tailored CV and the drafts never say "(0y)" (#76)
- CV: a phone number written with a label or a note ("Phone: ...", "Mobile: ...", "... (mobile)") is read as the phone (#74)
- Profile: overall years read the same in the drafts, the tailored CV summary and the years answer: "1 year", never "0" or "1 years", and left out when they round to zero (#73)
- CV: a dated role line near the top is no longer read as the contact line, so its employer no longer becomes the location, and a one-comma sentence is not read as a place (#67)
- Drafts: messages, cover letters, the summary and the "Tell us about yourself" answer leave the years out when the profile has none, instead of saying "0 years of experience" (#66)

## [0.1.0] - 2026-12-04

- Matching: an imported job is scored after a running re-score finishes, so it never saves a score from the profile, exclusions or filter that re-score replaced (#305)
- CV: an unheaded introduction is read as the summary, overall years stay unknown unless the CV states them, and page numbers and a combined Education & Languages section no longer end up in education (#293)
- ATS: the Personio reader checks each redirect before following it, and never requests a target off Personio's career sites (#203)
- Sender: a multi-select answer is sent as one value per selected option instead of being handed back (#209)
- Answers: a Current company question is answered from the stored current employer (#210)
- CV: a heading split after its first letter is joined only where the letter starts a word, so a hyphenated name such as "Type-C cables" keeps its space (#211)
- Web: the Settings safety card says what this server sends, by its sending setting, instead of claiming it never submits applications (#212)

## 2026-12-03 (`3e927ca`)

- Matching: score with the extraction when `EXTRACTION_SCORING` is on, and show what it read on the job page and in `get_job` (#299)

## 2026-12-02 (`8e40770`)

- Matching: extraction scoring counts the team's stack and examples of a general ask (#292)

## 2026-12-01 (`9906473`)

- Jobs: show only the jobs applied to, or hide them (#289)

## 2026-12-01 (`6fedd1d`)

- Answers: skill suggestions read a posting's title and description apart (#285)
- Technology: a comparison sign is text, not the start of a tag (#284)
- CV: highlight a skill that is also an ordinary word only where the vocabulary reads it (#283)
- Matching: technology filters join a spelling and its alias (#282)
- Matching and interview: read each field on its own when looking for a phrase (#281)
- Technology: count Node.js once, not again through its alias (#280)
- Technology: a cluster's node is not Node.js (#279)
- Technology: the verb "go" before its usual words is not the Go language (#274)
- Web: move Next.js to 16.4.6 and postcss to 8.5.32 for published advisories (#273)
- Compose: an Ollama service for the backup AI provider (#269)

## 2026-11-24 (`5d61e1f`)

- Extraction summary: show which part of the score the differences come from (#268)
- AI: a backup provider whose drafts are flagged and need the user's approval (#266)
- API: an image with the claude and codex CLIs, run with no tools, files or secrets (#265)

## 2026-11-23 (`3f5e0c3`)

- Matching: make a full re-score fit its deadline with shadow scoring on, and say when it does not (#261)
- CV: preserve wrapped experience bullets and section boundaries (#258)

## 2026-11-23 (`c5f40aa`)

- Technology: stop reading go-to-market and go live as the Go language (#257)
- Matching: count only technologies and held skills in the extraction's skill share (#256)
- Profile: show skill details and experience periods as stored (#253)

## 2026-11-20 (`6e0e935`)

- AI drafting: fence employer text in prompts and tell the model it is data, not instructions (#250)
- Extraction: score in shadow beside the rules and count the differences (#249)
- Extraction: a batch command that asks the local model about pending postings and posts the answers (#247)
- Extraction: store verified answers and add the admin routes for pending postings and answers (#245)

## 2026-11-19 (`e47bf08`)

- Extraction: drop an item that fails verification and keep the rest (#243)
- Matching: score with a verified extraction when a job has one (#241)
- Extraction: verify a model's reading of a posting against its text (#240)

## 2026-11-18 (`c7894d3`)

- Go: Move to 1.27.4 for GO-2026-6859 (#234)
- Applications: a filter rule for companies and roles already applied to (#232)
- Matching: warn on a citizenship requirement followed by a definition or the role (#230)
- Technology: count a term only as a whole word, inside one text (#229)
- Profile: reviewed repair of the profile from one stored base CV (#220)
- Matching: read a skill of several words only where its words are together (#223)
- Applications: private external application history with preview and conflict checks (#218)

## 2026-11-06 (`7b51dea`)

- Config: read secrets from files named by *_FILE variables (#217)
- Dependencies: golang.org/x/net v0.62.0 for GO-2026-6860 (#216)
- Go: Move to 1.27.3 for GO-2026-6809 (#199)
- Sender: record which CV version was read, so a later edit is never reported as sent (#195)
- CI: keep a failed artifact upload from failing publish (#194)

## 2026-10-19 (`16241f7`)

- Applications: surface quiet applications and save follow-up drafts (#191)
- Interview: a prep pack from the posting and the documents the interviewer read (#190)
- Matching: eligibility and language gates, quoted as warnings, rejecting only on an opt-in rule (#189)
- CV: check the generated PDF text layer as a parser reads it (#188)
- MCP: blacklist, discovery settings, source edits and find-jobs tools (#163)
- MCP: upload_cv refuses the file of an approved CV (#166)
- MCP: upgrade golang.org/x/sys to v0.44.0 (#167)
- MCP: upload_cv refuses pipes before opening, says links must be relative, and needs an absolute folder (#164)
- MCP: raise the tool catalog budget to 40 KB on purpose (#161)
- Staging on demand: make staging-up REF=... and make staging-down (#159)

## 2026-10-16 (`f24e1b8`)

- Accounts: email verification and password reset (#146)
- Check skill: integration step on a stack of its own per run (#148)
- CV: read PDF text with the full text state, and prefer the contact line's place (#153)
- MCP: upload a CV from one allowed folder (#157)
- Go: move both modules to Go 1.27.2, upgrade pgx, x/text and x/net, run govulncheck in CI (#141)

## 2026-10-15 (`c755941`)

The first release this log records. Earlier history is in `git log`.

[Unreleased]: https://github.com/cristiangirlea/jobpilot-core/compare/v0.2.0...master
[0.2.0]: https://github.com/cristiangirlea/jobpilot-core/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/cristiangirlea/jobpilot-core/compare/4a35dd7...v0.1.0
