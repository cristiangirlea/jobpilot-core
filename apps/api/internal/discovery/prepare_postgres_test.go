package discovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/db/dbtest"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// A run writes no documents from a profile a letter would misstate: the draft
// stays one, and is not counted as prepared.
func TestNothingIsPreparedFromAHeadingPostgres(t *testing.T) {
	ctx := context.Background()
	pool, err := database.Open(ctx, dbtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	for title, prepared := range map[string]int{"Backend Engineer": 1, "SKILLS": 0} {
		run := fmt.Sprint(time.Now().UnixNano())
		user, err := st.CreateUser(ctx, "prepare-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		profile, err := st.Profile(ctx, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		profile.Name, profile.CurrentTitle, profile.DesiredTitles = "Ana Example", title, []string{"Backend Engineer"}
		if err := st.SaveProfile(ctx, user.ID, profile); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddDiscoverySource(ctx, user.ID, models.DiscoverySource{Provider: "greenhouse", Name: "Prepare Test " + run, Identifier: "prepare-" + run, Active: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SaveDiscoverySettings(ctx, user.ID, models.DiscoverySettings{IntervalMinutes: 1440, AutoPrepare: true, MaxJobsPerRun: 10}); err != nil {
			t.Fatal(err)
		}
		board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"jobs":[{"id":1,"title":"Backend Engineer","absolute_url":"https://example.test/%s/1","content":"An invented posting."}]}`, run)
		}))
		defer board.Close()
		svc := NewService(st)
		svc.Fetcher.GreenhouseBase = board.URL
		got, err := svc.RunUser(ctx, user.ID)
		if err != nil || got.JobsAdded != 1 || got.ApplicationsPrepared != prepared {
			t.Fatalf("%s: %+v, %v", title, got, err)
		}
		applications, err := st.Applications(ctx, user.ID)
		if err != nil || len(applications) != 1 || applications[0].Status != map[int]string{1: "ready", 0: "draft"}[prepared] {
			t.Fatalf("%s: applications %+v, %v", title, applications, err)
		}
		documents, err := st.Documents(ctx, user.ID, applications[0].JobID)
		if err != nil {
			t.Fatal(err)
		}
		if documents.CoverLetter == "" != (prepared == 0) || prepared == 0 && (documents.RecruiterMessage != "" || documents.CandidateSummary != "" || len(documents.Answers) != 0) {
			t.Errorf("%s: documents %+v", title, documents)
		}
	}
}
