package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// notExported are the account tables without a section, and why.
var notExported = map[string]string{
	"job_extractions":         "read from the shared catalog's postings; a pasted-in job never gets one",
	"extraction_failures":     "as job_extractions",
	"job_fingerprint_aliases": "digests of the shared catalog's reposted links",
}

// secretColumn is what a column holding a secret, or a digest of one, is called.
var secretColumn = regexp.MustCompile(`hash|secret|password|token$|generation|cache_key`)

// mayBeLeftOut are the columns each section goes without, written out here so
// that leaving out one more fails too.
var mayBeLeftOut = map[string][]string{
	"account": {"password_hash", "session_generation"}, "sign_up_requests": {"token_hash", "invite_hash"},
	"invite_used": {"code_hash", "created_by", "note"}, "invites_created": {"code_hash", "used_by"},
	"email_links": {"token_hash"}, "agent_tokens": {"token_hash"}, "cvs": {"data"},
	"pasted_jobs": {"fingerprint", "partner_apply_url"}, "ai_answers": {"cache_key"},
}

// neverExported are the columns no export may carry under any name, written
// out here so that leaving one out of leftOut fails too.
var neverExported = []string{"password_hash", "session_generation", "token_hash", "invite_hash", "code_hash", "cache_key", "partner_apply_url"}

// expectedSections are the sections there must be, and the table each reads.
var expectedSections = map[string]string{
	"account": "users", "sign_in_identities": "user_identities", "sign_up_requests": "pending_signups", "invite_used": "invites", "invites_created": "invites",
	"email_links": "email_tokens", "agent_tokens": "agent_tokens", "profile": "user_profiles", "work_experiences": "work_experiences", "skills": "skills",
	"projects": "projects", "profile_repairs": "profile_repairs", "cvs": "cv_documents", "excluded_companies": "company_blacklist", "filters": "filter_presets",
	"pasted_jobs": "jobs", "pasted_job_closures": "job_closures", "job_matches": "job_matches", "job_reports": "job_reports", "applications": "applications", "application_documents": "application_documents",
	"application_events": "application_events", "application_follow_ups": "application_follow_ups", "outbox": "application_outbox", "answers": "answer_bank",
	"application_history": "external_application_history", "application_history_outcomes": "external_application_outcomes", "job_links_opened": "outbound_clicks", "notifications": "notifications", "ai_answers": "llm_cache",
	"settings": "discovery_settings", "discovery_sources": "discovery_sources", "discovery_runs": "discovery_runs",
}

func (s schema) columns(table string) (names []string) {
	for _, c := range s[table] {
		names = append(names, c.name)
	}
	return names
}

// Every table that holds a user's data has a section, and no section leaves
// out a column that is not named, or carries one that looks like a secret.
func TestAccountSectionsCoverTheSchemaPostgres(t *testing.T) {
	st := accountStore(t)
	s := readSchema(t, st)
	covered, keys := map[string]bool{}, map[string]bool{}
	for _, section := range AccountSections() {
		if section.Key == "" || section.Description == "" || keys[section.Key] {
			t.Errorf("section %q needs a key of its own and a description", section.Key)
		}
		covered[section.table], keys[section.Key] = true, true
		if !slices.Equal(section.leftOut, mayBeLeftOut[section.Key]) {
			t.Errorf("%s goes without %q, want %q", section.Key, section.leftOut, mayBeLeftOut[section.Key])
		}
		columns := s.columns(section.table)
		for _, name := range section.leftOut {
			if !slices.Contains(columns, name) {
				t.Errorf("%s leaves out %s, which %s does not have", section.Key, name, section.table)
			}
		}
		for _, name := range columns {
			if secretColumn.MatchString(name) && !slices.Contains(section.leftOut, name) {
				t.Errorf("%s exports %s.%s", section.Key, section.table, name)
			}
		}
	}
	for key, table := range expectedSections {
		if !slices.ContainsFunc(AccountSections(), func(x AccountSection) bool { return x.Key == key && x.table == table }) {
			t.Errorf("no section %s reads %s", key, table)
		}
	}
	tables := s.accountTables(t)
	for _, table := range tables {
		if covered[table] == (notExported[table] != "") {
			t.Errorf("table %s: exported %v, listed as not exported %v; want exactly one", table, covered[table], notExported[table] != "")
		}
	}
	for table := range notExported {
		if !slices.Contains(tables, table) {
			t.Errorf("%s is listed as not exported but holds no user's data", table)
		}
	}
}

