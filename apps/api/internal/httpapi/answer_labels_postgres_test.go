package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
	"unicode"

	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// Approving a draft as it is keeps saying who wrote it, an edit makes the user
// its author, and a save returns the approval it asked for, whatever the bank
// held for the same wording.
func TestAnswerLabelsPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "answer-labels-secret"
	ana, session := profileUser(t, st, "answer-labels", secret)
	_, other := profileUser(t, st, "answer-labels-other", secret)
	h := (&Server{Store: st, Secret: secret}).Handler()
	const wording = "I build small services.\nAnd I run them."

	draft := func(t *testing.T, question, source, answer string) models.AnswerEntry {
		t.Helper()
		entry, err := st.SaveDraftAnswer(ctx, ana.ID, models.AnswerEntry{QuestionText: question, QuestionNormalized: question, Answer: answer, RoleFamily: "general", Source: source})
		if err != nil || entry.Approved {
			t.Fatalf("draft = %+v, %v", entry, err)
		}
		return entry
	}
	send := func(t *testing.T, method, path string, body map[string]any) models.AnswerEntry {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := call(t, h, method, path, session, string(raw))
		var got models.AnswerEntry
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code/100 != 2 {
			t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body)
		}
		return got
	}
	// is checks what the route answered and what the bank then lists.
	is := func(t *testing.T, got models.AnswerEntry, id, source string, approved bool, answer string) {
		t.Helper()
		if got.ID != id || got.Source != source || got.Approved != approved || got.Answer != answer {
			t.Fatalf("got %s %s approved=%v %q, want %s %s approved=%v %q", got.ID, got.Source, got.Approved, got.Answer, id, source, approved, answer)
		}
		bank, err := st.ListAnswers(ctx, ana.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, stored := range bank {
			if stored.ID == id {
				if stored.Source != source || stored.Approved != approved || stored.Answer != answer {
					t.Fatalf("the bank holds %s approved=%v %q", stored.Source, stored.Approved, stored.Answer)
				}
				return
			}
		}
		t.Fatal("the answer is not in the bank")
	}

	for _, source := range []string{"ai", "ai_backup"} {
		t.Run(source, func(t *testing.T) {
			d := draft(t, "labels "+source, source, wording)
			path := "/api/answers/" + d.ID
			for range 2 {
				is(t, send(t, "PATCH", path, map[string]any{"answer": wording, "approved": true, "scope": "role_family"}), d.ID, source, true, wording)
			}
			is(t, send(t, "PATCH", path, map[string]any{"answer": " " + wording + "\n", "approved": false}), d.ID, source, false, wording)
			is(t, send(t, "PATCH", path, map[string]any{"approved": true}), d.ID, source, true, wording)
			is(t, send(t, "PATCH", path, map[string]any{"answer": "  ", "approved": true}), d.ID, source, true, wording)
			if w := call(t, h, "PATCH", path, other, `{"answer":"Mine now.","approved":false}`); w.Code != http.StatusNotFound {
				t.Fatalf("another account's answer = %d", w.Code)
			}
			is(t, send(t, "PATCH", path, map[string]any{"answer": "I build services.", "approved": true}), d.ID, "human", true, "I build services.")
			// An edit back to the first wording is still the user's.
			is(t, send(t, "PATCH", path, map[string]any{"answer": wording, "approved": true}), d.ID, "human", true, wording)
		})
	}

	// An option of an employer's list is stored as the form spells it. All of
	// these are spaces to Go, which trims what the route is sent.
	t.Run("a draft stored with spaces around it", func(t *testing.T) {
		all := ""
		for r := rune(1); r <= unicode.MaxRune; r++ {
			if unicode.IsSpace(r) {
				all += string(r)
			}
		}
		for i, stored := range []string{wording + " \n", "\u00a0" + wording + "\u00a0", all + wording + all} {
			question := fmt.Sprint("labels spaces ", i)
			d := draft(t, question, "ai", stored)
			is(t, send(t, "PATCH", "/api/answers/"+d.ID, map[string]any{"answer": d.Answer, "approved": true}), d.ID, "ai", true, wording)
			// Generated again, it keeps the approval.
			again, err := st.SaveDraftAnswer(ctx, ana.ID, models.AnswerEntry{QuestionText: question, QuestionNormalized: question, Answer: stored, RoleFamily: "general", Source: "ai"})
			if err != nil {
				t.Fatal(err)
			}
			is(t, again, d.ID, "ai", true, stored)
			is(t, send(t, "POST", "/api/answers", map[string]any{"question_text": question, "answer": stored, "approved": false}), d.ID, "ai", false, wording)
		}
	})

	t.Run("saving the same wording again", func(t *testing.T) {
		const question = "What do you enjoy building most at work?"
		save := func(answer string, approved any) models.AnswerEntry {
			body := map[string]any{"question_text": question, "answer": answer}
			if approved != nil {
				body["approved"] = approved
			}
			return send(t, "POST", "/api/answers", body)
		}
		first := save(wording, false)
		is(t, first, first.ID, "human", false, wording)
		is(t, save(wording, true), first.ID, "human", true, wording)
		is(t, save(wording, true), first.ID, "human", true, wording)
		is(t, save(wording, false), first.ID, "human", false, wording)
		// Without a word on approval, writing it is the approval, as before.
		is(t, save(wording, nil), first.ID, "human", true, wording)

		// A draft generated again decides nothing: same wording keeps the
		// approval and its author, new wording leaves an approved answer as it
		// is and replaces an unapproved one, to wait for the user.
		again := first
		again.ID, again.Source, again.Approved = "", "ai", false
		got, err := st.SaveDraftAnswer(ctx, ana.ID, again)
		if err != nil {
			t.Fatal(err)
		}
		is(t, got, first.ID, "human", true, wording)
		again.Answer = "Something newer."
		if _, err = st.SaveDraftAnswer(ctx, ana.ID, again); !errors.Is(err, store.ErrAnswerKept) {
			t.Fatalf("a draft over an approved answer must be refused, got %v", err)
		}
		is(t, save(wording, false), first.ID, "human", false, wording)
		if got, err = st.SaveDraftAnswer(ctx, ana.ID, again); err != nil {
			t.Fatal(err)
		}
		is(t, got, first.ID, "ai", false, "Something newer.")
		is(t, save("Something newer.", true), first.ID, "ai", true, "Something newer.")
	})

	t.Run("taking the approval back reaches an approved application", func(t *testing.T) {
		d := draft(t, "labels outbox", "ai", wording)
		job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "labels-"+d.ID, models.JobInput{Title: "Engineer", Company: "Labels " + d.ID, ApplyURL: "https://example.test/" + d.ID})
		if err != nil {
			t.Fatal(err)
		}
		is(t, send(t, "POST", "/api/answers", map[string]any{"question_text": "labels outbox", "answer": wording, "approved": true}), d.ID, "ai", true, wording)
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
			Answers: []models.OutboxAnswer{{Field: "q", Label: "labels outbox", Type: "textarea", Required: true, Answer: wording, Source: "ai", NeedsReview: true, EntryID: d.ID}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.DB.Exec(ctx, `UPDATE application_outbox SET status='approved',approved_at=$2 WHERE id=$1`, entry.ID, time.Now()); err != nil {
			t.Fatal(err)
		}
		is(t, send(t, "POST", "/api/answers", map[string]any{"question_text": "labels outbox", "answer": wording, "approved": false}), d.ID, "ai", false, wording)
		if got, err := st.OutboxEntry(ctx, ana.ID, entry.ID); err != nil || got.Status != models.OutboxNeedsReview {
			t.Fatalf("the application must go back to review, got %s, %v", got.Status, err)
		}
	})
}
