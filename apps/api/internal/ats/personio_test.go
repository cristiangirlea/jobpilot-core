package ats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// personioFormJSON mirrors the form a /job/<id>/apply page streams: standard
// fields with terse labels, the employer's own questions (an option field
// whose options are an id-to-label object), and document slots. Order on the
// page follows sortOrder, not the order here.
const personioFormJSON = `{"fields":[
  {"name":"email","label":"Email","required":true,"type":"text","options":null,"sortOrder":1},
  {"name":"first_name","label":"First","required":true,"type":"text","options":null,"sortOrder":0},
  {"name":"last_name","label":"Last","required":true,"type":"text","options":null,"sortOrder":0},
  {"name":"available_from","label":"Available from","required":true,"type":"text","options":null,"sortOrder":3},
  {"name":"custom_attribute_4441709","label":"Hast du einen festen Wohnsitz in Deutschland?","required":false,"type":"option",
   "options":{"custom_option_62559":"Ja","custom_option_62560":"Nein","custom_option_62607":"Noch nicht, aber in Kürze"},"sortOrder":7},
  {"name":"custom_attribute_9","label":"Which tools do you use?","required":false,"type":"multi_option",
   "options":{"custom_option_2":"Go","custom_option_1":"Kubernetes"},"sortOrder":8},
  {"name":"custom_attribute_10","label":"What is your gender?","required":false,"type":"option","options":{"custom_option_3":"Prefer not to say"},"sortOrder":9},
  {"name":"custom_attribute_11","label":"I agree to the privacy policy","required":true,"type":"option","options":{"custom_option_4":"Yes"},"sortOrder":10}
 ],
 "documentCategories":[
  {"name":"other","label":"Other","required":false,"sortOrder":2},
  {"name":"cv","label":"CV","required":true,"sortOrder":0},
  {"name":"cover_letter","label":"Cover letter","required":false,"sortOrder":1}
 ]}`

// personioPage wraps a payload the way the page streams it: string chunks
// pushed to self.__next_f, the form split across two of them.
func personioPage(t *testing.T, form string) string {
	t.Helper()
	payload := `1a:["$","div",null,{"children":["$","$L1c",null,{"form":` + form + `,"jobId":2798369}]}]`
	middle := len(payload) / 2
	var page strings.Builder
	page.WriteString("<html><body><h1>Backend Engineer</h1>")
	for _, chunk := range []string{`0:{"P":null}`, payload[:middle], payload[middle:]} {
		encoded, err := json.Marshal(chunk)
		if err != nil {
			t.Fatal(err)
		}
		page.WriteString(`<script>self.__next_f.push([1,` + string(encoded) + `])</script>`)
	}
	page.WriteString("</body></html>")
	return page.String()
}

func personioReader(t *testing.T, handler http.HandlerFunc) *Reader {
	t.Helper()
	reader, server := testReader(t, handler)
	reader.personioBase = server.URL
	return reader
}

func TestDetectRecognisesPersonioJobs(t *testing.T) {
	cases := []struct {
		link, board, id string
		ok              bool
	}{
		{"https://getpress-gmbh.jobs.personio.de/job/2798369?#apply?utm_source=arbeitnow.com", "getpress-gmbh", "2798369", true},
		{"https://acme.jobs.personio.com/job/42?language=en", "acme", "42", true},
		{"https://acme.jobs.personio.de/job/42/apply", "acme", "42", true},
		{"https://acme.jobs.personio.de/", "", "", false},
		{"https://acme.jobs.personio.de/job/", "", "", false},
	}
	for _, c := range cases {
		provider, board, id, ok := Detect(c.link)
		if ok != c.ok || (ok && (provider != ProviderPersonio || board != c.board || id != c.id)) {
			t.Errorf("Detect(%q) = %s %s %s %v", c.link, provider, board, id, ok)
		}
	}
}