type exported struct {
	ExportedAt time.Time                   `json:"exported_at"`
	Data       map[string][]map[string]any `json:"data"`
}

func exportOf(t *testing.T, st *Store, userID string) (exported, string) {
	t.Helper()
	var raw bytes.Buffer
	if err := st.ExportAccount(context.Background(), userID, &raw); err != nil {
		t.Fatal(err)
	}
	var out exported
	if err := json.Unmarshal(raw.Bytes(), &out); err != nil {
		t.Fatalf("the export is not JSON: %v", err)
	}
	return out, raw.String()
}

// The export carries every row of every section, with every column but those
// left out by name, and nothing of another account's.
func TestExportAccountPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	run := time.Now().Format("20060102150405.000000")
	ana, bea := s.person(t, st, "export-ana", run), s.person(t, st, "export-bea", run)
	// Bea let Ana in; Ana let Bea in.
	letIn := s.seed(t, st, bea, "invites", map[string]any{"used_by": ana.id, "note": bea.text("invites", "about Ana"), "code_hash": "secret-for-ana-" + run, "code_prefix": "abc"})
	wrote := s.seed(t, st, ana, "invites", map[string]any{"used_by": bea.id, "code_hash": "secret-for-bea-" + run})
	// A catalog job both work on, and Bea's own job, which Ana's answer names.
	catalog := s.seed(t, st, ana, "jobs", map[string]any{"discovered_at": time.Now(), "closed_at": nil, "title": "Catalog job", "slug": "catalog-" + run, "fingerprint": "catalog-" + run})
	mustBeOpen(t, st, catalog)
	onMatch := s.seed(t, st, ana, "job_matches", map[string]any{"job_id": catalog, "rejected": true})
	onCatalog := map[string]string{}
	for _, table := range []string{"applications", "application_outbox", "outbound_clicks"} {
		onCatalog[table] = s.seed(t, st, ana, table, map[string]any{"job_id": catalog})
		s.seed(t, st, bea, table, map[string]any{"job_id": catalog})
	}
	guessed := s.seed(t, st, ana, "answer_bank", map[string]any{"job_id": bea.rows["jobs"], "question_normalized": "guessed " + run})
	// Bytes no text encoding keeps, and enough of them for several lines of base64.
	pdf := bytes.Repeat([]byte("%PDF-1.4\x00\xff\xfe\r\n"), 300)
	if _, err := st.DB.Exec(ctx, `UPDATE cv_documents SET data=$2 WHERE id=$1`, ana.rows["cv_documents"], pdf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := st.DB.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, catalog); err != nil {
			t.Error(err)
		}
	})

	got, raw := exportOf(t, st, ana.id)
	if time.Since(got.ExportedAt).Abs() > time.Minute {
		t.Errorf("exported_at = %v", got.ExportedAt)
	}
	keys := []string{}
	for _, section := range AccountSections() {
		keys = append(keys, section.Key)
		rows := got.Data[section.Key]
		if len(rows) == 0 {
			t.Errorf("section %s has no row", section.Key)
			continue
		}
		want := slices.DeleteFunc(s.columns(section.table), func(name string) bool { return slices.Contains(section.leftOut, name) })
		for _, row := range rows {
			for _, name := range want {
				if _, ok := row[name]; !ok {
					t.Errorf("section %s lacks %s", section.Key, name)
				}
			}
			for _, name := range section.leftOut {
				if _, ok := row[name]; ok {
					t.Errorf("section %s carries %s", section.Key, name)
				}
			}
		}
	}
	slices.Sort(keys)
	if sections := slices.Sorted(maps.Keys(got.Data)); !slices.Equal(sections, keys) {
		t.Errorf("sections of the export %v, want %v", sections, keys)
	}

	// The rows themselves, by the ids they were stored with: the one each table
	// got with the account, and those added above.
	added := map[string][]string{
		"invites_created": {wrote}, "job_matches": {onMatch}, "applications": {onCatalog["applications"]},
		"outbox": {onCatalog["application_outbox"]}, "answers": {guessed}, "job_links_opened": {onCatalog["outbound_clicks"]},
	}
	// A trigger wrote one for each entry that waits for a review, and no other.
	waiting := []string{ana.rows["application_outbox"], onCatalog["application_outbox"]}
	written, err := st.DB.Query(ctx, `SELECT id::text FROM notifications WHERE user_id=$1 AND kind='outbox' AND subject_id=ANY($2)`, ana.id, waiting)
	if err != nil {
		t.Fatal(err)
	}
	if added["notifications"], err = pgx.CollectRows(written, pgx.RowTo[string]); err != nil || len(added["notifications"]) != len(waiting) {
		t.Fatalf("notifications about the entries %q: %q (%v)", waiting, added["notifications"], err)
	}
	// Ana's own job was stored closed, which a trigger noted.
	var closing string
	if err := st.DB.QueryRow(ctx, `SELECT id::text FROM job_closures WHERE job_id=$1 AND id<>$2`, ana.rows["jobs"], ana.rows["job_closures"]).Scan(&closing); err != nil {
		t.Fatal(err)
	}
	added["pasted_job_closures"] = []string{closing}
	for section, table := range expectedSections {
		want := append([]string{ana.rows[table]}, added[section]...)
		if section == "invite_used" {
			want = []string{letIn}
		}
		ids := []string{}
		for _, row := range got.Data[section] {
			id, _ := row["id"].(string)
			ids = append(ids, id)
		}
		slices.Sort(ids)
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Errorf("section %s has the rows %q, want %q", section, ids, want)
		}
	}
	subjects := []string{}
	for _, row := range got.Data["notifications"] {
		if id, _ := row["id"].(string); id != ana.rows["notifications"] {
			subject, _ := row["subject_id"].(string)
			subjects = append(subjects, subject)
		}
	}
	slices.Sort(subjects)
	slices.Sort(waiting)
	if !slices.Equal(subjects, waiting) {
		t.Errorf("the notifications are about %q, want the entries %q", subjects, waiting)
	}
	// Numbers, flags and times as seed stores them.
	checked := map[string]int{}
	for section, table := range expectedSections {
		for _, row := range got.Data[section] {
			if id, _ := row["id"].(string); id != ana.rows[table] {
				continue
			}
			for _, c := range s[table] {
				if _, fixed := fixedValues[table+"."+c.name]; fixed || slices.Contains(mayBeLeftOut[section], c.name) {
					continue
				}
				ok, kind := true, strings.Fields(c.kind)[0]
				switch kind {
				case "boolean":
					ok = row[c.name] == true
				case "integer", "bigint", "numeric":
					ok = row[c.name] == 1.0
				case "date":
					ok = row[c.name] == "2026-01-02"
				case "timestamp":
					text, _ := row[c.name].(string)
					at, err := time.Parse(time.RFC3339, text)
					ok = err == nil && at.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
				default:
					continue
				}
				checked[kind]++
				if !ok {
					t.Errorf("%s.%s came out as %v", section, c.name, row[c.name])
				}
			}
		}
	}
	if checked["boolean"] < 5 || checked["integer"] < 10 || checked["timestamp"] < 30 {
		t.Errorf("only %v were looked at", checked)
	}
	for _, column := range neverExported {
		if strings.Contains(raw, `"`+column+`"`) {
			t.Errorf("the export carries %s", column)
		}
	}
	if row := got.Data["invite_used"][0]; row["code_prefix"] != "abc" || row["used_at"] == nil || row["note"] != nil {
		t.Errorf("the invite Ana used came out as %v, want it without its note", row)
	}

	// Every text of Ana's, wherever it is stored.
	carried := map[string]bool{}
	for _, section := range AccountSections() {
		for _, c := range s[section.table] {
			text := ana.text(section.table, c.name)
			if slices.Contains(section.leftOut, c.name) || carried[text] {
				continue
			}
			if _, fixed := fixedValues[section.table+"."+c.name]; fixed || !slices.Contains([]string{"text", "text[]", "jsonb"}, c.kind) || c.name == "email" {
				continue
			}
			carried[text] = true
			if !strings.Contains(raw, text) {
				t.Errorf("the export lacks %s.%s", section.table, c.name)
			}
		}
	}
	if len(carried) < 100 {
		t.Errorf("only %d texts were looked for", len(carried))
	}
	for _, other := range []string{bea.id, bea.email, bea.marker, "secret-for-"} {
		if strings.Contains(raw, other) {
			t.Errorf("the export holds %q, which is not Ana's to have", other)
		}
	}
	for _, table := range []string{"users.password_hash", "agent_tokens.token_hash", "email_tokens.token_hash", "invites.code_hash", "pending_signups.token_hash", "pending_signups.invite_hash", "llm_cache.cache_key"} {
		if strings.Contains(raw, ana.marker+":"+table) {
			t.Errorf("the export holds %s", table)
		}
	}

	encoded, _ := got.Data["cvs"][0]["file_base64"].(string)
	file, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || !bytes.Equal(file, pdf) || strings.ContainsAny(encoded, "\r\n") {
		t.Errorf("the CV's file came out as %d bytes (%v), want the %d stored, on one line", len(file), err, len(pdf))
	}

	// A job named by id is described; a rejected one without its links.
	job := func(section, id string) map[string]any {
		t.Helper()
		for _, row := range got.Data[section] {
			if row["job_id"] == id {
				described, _ := row["job"].(map[string]any)
				return described
			}
		}
		t.Fatalf("section %s has no row for job %s", section, id)
		return nil
	}
	for _, section := range []string{"job_matches", "applications", "outbox", "job_links_opened"} {
		if j := job(section, ana.rows["jobs"]); j["title"] != ana.text("jobs", "title") || j["company"] != ana.text("jobs", "company") || j["slug"] != ana.text("jobs", "slug") ||
			j["apply_url"] != ana.text("jobs", "apply_url") || j["employer_url"] != ana.text("jobs", "employer_url") {
			t.Errorf("section %s describes the job as %v", section, j)
		}
		if j := job(section, catalog); j["title"] != "Catalog job" || j["slug"] != "" || j["apply_url"] != "" || j["employer_url"] != "" {
			t.Errorf("section %s describes the rejected job as %v, want no links", section, j)
		}
	}
	for _, section := range []string{"job_reports", "application_documents", "answers"} {
		if j := job(section, ana.rows["jobs"]); j["title"] != ana.text("jobs", "title") {
			t.Errorf("section %s describes the job as %v", section, j)
		}
	}
	if j := job("answers", bea.rows["jobs"]); j != nil {
		t.Errorf("an answer naming another account's job came with %v", j)
	}
	for _, row := range got.Data["job_links_opened"] {
		if want := map[bool]string{true: "", false: ana.text("outbound_clicks", "destination_url")}[row["job_id"] == catalog]; row["destination_url"] != want {
			t.Errorf("the link opened for job %v is %q, want %q", row["job_id"], row["destination_url"], want)
		}
	}
	if len(got.Data["pasted_jobs"]) != 1 || got.Data["pasted_jobs"][0]["apply_url"] != ana.text("jobs", "apply_url") {
		t.Errorf("pasted jobs = %v", got.Data["pasted_jobs"])
	}
	if _, err := st.DB.Exec(ctx, `UPDATE job_matches SET rejected=true WHERE id=$1`, ana.rows["job_matches"]); err != nil {
		t.Fatal(err)
	}
	got, _ = exportOf(t, st, ana.id)
	if j := got.Data["pasted_jobs"][0]; j["title"] != ana.text("jobs", "title") || j["slug"] != "" || j["apply_url"] != "" || j["employer_url"] != "" {
		t.Errorf("a pasted job that was rejected since = %v, want no links", j)
	}
}

