package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// A company the user excludes or worked for is refused from the moment that is
// saved, also when the re-score after it fails: no apply link, no documents, no
// application, no applied status and no approval of one already prepared.
func TestAnExclusionHoldsWhenTheRescoreFailsPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "company-rules-secret"
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	u, session := profileUser(t, st, "company-rules", secret)
	other, _ := profileUser(t, st, "company-rules-other", secret)
	run := time.Now().Format("20060102150405.000000000")
	svc := discovery.NewService(st)
	h := (&Server{Store: st, Discovery: svc, Secret: secret, rescoreTimeout: time.Nanosecond}).Handler()

	type prepared struct{ job, application, entry string }
	accepted := func(t *testing.T, name, company, domain string) prepared {
		t.Helper()
		job, err := st.CreateDiscoveredJob(ctx, u.ID, "", "", "", "", "company-rules-"+name+run, models.JobInput{
			Title: "Backend Engineer", Company: company, CompanyDomain: domain, Description: "Build Go services.", ApplyURL: "https://example.test/company-rules/" + name + run})
		must(t, err)
		for _, id := range []string{u.ID, other.ID} {
			_, err = st.SaveJobMatch(ctx, id, job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, "")
			must(t, err)
		}
		application, err := st.CreateApplication(ctx, u.ID, job.ID)
		must(t, err)
		cv, err := st.SaveCV(ctx, u.ID, models.CVDocument{Kind: "base", Filename: name + ".pdf", Format: "pdf", Approved: true, Fingerprint: name + run}, []byte("%PDF-1.4 ana"))
		must(t, err)
		entry, err := st.SaveOutboxEntry(ctx, u.ID, models.OutboxEntry{JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID})
		must(t, err)
		return prepared{job.ID, application.ID, entry.ID}
	}
	read := func(t *testing.T, user, job string) models.JobWithMatch {
		t.Helper()
		got, err := st.Job(ctx, user, job)
		must(t, err)
		return got
	}
	refused := func(t *testing.T, p prepared, reason string) {
		t.Helper()
		var shown models.JobWithMatch
		w := call(t, h, "GET", "/api/jobs/"+p.job, session, "")
		if err := json.Unmarshal(w.Body.Bytes(), &shown); err != nil || !shown.Match.Rejected || shown.Job.ApplyURL != "" || shown.Job.EmployerURL != "" {
			t.Fatalf("the job must be refused with its link withheld, got %s", w.Body)
		}
		if n := len(shown.Match.RejectionReasons); n != 1 || !strings.HasPrefix(shown.Match.RejectionReasons[0], reason) {
			t.Fatalf("want the one reason %q, got %q", reason, shown.Match.RejectionReasons)
		}
		for _, x := range []struct{ method, path, body string }{
			{"POST", "/api/applications", `{"job_id":"` + p.job + `"}`},
			{"PATCH", "/api/applications/" + p.application, `{"status":"applied"}`},
			{"POST", "/api/jobs/" + p.job + "/generate", ""},
			{"POST", "/api/jobs/" + p.job + "/compose", ""},
			{"POST", "/api/jobs/" + p.job + "/outbound", ""},
			{"POST", "/api/outbox/" + p.entry + "/approve", `{"version":1}`},
		} {
			if w := call(t, h, x.method, x.path, session, x.body); w.Code != http.StatusConflict {
				t.Errorf("%s %s = %d %s, want 409", x.method, x.path, w.Code, w.Body)
			}
		}
		var held models.OutboxEntry
		if w := call(t, h, "GET", "/api/outbox/"+p.entry, session, ""); json.Unmarshal(w.Body.Bytes(), &held) != nil || held.Review == nil || !held.Review.Rejected {
			t.Errorf("the prepared application must say its job is refused, got %s", w.Body)
		}
		if got := read(t, other.ID, p.job); got.Match.Rejected || got.Job.ApplyURL == "" {
			t.Fatalf("another account's match must not change, got %+v", got.Match)
		}
	}
	add := func(t *testing.T, path, body string) {
		t.Helper()
		var got struct{ Code string }
		w := call(t, h, "POST", path, session, body)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 500 || got.Code != NotRescoredCode {
			t.Fatalf("the re-score was meant to fail: %d %s", w.Code, w.Body)
		}
	}

	control := accepted(t, "control", "Unrelated "+run, "unrelated.example.test")
	for _, tc := range []struct{ name, company, domain, path, body, reason string }{
		{"excluded", "Excluded Works " + run + " Ltd", "", "/api/blacklist", `{"company_name":"EXCLUDED works ` + run + `"}`, "Company matches company blacklist"},
		{"domain", "Renamed " + run, "www.gone" + strings.ReplaceAll(run, ".", "") + ".example.test", "/api/blacklist",
			`{"company_name":"Former Name ` + run + `","company_domain":"gone` + strings.ReplaceAll(run, ".", "") + `.example.test"}`, "Company domain matches company blacklist"},
		{"employer", "Worked Here " + run, "", "/api/experiences", `{"company":"Worked Here ` + run + `","title":"Engineer"}`, "Company matches previous employer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := accepted(t, tc.name, tc.company, tc.domain)
			add(t, tc.path, tc.body)
			refused(t, p, tc.reason)
			// Saved once more, the reason is not repeated.
			add(t, tc.path, tc.body)
			refused(t, p, tc.reason)
		})
	}

	// A pass that read the older exclusions holds the matching lock and saves its
	// matches before it lets go. At no point may the exclusion be stored and the
	// company's match be open.
	t.Run("an older pass is still saving", func(t *testing.T) {
		p := accepted(t, "older-pass", "Older Pass "+run, "")
		stored := func() bool {
			list, err := st.Blacklist(ctx, u.ID)
			must(t, err)
			return slices.ContainsFunc(list, func(x models.BlacklistEntry) bool { return x.CompanyName == "Older Pass "+run })
		}
		// The client gives up while the save waits; the exclusion is kept.
		gone, leave := context.WithCancel(ctx)
		unlock := svc.LockMatching(u.ID)
		done := make(chan int, 1)
		go func() {
			r := httptest.NewRequest("POST", "/api/blacklist", strings.NewReader(`{"company_name":"Older Pass `+run+`"}`)).WithContext(gone)
			r.RemoteAddr = "192.0.2.20:5555"
			r.Header.Set("Authorization", "Bearer "+session)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			done <- w.Code
		}()
		time.Sleep(300 * time.Millisecond)
		leave()
		_, err := st.SaveJobMatch(ctx, u.ID, p.job, models.Evaluation{Score: 70, RejectionReasons: []string{}}, "")
		opened := stored() && !read(t, u.ID, p.job).Match.Rejected
		unlock()
		must(t, err)
		if opened {
			t.Error("the older pass opened a match of a company already excluded")
		}
		if code := <-done; code != 500 || !stored() {
			t.Fatalf("the exclusion must be saved and only its re-score fail, got %d, stored %v", code, stored())
		}
		refused(t, p, "Company matches company blacklist")
	})

	t.Run("a role imported from a CV", func(t *testing.T) {
		p := accepted(t, "imported", "Imported Employer "+run, "")
		doc, err := st.SaveCV(ctx, u.ID, models.CVDocument{Kind: "base", Filename: "roles.txt", Format: "text", Fingerprint: "roles" + run,
			Parsed: map[string]any{"experiences": []models.WorkExperience{{Company: "Imported Employer " + run, Title: "Engineer", Current: true}}}}, []byte("roles"))
		must(t, err)
		_, err = st.ImportCV(ctx, u.ID, doc.ID, store.CVImportRequest{ImportExperiences: true})
		must(t, err)
		refused(t, p, "Company matches current employer")
	})

	t.Run("a role a profile repair brings in", func(t *testing.T) {
		p := accepted(t, "repaired", "Repaired Employer "+run, "")
		doc, err := st.SaveCV(ctx, u.ID, models.CVDocument{Kind: "base", Filename: "repair.txt", Format: "text", Fingerprint: "repair" + run, ExtractedText: "text",
			Parsed: map[string]any{"name": "Ana Example", "text": "text", "experiences": []models.WorkExperience{{Company: "Repaired Employer " + run, Title: "Engineer"}}}}, []byte("repair"))
		must(t, err)
		repair, err := st.ProposeProfileRepair(ctx, u.ID, doc.ID, store.RepairByBrowser)
		must(t, err)
		if read(t, u.ID, p.job).Match.Rejected {
			t.Fatal("a proposal changes nothing")
		}
		_, err = st.DecideProfileRepair(ctx, u.ID, repair.ID, "apply", repair.BeforeFingerprint)
		must(t, err)
		refused(t, p, "Company matches previous employer")
	})

	if got := read(t, u.ID, control.job); got.Match.Rejected || got.Job.ApplyURL == "" || got.Match.Score != 70 {
		t.Fatalf("a job at another company must stay open, got %+v", got.Match)
	}
	// An exclusion taken back opens the job again once a re-score succeeds.
	again := accepted(t, "again", "Taken Back "+run, "")
	add(t, "/api/blacklist", `{"company_name":"Taken Back `+run+`"}`)
	refused(t, again, "Company matches company blacklist")
	list, err := st.Blacklist(ctx, u.ID)
	must(t, err)
	working := (&Server{Store: st, Discovery: svc, Secret: secret}).Handler()
	for _, x := range list {
		if x.CompanyName == "Taken Back "+run {
			if w := call(t, working, "DELETE", "/api/blacklist/"+x.ID, session, ""); w.Code != 204 {
				t.Fatalf("delete the exclusion = %d %s", w.Code, w.Body)
			}
		}
	}
	if got := read(t, u.ID, again.job); got.Match.Rejected || got.Job.ApplyURL == "" {
		t.Fatalf("a removed exclusion must open the job again, got %+v", got.Match)
	}
}