func TestPersonioFormIsNormalised(t *testing.T) {
	reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/job/2798369/apply" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(personioPage(t, personioFormJSON)))
	})
	form, err := reader.Fetch(context.Background(), "https://getpress-gmbh.jobs.personio.de/job/2798369?#apply")
	if err != nil {
		t.Fatal(err)
	}
	if form.Provider != ProviderPersonio || form.Board != "getpress-gmbh" || form.JobID != "2798369" {
		t.Fatalf("form = %+v", form)
	}
	var names []string
	byName := map[string]Field{}
	for _, field := range form.Fields {
		names = append(names, field.Name)
		byName[field.Name] = field
	}
	want := "first_name last_name email available_from custom_attribute_4441709 custom_attribute_9 custom_attribute_11 document:cv document:cover_letter document:other"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("fields = %s\nwant     %s", got, want)
	}
	checks := []struct {
		name, label, fieldType, role string
		required                     bool
	}{
		// Terse standard labels are named the way the answer resolver knows.
		{"first_name", "First name", TypeText, RoleQuestion, true},
		{"last_name", "Last name", TypeText, RoleQuestion, true},
		{"custom_attribute_4441709", "Hast du einen festen Wohnsitz in Deutschland?", TypeSelect, RoleQuestion, false},
		{"custom_attribute_9", "Which tools do you use?", TypeMultiSelect, RoleQuestion, false},
		{"custom_attribute_11", "I agree to the privacy policy", TypeSelect, RoleDeclaration, true},
		{"document:cv", "CV", TypeFile, RoleResume, true},
		{"document:cover_letter", "Cover letter", TypeFile, RoleCoverLetter, false},
		// Any other document is the applicant's own upload.
		{"document:other", "Other", TypeFile, RoleQuestion, false},
	}
	for _, c := range checks {
		field := byName[c.name]
		if field.Label != c.label || field.Type != c.fieldType || field.Role != c.role || field.Required != c.required {
			t.Errorf("%s = %+v, want %q %s %s %v", c.name, field, c.label, c.fieldType, c.role, c.required)
		}
	}
	if got := strings.Join(byName["custom_attribute_4441709"].Options, "|"); got != "Ja|Nein|Noch nicht, aber in Kürze" {
		t.Errorf("options should keep the page's order, got %s", got)
	}
	if got := strings.Join(byName["custom_attribute_9"].Options, "|"); got != "Go|Kubernetes" {
		t.Errorf("options should keep the page's order, not their ids', got %s", got)
	}
	if !strings.Contains(strings.Join(form.Skipped, "|"), "What is your gender?") {
		t.Errorf("a protected question must be skipped, skipped = %v", form.Skipped)
	}
}

func TestPersonioJobGoneIsNotFound(t *testing.T) {
	reader := personioReader(t, http.NotFound)
	if _, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a 404 for the job should be ErrNotFound, got %v", err)
	}
}

// Personio sends a company it no longer hosts to personio.com: no postings.
// The home page itself is not requested; the redirect says enough.
func TestPersonioCompanyGoneIsNotFound(t *testing.T) {
	for _, home := range []string{"https://www.personio.com/", "https://personio.de/de/"} {
		hops := 0
		reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			hops++
			if r.URL.Path == "/job/42/apply" {
				http.Redirect(w, r, "/careers", http.StatusFound)
				return
			}
			http.Redirect(w, r, home, http.StatusTemporaryRedirect)
		})
		if _, err := reader.Fetch(context.Background(), "https://gone-gmbh.jobs.personio.de/job/42"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: a career site redirected to Personio's home page should be ErrNotFound, got %v", home, err)
		}
		if hops != 2 {
			t.Errorf("%s: the hop within the career site should be followed, got %d requests", home, hops)
		}
	}
}

// A redirect off Personio's career sites is never requested, even when the
// page there carries a form, and leaves the form unread rather than the job
// closed.
func TestPersonioRedirectOffTheCareerSiteIsNotFollowed(t *testing.T) {
	requests := 0
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Write([]byte(personioPage(t, personioFormJSON)))
	}))
	defer forbidden.Close()
	for _, target := range []string{forbidden.URL + "/job/42/apply", forbidden.URL + "/", "https://www.personio.com/pricing/"} {
		reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target, http.StatusFound)
		})
		form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
			t.Errorf("%s: want the form unread, got %v (%d fields)", target, err, len(form.Fields))
		}
	}
	if requests != 0 {
		t.Fatalf("the forbidden target received %d requests, want 0", requests)
	}
}

// A redirect within the career site is followed and the form read there.
func TestPersonioRedirectWithinTheCareerSiteIsFollowed(t *testing.T) {
	reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/job/42/apply" {
			http.Redirect(w, r, "/job/42/apply/en", http.StatusMovedPermanently)
			return
		}
		w.Write([]byte(personioPage(t, personioFormJSON)))
	})
	form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
	if err != nil || len(form.Fields) == 0 {
		t.Fatalf("the form behind a redirect within the site should be read, got %v (%+v)", err, form)
	}
}