// The options chosen one by one come out as they were stored. A posting two
// accounts pasted in is among the first one's jobs, and named with the match of
// the other.
func TestExportKeepsSelectionsAndSharedPostingsPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	run := time.Now().Format("20060102150405.000000")
	ana, bea := s.person(t, st, "first-ana", run), s.person(t, st, "second-bea", run)
	s.seed(t, st, bea, "job_matches", map[string]any{"job_id": ana.rows["jobs"]})
	if _, err := st.DB.Exec(ctx, `UPDATE application_outbox SET answers=$2 WHERE id=$1`, ana.rows["application_outbox"],
		`[{"label":"Which languages?","type":"multiselect","answer":"Portuguese, Brazil, English","selections":["Portuguese, Brazil","English"]}]`); err != nil {
		t.Fatal(err)
	}
	first, _ := exportOf(t, st, ana.id)
	second, _ := exportOf(t, st, bea.id)

	answers, _ := first.Data["outbox"][0]["answers"].([]any)
	if len(answers) != 1 || !reflect.DeepEqual(answers[0].(map[string]any)["selections"], []any{"Portuguese, Brazil", "English"}) {
		t.Errorf("the answers came out as %v", first.Data["outbox"][0]["answers"])
	}
	has := func(rows []map[string]any, key string) bool {
		return slices.ContainsFunc(rows, func(row map[string]any) bool { return row[key] == ana.rows["jobs"] })
	}
	if !has(first.Data["pasted_jobs"], "id") || has(second.Data["pasted_jobs"], "id") {
		t.Error("the shared posting is not among the first account's pasted jobs alone")
	}
	i := slices.IndexFunc(second.Data["job_matches"], func(row map[string]any) bool { return row["job_id"] == ana.rows["jobs"] })
	if i < 0 {
		t.Fatal("the other account's match with the posting is missing")
	}
	if job, _ := second.Data["job_matches"][i]["job"].(map[string]any); job["title"] != ana.text("jobs", "title") || job["apply_url"] != ana.text("jobs", "apply_url") {
		t.Errorf("the match names the posting as %v", job)
	}
}

