package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

func TestFilterGateRulesPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)
	u, err := st.CreateUser(ctx, "filter-gates-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID)
	var legacyID string
	if err := pool.QueryRow(ctx, `INSERT INTO filter_presets(user_id,name) VALUES($1,'Legacy') RETURNING id`, u.ID).Scan(&legacyID); err != nil {
		t.Fatal(err)
	}
	check := func(id string, eligibility, language bool) models.FilterPreset {
		t.Helper()
		presets, err := st.Filters(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range presets {
			if f.ID != id {
				continue
			}
			data, _ := json.Marshal(f)
			var fields map[string]any
			_ = json.Unmarshal(data, &fields)
			if fields["reject_eligibility_requirements"] != eligibility || fields["reject_unlisted_languages"] != language {
				t.Fatalf("unexpected rules: %s", data)
			}
			return f
		}
		t.Fatal("missing preset")
		return models.FilterPreset{}
	}
	check(legacyID, false, false)
	var f models.FilterPreset
	if err := json.Unmarshal([]byte(`{"name":"Gates","active":true,"currency":"EUR","included_titles":[],"excluded_title_words":[],"locations":[],"remote_types":[],"employment_types":[],"excluded_industries":[],"required_skills":[],"included_technologies":[],"excluded_technologies":[],"reject_eligibility_requirements":true,"reject_unlisted_languages":true}`), &f); err != nil {
		t.Fatal(err)
	}
	f, err = st.SaveFilter(ctx, u.ID, f)
	if err != nil {
		t.Fatal(err)
	}
	f = check(f.ID, true, true)
	active, err := st.ActiveFilter(ctx, u.ID)
	if err != nil || active == nil || !active.RejectEligibilityRequirements || !active.RejectUnlistedLanguages {
		t.Fatalf("active preset rules: %+v %v", active, err)
	}
	for _, changes := range []string{`{"reject_eligibility_requirements":false}`, `{"reject_unlisted_languages":false}`} {
		if err := json.Unmarshal([]byte(changes), &f); err != nil {
			t.Fatal(err)
		}
		if f, err = st.SaveFilter(ctx, u.ID, f); err != nil {
			t.Fatal(err)
		}
		check(f.ID, f.RejectEligibilityRequirements, f.RejectUnlistedLanguages)
	}
	check(f.ID, false, false)
	active, err = st.ActiveFilter(ctx, u.ID)
	if err != nil || active == nil || active.ID != f.ID {
		t.Fatalf("active preset: %+v %v", active, err)
	}
	for _, reason := range []string{
		`Active filter rejects eligibility requirements: "Our employer requires US citizenship."`,
		`Active filter rejects unlisted language German: "German is required in our domain."`,
		"Company matches current employer: Example",
	} {
		job, err := st.InsertJob(ctx, u.ID, models.JobInput{Title: "Engineer " + reason, Company: "Gate test " + u.ID}, models.Evaluation{Rejected: true, RejectionReasons: []string{reason}}, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, job.Job.ID)
	}
	dashboard, err := st.Dashboard(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dashboard["jobs_rejected_filters"] != 2 || dashboard["jobs_rejected_blacklist"] != 1 {
		t.Fatalf("quoted text must not misclassify filter rejections: %+v", dashboard)
	}
}

// Filter presets belong to one user. Another user can neither list, change
// nor activate them, and activating a preset deactivates only the owner's
// others. An agent's set_filters relies on this, since it saves by id. This
// runs on a migrated database named by JOBPILOT_TEST_DATABASE_URL, and is
// skipped without one; CI's integration job provides it.
func TestFilterPresetsAgainstPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)

	run := time.Now().Format("20060102150405.000000")
	ana, err := st.CreateUser(ctx, "filters-ana-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := st.CreateUser(ctx, "filters-bob-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	preset := func(name string, active bool) models.FilterPreset {
		return models.FilterPreset{Name: name, Active: active, IncludedTitles: []string{"Backend Engineer"}, ExcludedTitleWords: []string{}, Locations: []string{},
			RemoteTypes: []string{"remote"}, Currency: "EUR", EmploymentTypes: []string{}, ExcludedIndustries: []string{}, RequiredSkills: []string{},
			IncludedTechnologies: []string{"Go"}, ExcludedTechnologies: []string{"PHP"}, MaxAgeDays: 30}
	}
	active := func(u string) string {
		f, err := st.ActiveFilter(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		if f == nil {
			return ""
		}
		return f.ID
	}

	anaFirst, err := st.SaveFilter(ctx, ana.ID, preset("Ana first", true))
	if err != nil {
		t.Fatal(err)
	}
	bobOwn, err := st.SaveFilter(ctx, bob.ID, preset("Bob own", true))
	if err != nil {
		t.Fatal(err)
	}

	// Bob does not see Ana's preset.
	bobs, err := st.Filters(ctx, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobs) != 1 || bobs[0].ID != bobOwn.ID {
		t.Fatalf("Bob should see only his own preset, got %+v", bobs)
	}

	// Bob cannot change or activate Ana's preset by its id, and the failed
	// attempt does not deactivate Bob's own preset either.
	stolen := preset("Taken over", true)
	stolen.ID = anaFirst.ID
	stolen.ExcludedTechnologies = []string{"Go"}
	if _, err = st.SaveFilter(ctx, bob.ID, stolen); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("saving another user's preset must find nothing, got %v", err)
	}
	anas, err := st.Filters(ctx, ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(anas) != 1 || anas[0].Name != "Ana first" || len(anas[0].ExcludedTechnologies) != 1 || anas[0].ExcludedTechnologies[0] != "PHP" || !anas[0].Active {
		t.Fatalf("Ana's preset must be unchanged, got %+v", anas)
	}
	if active(bob.ID) != bobOwn.ID {
		t.Fatal("a refused save must not deactivate the caller's own preset")
	}

	// Activating a second preset leaves exactly one active, for Ana only.
	anaSecond, err := st.SaveFilter(ctx, ana.ID, preset("Ana second", false))
	if err != nil {
		t.Fatal(err)
	}
	if active(ana.ID) != anaFirst.ID {
		t.Fatal("saving an inactive preset must not change which one is active")
	}
	anaSecond.Active = true
	anaSecond.MaxAgeDays = 7
	if _, err = st.SaveFilter(ctx, ana.ID, anaSecond); err != nil {
		t.Fatal(err)
	}
	if active(ana.ID) != anaSecond.ID {
		t.Fatal("the updated preset should be the active one")
	}
	if anas, err = st.Filters(ctx, ana.ID); err != nil {
		t.Fatal(err)
	}
	activeCount := 0
	for _, f := range anas {
		if f.Active {
			activeCount++
		}
		if f.ID == anaSecond.ID && f.MaxAgeDays != 7 {
			t.Fatalf("the update must be stored, got %+v", f)
		}
	}
	if activeCount != 1 {
		t.Fatalf("exactly one preset may be active, got %d", activeCount)
	}
	if active(bob.ID) != bobOwn.ID {
		t.Fatal("activating Ana's preset must not touch Bob's")
	}
}

// Two saves that start from the same stored preset must not silently undo one
// another: the one that names an older version than the stored one changes
// nothing and gets ErrFilterChanged. A save without a version, as older
// clients send, still saves.
func TestFilterSavesCheckTheVersionPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)
	u, err := st.CreateUser(ctx, "filter-version-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID)
	preset := func(name string, active bool) models.FilterPreset {
		return models.FilterPreset{Name: name, Active: active, IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{"Lisbon"},
			RemoteTypes: []string{"remote"}, Currency: "EUR", EmploymentTypes: []string{}, ExcludedIndustries: []string{}, RequiredSkills: []string{},
			IncludedTechnologies: []string{}, ExcludedTechnologies: []string{"PHP"}, MaxAgeDays: 30}
	}
	stored := func(id string) models.FilterPreset {
		t.Helper()
		all, err := st.Filters(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range all {
			if f.ID == id {
				return f
			}
		}
		t.Fatalf("preset %s is missing", id)
		return models.FilterPreset{}
	}

	opened, err := st.SaveFilter(ctx, u.ID, preset("Main", true))
	if err != nil {
		t.Fatal(err)
	}
	if opened.Version != 1 || stored(opened.ID).Version != 1 {
		t.Fatalf("a new preset should start at version 1, got %d and %d", opened.Version, stored(opened.ID).Version)
	}

	// Two clients opened version 1. The first changes the exclusions.
	first := opened
	first.ExcludedTechnologies = []string{"PHP", "Perl"}
	saved, err := st.SaveFilter(ctx, u.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != 2 || stored(opened.ID).Version != 2 {
		t.Fatalf("a save should raise the version to 2, got %d and %d", saved.Version, stored(opened.ID).Version)
	}
	// The second still holds version 1 and changes the locations.
	second := opened
	second.Locations = []string{"Porto"}
	if _, err := st.SaveFilter(ctx, u.ID, second); !errors.Is(err, ErrFilterChanged) {
		t.Fatalf("a save from an older version should be refused, got %v", err)
	}
	if got := stored(opened.ID); len(got.ExcludedTechnologies) != 2 || got.Locations[0] != "Lisbon" || got.Version != 2 {
		t.Fatalf("a refused save must change nothing, got %+v", got)
	}
	// Read again, it saves.
	second = stored(opened.ID)
	second.Locations = []string{"Porto"}
	if saved, err = st.SaveFilter(ctx, u.ID, second); err != nil || saved.Version != 3 {
		t.Fatalf("a save from the current version: %+v %v", saved, err)
	}
	if got := stored(opened.ID); len(got.ExcludedTechnologies) != 2 || got.Locations[0] != "Porto" {
		t.Fatalf("both changes should be kept, got %+v", got)
	}

	// Activating another preset turns this one off and raises its version, so
	// a save still holding it as active cannot switch it back on unseen.
	stale := stored(opened.ID)
	other, err := st.SaveFilter(ctx, u.ID, preset("Other", true))
	if err != nil {
		t.Fatal(err)
	}
	if got := stored(opened.ID); got.Active || got.Version != stale.Version+1 {
		t.Fatalf("the preset turned off should be inactive at version %d, got %+v", stale.Version+1, got)
	}
	stale.MaxAgeDays = 7
	if _, err := st.SaveFilter(ctx, u.ID, stale); !errors.Is(err, ErrFilterChanged) {
		t.Fatalf("a save from before the switch should be refused, got %v", err)
	}
	if got := stored(other.ID); !got.Active || got.Version != 1 {
		t.Fatalf("the refused save must leave the other preset active and unchanged, got %+v", got)
	}

	// No version: saves as before.
	legacy := stored(opened.ID)
	legacy.Version = 0
	legacy.Name = "Renamed"
	if saved, err = st.SaveFilter(ctx, u.ID, legacy); err != nil || saved.Name != "Renamed" || saved.Version != stored(opened.ID).Version {
		t.Fatalf("a save without a version: %+v %v", saved, err)
	}

	// Another account's preset is not found either, whatever version is
	// named, so a refusal never tells that it exists.
	stranger, err := st.CreateUser(ctx, "filter-version-other-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, stranger.ID)
	theirs := stored(opened.ID)
	theirs.Version = 1
	if _, err := st.SaveFilter(ctx, stranger.ID, theirs); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("saving another account's preset should find nothing, got %v", err)
	}

	// A missing preset is still not found, whatever version is named.
	gone := preset("Gone", false)
	gone.ID, gone.Version = "00000000-0000-0000-0000-000000000000", 1
	if _, err := st.SaveFilter(ctx, u.ID, gone); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("saving a missing preset should find nothing, got %v", err)
	}
}

// Two saves from the same version at the same moment: exactly one is stored.
func TestFilterSavesAtOnceKeepOnePostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)
	u, err := st.CreateUser(ctx, "filter-race-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID)
	base := models.FilterPreset{Name: "Race", Active: true, IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{},
		RemoteTypes: []string{}, Currency: "EUR", EmploymentTypes: []string{}, ExcludedIndustries: []string{}, RequiredSkills: []string{},
		IncludedTechnologies: []string{}, ExcludedTechnologies: []string{}}
	opened, err := st.SaveFilter(ctx, u.ID, base)
	if err != nil {
		t.Fatal(err)
	}
	// A second preset each save switches on, so both also turn the other off.
	spare, err := st.SaveFilter(ctx, u.ID, models.FilterPreset{Name: "Spare", IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{},
		RemoteTypes: []string{}, Currency: "EUR", EmploymentTypes: []string{}, ExcludedIndustries: []string{}, RequiredSkills: []string{},
		IncludedTechnologies: []string{}, ExcludedTechnologies: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 20; round++ {
		all, err := st.Filters(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		var a, b models.FilterPreset
		for _, f := range all {
			switch f.ID {
			case opened.ID:
				a = f
			case spare.ID:
				b = f
			}
		}
		a.Active, b.Active = true, true
		a.MaxAgeDays, b.MaxAgeDays = round+1, round+1
		errs := make(chan error, 2)
		for _, f := range []models.FilterPreset{a, b} {
			go func(f models.FilterPreset) {
				_, err := st.SaveFilter(ctx, u.ID, f)
				errs <- err
			}(f)
		}
		for i := 0; i < 2; i++ {
			if err := <-errs; err != nil && !errors.Is(err, ErrFilterChanged) {
				t.Fatalf("round %d: a save failed with %v", round, err)
			}
		}
		active := 0
		after, err := st.Filters(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range after {
			if f.Active {
				active++
			}
		}
		if active != 1 {
			t.Fatalf("round %d: %d presets are active, want 1: %+v", round, active, after)
		}
	}

	// The same preset saved twice from one version: one wins, one is refused.
	current, err := st.Filters(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var same models.FilterPreset
	for _, f := range current {
		if f.ID == opened.ID {
			same = f
		}
	}
	errs := make(chan error, 2)
	for _, loc := range []string{"Lisbon", "Porto"} {
		f := same
		f.Locations = []string{loc}
		go func() {
			_, err := st.SaveFilter(ctx, u.ID, f)
			errs <- err
		}()
	}
	saved, refused := 0, 0
	for i := 0; i < 2; i++ {
		switch err := <-errs; {
		case err == nil:
			saved++
		case errors.Is(err, ErrFilterChanged):
			refused++
		default:
			t.Fatal(err)
		}
	}
	if saved != 1 || refused != 1 {
		t.Fatalf("two saves from one version: %d saved, %d refused; want one of each", saved, refused)
	}
}

// Saves that create presets while others are saved, including the first
// presets of an account, queue on the account's lock: no deadlock, and one
// active preset at the end of each round.
func TestFilterCreatesAtOnceKeepOneActivePostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)
	u, err := st.CreateUser(ctx, "filter-creates-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID)
	preset := func(name string) models.FilterPreset {
		return models.FilterPreset{Name: name, Active: true, IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{},
			RemoteTypes: []string{}, Currency: "EUR", EmploymentTypes: []string{}, ExcludedIndustries: []string{}, RequiredSkills: []string{},
			IncludedTechnologies: []string{}, ExcludedTechnologies: []string{}}
	}
	activeCount := func(round int) {
		t.Helper()
		all, err := st.Filters(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, f := range all {
			if f.Active {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("round %d: %d presets are active, want 1: %+v", round, n, all)
		}
	}
	run := func(round int, saves []models.FilterPreset) {
		t.Helper()
		errs := make(chan error, len(saves))
		for _, f := range saves {
			go func(f models.FilterPreset) {
				_, err := st.SaveFilter(ctx, u.ID, f)
				errs <- err
			}(f)
		}
		for range saves {
			if err := <-errs; err != nil && !errors.Is(err, ErrFilterChanged) {
				t.Fatalf("round %d: a save failed with %v", round, err)
			}
		}
		activeCount(round)
	}
	// The account has no presets yet: two active ones created at once.
	run(0, []models.FilterPreset{preset("First"), preset("Second")})
	// Then each round creates an active preset while two stored ones are
	// switched on from their current versions.
	for round := 1; round <= 10; round++ {
		all, err := st.Filters(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		a, b := all[0], all[1]
		a.Active, b.Active = true, true
		run(round, []models.FilterPreset{preset(fmt.Sprintf("Round %d", round)), a, b})
	}
}

// The database keeps one active preset per account, whoever writes the row,
// and migration 036 turns off any extra one an account was left with, keeping
// its newest.
func TestOneActiveFilterPresetPerAccountPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)
	user := func(name string) string {
		t.Helper()
		u, err := st.CreateUser(ctx, name+"-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, u.ID) })
		return u.ID
	}

	u := user("one-active")
	if _, err := pool.Exec(ctx, `INSERT INTO filter_presets(user_id,name,active) VALUES($1,'First',true)`, u); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO filter_presets(user_id,name,active) VALUES($1,'Second',true)`, u)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("a second active preset should be refused by the database, got %v", err)
	}
	// Turning the active preset off leaves the account with none; turning it
	// on again is allowed.
	all, err := st.Filters(ctx, u)
	if err != nil || len(all) != 1 {
		t.Fatalf("presets: %v %v", all, err)
	}
	first := all[0]
	first.Active = false
	if first, err = st.SaveFilter(ctx, u, first); err != nil {
		t.Fatal(err)
	}
	if active, err := st.ActiveFilter(ctx, u); err != nil || active != nil {
		t.Fatalf("after turning the only preset off: %v %v", active, err)
	}
	first.Active = true
	if _, err = st.SaveFilter(ctx, u, first); err != nil {
		t.Fatal(err)
	}
	if active, err := st.ActiveFilter(ctx, u); err != nil || active == nil || active.ID != first.ID {
		t.Fatalf("after turning it on again: %v %v", active, err)
	}

	// The migration, run on an account left with four active presets before
	// the index existed, the newest two created at the same moment. Rolled
	// back, so the index stays.
	migration, err := os.ReadFile("../../../../migrations/036_one_active_filter_preset.sql")
	if err != nil {
		t.Fatal(err)
	}
	left, other := user("left-active"), user("other-active")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `DROP INDEX filter_presets_one_active`); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"Oldest", "Older"} {
		if _, err = tx.Exec(ctx, `INSERT INTO filter_presets(user_id,name,active,created_at) VALUES($1,$2,true,now()-make_interval(hours=>$3))`, left, name, 3-i); err != nil {
			t.Fatal(err)
		}
	}
	tie := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	for _, name := range []string{"Tie A", "Tie B"} {
		if _, err = tx.Exec(ctx, `INSERT INTO filter_presets(user_id,name,active,created_at) VALUES($1,$2,true,$3)`, left, name, tie); err != nil {
			t.Fatal(err)
		}
	}
	kept, dropped := "", ""
	if err = tx.QueryRow(ctx, `SELECT min(name) FILTER (WHERE rank=1), min(name) FILTER (WHERE rank=2) FROM (SELECT name, row_number() OVER (ORDER BY id) AS rank FROM filter_presets WHERE user_id=$1 AND name LIKE 'Tie %') t`, left).Scan(&kept, &dropped); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO filter_presets(user_id,name,active) VALUES($1,'Only',true)`, other); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rows, err := tx.Query(ctx, `SELECT name, active::text || '/' || version::text FROM filter_presets WHERE user_id IN ($1,$2)`, left, other)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, state string
		if err = rows.Scan(&name, &state); err != nil {
			t.Fatal(err)
		}
		got[name] = state
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Oldest": "false/2", "Older": "false/2", kept: "true/1", dropped: "false/2", "Only": "true/1"}
	for name, state := range want {
		if got[name] != state {
			t.Fatalf("after the migration: %v, want %v", got, want)
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO filter_presets(user_id,name,active) VALUES($1,'Again',true)`, left); err == nil {
		t.Fatal("the migration should leave the index in place")
	}
}
