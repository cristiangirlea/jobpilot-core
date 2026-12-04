package httpapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
)

// An import that arrives while another pass holds the account's matching lock
// waits for it, then scores with what that pass left: an exclusion saved
// during the pass rejects the imported job, whether the job was already in
// the catalog or is new.
func TestImportScoresUnderTheMatchingLockAgainstPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "import-lock-secret"
	for _, mode := range []string{"", "shadow", "on"} {
		for _, known := range []bool{true, false} {
			name := map[string]string{"": "off"}[mode]
			if name == "" {
				name = mode
			}
			name += map[bool]string{true: "/known", false: "/new"}[known]
			t.Run(name, func(t *testing.T) {
				run := time.Now().Format("20060102150405.000000")
				user, err := st.CreateUser(ctx, "import-lock-"+run+"@example.test", "not a real hash")
				if err != nil {
					t.Fatal(err)
				}
				company := "Import Lock " + run
				input := models.JobInput{
					Title: "Backend Engineer", Company: company, Description: "Build services in Go.",
					ApplyURL: "https://example.test/import-lock/" + run,
				}
				if known {
					if _, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "", "", discovery.Fingerprint(input), input); err != nil {
						t.Fatal(err)
					}
				}
				svc := discovery.NewService(st)
				// As main wires it, so a known job's extraction lookup also runs under the lock.
				svc.ShadowScoring, svc.UseExtraction = mode != "", mode == "on"
				h := (&Server{Store: st, Discovery: svc, Secret: secret, TokenTTL: time.Hour, ExtractionScoring: mode}).Handler()
				session, _ := auth.Token(user.ID, user.Email, secret, time.Hour)
				body, _ := json.Marshal(input)

				// A re-score holds the account's lock, as a profile or filter save does.
				unlock := svc.LockMatching(user.ID)
				done := make(chan int, 1)
				var answer string
				go func() {
					w := call(t, h, "POST", "/api/jobs", session, string(body))
					answer = w.Body.String()
					done <- w.Code
				}()
				select {
				case code := <-done:
					unlock()
					t.Fatalf("the import did not wait for the matching lock (answered %d)", code)
				case <-time.After(300 * time.Millisecond):
				}
				// The pass saves an exclusion the import must see.
				if _, err := st.AddBlacklist(ctx, user.ID, models.BlacklistEntry{CompanyName: company}); err != nil {
					unlock()
					t.Fatal(err)
				}
				unlock()
				if code := <-done; code != 201 {
					t.Fatalf("import = %d %s", code, answer)
				}
				var saved models.JobWithMatch
				if err := json.Unmarshal([]byte(answer), &saved); err != nil {
					t.Fatal(err)
				}
				if !saved.Match.Rejected || saved.Job.ApplyURL != "" {
					t.Fatalf("the import scored with the exclusions read before the lock: rejected=%v apply_url=%q", saved.Match.Rejected, saved.Job.ApplyURL)
				}
			})
		}
	}
}
