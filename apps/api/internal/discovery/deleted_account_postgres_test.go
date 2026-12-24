package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/db/dbtest"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

// onSecond runs do once, before the second statement that starts with sql, or
// before the first that also carries arg.
type onSecond struct {
	sql  string
	arg  string
	mu   sync.Mutex
	seen int
	do   func()
}

func (o *onSecond) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(q.SQL, o.sql) && (o.arg == "" || slices.Contains(q.Args, any(o.arg))) {
		o.mu.Lock()
		o.seen++
		second := o.seen == 2 || o.arg != "" && o.seen == 1
		o.mu.Unlock()
		if second {
			o.do()
		}
	}
	return ctx
}

func (*onSecond) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A run takes minutes, and its admin can delete the account meanwhile. The run
// then ends without bringing anything of the account back.
func TestRunOutlivedByItsDeletedAdminPostgres(t *testing.T) {
	url := dbtest.New(t)
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)

	for _, c := range []struct {
		name   string
		during string
		// left is how many of the board's three jobs the run stored first.
		left int
	}{
		{"while it fetches", "fetch", 0},
		{"while it stores", "store", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := fmt.Sprint(time.Now().UnixNano())
			company := "Deleted Admin Test " + run
			admin, err := st.CreateUser(ctx, "deleted-admin-"+run+"@example.test", "not a real hash")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.AddDiscoverySource(ctx, admin.ID, models.DiscoverySource{Provider: "greenhouse", Name: company, Identifier: "deleted-admin-" + run, Active: true}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SaveDiscoverySettings(ctx, admin.ID, models.DiscoverySettings{IntervalMinutes: 1440, AutoPrepare: true, MaxJobsPerRun: 10}); err != nil {
				t.Fatal(err)
			}
			var deleted atomic.Int32
			remove := func() {
				if err := st.DeleteAccount(ctx, admin.ID, admin.Email); err != nil {
					t.Errorf("deleting the account during the run: %v", err)
				}
				deleted.Add(1)
			}
			board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.during == "fetch" {
					remove()
				}
				jobs := []string{}
				for i, title := range []string{"Backend Engineer", "Data Analyst", "Office Manager"} {
					jobs = append(jobs, fmt.Sprintf(`{"id":%d,"title":%q,"absolute_url":"https://example.test/%s/%d","content":"An invented posting."}`, i+1, title, run, i+1))
				}
				fmt.Fprintf(w, `{"jobs":[%s]}`, strings.Join(jobs, ","))
			}))
			defer board.Close()
			config, err := pgxpool.ParseConfig(url)
			if err != nil {
				t.Fatal("the test database's address cannot be read")
			}
			if c.during == "store" {
				config.ConnConfig.Tracer = &onSecond{sql: "INSERT INTO jobs(", do: remove}
			}
			traced, err := pgxpool.NewWithConfig(ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			defer traced.Close()
			svc := NewService(store.New(traced))
			svc.Fetcher.GreenhouseBase = board.URL

			_, err = svc.RunUser(ctx, admin.ID)
			if n := deleted.Load(); n != 1 {
				t.Fatalf("the account was deleted %d times during the run", n)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("the run ended with %v, want its own record gone", err)
			}
			for table, column := range map[string]string{"users": "id", "jobs": "user_id", "job_matches": "user_id", "applications": "user_id", "discovery_runs": "user_id", "discovery_sources": "user_id", "discovery_settings": "user_id"} {
				var rows int
				if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+column+`=$1`, admin.ID).Scan(&rows); err != nil {
					t.Fatal(err)
				}
				if rows != 0 {
					t.Errorf("%d rows of the deleted account in %s", rows, table)
				}
			}
			var stored, tied int
			if err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE user_id IS NOT NULL OR source_name<>'greenhouse') FROM jobs WHERE company=$1`, company).Scan(&stored, &tied); err != nil {
				t.Fatal(err)
			}
			if stored != c.left || tied != 0 {
				t.Errorf("the catalog has %d of the board's jobs, %d still tied to the account; want %d and none", stored, tied, c.left)
			}
		})
	}
}

// A run can find a posting someone pasted in just as they delete their account.
// The run goes on with the rest.
func TestRunOutlivesTheDeletionOfAPastedPostingPostgres(t *testing.T) {
	url := dbtest.New(t)
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := store.New(pool)
	run := fmt.Sprint(time.Now().UnixNano())
	company := "Pasted Posting Test " + run
	var listed atomic.Value
	listed.Store([]string{"Office Manager", "Backend Engineer"})
	board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jobs := []string{}
		for _, title := range listed.Load().([]string) {
			jobs = append(jobs, fmt.Sprintf(`{"id":%d,"title":%q,"absolute_url":"https://example.test/%s/%d","content":"An invented posting."}`, len(title), title, run, len(title)))
		}
		fmt.Fprintf(w, `{"jobs":[%s]}`, strings.Join(jobs, ","))
	}))
	defer board.Close()
	user := func(name string) models.User {
		t.Helper()
		u, err := st.CreateUser(ctx, name+"-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddDiscoverySource(ctx, u.ID, models.DiscoverySource{Provider: "greenhouse", Name: company, Identifier: "pasted-" + run, Active: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SaveDiscoverySettings(ctx, u.ID, models.DiscoverySettings{IntervalMinutes: 1440, MaxJobsPerRun: 10}); err != nil {
			t.Fatal(err)
		}
		return u
	}
	paster, admin := user("paster"), user("admin")
	first := NewService(st)
	first.Fetcher.GreenhouseBase = board.URL
	if _, err := first.RunUser(ctx, paster.ID); err != nil {
		t.Fatal(err)
	}
	var pasted string
	if err := pool.QueryRow(ctx, `UPDATE jobs SET discovered_at=NULL,source_id=NULL WHERE company=$1 AND title='Office Manager' RETURNING id::text`, company).Scan(&pasted); err != nil {
		t.Fatalf("making the posting a pasted one: %v", err)
	}
	// The run that stored it scored it for every account; a pasted one is its owner's alone.
	if _, err := pool.Exec(ctx, `DELETE FROM job_matches WHERE job_id=$1 AND user_id<>$2`, pasted, paster.ID); err != nil {
		t.Fatal(err)
	}

	// The run takes the new posting first, then the pasted one, then the other known one.
	listed.Store([]string{"Data Analyst", "Office Manager", "Backend Engineer"})
	var deleted atomic.Bool
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("the test database's address cannot be read")
	}
	config.ConnConfig.Tracer = &onSecond{sql: "INSERT INTO job_matches", arg: pasted, do: func() {
		if err := st.DeleteAccount(ctx, paster.ID, paster.Email); err != nil {
			t.Errorf("deleting the account during the run: %v", err)
		}
		deleted.Store(true)
	}}
	traced, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	svc := NewService(store.New(traced))
	svc.Fetcher.GreenhouseBase = board.URL
	got, err := svc.RunUser(ctx, admin.ID)
	if err != nil || got.ErrorMessage != "" || !deleted.Load() {
		t.Fatalf("the run ended with %v and %q, deleted in between = %v", err, got.ErrorMessage, deleted.Load())
	}
	var stored, matched int
	if err := pool.QueryRow(ctx, `SELECT count(*),(SELECT count(*) FROM job_matches m JOIN jobs j ON j.id=m.job_id WHERE m.user_id=$2 AND j.company=$1) FROM jobs WHERE company=$1`, company, admin.ID).Scan(&stored, &matched); err != nil {
		t.Fatal(err)
	}
	if got.JobsSeen != 3 || got.JobsAdded != 1 || got.DuplicatesSkipped != 2 || stored != 2 || matched != 2 {
		t.Errorf("the run was %+v, with %d stored and %d matched; want the two other postings", got, stored, matched)
	}
}
