package httpapi

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/generator"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

func TestInterviewPrepRoutePostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated throwaway database")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := store.New(pool)
	run := time.Now().Format("20060102150405.000000")
	user, err := st.CreateUser(ctx, "prep-route-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateUser(ctx, "prep-route-other-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, user.ID, other.ID) })
	job, err := st.InsertJob(ctx, user.ID, models.JobInput{Title: "Engineer", Company: "Prep Route", Description: "Build Go services", ApplyURL: "https://example.test/prep-route-" + run}, models.Evaluation{}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, job.Job.ID) })
	app, err := st.CreateApplication(ctx, user.ID, job.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "interview-route-test"
	token, _, err := st.CreateAgentToken(ctx, user.ID, "prep", []string{auth.ScopeRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := auth.Token(other.ID, other.Email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Secret: secret, UserAgentTokens: TokensRead}).Handler()
	get := func(bearer string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/applications/"+app.ID+"/interview-prep", nil)
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		h.ServeHTTP(w, r)
		return w
	}
	if w := get(""); w.Code != 401 {
		t.Fatalf("want auth refusal: %d %s", w.Code, w.Body.String())
	}
	for _, status := range []string{"draft", "ready", "applied", "rejected", "offer", "withdrawn", "interview"} {
		if _, err := pool.Exec(ctx, `UPDATE applications SET status=$2 WHERE id=$1`, app.ID, status); err != nil {
			t.Fatal(err)
		}
		w := get(token)
		if status != "interview" {
			if w.Code != 409 || !strings.Contains(w.Body.String(), "interview status") {
				t.Fatalf("%s: %d %s", status, w.Code, w.Body.String())
			}
		} else {
			var pack generator.InterviewPack
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &pack) != nil || pack.ApplicationID != app.ID || pack.Posting.Job.Description != job.Job.Description {
				t.Fatalf("want pack with no AI provider: %d %s", w.Code, w.Body.String())
			}
		}
		if w := get(otherToken); w.Code != 404 {
			t.Fatalf("foreign application must be 404: %d %s", w.Code, w.Body.String())
		}
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM application_events WHERE application_id=$1`, app.ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("reads changed application events: %d, %v", events, err)
	}
	cv, err := st.SaveCV(ctx, user.ID, models.CVDocument{Kind: "base", Filename: "test.pdf", Format: "pdf", Approved: true, ExtractedText: " CV sent\n"}, []byte("%PDF test"))
	if err != nil {
		t.Fatal(err)
	}
	// Prepared before it was applied to; afterwards it is refused.
	if _, err := pool.Exec(ctx, `UPDATE applications SET status='ready' WHERE id=$1`, app.ID); err != nil {
		t.Fatal(err)
	}
	entry, err := st.SaveOutboxEntry(ctx, user.ID, models.OutboxEntry{JobID: app.JobID, ApplicationID: app.ID, CVDocumentID: cv.ID, Status: models.OutboxReady, CoverLetter: " Letter sent\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE applications SET status='interview' WHERE id=$1`, app.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sources string
		cv, letter    bool
	}{
		{"both document fields", `[{"source":"cv"},{"source":"cover_letter"}]`, true, true},
		{"no resume field", `[{"source":"cover_letter"}]`, false, true},
		{"no cover-letter field", `[{"source":"cv"}]`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Sent at the CV's own timestamp rather than now(), so a backward step
			// of the database's clock cannot date the send before the CV.
			if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='sent',sent_at=$3,answers=$2 WHERE id=$1`, entry.ID, tc.sources, cv.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			w := get(token)
			var pack generator.InterviewPack
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &pack) != nil || pack.SentDocuments == nil {
				t.Fatalf("want sent pack: %d %s", w.Code, w.Body.String())
			}
			if (pack.SentDocuments.CVText != nil) != tc.cv || (pack.SentDocuments.CoverLetter != "") != tc.letter {
				t.Fatalf("only documents with fields in the sent form belong: %+v", pack.SentDocuments)
			}
		})
	}
	t.Run("CV approval withdrawn after sending", func(t *testing.T) {
		// The previous case sent a CV. Withdrawing approval leaves its bytes and
		// extracted text intact, but the pack must disclose the safe limitation.
		updated, err := st.SetCVApproval(ctx, user.ID, cv.ID, false)
		if err != nil || updated.ExtractedText != cv.ExtractedText {
			t.Fatalf("approval must leave the text intact: %+v, %v", updated, err)
		}
		w := get(token)
		var pack generator.InterviewPack
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &pack) != nil || pack.SentDocuments == nil || pack.SentDocuments.CVText != nil {
			t.Fatalf("approval changes make sent CV text unavailable: %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(strings.Join(pack.Notices, " "), "approval") {
			t.Fatalf("the notice must explain approval changes: %v", pack.Notices)
		}
	})
	// The status decides first: a non-interview application is a 409 even when its job cannot load.
	if _, err := pool.Exec(ctx, `UPDATE applications SET status='applied' WHERE id=$1`, app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM job_matches WHERE user_id=$1 AND job_id=$2`, user.ID, job.Job.ID); err != nil {
		t.Fatal(err)
	}
	if w := get(token); w.Code != 409 || !strings.Contains(w.Body.String(), "interview status") {
		t.Fatalf("non-interview status must be refused before loading the job: %d %s", w.Code, w.Body.String())
	}
}

func TestInterviewLayering(t *testing.T) {
	t.Run("store only loads data", func(t *testing.T) {
		file, err := parser.ParseFile(token.NewFileSet(), "../store/interview.go", nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			if imp.Path.Value == `"jobpilot/core/api/internal/generator"` {
				t.Fatal("store must not depend on generator; the handler prepares the pack")
			}
		}
	})
	// Sharing the domain rule is a structural guarantee; examples alone would
	// let two initially identical copies drift when a new source is introduced.
	for _, path := range []string{"../generator/interview.go", "../sender/greenhouse.go"} {
		t.Run(path, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			shared := false
			ast.Inspect(file, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "SendsFormValue" {
						if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "models" {
							shared = true
						}
					}
				}
				return true
			})
			if !shared {
				t.Fatal("interview preparation and sending must use models.SendsFormValue")
			}
		})
	}
}
