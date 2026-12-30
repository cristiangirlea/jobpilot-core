package store

import (
	"bufio"
	"context"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// AccountSection is one kind of data stored for an account: what the privacy
// page says about it, and how its rows are read for the export.
type AccountSection struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	// table is read as t, for the account $1, and where picks its rows.
	table, where string
	// leftOut names the columns the export does not carry: digests of
	// secrets, internals, and other accounts' ids.
	leftOut []string
	// extra is a jsonb expression added to each row, or replacing what it names.
	extra string
}

const (
	ownRows      = `t.user_id=$1`
	ofOwnRequest = ` FROM jobs j LEFT JOIN effective_job_matches m ON m.job_id=j.id AND m.user_id=$1 WHERE j.id=t.job_id`
	// jobNamed is the job a row names by id only. A rejected one goes without
	// its links and the slug made from them, as everywhere else in the API.
	jobNamed = `jsonb_build_object('job',(SELECT jsonb_build_object('title',j.title,'company',j.company,
		'slug',CASE WHEN m.rejected THEN '' ELSE j.slug END,
		'apply_url',CASE WHEN m.rejected THEN '' ELSE j.apply_url END,
		'employer_url',CASE WHEN m.rejected THEN '' ELSE j.employer_url END)` + ofOwnRequest
	jobOfRow = jobNamed + `))`
	// An answer may name any job id its author sent, so only the user's own jobs are described.
	jobOfAnswer = jobNamed + ` AND m.id IS NOT NULL))`
	jobOfClick  = jobOfRow + ` || (SELECT CASE WHEN m.rejected THEN '{"destination_url":""}'::jsonb ELSE '{}' END` + ofOwnRequest + `)`
	ownJobLinks = `CASE WHEN EXISTS(SELECT 1 FROM effective_job_matches m WHERE m.job_id=t.id AND m.user_id=$1 AND m.rejected)
		THEN '{"slug":"","apply_url":"","employer_url":""}'::jsonb ELSE '{}' END`
	jobOfApplication = jobOfRow + ` || (SELECT CASE WHEN m.rejected THEN '{"applied_postings":[]}'::jsonb ELSE '{}' END` + ofOwnRequest + `)`
	// jobOfOutbox also takes the links out of a rejected job's prepared
	// application: the form it was read from, and what the server wrote about
	// it. What the user or the employer wrote stays word for word.
	jobOfOutbox = jobOfRow + ` || (SELECT CASE WHEN m.rejected THEN
		regexp_replace(jsonb_build_object('error',t.error,'blockers',t.blockers,'notices',t.notices)::text,` + anyLink + `,'','gi')::jsonb
		|| jsonb_build_object('attempted_posting','','form',CASE WHEN t.form ? 'apply_url' THEN t.form || '{"apply_url":"","board":"","job_id":""}' ELSE t.form END)
		ELSE '{}' END` + ofOwnRequest + `)`
	// A notification repeats the blockers and errors of the application it is about.
	noticeLinks = `CASE WHEN t.detail::text ~* ` + anyLink + ` AND EXISTS(SELECT 1 FROM effective_job_matches m WHERE m.user_id=$1 AND m.rejected
			AND m.job_id=CASE WHEN t.detail->>'job_id' ~ '^[0-9a-f-]{36}$' THEN (t.detail->>'job_id')::uuid END)
		THEN jsonb_build_object('detail',regexp_replace(t.detail::text,` + anyLink + `,'','gi')::jsonb) ELSE '{}' END`
	// anyLink ends before the quote or escape that ends it in JSON text.
	anyLink = `'https?://[^\s"\\]+'`
	// encode breaks its lines, which a decoder need not accept.
	cvFile = `jsonb_build_object('file_base64',translate(encode(t.data,'base64'),E'\n',''))`
)

