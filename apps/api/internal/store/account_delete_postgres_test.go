package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"jobpilot/core/api/internal/models"
)

// jobTables are the tables where another account's row can name a job.
func (s schema) jobTables(t *testing.T) []string {
	t.Helper()
	var out []string
	for table, columns := range s {
		names := func(refs string) bool {
			return slices.ContainsFunc(columns, func(c schemaColumn) bool { return c.refs == refs })
		}
		if table != "jobs" && names("jobs") && names("users") {
			out = append(out, table)
		}
	}
	if len(out) < 7 {
		t.Fatalf("only %v name a user and a job", out)
	}
	return out
}

// Deleting an account leaves nothing that names it, in any table, and changes
// nothing of another account's: not its rows on a job the deleted one's
// discovery found, nor on one the deleted account pasted in first.
func TestDeleteAccountLeavesNothingPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	run := time.Now().Format("20060102150405.000000")
	ana, bea := s.person(t, st, "ana", run), s.person(t, st, "bea", run)

	// Neutral text: a job others use stays, so nothing of Ana's may be in it.
	other := &person{id: ana.id, marker: "shared-" + run, rows: map[string]string{}}
	other.rows["companies"] = s.seed(t, st, other, "companies", nil)
	found := s.seed(t, st, other, "jobs", map[string]any{"discovered_at": time.Now(), "closed_at": nil, "source_id": ana.rows["discovery_sources"], "slug": "found-" + run, "fingerprint": "found-" + run})
	mustBeOpen(t, st, found)
	// pasted is one of Ana's jobs for each table where Bea's row is the only sign that she uses it.
	pasted := map[string]string{}
	t.Cleanup(func() {
		if _, err := st.DB.Exec(ctx, `DELETE FROM jobs WHERE id=ANY($1::uuid[])`, append(slices.Collect(maps.Values(pasted)), found)); err != nil {
			t.Error(err)
		}
	})
	// Bea works on Ana's jobs, in every table that can say so, and Ana on the one she found.
	for _, table := range s.jobTables(t) {
		s.seed(t, st, bea, table, map[string]any{"job_id": found, "question_normalized": "found " + run})
		s.seed(t, st, ana, table, map[string]any{"job_id": found, "question_normalized": "found " + run})
		pasted[table] = s.seed(t, st, other, "jobs", map[string]any{"slug": table + run, "fingerprint": table + run})
		s.seed(t, st, bea, table, map[string]any{"job_id": pasted[table], "question_normalized": "pasted " + run})
	}
	// Each let the other in, with a note about them.
	s.seed(t, st, bea, "invites", map[string]any{"used_by": ana.id, "note": ana.marker, "code_hash": "for-ana-" + run})
	s.seed(t, st, ana, "invites", map[string]any{"used_by": bea.id, "code_hash": "for-bea-" + run})
	// A second sign-up asked for with the address, before it had the account.
	s.seed(t, st, ana, "pending_signups", map[string]any{"token_hash": "second-" + run})

	stored := s.everything(t, st, ana)
	for _, table := range s.accountTables(t) {
		if len(stored[table]) == 0 {
			t.Errorf("Ana has no row in %s, so this would not notice one left behind", table)
		}
	}
	// What names both is Ana's: the job her discovery found, the invite she wrote.
	of := func(p *person) map[string][]string {
		rows := s.everything(t, st, p)
		for table := range rows {
			rows[table] = slices.DeleteFunc(rows[table], func(row string) bool { return strings.Contains(row, ana.id) })
		}
		return rows
	}
	before := of(bea)

	for _, wrong := range []string{"", bea.email, "x" + ana.email, ana.id} {
		if err := st.DeleteAccount(ctx, ana.id, wrong); !errors.Is(err, ErrAccountEmail) {
			t.Fatalf("deleting with %q: %v, want ErrAccountEmail", wrong, err)
		}
	}
	if after := s.everything(t, st, ana); !reflect.DeepEqual(after, stored) {
		t.Fatalf("a refused deletion changed the account:\nbefore %.2000q\nafter  %.2000q", stored, after)
	}

	if err := st.DeleteAccount(ctx, ana.id, "  "+strings.ToUpper(ana.email)+" "); err != nil {
		t.Fatal(err)
	}
	for table, rows := range s.everything(t, st, ana) {
		t.Errorf("%d rows of %s still name the deleted account, for example %.200s", len(rows), table, rows[0])
	}
	after := of(bea)
	// The invite Bea wrote for Ana named Ana, so it was not among Bea's rows before.
	after["invites"] = slices.DeleteFunc(after["invites"], func(row string) bool { return strings.Contains(row, "for-ana-"+run) })
	for table, rows := range before {
		kept := after[table]
		if table == "jobs" { // the pasted jobs are hers now, so they are new here
			kept = slices.DeleteFunc(slices.Clone(kept), func(row string) bool {
				return slices.ContainsFunc(slices.Collect(maps.Values(pasted)), func(job string) bool { return strings.Contains(row, job) })
			})
		}
		if !slices.Equal(rows, kept) {
			t.Errorf("Bea's rows of %s changed:\nbefore %.600q\nafter  %.600q", table, rows, kept)
		}
	}
	owner := func(job string) string {
		t.Helper()
		var user *string
		if err := st.DB.QueryRow(ctx, `SELECT user_id::text FROM jobs WHERE id=$1`, job).Scan(&user); err != nil {
			t.Fatalf("the job is gone: %v", err)
		}
		if user == nil {
			return ""
		}
		return *user
	}
	if got := owner(found); got != "" {
		t.Errorf("the discovered job belongs to %q, want nobody", got)
	}
	mustBeOpen(t, st, found)
	for table, job := range pasted {
		if got := owner(job); got != bea.id {
			t.Errorf("the pasted job of Bea's row in %s belongs to %q, want her", table, got)
		}
	}
	if err := st.DeleteAccount(ctx, ana.id, ana.email); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("deleting twice: %v, want no account found", err)
	}

	// Bea was the last to use the pasted jobs, so they go with her account.
	if err := st.DeleteAccount(ctx, bea.id, bea.email); err != nil {
		t.Fatal(err)
	}
	if left := s.everything(t, st, bea); len(left) != 0 {
		t.Errorf("Bea's deletion left %v", left)
	}
	if owner(found) != "" {
		t.Error("the discovered job got an owner")
	}
	var left int
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE id=ANY($1::uuid[])`, slices.Collect(maps.Values(pasted))).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d pasted jobs outlived every account that used them (%v)", left, err)
	}
}

// A sign-up that found the address free, and stores its row only after the
// account was made and deleted, leaves nothing behind.
func TestDeleteAccountWaitsForASignUpPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	const barrier = 4711
	if _, err := st.DB.Exec(ctx, fmt.Sprintf(`CREATE FUNCTION hold_signup() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM pg_advisory_xact_lock(%d); RETURN NEW; END';
		CREATE TRIGGER hold_signup BEFORE INSERT ON pending_signups FOR EACH ROW EXECUTE FUNCTION hold_signup()`, barrier)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := st.DB.Exec(ctx, `DROP TRIGGER hold_signup ON pending_signups; DROP FUNCTION hold_signup()`); err != nil {
			t.Error(err)
		}
	})
	holder, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	if _, err = holder.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, barrier); err != nil {
		t.Fatal(err)
	}
	email := fmt.Sprintf("sign-up-%d@example.test", time.Now().UnixNano())
	asked, deleted := make(chan error, 1), make(chan error, 1)
	go func() { _, err := st.RequestSignUp(ctx, strings.ToUpper(email), "", time.Hour); asked <- err }()
	waitsFor(t, st, holder)
	user, err := st.CreateUser(ctx, email, "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	go func() { deleted <- st.DeleteAccount(ctx, user.ID, email) }()
	// The sign-up waits for the test, and the deletion for the sign-up; were it to end first, the row below would be left.
	for waiting, deadline := 0, time.Now().Add(5*time.Second); waiting < 2; time.Sleep(10 * time.Millisecond) {
		if len(deleted) > 0 || time.Now().After(deadline) {
			t.Error("the deletion did not wait for the sign-up")
			break
		}
		if err := holder.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND NOT granted AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err = holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-asked; err != nil {
		t.Fatal(err)
	}
	if err = <-deleted; err != nil {
		t.Fatal(err)
	}
	var left int
	if err = st.DB.QueryRow(ctx, `SELECT count(*) FROM pending_signups WHERE email=$1`, email).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d sign-ups for the deleted account's address are left (%v)", left, err)
	}
}

// waitsFor returns once another connection waits for a lock tx holds.
func waitsFor(t *testing.T, st *Store, tx pgx.Tx) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		waiting := false
		if err := st.DB.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND pg_blocking_pids(pid) @> ARRAY[$1::int])`,
			int(tx.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
	}
	t.Fatal("nothing waited for the open transaction")
}

