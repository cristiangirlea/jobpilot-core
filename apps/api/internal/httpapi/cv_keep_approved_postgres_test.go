package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
)

// The file of a CV the user approved, uploaded again as file_unless_approved,
// changes nothing: not the CV, not its approval, and not the applications using it. That
// holds for an approval given a moment before and however many CVs are stored.
// Sent as file it clears the approval, as the web app relies on.
func TestUploadKeepsAnApprovedCVPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const secret = "keep-approved-secret"
	ana, session := profileUser(t, st, "keep-approved", secret)
	bob, bobSession := profileUser(t, st, "keep-approved-bob", secret)
	agent, _, err := st.CreateAgentToken(ctx, ana.ID, "keep-approved", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	must(err)
	h := (&Server{Store: st, Secret: secret}).Handler()
	run := fmt.Sprint(time.Now().UnixNano())

	type answer struct {
		code   int
		cv     models.CVDocument
		reason struct{ Error, Code string }
	}
	const keep = "file_unless_approved"
	// A field written "name=" goes without a filename, as an empty file input.
	upload := func(token, text, label string, fields ...string) answer {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if label != "" {
			_ = form.WriteField("label", label)
		}
		for _, field := range fields {
			if name, empty := strings.CutSuffix(field, "="); empty {
				_ = form.WriteField(name, "")
				continue
			}
			part, _ := form.CreateFormFile(field, "ana.txt")
			_, _ = part.Write([]byte(text))
		}
		_ = form.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/cv", &body)
		r.RemoteAddr = "192.0.2.20:5555"
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got := answer{code: w.Code}
		_ = json.Unmarshal(w.Body.Bytes(), &got.cv)
		_ = json.Unmarshal(w.Body.Bytes(), &got.reason)
		return got
	}
	text := "Ana Example\nBackend Engineer\nSkills: Go, PostgreSQL\n" + run
	first := upload(agent, text, "Platform", keep)
	if first.code != 201 || first.cv.Approved {
		t.Fatalf("a new file is stored unapproved, got %+v", first)
	}
	if again := upload(agent, text, "Platform", keep); again.code != 201 || again.cv.ID != first.cv.ID {
		t.Fatalf("an unapproved CV has no approval to keep, got %+v", again)
	}
	_, err = st.SetCVApproval(ctx, ana.ID, first.cv.ID, true)
	must(err)
	job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "keep-approved-"+run, models.JobInput{Title: "Engineer", Company: "Keep Approved " + run, ApplyURL: "https://example.test/keep/" + run})
	must(err)
	_, err = st.SaveJobMatch(ctx, ana.ID, job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, "")
	must(err)
	entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: first.cv.ID})
	must(err)
	_, err = st.DB.Exec(ctx, `UPDATE application_outbox SET status='approved',approved_at=now() WHERE id=$1`, entry.ID)
	must(err)
	before, err := st.CV(ctx, ana.ID, first.cv.ID)
	must(err)

	stands := func(what string, got answer) {
		t.Helper()
		if got.code != http.StatusConflict || got.reason.Code != CVApprovedCode || !strings.Contains(got.reason.Error, first.cv.ID) || !strings.Contains(got.reason.Error, "Platform") {
			t.Fatalf("%s: want a 409 naming the CV, got %+v", what, got)
		}
		cv, err := st.CV(ctx, ana.ID, first.cv.ID)
		must(err)
		if !cv.Approved || cv.Label != "Platform" || !cv.UpdatedAt.Equal(before.UpdatedAt) {
			t.Fatalf("%s: the CV must stay as it was, got %+v", what, cv)
		}
		e, err := st.OutboxEntry(ctx, ana.ID, entry.ID)
		must(err)
		if e.Status != models.OutboxApproved || len(e.Notices) != 0 {
			t.Fatalf("%s: the application must stay approved, got %s %v", what, e.Status, e.Notices)
		}
	}
	stands("an agent's copy", upload(agent, text, "Other label", keep))
	stands("the same copy again", upload(agent, text, "", keep))
	stands("a browser that asks for it", upload(session, text, "", keep))

	// A list of CVs stops at 100, approved and newest first.
	_, err = st.DB.Exec(ctx, `INSERT INTO cv_documents(user_id,kind,filename,format,data,fingerprint,approved,created_at)
		SELECT $1,'tailored','cv-'||n||'.pdf','pdf','x','keep-'||$2||n,true,now()+interval '1 hour' FROM generate_series(1,101) n`, ana.ID, run)
	must(err)
	list, err := st.ListCVs(ctx, ana.ID)
	must(err)
	for _, cv := range list {
		if cv.ID == first.cv.ID {
			t.Fatal("the fixture needs the approved CV beyond the end of the list")
		}
	}
	stands("behind more than 100 CVs", upload(agent, text, "", keep))

	// Another account's approval is not this one's.
	if got := upload(bobSession, text, "", keep); got.code != 201 || got.cv.ID == first.cv.ID {
		t.Fatalf("another account stores its own copy, got %+v", got)
	}
	if mine, err := st.ListCVs(ctx, bob.ID); err != nil || len(mine) != 1 || mine[0].Approved {
		t.Fatalf("another account's CVs: %+v, %v", mine, err)
	}

	for _, fields := range [][]string{nil, {"file", keep}, {"file", keep + "="}, {"file=", keep}, {keep + "="}, {"another_name"}} {
		if got := upload(agent, text, "", fields...); got.code != 400 {
			t.Fatalf("an upload as %q = %d, want 400", fields, got.code)
		}
	}
	if cv, err := st.CV(ctx, ana.ID, first.cv.ID); err != nil || !cv.Approved {
		t.Fatalf("an unclear upload must change nothing, got %+v, %v", cv, err)
	}

	// Approved between the agent's decision to upload and the save: the upload
	// waits for the approval and is refused.
	_, err = st.SetCVApproval(ctx, ana.ID, first.cv.ID, false)
	must(err)
	_, err = st.DB.Exec(ctx, `UPDATE application_outbox SET status='approved',approved_at=now(),blockers='{}',notices='{}' WHERE id=$1`, entry.ID)
	must(err)
	approving, err := st.DB.Begin(ctx)
	must(err)
	defer approving.Rollback(ctx)
	must(approving.QueryRow(ctx, `UPDATE cv_documents SET approved=true,approved_at=now(),updated_at=now() WHERE id=$1 RETURNING updated_at`, first.cv.ID).Scan(&before.UpdatedAt))
	var holder int
	must(approving.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holder))
	done := make(chan answer, 1)
	go func() { done <- upload(agent, text, "", keep) }()
	for waiting := false; !waiting; {
		select {
		case got := <-done:
			t.Fatalf("the upload did not wait for the approval: %+v", got)
		case <-time.After(20 * time.Millisecond):
		}
		must(st.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, holder).Scan(&waiting))
	}
	must(approving.Commit(ctx))
	select {
	case got := <-done:
		stands("approved a moment before", got)
	case <-ctx.Done():
		t.Fatal("timed out waiting for the upload")
	}

	// The web app's upload clears the approval, the second time too.
	for range 2 {
		_, err = st.SetCVApproval(ctx, ana.ID, first.cv.ID, true)
		must(err)
		if got := upload(session, text, "", "file"); got.code != 201 || got.cv.ID != first.cv.ID || got.cv.Approved {
			t.Fatalf("an upload as file must clear the approval, got %+v", got)
		}
		if e, err := st.OutboxEntry(ctx, ana.ID, entry.ID); err != nil || e.Status != models.OutboxNeedsReview {
			t.Fatalf("the application goes back to review, got %s, %v", e.Status, err)
		}
	}
}
