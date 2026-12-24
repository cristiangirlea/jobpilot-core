package dbtest

import (
	"context"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

func TestAddressOfReplacesOnlyTheDatabase(t *testing.T) {
	t.Setenv("PGSSLMODE", "") // the default when an address names none
	const server = "://u:p@db.example.test:5433"
	for shared, tls := range map[string]bool{
		"postgres" + server + "/shared?sslmode=disable":                                         false,
		"postgresql" + server + "/?dbname=shared&sslmode=disable":                               false,
		"postgres" + server + "/other?database=shared&dbname=shared&sslmode=disable":            false,
		"postgres" + server + "?sslmode=disable":                                                false,
		"postgres" + server + "/shared":                                                         true,
		"postgres" + server + "/other?db%6Eame=shared&data%62ase=shared&sslmode=disable":        false,
		"postgres://u:p?a&b@db.example.test:5433/shared?sslmode=disable":                        false,
		"postgres://u:p@db.ex%61mple.test:5433/shared?sslmode=disable":                          false,
		"postgres" + server + "/shared?sslmode=disable&":                                        false,
		"postgres" + server + "/shared?":                                                        true,
		"postgres" + server + "/shared?sslmode=disable&ssl=true":                                true,
		"postgres" + server + "/shared?ssl=true&sslmode=disable":                                false,
		"postgres" + server + "/shared?sslmode=disable&pool_max_conns=3&options=-c%20jit%3Doff": false,
	} {
		before, err := pgxpool.ParseConfig(shared)
		if err != nil {
			t.Fatal(err)
		}
		address, err := addressOf(shared, "own")
		if err != nil {
			t.Errorf("%s: %v", shared, err)
			continue
		}
		after, err := pgxpool.ParseConfig(address)
		if err != nil {
			t.Fatal(err)
		}
		was, is := before.ConnConfig, after.ConnConfig
		if is.Database != "own" || is.Host != "db.example.test" || is.Port != 5433 || is.User != "u" || is.Password != was.Password ||
			!maps.Equal(is.RuntimeParams, was.RuntimeParams) || after.MaxConns != before.MaxConns {
			t.Errorf("%s became %s", shared, address)
		}
		if (was.TLSConfig != nil) != tls || (is.TLSConfig != nil) != tls || len(is.Fallbacks) != len(was.Fallbacks) {
			t.Errorf("%s: TLS %v became %v, want %v", shared, was.TLSConfig != nil, is.TLSConfig != nil, tls)
		}
	}
	for _, shared := range []string{"host=db.example.test dbname=shared", "https://db.example.test/shared",
		"postgres://u:secret@db.example.test:port/shared", "postgres://u:secret?@db.example.test/shared"} {
		if address, err := addressOf(shared, "own"); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %q, %v; want an error that repeats nothing of it", shared, address, err)
		}
	}
}

// value reads one text from the database at address.
func value(t *testing.T, address, sql string, args ...any) string {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), address)
	if err != nil {
		t.Fatal("the database's address cannot be read") // the error could quote it
	}
	defer pool.Close()
	var out string
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func exists(t *testing.T, shared, name string) bool {
	t.Helper()
	return value(t, shared, `SELECT count(*)::text FROM pg_database WHERE datname=$1`, name) == "1"
}

// However the shared address names its database, a copy is another one and the
// statements run on neither.
func TestCopyLeavesTheSharedDatabaseAlonePostgres(t *testing.T) {
	shared := New(t)
	if err := run(shared, "CREATE TABLE sentinel(kept text); INSERT INTO sentinel VALUES('yes')"); err != nil {
		t.Fatal(err)
	}
	own := value(t, shared, `SELECT current_database()::text`)
	if configured := os.Getenv("JOBPILOT_TEST_DATABASE_URL"); value(t, configured, `SELECT current_database()::text`) == own {
		t.Fatal("New's address leads to the configured database")
	}
	server, ok := strings.CutSuffix(shared, "dbname="+own)
	if !ok {
		t.Fatal("the address does not end in the database's name")
	}
	server += "pool_max_conns=2&"
	for by, named := range map[string]string{"dbname": server + "dbname=" + own, "database": server + "database=" + own} {
		t.Run("named by "+by, func(t *testing.T) {
			if got := value(t, named, `SELECT current_database()::text`); got != own {
				t.Fatalf("the address leads to %s, want %s", got, own)
			}
			m, name := &template{name: newName()}, newName()
			t.Cleanup(func() {
				if err := m.drop(named); err != nil || exists(t, shared, m.name) {
					t.Errorf("the template is still there (%v)", err)
				}
			})
			address, err := m.copy(named, name, func() ([]string, error) {
				return []string{"DROP TABLE IF EXISTS sentinel", "CREATE TABLE copied(name text); INSERT INTO copied VALUES('yes')"}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := run(shared, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
					t.Error(err)
				}
			})
			if got := value(t, address, `SELECT current_database()::text`); got != name {
				t.Errorf("the copy's address leads to %s, want %s", got, name)
			}
			if value(t, address, `SELECT name FROM copied`) != "yes" || value(t, shared, `SELECT kept FROM sentinel`) != "yes" {
				t.Error("the statements ran on the shared database")
			}
		})
	}
}

