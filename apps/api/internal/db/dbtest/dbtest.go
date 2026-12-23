// Package dbtest gives a test a database of its own.
package dbtest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// template is a migrated database that is copied for each test: migrating takes
// seconds, a copy a moment.
type template struct {
	name    string
	once    sync.Once
	created bool
	err     error // why it cannot be copied
}

var migrated = template{name: newName()}

func newName() string { return "test_" + strings.ToLower(rand.Text()) }

// Main runs a package's tests that use New. Call it from TestMain.
func Main(m *testing.M) int {
	code := m.Run()
	if err := migrated.drop(os.Getenv("JOBPILOT_TEST_DATABASE_URL")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}

// New returns the address of a new, migrated database, dropped when the test
// ends. A test needs one when it says what is stored for an account: in the
// shared one, other packages' tests score the open catalog for every account.
// It skips without JOBPILOT_TEST_DATABASE_URL, a postgres:// address whose role
// must be allowed to create databases.
func New(t *testing.T) string {
	t.Helper()
	shared := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if shared == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	name := newName()
	address, err := migrated.copy(shared, name, migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := run(shared, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	return address
}

// copy creates the database name from the template and returns its address. The
// first call creates the template with the statements of texts.
func (m *template) copy(shared, name string, texts func() ([]string, error)) (string, error) {
	address, err := addressOf(shared, name)
	if err != nil {
		return "", err
	}
	m.once.Do(func() { m.err = m.create(shared, texts) })
	if m.err != nil {
		return "", fmt.Errorf("the migrated database: %w", m.err)
	}
	return address, run(shared, "CREATE DATABASE "+name+" TEMPLATE "+m.name)
}

func (m *template) create(shared string, texts func() ([]string, error)) error {
	address, err := addressOf(shared, m.name)
	if err != nil {
		return err
	}
	statements, err := texts()
	if err != nil {
		return err
	}
	if err := run(shared, "CREATE DATABASE "+m.name); err != nil {
		return err
	}
	m.created = true
	return run(address, statements...)
}

// drop removes the template if this process created it.
func (m *template) drop(shared string) error {
	if !m.created {
		return nil
	}
	return run(shared, "DROP DATABASE "+m.name+" WITH (FORCE)")
}

// addressOf is the shared database's address with another database's name.
func addressOf(shared, name string) (string, error) {
	if !strings.HasPrefix(shared, "postgres://") && !strings.HasPrefix(shared, "postgresql://") {
		return "", errors.New("JOBPILOT_TEST_DATABASE_URL is not a postgres:// address")
	}
	// The last name given wins, and everything else stays as it was written.
	address := shared
	switch {
	case !strings.Contains(shared, "?"):
		address += "?"
	case !strings.HasSuffix(shared, "?") && !strings.HasSuffix(shared, "&"):
		address += "&"
	}
	address += "dbname=" + name
	config, err := pgxpool.ParseConfig(address)
	if err != nil {
		return "", errors.New("JOBPILOT_TEST_DATABASE_URL cannot be read")
	}
	if config.ConnConfig.Database != name {
		return "", errors.New("JOBPILOT_TEST_DATABASE_URL names its database in a way that cannot be replaced")
	}
	return address, nil
}

// run sends each text as it is, so one can hold many statements.
func run(address string, texts ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The pool's parser, since the address may carry options for a pool.
	config, err := pgxpool.ParseConfig(address)
	if err != nil {
		return errors.New("the test database's address cannot be read")
	}
	conn, err := pgx.ConnectConfig(ctx, config.ConnConfig)
	if err != nil {
		return fmt.Errorf("connect to the test database: %w", err)
	}
	defer conn.Close(ctx)
	for _, text := range texts {
		if _, err := conn.PgConn().Exec(ctx, text).ReadAll(); err != nil {
			return fmt.Errorf("%.60q: %w", text, err)
		}
	}
	return nil
}

// migrations reads the files of the first migrations directory above the test.
func migrations() ([]string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for {
		files, _ := filepath.Glob(filepath.Join(dir, "migrations", "[0-9][0-9][0-9]_*.sql"))
		if len(files) > 0 {
			texts := make([]string, len(files)) // Glob sorts them
			for i, file := range files {
				text, err := os.ReadFile(file)
				if err != nil {
					return nil, err
				}
				texts[i] = string(text)
			}
			return texts, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return nil, errors.New("no migrations directory above the test")
		}
		dir = up
	}
}