// A job discovery is storing, and a match another account is saving on a
// pasted-in job, both outlive a deletion that starts before they are committed.
func TestDeleteAccountWaitsForRowsBeingSavedPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	for name, row := range map[string]struct {
		save func(tx pgx.Tx, ana, bea *person) pgx.Row
		left string
	}{
		"job": {func(tx pgx.Tx, ana, _ *person) pgx.Row {
			return tx.QueryRow(ctx, `INSERT INTO jobs(user_id,title,company,company_normalized,description,discovered_at) VALUES($1,'Engineer','Saved Meanwhile','saved meanwhile','Build.',now()) RETURNING id::text,id::text`, ana.id)
		}, `SELECT count(*) FROM jobs WHERE id=$1 AND user_id IS NULL`},
		"match": {func(tx pgx.Tx, ana, bea *person) pgx.Row {
			return tx.QueryRow(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80) RETURNING id::text,job_id::text`, bea.id, ana.rows["jobs"])
		}, `SELECT count(*) FROM job_matches WHERE id=$1`},
	} {
		run := name + "-" + time.Now().Format("20060102150405.000000")
		ana, bea := s.person(t, st, "saving-ana", run), s.person(t, st, "saving-bea", run)
		tx, err := st.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var id, job string
		if err := row.save(tx, ana, bea).Scan(&id, &job); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := st.DB.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, job); err != nil {
				t.Error(err)
			}
		})
		done := make(chan error, 1)
		go func() { done <- st.DeleteAccount(ctx, ana.id, ana.email) }()
		waitsFor(t, st, tx)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var left int
		if err := st.DB.QueryRow(ctx, row.left, id).Scan(&left); err != nil || left != 1 {
			t.Errorf("the %s saved while the account was deleted: %d left (%v), want 1", name, left, err)
		}
	}
}

// The employer of a pasted-in job goes with it, unless another job names it.
func TestDeleteAccountKeepsSharedEmployersPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	user := func(name string) models.User {
		u, err := st.CreateUser(ctx, "employers-"+name+"-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	paste := func(u models.User, company string) {
		if _, err := st.CreateDiscoveredJob(ctx, u.ID, "", "", "", "", u.ID+company, models.JobInput{Title: "Engineer", Company: company, Description: "Build."}); err != nil {
			t.Fatal(err)
		}
	}
	ana, bea := user("ana"), user("bea")
	paste(ana, "Only Ana "+run)
	paste(ana, "Both "+run)
	paste(bea, "Both "+run)
	employers := func() (names []string) {
		rows, err := st.DB.Query(ctx, `SELECT name FROM companies WHERE name LIKE '%'||$1 ORDER BY name`, run)
		if err == nil {
			names, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	if err := st.DeleteAccount(ctx, ana.ID, ana.Email); err != nil {
		t.Fatal(err)
	}
	if got := employers(); !slices.Equal(got, []string{"Both " + run}) {
		t.Errorf("employers after Ana's deletion: %q", got)
	}
	if err := st.DeleteAccount(ctx, bea.ID, bea.Email); err != nil {
		t.Fatal(err)
	}
	if got := employers(); len(got) != 0 {
		t.Errorf("employers after both deletions: %q", got)
	}
}

// The invite an account came in with stays with the admin who wrote it: still
// used, and without the note, which is about the person who left.
func TestDeleteAccountKeepsTheInviteUsedPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	admin, err := st.CreateUser(ctx, "inviter-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	const note = "Invented note: met at the example fair"
	code, invite, err := st.CreateInvite(ctx, admin.ID, note, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := st.CreateUserWithInvite(ctx, "invited-"+run+"@example.test", "not a real hash", code)
	if err != nil {
		t.Fatal(err)
	}
	invites := func() models.Invite {
		t.Helper()
		list, err := st.Invites(ctx, admin.ID)
		if err != nil || len(list) != 1 {
			t.Fatalf("the admin sees %d invites (%v), want the one created", len(list), err)
		}
		return list[0]
	}
	before := invites()

	used, raw := exportOf(t, st, guest.ID)
	if rows := used.Data["invite_used"]; len(rows) != 1 || rows[0]["id"] != invite.ID || strings.Contains(raw, "example fair") {
		t.Errorf("the guest's export has %v, want the invite without its note", rows)
	}
	created, _ := exportOf(t, st, admin.ID)
	if rows := created.Data["invites_created"]; len(rows) != 1 || rows[0]["note"] != note {
		t.Errorf("the admin's export has %v, want the invite with its note", rows)
	}

	if err := st.DeleteAccount(ctx, guest.ID, guest.Email); err != nil {
		t.Fatal(err)
	}
	after, want := invites(), before
	want.Note = ""
	if before.UsedAt == nil || before.Note != note || !reflect.DeepEqual(after, want) {
		t.Errorf("the admin's invite was %+v and is %+v, want it used as before and without its note", before, after)
	}
	if usable, err := st.InviteUsable(ctx, code); err != nil || usable {
		t.Errorf("the code can be used again: %v (%v)", usable, err)
	}
	if _, err := st.CreateUserWithInvite(ctx, "second-"+run+"@example.test", "not a real hash", code); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("signing up with the code again: %v, want it refused", err)
	}
}

// A recommended search is named after a title from the profile, and discovery
// puts the name of a source on every job it stores.
func TestDeleteAccountTakesItsNameOffTheCatalogPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	run := time.Now().Format("20060102150405.000000")
	ids := map[string]string{}
	t.Cleanup(func() {
		if _, err := st.DB.Exec(ctx, `DELETE FROM jobs WHERE id=ANY($1::uuid[])`, slices.Collect(maps.Values(ids))); err != nil {
			t.Error(err)
		}
	})
	find := func(u models.User, job, title string) models.DiscoverySource {
		t.Helper()
		source, err := st.EnsureRecommendedSource(ctx, u.ID, title)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := st.CreateDiscoveredJob(ctx, u.ID, source.ID, source.Provider, source.Name, "", "label-"+job+run, models.JobInput{Title: "Engineer", Company: "Label Test " + run, Description: "Build."})
		if err != nil {
			t.Fatal(err)
		}
		ids[job] = stored.ID
		return source
	}
	label := func(job string) (name string, owned bool) {
		t.Helper()
		if err := st.DB.QueryRow(ctx, `SELECT source_name,user_id IS NOT NULL FROM jobs WHERE id=$1`, ids[job]).Scan(&name, &owned); err != nil {
			t.Fatalf("job %s: %v", job, err)
		}
		return name, owned
	}
	ana, err := st.CreateUser(ctx, "label-ana-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	bea, err := st.CreateUser(ctx, "label-bea-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	marker := "Example Title " + run
	earlier := find(ana, "earlier", marker+" one")
	if err := st.DeleteDiscoverySource(ctx, ana.ID, earlier.ID); err != nil {
		t.Fatal(err)
	}
	find(ana, "current", marker+" two")
	find(bea, "other", "Another title")
	if name, _ := label("earlier"); name != "Profile search: "+marker+" one" {
		t.Fatalf("the job of a deleted source is labelled %q, so this would show nothing", name)
	}
	if err := st.DeleteAccount(ctx, ana.ID, ana.Email); err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"earlier", "current"} {
		if name, owned := label(job); name != "remotive" || owned {
			t.Errorf("the %s job is labelled %q, owned %v; want its provider and no owner", job, name, owned)
		}
	}
	if name, owned := label("other"); name != "Profile search: Another title" || !owned {
		t.Errorf("another account's job is now labelled %q, owned %v", name, owned)
	}
	if left := s.naming(t, st, marker); len(left) != 0 {
		t.Errorf("the title is still in %v", left)
	}
}

// Reports go with their account, so a job that closed on reports alone opens
// again once too few are left, whoever it belongs to.
func TestDeleteAccountReopensJobsClosedOnItsReportPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	users := map[string]models.User{}
	for _, name := range []string{"ana", "bob", "cleo"} {
		u, err := st.CreateUser(ctx, "reporting-"+name+"-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		users[name] = u
	}
	ana := users["ana"]
	// Each job is pasted in by owner, matched by all three and closed.
	jobs := map[string]string{}
	for name, c := range map[string]struct {
		owner     string
		reporters []string
		reason    string
	}{
		"shared":      {"bob", []string{"ana", "bob"}, ReasonReported},
		"handed over": {"ana", []string{"ana", "bob"}, ReasonReported},
		"three":       {"bob", []string{"ana", "bob", "cleo"}, ReasonReported},
		"checked":     {"bob", []string{"ana", "bob"}, "its link now returns 404 Not Found"},
		"not hers":    {"bob", []string{"bob"}, ReasonReported},
	} {
		job, err := st.CreateDiscoveredJob(ctx, users[c.owner].ID, "", "", "", "", "reporting-"+name+run, models.JobInput{Title: "Engineer", Company: "Reporting Test " + run, Description: "Build."})
		if err != nil {
			t.Fatal(err)
		}
		jobs[name] = job.ID
		for _, u := range users {
			if _, err := st.SaveJobMatch(ctx, u.ID, job.ID, models.Evaluation{Score: 80, RejectionReasons: []string{}}, ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, reporter := range c.reporters {
			if _, err := st.ReportJob(ctx, users[reporter].ID, job.ID); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.CloseJob(ctx, job.ID, c.reason); err != nil {
			t.Fatal(err)
		}
	}
	open := func(user string) (names []string) {
		t.Helper()
		found, _, err := st.Jobs(ctx, users[user].ID, JobQuery{OpenOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		for name, id := range jobs {
			if slices.ContainsFunc(found, func(x models.JobWithMatch) bool { return x.Job.ID == id }) {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		return names
	}
	if got := open("cleo"); len(got) != 0 {
		t.Fatalf("open before the deletion: %q", got)
	}
	if err := st.DeleteAccount(ctx, ana.ID, ana.Email); err != nil {
		t.Fatal(err)
	}
	if got := open("cleo"); !slices.Equal(got, []string{"handed over", "shared"}) {
		t.Errorf("open for someone who reported nothing: %q, want the two with one report left", got)
	}
	if got := open("bob"); len(got) != 0 {
		t.Errorf("open for the reporter who stays: %q, want none", got)
	}
	var reason string
	if err := st.DB.QueryRow(ctx, `SELECT closed_reason FROM jobs WHERE id=$1`, jobs["checked"]).Scan(&reason); err != nil || reason != "its link now returns 404 Not Found" {
		t.Errorf("the job its link check closed: %q (%v)", reason, err)
	}

	// Of three reporters two leave at once: the later sees that the earlier is gone.
	last, err := st.CreateUser(ctx, "reporting-last-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReportJob(ctx, last.ID, jobs["three"]); err != nil {
		t.Fatal(err)
	}
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM jobs WHERE id=$1 FOR UPDATE`, jobs["three"]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM job_reports WHERE job_id=$1 AND user_id=$2`, jobs["three"], users["cleo"].ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- st.DeleteAccount(ctx, last.ID, last.Email) }()
	waitsFor(t, st, tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := open("cleo"); !slices.Contains(got, "three") {
		t.Errorf("open once two of three reporters left at once: %q, want it among them", got)
	}
}

// Taking a report back waits for a reporter's deletion and counts without
// them, and a job is closed on the reports that are there by then.
func TestReportsAreCountedOnceADeletionEndedPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	users := make([]models.User, 3)
	for i := range users {
		u, err := st.CreateUser(ctx, fmt.Sprintf("counting-%d-%s@example.test", i, run), "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		users[i] = u
	}
	closed := func(id string) bool {
		t.Helper()
		var is bool
		if err := st.DB.QueryRow(ctx, `SELECT closed_at IS NOT NULL FROM jobs WHERE id=$1`, id).Scan(&is); err != nil {
			t.Fatal(err)
		}
		return is
	}
	// leaving deletes the first user's report as their deletion does, does act meanwhile, and lets the deletion end.
	leaving := func(id string, act func() error) {
		t.Helper()
		tx, err := st.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SELECT 1 FROM jobs WHERE id=$1 FOR UPDATE`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM job_reports WHERE job_id=$1 AND user_id=$2`, id, users[0].ID); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- act() }()
		waitsFor(t, st, tx)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, reporters := range []int{2, 3} {
		job, err := st.CreateDiscoveredJob(ctx, users[2].ID, "", "", "", "", fmt.Sprintf("counting-%d-%s", reporters, run), models.JobInput{Title: "Engineer", Company: "Counting Test " + run, Description: "Build."})
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range users[:reporters] {
			if _, err := st.ReportJob(ctx, u.ID, job.ID); err != nil {
				t.Fatal(err)
			}
		}
		if reporters == 2 {
			leaving(job.ID, func() error {
				is, err := st.CloseReported(ctx, job.ID)
				if is {
					t.Error("a job with one report left was reported closed")
				}
				return err
			})
			if closed(job.ID) {
				t.Error("a job was closed on the report of a deleted account")
			}
			continue
		}
		if is, err := st.CloseReported(ctx, job.ID); err != nil || !is || !closed(job.ID) {
			t.Fatalf("closing on three reports: %v, %v", is, err)
		}
		leaving(job.ID, func() error { return st.WithdrawReport(ctx, users[1].ID, job.ID, ReasonReported) })
		if closed(job.ID) {
			t.Error("a job with one of three reports left stayed closed")
		}
	}
	if is, err := st.CloseReported(ctx, "00000000-0000-0000-0000-000000000000"); err != nil || is {
		t.Errorf("a job deleted meanwhile: closed %v, %v", is, err)
	}
}

// Only the lost posting is a reason to look it up again.
func TestOnlyALostPostingIsLookedUpAgain(t *testing.T) {
	pg := func(code, constraint string) error {
		return fmt.Errorf("save: %w", &pgconn.PgError{Code: code, ConstraintName: constraint})
	}
	for _, c := range []struct {
		err          error
		gone, stored bool
	}{
		{pg("23503", "job_matches_job_id_fkey"), true, false},
		{pg("23503", "job_matches_user_id_fkey"), false, false},
		{pg("23503", "job_matches_filter_id_fkey"), false, false},
		{pg("23505", "jobs_fingerprint_unique"), false, true},
		{pg("23505", "jobs_slug_unique"), false, false},
		{pg("40P01", ""), false, false},
		{errors.New("closed pool"), false, false},
		{nil, false, false},
	} {
		if gone, stored := IsJobGone(c.err), IsJobStored(c.err); gone != c.gone || stored != c.stored {
			t.Errorf("%v: gone %v, stored %v; want %v, %v", c.err, gone, stored, c.gone, c.stored)
		}
	}
}

// Two accounts that use each other's pasted jobs can leave at the same moment:
// neither hands a job to the other for good, and nothing of either is left.
func TestTwoAccountsSharingJobsDeletedAtOncePostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	for round := range 3 {
		run := fmt.Sprint(round, "-", time.Now().Format("20060102150405.000000"))
		ana, bea := s.person(t, st, "at-once-ana", run), s.person(t, st, "at-once-bea", run)
		for _, table := range s.jobTables(t) {
			s.seed(t, st, bea, table, map[string]any{"job_id": ana.rows["jobs"], "question_normalized": "shared " + run})
			s.seed(t, st, ana, table, map[string]any{"job_id": bea.rows["jobs"], "question_normalized": "shared " + run})
		}
		done := make(chan error, 2)
		for _, p := range []*person{ana, bea} {
			go func() { done <- st.DeleteAccount(ctx, p.id, p.email) }()
		}
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range []*person{ana, bea} {
			if left := s.everything(t, st, p); len(left) != 0 {
				t.Errorf("round %d left %v", round, left)
			}
		}
		var jobs int
		if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE id=ANY($1::uuid[])`, []string{ana.rows["jobs"], bea.rows["jobs"]}).Scan(&jobs); err != nil || jobs != 0 {
			t.Errorf("round %d left %d of the pasted jobs (%v)", round, jobs, err)
		}
	}
}