// Only the statuses Go's client follows can be a redirect the guard stopped.
// Any other 3xx pointing at Personio's home page leaves the form unread, not
// the job closed, and its body is never read as a form.
func TestPersonioUnfollowedRedirectStatusIsUnread(t *testing.T) {
	for _, status := range []int{http.StatusMultipleChoices, http.StatusNotModified, http.StatusUseProxy, 306, 399} {
		reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://www.personio.com/")
			w.WriteHeader(status)
			w.Write([]byte(personioPage(t, personioFormJSON)))
		})
		form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
			t.Errorf("%d: want the form unread, got %v (%d fields)", status, err, len(form.Fields))
		}
	}
}

// A stopped redirect's body is no form, even when it carries one.
func TestPersonioRedirectBodyIsNotParsed(t *testing.T) {
	reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://elsewhere.example/job/42/apply")
		w.WriteHeader(http.StatusFound)
		w.Write([]byte(personioPage(t, personioFormJSON)))
	})
	form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
	if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
		t.Fatalf("want the form unread, got %v (%d fields)", err, len(form.Fields))
	}
}

// Personio's home page counts only over HTTPS on the default port.
func TestPersonioHomepageOtherSchemeOrPortIsUnread(t *testing.T) {
	for _, home := range []string{
		"ftp://www.personio.com/", "http://www.personio.com/", "https://www.personio.com:8443/",
		"https://www.personio.com:443/", "https://user@www.personio.com/",
	} {
		reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, home, http.StatusFound)
		})
		_, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: want the form unread, got %v", home, err)
		}
	}
}

// A hop within the career site is followed, and a later hop off it is still
// never requested.
func TestPersonioForbiddenHopAfterAllowedHopIsNotRequested(t *testing.T) {
	requests := 0
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Write([]byte(personioPage(t, personioFormJSON)))
	}))
	defer forbidden.Close()
	hops := 0
	reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
		hops++
		if r.URL.Path == "/job/42/apply" {
			http.Redirect(w, r, "/job/42/apply/en", http.StatusFound)
			return
		}
		http.Redirect(w, r, forbidden.URL+"/job/42/apply", http.StatusFound)
	})
	form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
	if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
		t.Errorf("want the form unread, got %v (%d fields)", err, len(form.Fields))
	}
	if hops != 2 {
		t.Errorf("the hop within the career site should be followed, got %d requests", hops)
	}
	if requests != 0 {
		t.Fatalf("the forbidden target received %d requests, want 0", requests)
	}
}

// The guard is set on a copy: the reader's own client keeps its policy.
func TestPersonioGuardLeavesTheReaderClientAlone(t *testing.T) {
	reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
	})
	own := errors.New("the reader's own policy")
	reader.client.CheckRedirect = func(*http.Request, []*http.Request) error { return own }
	if _, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42"); errors.Is(err, own) {
		t.Fatalf("the Personio read used the reader's own redirect policy: %v", err)
	}
	if reader.client.CheckRedirect == nil || reader.client.CheckRedirect(nil, nil) != own {
		t.Fatal("the reader's client lost its own redirect policy")
	}
}

func TestPersonioSiteIsTheRedirectBoundary(t *testing.T) {
	reader := NewReader()
	for link, want := range map[string]bool{
		"https://acme.jobs.personio.de/job/42/apply":  true,
		"https://Acme-GmbH.jobs.personio.com/job/1":   true,
		"http://acme.jobs.personio.de/job/42/apply":   false,
		"https://acme.jobs.personio.de:8443/job/42":   false,
		"https://acme.jobs.personio.de:443/job/42":    false,
		"https://user@acme.jobs.personio.de/job/42":   false,
		"https://user:pw@acme.jobs.personio.de/":      false,
		"https://acme.jobs.personio.de./job/42":       false,
		"https://\u212Aatz.jobs.personio.de/job/42":   false, // Kelvin sign folds to "k"
		"https://acme.jobs.person\u0130o.de/job/42":   false, // dotted capital I
		"https://acme.jobs.pers\u043Enio.de/job/42":   false, // Cyrillic o
		"https://www.personio.com/":                   false,
		"https://acme.jobs.personio.de.evil.example/": false,
		"http://127.0.0.1/job/42/apply":               false,
	} {
		parsed, err := url.Parse(link)
		if err != nil {
			t.Fatalf("%s: %v", link, err)
		}
		if got := reader.personioSite(parsed); got != want {
			t.Errorf("personioSite(%s) = %v, want %v", link, got, want)
		}
	}
}