var accountSections = []AccountSection{
	{Key: "account", Description: "Your account: its email address, when it was created and when the address was verified. Your password is stored only as a hash, which the export leaves out.",
		table: "users", where: `t.id=$1`, leftOut: []string{"password_hash", "session_generation"}},
	{Key: "sign_in_identities", Description: "The Google account you linked for signing in, if any: its id and email address.",
		table: "user_identities", where: ownRows},
	{Key: "sign_up_requests", Description: "Sign-ups asked for with your email address that waited for the emailed link.",
		table: "pending_signups", where: `t.email=(SELECT email FROM users WHERE id=$1)`, leftOut: []string{"token_hash", "invite_hash"}},
	{Key: "invite_used", Description: "The invite you signed up with: the first characters of its code, and when it was created, expired and was used.",
		table: "invites", where: `t.used_by=$1`, leftOut: []string{"code_hash", "created_by", "note"}},
	{Key: "email_links", Description: "When links to verify your address or reset your password were made, when each expires, and when it was used or replaced. The links themselves are not stored.",
		table: "email_tokens", where: ownRows, leftOut: []string{"token_hash"}},
	{Key: "agent_tokens", Description: "The agent tokens you created: name, first characters, permissions, and when each was created, last used and revoked. The tokens themselves are not stored.",
		table: "agent_tokens", where: ownRows, leftOut: []string{"token_hash"}},
	{Key: "profile", Description: "Your candidate profile: name, contact details, location, links, titles, languages, certifications, pay expectations, work preferences, work authorization and summary.",
		table: "user_profiles", where: ownRows},
	{Key: "work_experiences", Description: "The roles in your profile: employer, title, dates and description.",
		table: "work_experiences", where: ownRows},
	{Key: "skills", Description: "The skills in your profile, with level and years.",
		table: "skills", where: ownRows},
	{Key: "projects", Description: "The projects in your profile.",
		table: "projects", where: ownRows},
	{Key: "profile_repairs", Description: "Proposed corrections to your profile, each with the profile before and after it and the facts read from the CV it came from.",
		table: "profile_repairs", where: ownRows},
	{Key: "cvs", Description: "Your CVs, uploaded and tailored: the files, their text, the facts read from them and whether you approved them.",
		table: "cv_documents", where: ownRows, leftOut: []string{"data"}, extra: cvFile},
	{Key: "excluded_companies", Description: "The companies you excluded, and why.",
		table: "company_blacklist", where: ownRows},
	{Key: "filters", Description: "Your job filters.",
		table: "filter_presets", where: ownRows},
	{Key: "pasted_jobs", Description: "The jobs you pasted in, and any taken over from a deleted account that pasted the same posting first. Accounts that paste the same posting share one, with the text and link of the first.",
		table: "jobs", where: ownRows + ` AND t.discovered_at IS NULL`, leftOut: []string{"fingerprint", "partner_apply_url"}, extra: ownJobLinks},
	{Key: "pasted_job_closures", Description: "When the postings you pasted in closed, why, and when one opened again.",
		table: "job_closures", where: `t.job_id IN (SELECT id FROM jobs WHERE user_id=$1 AND discovered_at IS NULL)`},
	{Key: "job_matches", Description: "How each job fits you: score, reasons, warnings, and matched and missing skills.",
		table: "job_matches", where: ownRows, extra: jobOfRow},
	{Key: "job_reports", Description: "The jobs you reported as no longer open.",
		table: "job_reports", where: ownRows, extra: jobOfRow},
	{Key: "applications", Description: "Your applications, with their status and notes.",
		table: "applications", where: ownRows, extra: jobOfApplication},
	{Key: "application_documents", Description: "The cover letters and other texts drafted for your applications.",
		table: "application_documents", where: ownRows, extra: jobOfRow},
	{Key: "application_events", Description: "What happened to each application, and when.",
		table: "application_events", where: ownRows},
	{Key: "application_follow_ups", Description: "Follow-up messages drafted for your applications.",
		table: "application_follow_ups", where: `t.application_id IN (SELECT id FROM applications WHERE user_id=$1)`},
	{Key: "outbox", Description: "Applications prepared for you to review: the form, the answers, the cover letter, which CV goes with it, and whether it was approved and sent.",
		table: "application_outbox", where: ownRows, extra: jobOfOutbox},
	{Key: "outbox_corrections", Description: "Wordings proposed for the cover letters and answers of those applications, what each rests on, and what you decided.",
		table: "outbox_corrections", where: ownRows},
	{Key: "answers", Description: "Your answers to application questions.",
		table: "answer_bank", where: ownRows, extra: jobOfAnswer},
	{Key: "application_history", Description: "Earlier applications you imported from elsewhere.",
		table: "external_application_history", where: ownRows},
	{Key: "application_history_outcomes", Description: "What you recorded later about those earlier applications.",
		table: "external_application_outcomes", where: ownRows},
	{Key: "job_links_opened", Description: "The job links you opened from here, and when.",
		table: "outbound_clicks", where: ownRows, extra: jobOfClick},
	{Key: "notifications", Description: "Your notifications.",
		table: "notifications", where: ownRows, extra: noticeLinks},
	{Key: "ai_answers", Description: "Texts an AI provider drafted for you, kept so the same request is not sent twice.",
		table: "llm_cache", where: ownRows, leftOut: []string{"cache_key"}},
	{Key: "settings", Description: "Your reminder setting and, for admins, the discovery schedule.",
		table: "discovery_settings", where: ownRows},
	{Key: "discovery_sources", Description: "For admins, the job boards you set up for discovery. The jobs found there are a catalog every account shares. They stay when your account is deleted. The name you gave the source is taken off them, except where you entered it as the employer's name.",
		table: "discovery_sources", where: ownRows},
	{Key: "discovery_runs", Description: "For admins, when discovery ran for you and how many jobs it found.",
		table: "discovery_runs", where: ownRows},
	{Key: "invites_created", Description: "For admins, the invites you created, with your notes. Of an invite's code, only a hash and the first characters are stored, and the export leaves out the hash.",
		table: "invites", where: `t.created_by=$1`, leftOut: []string{"code_hash", "used_by"}},
}

