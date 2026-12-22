package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"jobpilot/core/api/internal/models"
)

// Two edits that start from the same settings must not silently undo each
// other, also when the account has none stored yet.
func TestDiscoverySettingsCheckTheVersionPostgres(t *testing.T) {
	st, ctx, user := discoveryVersionStore(t)
	u := user("settings")
	read := func() models.DiscoverySettings {
		t.Helper()
		x, err := st.DiscoverySettings(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	opened := read()
	if opened.Version != 1 {
		t.Fatalf("settings nobody saved should read as version 1: %+v", opened)
	}
	unknown := opened
	unknown.Version, unknown.MinScore = 7, 10
	if _, err := st.SaveDiscoverySettings(ctx, u, unknown); !errors.Is(err, ErrDiscoverySettingsChanged) || read() != opened {
		t.Fatalf("a first save naming another version should be refused, got %v and %+v", err, read())
	}
	first, second := opened, opened
	first.MinScore, second.MaxJobsPerRun = 90, 7
	saved, err := st.SaveDiscoverySettings(ctx, u, first)
	if err != nil || saved.Version != 2 || read().Version != 2 {
		t.Fatalf("the first save: %+v %v", saved, err)
	}
	if _, err := st.SaveDiscoverySettings(ctx, u, second); !errors.Is(err, ErrDiscoverySettingsChanged) {
		t.Fatalf("a first save from settings saved since should be refused, got %v", err)
	}
	if got := read(); got.MinScore != 90 || got.MaxJobsPerRun != 100 || got.Version != 2 {
		t.Fatalf("a refused save must change nothing: %+v", got)
	}
	second = read()
	second.MaxJobsPerRun, second.Enabled = 7, true
	if saved, err = st.SaveDiscoverySettings(ctx, u, second); err != nil || saved.Version != 3 {
		t.Fatalf("a save from the current version: %+v %v", saved, err)
	}

	// The schedule and the quiet days are written by others and are no edit.
	if err := st.TouchDiscoverySchedule(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveAccountSettings(ctx, u, 5); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.MinScore != 90 || got.MaxJobsPerRun != 7 || got.Version != 3 || got.LastRunAt == nil {
		t.Fatalf("both edits should be kept at version 3: %+v", got)
	}
	unversioned := read()
	unversioned.Version, unversioned.MinScore = 0, 50
	if saved, err = st.SaveDiscoverySettings(ctx, u, unversioned); err != nil || saved.MinScore != 50 || saved.Version != 4 {
		t.Fatalf("a save without a version: %+v %v", saved, err)
	}

	// Quiet days saved first store a row, which is not an edit of these either.
	u = user("quiet")
	opened = read()
	if _, err := st.SaveAccountSettings(ctx, u, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveDiscoverySettings(ctx, u, opened); err != nil {
		t.Fatalf("a save after only the quiet days changed: %v", err)
	}
}

func TestDiscoverySourcesCheckTheVersionPostgres(t *testing.T) {
	st, ctx, user := discoveryVersionStore(t)
	u, stranger := user("source"), user("source-other")
	add := func(x models.DiscoverySource) models.DiscoverySource {
		t.Helper()
		x, err := st.AddDiscoverySource(ctx, u, x)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	read := func(id string) models.DiscoverySource {
		t.Helper()
		all, err := st.DiscoverySources(ctx, u, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			if x.ID == id {
				return x
			}
		}
		t.Fatalf("source %s is missing", id)
		return models.DiscoverySource{}
	}
	board := models.DiscoverySource{Provider: "greenhouse", Name: "Example", Identifier: "example", SearchQuery: "Go", Active: true, Version: 9}
	opened := add(board)
	if opened.Version != 1 || read(opened.ID).Version != 1 {
		t.Fatalf("a new source starts at version 1 whatever it names: %+v", opened)
	}
	first, second := opened, opened
	first.Active, second.Name = false, "Renamed"
	saved, err := st.UpdateDiscoverySource(ctx, u, opened.ID, first)
	if err != nil || saved.Version != 2 {
		t.Fatalf("the first edit: %+v %v", saved, err)
	}
	if _, err := st.UpdateDiscoverySource(ctx, u, opened.ID, second); !errors.Is(err, ErrDiscoverySourceChanged) {
		t.Fatalf("an edit from an older version should be refused, got %v", err)
	}
	if got := read(opened.ID); got.Active || got.Name != "Example" || got.Version != 2 {
		t.Fatalf("a refused edit must change nothing: %+v", got)
	}
	second = read(opened.ID)
	second.Name = "Renamed"
	if saved, err = st.UpdateDiscoverySource(ctx, u, opened.ID, second); err != nil || saved.Active || saved.Name != "Renamed" || saved.Version != 3 {
		t.Fatalf("an edit from the current version keeps both changes: %+v %v", saved, err)
	}

	// Adding a stored source again edits it only when that changes it.
	board.Name, board.Active = "Renamed", false
	if got := add(board); got.ID != opened.ID || got.Version != 3 {
		t.Fatalf("adding it as it stands is no edit: %+v", got)
	}
	board.Active = true
	if got := add(board); got.Version != 4 {
		t.Fatalf("adding it switched on is an edit: %+v", got)
	}
	if _, err := st.UpdateDiscoverySource(ctx, u, opened.ID, saved); !errors.Is(err, ErrDiscoverySourceChanged) {
		t.Fatalf("an edit from before it was added again should be refused, got %v", err)
	}
	recommend := func() models.DiscoverySource {
		t.Helper()
		x, err := st.EnsureRecommendedSource(ctx, u, "backend engineer")
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	recommended := recommend()
	if again := recommend(); again.ID != recommended.ID || again.Version != 1 {
		t.Fatalf("a recommended search used again as it stands is no edit: %+v", again)
	}
	recommended.Active = false
	if _, err := st.UpdateDiscoverySource(ctx, u, recommended.ID, recommended); err != nil {
		t.Fatal(err)
	}
	if again := recommend(); !again.Active || again.Version != 3 {
		t.Fatalf("a recommended search switched on again is an edit: %+v", again)
	}

	unversioned := read(opened.ID)
	unversioned.Version, unversioned.Name = 0, "Example"
	if saved, err = st.UpdateDiscoverySource(ctx, u, opened.ID, unversioned); err != nil || saved.Name != "Example" || saved.Version != 5 {
		t.Fatalf("an edit without a version: %+v %v", saved, err)
	}

	// Another account's source, and one removed since, are not found whatever
	// version is named, so a refusal never tells that it exists.
	for _, version := range []int64{0, 1, saved.Version} {
		probe := saved
		probe.Version = version
		if _, err := st.UpdateDiscoverySource(ctx, stranger, opened.ID, probe); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("another account's source at version %d: %v", version, err)
		}
	}
	other := add(models.DiscoverySource{Provider: "greenhouse", Name: "Other", Identifier: "other", SearchQuery: "Go", Active: true})
	other.Identifier = "example"
	if _, err := st.UpdateDiscoverySource(ctx, u, other.ID, other); !errors.Is(err, ErrDuplicateDiscoverySource) {
		t.Fatalf("an edit into another source's rule: %v", err)
	}
	if err := st.DeleteDiscoverySource(ctx, u, opened.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateDiscoverySource(ctx, u, opened.ID, saved); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("a source removed since: %v", err)
	}
}

// Of several edits made at once from one version, one is saved.
func TestConcurrentDiscoveryEditsSaveOnePostgres(t *testing.T) {
	st, ctx, user := discoveryVersionStore(t)
	const edits = 8
	race := func(t *testing.T, refused error, edit func(n int) error) {
		t.Helper()
		start, errs := make(chan struct{}), make(chan error, edits)
		for n := range edits {
			go func() { <-start; errs <- edit(n) }()
		}
		close(start)
		saved := 0
		for range edits {
			switch err := <-errs; {
			case err == nil:
				saved++
			case !errors.Is(err, refused):
				t.Errorf("unexpected error: %v", err)
			}
		}
		if saved != 1 {
			t.Errorf("%d of %d edits from one version were saved", saved, edits)
		}
	}
	var fresh []string
	for i := range 10 {
		fresh = append(fresh, user(fmt.Sprintf("first-%d", i)))
	}
	t.Run("a first save without a version", func(t *testing.T) {
		for _, u := range fresh {
			start, versioned, plain := make(chan struct{}), make(chan error), make(chan error)
			save := func(done chan error, version int64, score int) {
				x := models.DiscoverySettings{IntervalMinutes: 360, MaxJobsPerRun: 100, MinScore: score, Version: version}
				<-start
				_, err := st.SaveDiscoverySettings(ctx, u, x)
				done <- err
			}
			go save(versioned, 1, 90)
			go save(plain, 0, 60)
			close(start)
			first, second := <-versioned, <-plain
			want := int64(3)
			if errors.Is(first, ErrDiscoverySettingsChanged) {
				want = 2
			} else if first != nil {
				t.Fatal(first)
			}
			// An older client's save always goes through, and is never undone by the other.
			if got, err := st.DiscoverySettings(ctx, u); second != nil || err != nil || got.MinScore != 60 || got.Version != want {
				t.Fatalf("got %+v, want version %d: %v %v", got, want, second, err)
			}
		}
	})
	u := user("race")
	for _, name := range []string{"nothing stored", "stored"} {
		opened, err := st.DiscoverySettings(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		t.Run("settings, "+name, func(t *testing.T) {
			race(t, ErrDiscoverySettingsChanged, func(n int) error {
				x := opened
				x.MinScore = n
				_, err := st.SaveDiscoverySettings(ctx, u, x)
				return err
			})
		})
	}
	source, err := st.AddDiscoverySource(ctx, u, models.DiscoverySource{Provider: "lever", Name: "Example", Identifier: "example", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("source", func(t *testing.T) {
		race(t, ErrDiscoverySourceChanged, func(n int) error {
			x := source
			x.Name = string(rune('A' + n))
			_, err := st.UpdateDiscoverySource(ctx, u, source.ID, x)
			return err
		})
	})
}

// An edit keeps the last crawl's error unless it changes what is crawled.
func TestDiscoverySourceEditKeepsItsCrawlErrorPostgres(t *testing.T) {
	st, ctx, user := discoveryVersionStore(t)
	u := user("crawl-error")
	const failure = "board not found"
	for name, tc := range map[string]struct {
		edit func(*models.DiscoverySource)
		kept bool
	}{
		"saved as it is":   {func(*models.DiscoverySource) {}, true},
		"renamed":          {func(x *models.DiscoverySource) { x.Name = "Renamed" }, true},
		"paused":           {func(x *models.DiscoverySource) { x.Active = false }, true},
		"another provider": {func(x *models.DiscoverySource) { x.Provider = "lever" }, false},
		"another board":    {func(x *models.DiscoverySource) { x.Identifier = "example-two" }, false},
		"other titles":     {func(x *models.DiscoverySource) { x.SearchQuery = "Rust" }, false},
		"no titles":        {func(x *models.DiscoverySource) { x.SearchQuery = "" }, false},
		"other exclusions": {func(x *models.DiscoverySource) { x.ExcludedSearchQuery = "Sales" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			x, err := st.AddDiscoverySource(ctx, u, models.DiscoverySource{Provider: "greenhouse", Name: "Example", Identifier: "example", SearchQuery: "Go", Active: true})
			if err != nil {
				t.Fatal(err)
			}
			defer st.DeleteDiscoverySource(ctx, u, x.ID)
			if err := st.UpdateDiscoverySourceResult(ctx, u, x.ID, failure); err != nil {
				t.Fatal(err)
			}
			// A crawl between opening and saving is no edit.
			tc.edit(&x)
			saved, err := st.UpdateDiscoverySource(ctx, u, x.ID, x)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]string{true: failure}[tc.kept]; saved.LastError != want || saved.LastCrawledAt == nil {
				t.Fatalf("got %+v, want the error %q", saved, want)
			}
		})
	}
	// Adding a stored source again, as it is or under another name, crawls nothing new.
	x := models.DiscoverySource{Provider: "remotive", Name: "Example", SearchQuery: "backend engineer", Active: true}
	added, err := st.AddDiscoverySource(ctx, u, x)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateDiscoverySourceResult(ctx, u, added.ID, failure); err != nil {
		t.Fatal(err)
	}
	if again, err := st.AddDiscoverySource(ctx, u, x); err != nil || again.ID != added.ID || again.LastError != failure || again.Version != 1 {
		t.Fatalf("added again as it is: %+v %v", again, err)
	}
	x.Name = "Renamed"
	if again, err := st.AddDiscoverySource(ctx, u, x); err != nil || again.Name != "Renamed" || again.LastError != failure || again.Version != 2 {
		t.Fatalf("added again: %+v %v", again, err)
	}
	if again, err := st.EnsureRecommendedSource(ctx, u, x.SearchQuery); err != nil || again.ID != added.ID || again.Name == "Renamed" || again.LastError != failure || again.Version != 3 {
		t.Fatalf("used by the recommended search: %+v %v", again, err)
	}
}

func discoveryVersionStore(t *testing.T) (*Store, context.Context, func(string) string) {
	t.Helper()
	st, ctx := emailTokenStore(t), context.Background()
	return st, ctx, func(name string) string {
		t.Helper()
		u, err := st.CreateUser(ctx, "discovery-"+name+"-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
		return u.ID
	}
}