// A page that no longer carries the form says nothing about the job.
func TestPersonioPageWithoutTheFormIsUnreadable(t *testing.T) {
	answers := map[string]http.HandlerFunc{
		"no form": func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(personioPage(t, `{"other":1}`))) },
		"plain page": func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte("<html><body>Apply</body></html>"))
		},
		"server error": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) },
	}
	for name, handler := range answers {
		form, err := personioReader(t, handler).Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnsupported) || form.Provider != ProviderPersonio {
			t.Errorf("%s: want the form unread, got %v (%+v)", name, err, form)
		}
	}
}

// realPersonioChunks is written the way a real /apply page streams its data:
// JSON string literals with \" and \n escapes and literal UTF-8, a talent-pool
// form ahead of the application form, and undefined values as "$undefined".
const realPersonioChunks = `<script>self.__next_f.push([1,"0:{\"P\":null}\n"])</script>` +
	`<script>self.__next_f.push([1,"12:[\"$\",\"$L9\",null,{\"form\":{\"fields\":[{\"name\":\"email\",\"label\":\"Email\",\"required\":true,\"type\":\"text\",\"options\":null,\"sortOrder\":0}]}}]\n"])</script>` +
	`<script>self.__next_f.push([1,"1a:[\"$\",\"div\",null,{\"children\":[\"$\",\"$L1c\",null,{\"form\":{\"fields\":[{\"name\":\"first_name\",\"label\":\"First\",\"required\":true,\"type\":\"text\",\"options\":null,\"sortOrder\":0},` +
	`{\"name\":\"custom_attribute_1\",\"label\":\"Hast du einen Wohnsitz in Deutschland?\",\"required\":\"$undefined\",\"type\":\"option\",\"options\":{\"custom_option_2\":\"Ja\",\"custom_option_1\":\"Noch nicht, aber in Kürze\",\"custom_option_3\":\"$undefined\"},\"sortOrder\":1},"])</script>` +
	`<script>self.__next_f.push([1,"{\"name\":\"custom_attribute_2\",\"label\":\"$undefined\",\"required\":false,\"type\":\"text\",\"options\":null,\"sortOrder\":2}],` +
	`\"documentCategories\":[{\"name\":\"cv\",\"label\":\"CV\",\"required\":true,\"sortOrder\":0}]},\"jobId\":2798369}]}]\n"])</script>`

func TestPersonioReadsARealPagesEscapingAndPicksTheApplicationForm(t *testing.T) {
	form, ok := personioFormIn([]byte("<html><body>" + realPersonioChunks + "</body></html>"))
	if !ok {
		t.Fatal("the application form should be found")
	}
	if len(form.DocumentCategories) != 1 || len(form.Fields) != 3 {
		t.Fatalf("the talent-pool form was read instead of the application form: %+v", form)
	}
	converted := convertPersonio(form, Form{Provider: ProviderPersonio})
	var names []string
	for _, field := range converted.Fields {
		names = append(names, field.Name)
	}
	// The field whose label is undefined is left out; the others read.
	if got := strings.Join(names, " "); got != "first_name custom_attribute_1 document:cv" {
		t.Errorf("fields = %s", got)
	}
	residence := converted.Fields[1]
	if residence.Required || strings.Join(residence.Options, "|") != "Ja|Noch nicht, aber in Kürze" {
		t.Errorf("an undefined required flag reads as optional and undefined options are dropped, got %+v", residence)
	}
}

func TestPersonioUndecodableChunkLeavesTheFormUnread(t *testing.T) {
	broken := strings.Replace(realPersonioChunks, `{\"P\":null}`, `{\"P\":\x3c}`, 1)
	if _, ok := personioFormIn([]byte(broken)); ok {
		t.Fatal("a chunk that does not decode must not leave a silent hole in the form")
	}
}