// A deletion that lost to another writer is tried again: here it hands a job
// to an account whose own deletion commits first, which Postgres refuses.
func TestDeleteAccountTriesAgainAfterLosingPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	run := time.Now().Format("20060102150405.000000")
	ana, bea := s.person(t, st, "losing-ana", run), s.person(t, st, "losing-bea", run)
	s.seed(t, st, bea, "job_matches", map[string]any{"job_id": ana.rows["jobs"]})
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id=$1`, bea.id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- st.DeleteAccount(ctx, ana.id, ana.email) }()
	waitsFor(t, st, tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the deletion that lost: %v", err)
	}
	if left := s.everything(t, st, ana); len(left) != 0 {
		t.Errorf("the deletion left %v", left)
	}
}

func TestLostToAnotherWriter(t *testing.T) {
	for code, want := range map[string]bool{"40P01": true, "23503": true, "23505": false, "55P03": false, "57014": false} {
		if got := lostToAnotherWriter(fmt.Errorf("delete: %w", &pgconn.PgError{Code: code})); got != want {
			t.Errorf("an error %s is tried again: %v, want %v", code, got, want)
		}
	}
	if lostToAnotherWriter(nil) || lostToAnotherWriter(ErrAccountEmail) {
		t.Error("a deletion that succeeded or was refused is tried again")
	}
}

// Postgres ends one of two transactions that wait for each other, as a send
// that is finishing and a deletion can. Whichever it ends, the account goes.
func TestDeleteAccountSurvivesADeadlockPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	s := readSchema(t, st)
	run := time.Now().Format("20060102150405.000000")
	ana := s.person(t, st, "deadlock", run)
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE applications SET notes='x' WHERE id=$1`, ana.rows["applications"]); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- st.DeleteAccount(ctx, ana.id, ana.email) }()
	waitsFor(t, st, tx)
	// The deletion holds the account's row, which this insert checks.
	_, err = tx.Exec(ctx, `INSERT INTO application_events(user_id,application_id,event_type) VALUES($1,$2,'status_changed')`, ana.id, ana.rows["applications"])
	var pg *pgconn.PgError
	if err == nil {
		err = tx.Commit(ctx)
	} else if errors.As(err, &pg) && pg.Code == "40P01" {
		err = tx.Rollback(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the deletion after the deadlock: %v", err)
	}
	if left := s.everything(t, st, ana); len(left) != 0 {
		t.Errorf("the deletion left %v", left)
	}
}

