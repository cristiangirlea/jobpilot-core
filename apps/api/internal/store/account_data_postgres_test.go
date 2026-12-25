package store

import (
	"context"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/db/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

// sharedTables hold no account's data. A table that is neither here nor
// reachable from users fails the account tests until someone decides.
var sharedTables = map[string]string{
	"companies":         "employers' names, shared by the jobs that name them",
	"schema_migrations": "which migrations ran",
}

type schemaColumn struct {
	name, kind string
	// refs is the table the column's foreign key names, if any.
	refs string
}

// schema is every table as the database describes it, so a table or a column
// added later takes part in the account tests without anyone listing it.
type schema map[string][]schemaColumn

func accountStore(t *testing.T) *Store {
	t.Helper()
	pool, err := database.Open(context.Background(), dbtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(pool)
}

func readSchema(t *testing.T, st *Store) schema {
	t.Helper()
	rows, err := st.DB.Query(context.Background(), `SELECT c.relname, a.attname, format_type(a.atttypid, NULL), COALESCE(f.confrelid::regclass::text, '')
		FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped AND a.attgenerated=''
		LEFT JOIN pg_constraint f ON f.contype='f' AND f.conrelid=c.oid AND f.conkey=ARRAY[a.attnum]
		WHERE c.relkind='r' AND c.relnamespace='public'::regnamespace ORDER BY c.relname, a.attnum`)
	if err != nil {
		t.Fatal(err)
	}
	tables := schema{}
	var table string
	var column schemaColumn
	if _, err := pgx.ForEachRow(rows, []any{&table, &column.name, &column.kind, &column.refs}, func() error {
		tables[table] = append(tables[table], column)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(tables) < 30 {
		t.Fatalf("only %d tables found, so this would check next to nothing", len(tables))
	}
	return tables
}

// accountTables are the tables that hold a user's data: those with a foreign
// key to users, directly or through another table of the user's, and those
// that keep an email address.
func (s schema) accountTables(t *testing.T) []string {
	t.Helper()
	found := map[string]bool{"users": true}
	for grew := true; grew; {
		grew = false
		for table, columns := range s {
			if !found[table] && slices.ContainsFunc(columns, func(c schemaColumn) bool { return found[c.refs] || strings.Contains(c.name, "email") }) {
				found[table], grew = true, true
			}
		}
	}
	for table := range s {
		if !found[table] && sharedTables[table] == "" {
			t.Errorf("table %s names no user: say in sharedTables what it holds, or give it an owner", table)
		}
		if found[table] && sharedTables[table] != "" {
			t.Errorf("table %s is listed as shared but holds a user's data", table)
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// person is one account with a row in every table. Every text it holds
// carries marker, followed by the table and column it was put in.
type person struct {
	id, email, marker string
	// rows is the id of the row seeded in each table.
	rows map[string]string
}

func (p *person) text(table, column string) string { return p.marker + ":" + table + "." + column }

// fixedValues are the columns that take only certain values, and those whose
// value the tests rely on. nil leaves a column empty.
var fixedValues = map[string]any{
	"answer_bank.scope":                   "job",
	"applications.status":                 "applied",
	"application_outbox.status":           "needs_review",
	"cv_documents.parent_id":              nil,
	"discovery_runs.status":               "completed",
	"discovery_settings.enabled":          false,
	"discovery_settings.interval_minutes": 360,
	"discovery_sources.provider":          "greenhouse",
	"email_tokens.purpose":                "verify",
	"extraction_failures.reason":          "timeout",
	"filter_presets.history_lookback":     "all",
	"filter_presets.history_mode":         "warn",
	"invites.used_by":                     nil,
	"job_extractions.status":              "ok",
	"job_matches.rejected":                false,
	"jobs.discovered_at":                  nil, // pasted in
	"jobs.source_id":                      nil,
	"outbox_corrections.target":           "answer",
	"outbox_corrections.proposed_by":      "agent",
	"outbox_corrections.status":           "accepted",
	"profile_repairs.status":              "applied",
}

// seed stores one row of the person's in table and returns its id, or "" for a
// table without one. over replaces values by column name.
func (s schema) seed(t *testing.T, st *Store, p *person, table string, over map[string]any) string {
	t.Helper()
	var names, slots []string
	var values []any
	id := ""
	for _, c := range s[table] {
		value, given := over[c.name]
		if !given {
			value, given = fixedValues[table+"."+c.name]
		}
		if !given {
			switch {
			case c.refs == "users":
				value = p.id
			case c.refs != "":
				if value = p.rows[c.refs]; value == "" {
					t.Fatalf("%s.%s names %s, which has no row yet", table, c.name, c.refs)
				}
			case c.name == "email":
				value = p.email
			case c.kind == "uuid":
				if err := st.DB.QueryRow(context.Background(), `SELECT gen_random_uuid()::text`).Scan(&value); err != nil {
					t.Fatal(err)
				}
			case c.kind == "text":
				value = p.text(table, c.name)
			case c.kind == "text[]":
				value = []string{p.text(table, c.name)}
			case c.kind == "jsonb":
				value = map[string]string{"note": p.text(table, c.name)}
			case c.kind == "bytea":
				value = []byte(p.text(table, c.name))
			case c.kind == "boolean":
				value = true
			case c.kind == "integer", c.kind == "bigint", c.kind == "numeric":
				value = 1
			case c.kind == "date", strings.HasPrefix(c.kind, "timestamp"):
				value = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			default:
				t.Fatalf("no test value for %s.%s of type %s", table, c.name, c.kind)
			}
		}
		if c.name == "id" {
			id = value.(string)
		}
		names, values = append(names, c.name), append(values, value)
		slots = append(slots, fmt.Sprintf("$%d", len(values)))
	}
	if _, err := st.DB.Exec(context.Background(), `INSERT INTO `+table+`(`+strings.Join(names, ",")+`) VALUES(`+strings.Join(slots, ",")+`)`, values...); err != nil {
		t.Fatalf("seed %s: %v", table, err)
	}
	return id
}

// person creates an account with a row in every table that holds user data,
// each after the tables it refers to.
func (s schema) person(t *testing.T, st *Store, name, run string) *person {
	t.Helper()
	p := &person{email: name + "-" + run + "@example.test", marker: "marker-" + name + "-" + run, rows: map[string]string{}}
	tables := append(s.accountTables(t), "companies")
	for done := map[string]bool{}; len(done) < len(tables); {
		before := len(done)
		for _, table := range tables {
			if done[table] || slices.ContainsFunc(s[table], func(c schemaColumn) bool {
				return c.refs != "" && c.refs != table && !done[c.refs]
			}) {
				continue
			}
			p.rows[table] = s.seed(t, st, p, table, nil)
			if table == "users" {
				p.id = p.rows[table]
			}
			done[table] = true
		}
		if len(done) == before {
			t.Fatalf("tables that refer to each other: %v of %v seeded", done, tables)
		}
	}
	return p
}

// naming lists, by table, every stored row that holds one of the texts.
func (s schema) naming(t *testing.T, st *Store, texts ...string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	needles := []string{}
	for _, text := range texts {
		// A file is stored as bytes, which read as text show in hex.
		needles = append(needles, strings.ToLower(text), hex.EncodeToString([]byte(text)))
	}
	for table := range s {
		rows, err := st.DB.Query(context.Background(), `SELECT x.row FROM (SELECT t::text AS row FROM `+table+` t) x
			WHERE EXISTS(SELECT 1 FROM unnest($1::text[]) n WHERE strpos(lower(x.row), n)>0) ORDER BY 1`, needles)
		if err != nil {
			t.Fatal(err)
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if len(found) > 0 {
			out[table] = found
		}
	}
	return out
}

// mustBeOpen fails the test when the job is closed.
func mustBeOpen(t *testing.T, st *Store, job string) {
	t.Helper()
	var open bool
	if err := st.DB.QueryRow(context.Background(), `SELECT closed_at IS NULL FROM jobs WHERE id=$1`, job).Scan(&open); err != nil || !open {
		t.Errorf("the catalog job is closed (%v)", err)
	}
}

// everything lists every row that names the person.
func (s schema) everything(t *testing.T, st *Store, p *person) map[string][]string {
	t.Helper()
	return s.naming(t, st, p.id, p.email, p.marker)
}