// The address as it is configured, which CI writes with the name in its path.
func TestCopyFromTheConfiguredAddressPostgres(t *testing.T) {
	configured := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if configured == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	m, name := &template{name: newName()}, newName()
	t.Cleanup(func() {
		if err := m.drop(configured); err != nil || exists(t, configured, m.name) {
			t.Errorf("the template is still there (%v)", err)
		}
	})
	address, err := m.copy(configured, name, func() ([]string, error) {
		// The first fails anywhere but in the template, before anything is written.
		return []string{"SELECT 1/(current_database()='" + m.name + "')::int", "CREATE TABLE copied(name text); INSERT INTO copied VALUES('yes')"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := run(configured, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	if got := value(t, address, `SELECT current_database()::text`); got != name {
		t.Fatalf("the copy's address leads to %s, want %s", got, name)
	}
	if value(t, address, `SELECT name FROM copied`) != "yes" {
		t.Error("the copy lacks what the statements made")
	}
}

// A template that could not be made is never copied, and one this process did
// not create is never dropped.
func TestBrokenTemplatePostgres(t *testing.T) {
	shared := New(t)
	works := func() ([]string, error) { return []string{"SELECT 1"}, nil }
	t.Run("a statement fails", func(t *testing.T) {
		m, calls := &template{name: newName()}, 0
		for range 2 {
			name := newName()
			_, err := m.copy(shared, name, func() ([]string, error) {
				calls++
				return []string{"CREATE TABLE half(id int)", "SELECT broken"}, nil
			})
			if err == nil || !strings.Contains(err.Error(), "SELECT broken") || exists(t, shared, name) {
				t.Errorf("a copy of a half-migrated database: %v", err)
			}
		}
		if calls != 1 {
			t.Errorf("migrated %d times", calls)
		}
		if err := m.drop(shared); err != nil || exists(t, shared, m.name) {
			t.Errorf("the half-migrated database is still there (%v)", err)
		}
	})
	t.Run("the name is taken", func(t *testing.T) {
		taken := newName()
		if err := run(shared, "CREATE DATABASE "+taken); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := run(shared, "DROP DATABASE "+taken); err != nil {
				t.Error(err)
			}
		})
		address, err := addressOf(shared, taken)
		if err != nil {
			t.Fatal(err)
		}
		if err := run(address, "CREATE TABLE sentinel(kept text); INSERT INTO sentinel VALUES('yes')"); err != nil {
			t.Fatal(err)
		}
		m := &template{name: taken}
		for range 2 {
			name := newName()
			if _, err := m.copy(shared, name, works); err == nil || exists(t, shared, name) {
				t.Errorf("a copy of a database that is not ours: %v", err)
			}
		}
		if err := m.drop(shared); err != nil || !exists(t, shared, taken) || value(t, address, `SELECT kept FROM sentinel`) != "yes" {
			t.Errorf("someone else's database is gone (%v)", err)
		}

		// A copy with the taken name fails, too, and leaves it alone.
		ours := &template{name: newName()}
		if _, err := ours.copy(shared, taken, works); err == nil {
			t.Error("a copy took a name that was taken")
		}
		if err := ours.drop(shared); err != nil || exists(t, shared, ours.name) || !exists(t, shared, taken) || value(t, address, `SELECT kept FROM sentinel`) != "yes" {
			t.Errorf("the template is still there, or someone else's database is gone (%v)", err)
		}
	})
	t.Run("the role may not create databases", func(t *testing.T) {
		m, name := &template{name: newName()}, newName()
		_, err := m.copy(shared+"&options=-c%20role%3Dpg_monitor", name, works)
		if err == nil || !strings.Contains(err.Error(), "permission denied") || m.created || exists(t, shared, name) {
			t.Errorf("a copy without the right to make one: %v", err)
		}
	})
}