// An answer a model gave is its account's: exported with it and deleted with
// it. One asked for by no account has no owner.
func TestCachedCompletionsBelongToTheirAccountPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	run := time.Now().Format("20060102150405.000000")
	ana, err := st.CreateUser(ctx, "completions-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	mine, nobodys := "mine-"+run, "nobodys-"+run
	for key, user := range map[string]string{mine: ana.ID, nobodys: ""} {
		if err := st.StoreCompletion(ctx, key, user, "cover_letter", "ollama", "example-model", "Text for "+key); err != nil {
			t.Fatal(err)
		}
	}
	found := func(key string) bool {
		_, ok, err := st.LookupCompletion(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !found(mine) || found(nobodys) {
		t.Fatalf("stored for the account: %v, for nobody: %v", found(mine), found(nobodys))
	}
	if got, _ := exportOf(t, st, ana.ID); len(got.Data["ai_answers"]) != 1 || got.Data["ai_answers"][0]["response"] != "Text for "+mine {
		t.Errorf("the export's model answers = %v", got.Data["ai_answers"])
	}
	if err := st.DeleteAccount(ctx, ana.ID, ana.Email); err != nil {
		t.Fatal(err)
	}
	if found(mine) {
		t.Error("the account's answer outlived it")
	}
	// A model that answers after the account is gone stores nothing.
	if err := st.StoreCompletion(ctx, "late-"+run, ana.ID, "cover_letter", "ollama", "example-model", "Late"); err == nil || found("late-"+run) {
		t.Error("an answer for the deleted account was stored")
	}
}

// Answers cached before they had an owner go when the table gets one, since
// nobody could tell whose they are. Running the file again keeps the new ones.
func TestCacheOwnerMigrationPostgres(t *testing.T) {
	st, ctx := accountStore(t), context.Background()
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	name := pgx.Identifier{fmt.Sprintf("cache_owner_%d", time.Now().UnixNano())}.Sanitize()
	exec(`CREATE SCHEMA ` + name)
	exec(`SET LOCAL search_path TO ` + name)
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	owner := ""
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(file) == "043_llm_cache_owner.sql" {
			owner = string(raw)
			break
		}
		exec(string(raw))
	}
	if owner == "" {
		t.Fatal("the migration was not found")
	}
	cached := func() (keys []string) {
		t.Helper()
		rows, err := tx.Query(ctx, `SELECT cache_key FROM llm_cache ORDER BY 1`)
		if err == nil {
			keys, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		if err != nil {
			t.Fatal(err)
		}
		return keys
	}
	var user string
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash) VALUES('cache-owner@example.test','not a real hash') RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO llm_cache(cache_key,task,response,hits) SELECT 'old-'||n,'cover_letter','An invented letter',1 FROM generate_series(1,500) n`)
	if got := cached(); len(got) != 500 {
		t.Fatalf("%d rows before the migration", len(got))
	}
	exec(owner)
	if got := cached(); len(got) != 0 {
		t.Errorf("%d answers without an owner are left", len(got))
	}
	// What the API before this migration runs, in case it is started again.
	exec(`SAVEPOINT older`)
	if _, err := tx.Exec(ctx, `INSERT INTO llm_cache(cache_key,task,provider,model,response,hits) VALUES('older','','','','An invented letter',1)`); err == nil {
		t.Error("an answer without an owner was stored")
	}
	exec(`ROLLBACK TO older`)
	exec(`INSERT INTO llm_cache(cache_key,user_id,response) VALUES('new',$1,'An invented letter')`, user)
	exec(owner)
	if got := cached(); !slices.Equal(got, []string{"new"}) {
		t.Errorf("after running it again the cache holds %q, want the account's answer", got)
	}
	exec(`DELETE FROM users WHERE id=$1`, user)
	if got := cached(); len(got) != 0 {
		t.Errorf("the deleted account's answers are left: %q", got)
	}
}