// A prepared application repeats its job's link: in the form it was read from,
// in what went wrong and in the notification about it. Once the job is
// rejected none of them is in the export. What the user and the employer wrote
// is, word for word.
func TestExportWithholdsARejectedJobsLinksPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	run := time.Now().Format("20060102150405.000000")
	ana := s.person(t, st, "links", run)
	unique := "opening-" + strings.ReplaceAll(run, ".", "")
	apply, employer := "https://jobs.example.test/apply/"+unique+"?ref=a&b=c", "HTTPS://careers.example.test/"+unique
	// Texts that name the job's address, and one that only starts like it.
	letter := "I saw your posting at " + apply + " and \"liked\" it.\nMine: " + apply + "2 \\o/"
	question := "Why us? See " + employer
	job := s.seed(t, st, ana, "jobs", map[string]any{"apply_url": apply, "employer_url": employer, "slug": "links-" + run, "fingerprint": "links-" + run})
	match := s.seed(t, st, ana, "job_matches", map[string]any{"job_id": job})
	unread := `The employer's application form could not be read: Get "https://api.example.test/boards/` + unique + `/jobs/7": timeout`
	entry := s.seed(t, st, ana, "application_outbox", map[string]any{
		"job_id": job, "error": unread, "blockers": []string{unread}, "notices": []string{"See " + employer + " first."},
		"cover_letter": letter, "attempted_posting": "greenhouse:board-" + unique + "/jobs/" + unique,
		"form": map[string]any{"provider": "greenhouse", "board": "board-" + unique, "job_id": unique, "title": "Engineer", "company": "Example", "apply_url": apply,
			"fields": []any{map[string]any{"name": "q1", "label": question, "type": "text", "role": "", "required": true}}},
		"answers": []any{
			map[string]any{"field": "q1", "label": question, "answer": "Because."},
			map[string]any{"field": "q2", "label": "Portfolio", "answer": "https://ana.example.test/work"}},
	})
	s.seed(t, st, ana, "applications", map[string]any{"job_id": job, "status": "applied", "applied_postings": []string{"greenhouse:board-" + unique + "/jobs/" + unique}})
	s.seed(t, st, ana, "outbound_clicks", map[string]any{"job_id": job, "destination_url": apply})
	s.seed(t, st, ana, "notifications", map[string]any{"kind": "handed_back", "subject_id": entry, "detail": map[string]any{"reason": unread, "job_id": job, "href": "/outbox"}})
	s.seed(t, st, ana, "notifications", map[string]any{"kind": "other", "subject_id": "own", "detail": map[string]any{"job_id": "no id", "note": "https://ana.example.test/note"}})
	// A form that was never read is stored as null.
	s.seed(t, st, ana, "application_outbox", map[string]any{"job_id": s.rejectedJob(t, st, ana, "unread-"+run), "form": json.RawMessage("null")})

	outbox := func() (map[string]any, string) {
		t.Helper()
		got, raw := exportOf(t, st, ana.id)
		for _, row := range got.Data["outbox"] {
			if row["id"] == entry {
				return row, raw
			}
		}
		t.Fatal("the prepared application is not in the export")
		return nil, ""
	}
	row, raw := outbox()
	form, _ := row["form"].(map[string]any)
	if form["apply_url"] != apply || row["error"] != unread {
		t.Fatalf("while the job fits, its application came out as %v", row)
	}
	// The job in three sections, the click, the form, the errors and their notifications.
	if n := strings.Count(raw, unique); n < 12 {
		t.Fatalf("the links are in the export %d times, so finding none later would show little", n)
	}

	if _, err := st.DB.Exec(ctx, `UPDATE job_matches SET rejected=true WHERE id=$1`, match); err != nil {
		t.Fatal(err)
	}
	row, raw = outbox()
	rest := raw
	// The letter names it twice, and the question once in the form and once in the answers.
	for _, written := range []string{letter, question} {
		var text strings.Builder
		encoder := json.NewEncoder(&text)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(written); err != nil {
			t.Fatal(err)
		}
		rest = strings.ReplaceAll(rest, strings.TrimSpace(text.String()), "")
	}
	if n := strings.Count(raw, unique) - strings.Count(rest, unique); n != 4 {
		t.Errorf("the user's and the employer's texts name the posting %d times, want 4", n)
	}
	if at := strings.Index(rest, unique); at >= 0 {
		t.Fatalf("the rejected job's link is still in the export: %q", rest[max(0, at-300):min(len(rest), at+60)])
	}
	form, _ = row["form"].(map[string]any)
	fields, _ := form["fields"].([]any)
	answers, _ := row["answers"].([]any)
	if len(answers) != 2 || answers[0].(map[string]any)["label"] != question || len(fields) != 1 || fields[0].(map[string]any)["label"] != question || row["cover_letter"] != letter {
		t.Errorf("what the user or the employer wrote was changed: %v", row)
	}
	if form["title"] != "Engineer" || row["error"] != `The employer's application form could not be read: Get "": timeout` {
		t.Errorf("more than the links was taken out: %v", row)
	}
	for _, own := range []string{"https://ana.example.test/work", "https://ana.example.test/note"} {
		if !strings.Contains(raw, own) {
			t.Errorf("the user's own link %s is gone", own)
		}
	}
}