func TestPersonioSiteGoneOnlyForCareerSiteLinks(t *testing.T) {
	home, _ := url.Parse("https://www.personio.com/")
	elsewhere, _ := url.Parse("https://acme.jobs.personio.de/job/42")
	cases := []struct {
		link  string
		final *url.URL
		want  bool
	}{
		{"https://acme.jobs.personio.de/job/42", home, true},
		{"https://acme.jobs.personio.de/job/42", elsewhere, false},
		// Someone linking to Personio's own site is not a career site gone.
		{"https://www.personio.com/", home, false},
		{"https://example.com/careers", home, false},
	}
	for _, c := range cases {
		if got := PersonioSiteGone(c.link, c.final); got != c.want {
			t.Errorf("PersonioSiteGone(%s, %s) = %v, want %v", c.link, c.final, got, c.want)
		}
	}
}

// Only Personio's own home page means the company is gone; any other page
// a request ends on leaves the job alone.
func TestPersonioHomepageMeansTheCompanyIsGone(t *testing.T) {
	for link, want := range map[string]bool{
		"https://personio.com/":                      true,
		"https://www.personio.de/de/":                true,
		"https://www.personio.com/en-gb":             true,
		"https://www.personio.com/pricing/":          false,
		"https://status.personio.com/":               false,
		"https://acme.jobs.personio.de/job/42/apply": false,
		"https://personio.com.evil.example/":         false,
	} {
		parsed, _ := url.Parse(link)
		if got := personioHomepage(parsed); got != want {
			t.Errorf("personioHomepage(%s) = %v, want %v", link, got, want)
		}
	}
}

func TestPersonioOptionsKeepTheirOrder(t *testing.T) {
	cases := map[string]string{
		`{"b":"Second?","a":"First?"}`: "Second?|First?",
		`["One","Two"]`:                "One|Two",
		`null`:                         "",
		``:                             "",
		`{"a":""}`:                     "",
	}
	for raw, want := range cases {
		if got := strings.Join(personioOptions(json.RawMessage(raw)), "|"); got != want {
			t.Errorf("personioOptions(%s) = %q, want %q", raw, got, want)
		}
	}
}

// Nine redirects within the career site are followed to the form; the tenth
// hop is refused before it is requested.
func TestPersonioRedirectCutoff(t *testing.T) {
	for _, chain := range []int{9, 10} {
		requests := map[string]int{}
		reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			requests[r.URL.Path]++
			hop := 0
			if r.URL.Path != "/job/42/apply" {
				if _, err := fmt.Sscanf(r.URL.Path, "/r/%d", &hop); err != nil {
					http.NotFound(w, r)
					return
				}
			}
			if hop < chain {
				http.Redirect(w, r, fmt.Sprintf("/r/%d", hop+1), http.StatusFound)
				return
			}
			w.Write([]byte(personioPage(t, personioFormJSON)))
		})
		form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		if requests["/r/9"] != 1 {
			t.Errorf("chain of %d: the ninth hop should be requested once, got %d", chain, requests["/r/9"])
		}
		if chain == 9 {
			if err != nil || len(form.Fields) == 0 {
				t.Errorf("nine redirects within the site should reach the form, got %v (%d fields)", err, len(form.Fields))
			}
			continue
		}
		if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
			t.Errorf("a tenth redirect should leave the form unread, got %v (%d fields)", err, len(form.Fields))
		}
		if requests["/r/10"] != 0 {
			t.Errorf("the tenth hop's target received %d requests, want 0", requests["/r/10"])
		}
	}
}

// A redirect whose Location is missing, empty or unparseable leaves the form
// unread and is not followed anywhere.
func TestPersonioRedirectWithoutAUsableLocationIsUnread(t *testing.T) {
	for name, location := range map[string][]string{
		"missing":    nil,
		"empty":      {""},
		"bad escape": {"https://acme.jobs.personio.de/job/%zz"},
		"bad port":   {"https://acme.jobs.personio.de:port/job/42/apply"},
	} {
		requests := 0
		reader := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			requests++
			if location != nil {
				w.Header()["Location"] = location
			}
			w.WriteHeader(http.StatusFound)
			w.Write([]byte(personioPage(t, personioFormJSON)))
		})
		form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
			t.Errorf("%s: want the form unread, got %v (%d fields)", name, err, len(form.Fields))
		}
		if requests != 1 {
			t.Errorf("%s: want only the first request, got %d", name, requests)
		}
	}
}