// AccountSections lists everything stored for an account, for the privacy
// page. The export carries the same sections.
func AccountSections() []AccountSection { return accountSections }

func (x AccountSection) query() string {
	row := `to_jsonb(t)`
	if len(x.leftOut) > 0 {
		row = `(` + row + ` - ARRAY['` + strings.Join(x.leftOut, `','`) + `'])`
	}
	if x.extra != "" {
		row += ` || ` + x.extra
	}
	return `SELECT (` + row + `)::text FROM ` + x.table + ` t WHERE ` + x.where
}

// ExportAccount writes everything stored for the account to w as one JSON
// object, a list of rows for each section, all as they were at one moment.
// Rows are written as they are read. After an error w holds an unfinished
// object, if anything.
func (s *Store) ExportAccount(ctx context.Context, userID string, w io.Writer) error {
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	out := bufio.NewWriterSize(w, 64<<10)
	// bufio keeps the first error a write meets, and Flush returns it.
	out.WriteString(`{"exported_at":"` + time.Now().UTC().Format(time.RFC3339) + `","data":{`)
	for i, section := range accountSections {
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString("\n\"" + section.Key + `":[`)
		rows, err := tx.Query(ctx, section.query(), userID)
		if err != nil {
			return err
		}
		var row []byte
		separator := "\n"
		if _, err = pgx.ForEachRow(rows, []any{&row}, func() error {
			out.WriteString(separator)
			separator = ",\n"
			_, err := out.Write(row)
			return err
		}); err != nil {
			return err
		}
		out.WriteByte(']')
	}
	out.WriteString("}}\n")
	return out.Flush()
}