// rejectedJob stores a pasted-in job of the person's that does not fit.
func (s schema) rejectedJob(t *testing.T, st *Store, p *person, name string) string {
	t.Helper()
	job := s.seed(t, st, p, "jobs", map[string]any{"slug": name, "fingerprint": name})
	s.seed(t, st, p, "job_matches", map[string]any{"job_id": job, "rejected": true})
	return job
}

// An account that has saved nothing still has every section.
func TestExportEmptyAccountPostgres(t *testing.T) {
	st := accountStore(t)
	u, err := st.CreateUser(context.Background(), "export-empty-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := exportOf(t, st, u.ID)
	for _, section := range AccountSections() {
		want := 0
		if section.Key == "account" {
			want = 1
		}
		if rows := got.Data[section.Key]; rows == nil || len(rows) != want {
			t.Errorf("section %s = %v, want %d rows", section.Key, rows, want)
		}
	}
}

// changingWriter runs change once, after the first bytes are out.
type changingWriter struct {
	bytes.Buffer
	change func() error
	err    error
	calls  int
}

func (w *changingWriter) Write(p []byte) (int, error) {
	if w.calls++; w.calls == 1 {
		w.err = w.change()
	}
	return w.Buffer.Write(p)
}

// The export is of one moment: a change made while it is written is not in it.
func TestExportIsOneSnapshotPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	u, err := st.CreateUser(ctx, "export-snapshot-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	// More than the export buffers, in a section written before the answers.
	if _, err := st.DB.Exec(ctx, `INSERT INTO projects(user_id,name,description) VALUES($1,'Big',repeat('x',200000))`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(ctx, `INSERT INTO answer_bank(user_id,question_text,question_normalized,answer) VALUES($1,'Why?','why','Because.')`, u.ID); err != nil {
		t.Fatal(err)
	}
	w := &changingWriter{change: func() error {
		_, err := st.DB.Exec(ctx, `DELETE FROM answer_bank WHERE user_id=$1`, u.ID)
		return err
	}}
	if err := st.ExportAccount(ctx, u.ID, w); err != nil || w.err != nil {
		t.Fatal(err, w.err)
	}
	var got exported
	if err := json.Unmarshal(w.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if w.calls < 2 || len(got.Data["answers"]) != 1 {
		t.Errorf("%d writes, answers %v; want the answer deleted meanwhile still in it", w.calls, got.Data["answers"])
	}
}

type brokenWriter struct{ err error }

func (w brokenWriter) Write([]byte) (int, error) { return 0, w.err }

func TestExportReportsABrokenWriterPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	u, err := st.CreateUser(ctx, "export-broken-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	gone := errors.New("the client is gone")
	if err := st.ExportAccount(ctx, u.ID, brokenWriter{gone}); !errors.Is(err, gone) {
		t.Errorf("exporting to a broken connection: %v, want its error", err)
	}
}