// Every status the client follows is judged the same way: Personio's home page
// means the company is gone, and a forbidden host is never requested.
func TestPersonioEveryFollowedStatusIsGuarded(t *testing.T) {
	requests := 0
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Write([]byte(personioPage(t, personioFormJSON)))
	}))
	defer forbidden.Close()
	statuses := []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect}
	for _, status := range statuses {
		home := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://www.personio.com/", status)
		})
		if _, err := home.Fetch(context.Background(), "https://gone-gmbh.jobs.personio.de/job/42"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%d to Personio's home page: want ErrNotFound, got %v", status, err)
		}
		away := personioReader(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, forbidden.URL+"/job/42/apply", status)
		})
		form, err := away.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
			t.Errorf("%d to a forbidden host: want the form unread, got %v (%d fields)", status, err, len(form.Fields))
		}
	}
	if requests != 0 {
		t.Fatalf("the forbidden target received %d requests, want 0", requests)
	}
}

// personioTransport answers for real hostnames inside the process and records
// every request it is given, so the production boundary (no test origin) is
// exercised without a request leaving the machine.
type personioTransport struct {
	page     string
	answers  map[string]string // host+path to a Location, or "" for the form
	requests []*url.URL
}

func (p *personioTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	p.requests = append(p.requests, request.URL)
	response := &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: request}
	location, ok := p.answers[request.URL.Host+request.URL.Path]
	switch {
	case ok && location != "":
		response.StatusCode = http.StatusFound
		response.Header.Set("Location", location)
	case ok:
		response.StatusCode = http.StatusOK
		response.Body = io.NopCloser(strings.NewReader(p.page))
	}
	return response, nil
}

// Without a test origin, the guard judges each hop on its resolved URL: a hop
// between two career sites is followed, relative Locations resolve against the
// page, and neither Personio's home page nor another host is ever requested.
func TestPersonioProductionRedirectBoundary(t *testing.T) {
	const start = "acme.jobs.personio.de/job/42/apply"
	cases := []struct {
		name, location string
		want           string // "form", "gone" or "unread"
		reached        string // host+path that serves the form
	}{
		{"cross-host career site", "https://acme-gmbh.jobs.personio.com/job/42/apply", "form", "acme-gmbh.jobs.personio.com/job/42/apply"},
		{"protocol-relative career site", "//acme-gmbh.jobs.personio.de/job/42/apply", "form", "acme-gmbh.jobs.personio.de/job/42/apply"},
		{"path-relative", "apply/en", "form", "acme.jobs.personio.de/job/42/apply/en"},
		{"root-relative", "/job/42/apply/en", "form", "acme.jobs.personio.de/job/42/apply/en"},
		{"protocol-relative elsewhere", "//evil.example/x", "unread", "evil.example/x"},
		{"protocol-relative home page", "//www.personio.com/", "gone", ""},
		{"home page", "https://www.personio.com/", "gone", ""},
		{"localised home page", "https://personio.de/de/", "gone", ""},
		{"home page over http", "http://www.personio.de/", "unread", ""},
	}
	for _, c := range cases {
		fake := &personioTransport{page: personioPage(t, personioFormJSON), answers: map[string]string{
			start: c.location, "www.personio.com/": "", "personio.de/de/": "", "www.personio.de/": "",
		}}
		if c.reached != "" {
			fake.answers[c.reached] = ""
		}
		reader := &Reader{client: &http.Client{Transport: fake}}
		form, err := reader.Fetch(context.Background(), "https://acme.jobs.personio.de/job/42")
		switch c.want {
		case "form":
			if err != nil || len(form.Fields) == 0 {
				t.Errorf("%s: the form should be read, got %v (%d fields)", c.name, err, len(form.Fields))
			}
		case "gone":
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("%s: want ErrNotFound, got %v", c.name, err)
			}
		default:
			if err == nil || errors.Is(err, ErrNotFound) || len(form.Fields) != 0 {
				t.Errorf("%s: want the form unread, got %v (%d fields)", c.name, err, len(form.Fields))
			}
		}
		var seen []string
		for _, requested := range fake.requests {
			seen = append(seen, requested.Host+requested.Path)
			switch strings.ToLower(requested.Hostname()) {
			case "personio.com", "www.personio.com", "personio.de", "www.personio.de", "evil.example":
				t.Errorf("%s: %s was requested", c.name, requested)
			}
			if requested.Scheme != "https" {
				t.Errorf("%s: %s was requested without HTTPS", c.name, requested)
			}
		}
		want := []string{start}
		if c.want == "form" {
			want = append(want, c.reached)
		}
		if strings.Join(seen, " ") != strings.Join(want, " ") {
			t.Errorf("%s: requested %v, want %v", c.name, seen, want)
		}
	}
}
