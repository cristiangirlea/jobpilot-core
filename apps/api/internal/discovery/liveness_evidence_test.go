package discovery

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobpilot/core/api/internal/ats"
)

// answers stands in for the internet: a URL without its query to a status, or
// to the address it redirects to.
type answers struct {
	status map[string]int
	to     map[string]string
	body   map[string]string
	code   int // the redirects' status, 302 if unset
	asked  []string
}

func (a *answers) RoundTrip(r *http.Request) (*http.Response, error) {
	page := *r.URL
	page.RawQuery = ""
	a.asked = append(a.asked, page.String())
	w := httptest.NewRecorder()
	if to, ok := a.to[page.String()]; ok {
		w.Header().Set("Location", to)
		w.WriteHeader(cmp.Or(a.code, http.StatusFound))
	} else if status, ok := a.status[page.String()]; ok {
		w.WriteHeader(status)
	} else {
		_, _ = io.WriteString(w, cmp.Or(a.body[page.String()], "<h1>A page</h1>"))
	}
	res := w.Result()
	res.Request = r
	return res, nil
}

// The link check and the form reader are sent the same answers for a Personio
// job and must agree on whether it is gone.
func TestTheLinkCheckAndTheReaderAgreeOnPersonio(t *testing.T) {
	const link = "https://acme.jobs.personio.de/job/42"
	for _, tc := range []struct {
		name   string
		status int
		to     string
		closed bool
	}{
		{"not found", 404, "", true},
		{"gone", 410, "", true},
		{"a live page", 200, "", false},
		{"bot protection", 403, "", false},
		{"rate limited", 429, "", false},
		{"a server error", 503, "", false},
		{"Personio's home page", 0, "https://www.personio.com/", true},
		{"its home page in a language", 0, "https://personio.de/de/", true},
		{"a missing page on another career site", 0, "https://acme-gmbh.jobs.personio.com/missing", true},
		{"the home page over HTTP", 0, "http://www.personio.com/", false},
		{"the home page on a port", 0, "https://www.personio.com:8443/", false},
		{"the home page with user info", 0, "https://user@www.personio.com/", false},
		{"another page of Personio", 0, "https://www.personio.com/pricing/", false},
		{"a look-alike home page", 0, "https://www.personio.com.example.com/", false},
		{"a missing page elsewhere", 0, "https://elsewhere.example/missing", false},
		{"the home page by way of elsewhere", 0, "https://elsewhere.example/home", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			web := func() *answers {
				a := &answers{status: map[string]int{"https://acme-gmbh.jobs.personio.com/missing": 404, "https://elsewhere.example/missing": 404},
					to: map[string]string{"https://elsewhere.example/home": "https://www.personio.com/"}}
				for _, page := range []string{link, link + "/apply"} {
					if tc.to != "" {
						a.to[page] = tc.to
					} else {
						a.status[page] = tc.status
					}
				}
				return a
			}
			_, err := ats.NewReader().WithClient(&http.Client{Transport: web()}).Fetch(context.Background(), link)
			if got := errors.Is(err, ats.ErrNotFound); got != tc.closed {
				t.Errorf("the reader: gone=%v (%v), want %v", got, err, tc.closed)
			}
			a := web()
			checker := NewLinkChecker(true)
			checker.client.Transport = a
			closed, reason, _, err := checker.Check(context.Background(), link, "")
			if err != nil || closed != tc.closed || (reason != "") != closed {
				t.Errorf("the link check: closed=%v %q (%v), want %v", closed, reason, err, tc.closed)
			}
			for _, asked := range a.asked {
				if !strings.Contains(asked, ".jobs.personio.") {
					t.Errorf("the link check asked %s, off the career sites", asked)
				}
			}
		})
	}
}

// A career site is asked over HTTPS, however its link is written. A link with a
// port is no career site's to either: the reader asks nothing, and the link
// check asks the link as any other.
func TestAPersonioLinkIsAskedAsTheReaderAsksIt(t *testing.T) {
	const link, page = "http://user@acme.jobs.personio.de/job/42", "https://acme.jobs.personio.de/job/42"
	for status, want := range map[int]bool{404: true, 200: false} {
		reader := &answers{status: map[string]int{page + "/apply": status}}
		if _, err := ats.NewReader().WithClient(&http.Client{Transport: reader}).Fetch(context.Background(), link); errors.Is(err, ats.ErrNotFound) != want {
			t.Errorf("%d, the reader: %v, want gone=%v", status, err, want)
		}
		check := &answers{status: map[string]int{page: status, link: 404}}
		checker := NewLinkChecker(true)
		checker.client.Transport = check
		if closed, _, _, err := checker.Check(context.Background(), link, ""); err != nil || closed != want {
			t.Errorf("%d, the link check: closed=%v (%v), want %v", status, closed, err, want)
		}
		if len(reader.asked) != 1 || reader.asked[0] != page+"/apply" || len(check.asked) != 1 || check.asked[0] != page {
			t.Errorf("asked %v and %v", reader.asked, check.asked)
		}
	}
	const ported = "https://acme.jobs.personio.de:8443/job/42"
	web := &answers{to: map[string]string{ported: "https://www.personio.com/"}}
	if _, err := ats.NewReader().WithClient(&http.Client{Transport: web}).Fetch(context.Background(), ported); !errors.Is(err, ats.ErrUnsupported) || len(web.asked) != 0 {
		t.Errorf("the reader on a link with a port: %v, asked %v", err, web.asked)
	}
	checker := NewLinkChecker(true)
	checker.client.Transport = web
	if closed, _, _, err := checker.Check(context.Background(), ported, ""); err != nil || closed {
		t.Errorf("the link check on a link with a port: closed=%v (%v)", closed, err)
	}
}

// Both ask Greenhouse about a job that names no board, and judge its answer
// alike.
func TestTheLinkCheckAndTheReaderAgreeOnGreenhouse(t *testing.T) {
	const (
		link   = "https://careers.example.com/?gh_jid=123"
		asked  = "https://boards.greenhouse.io/embed/job_app"
		board  = "https://job-boards.greenhouse.io/acme"
		job    = board + "/jobs/123"
		api    = "https://boards-api.greenhouse.io/v1/boards/acme/jobs/123"
		failed = board + "?error=true"
	)
	for name, tc := range map[string]struct {
		code   int
		to     map[string]string
		status map[string]int
		closed bool
	}{
		"not found":                       {status: map[string]int{asked: 404}, closed: true},
		"gone":                            {status: map[string]int{asked: 410}, closed: true},
		"a server error":                  {status: map[string]int{asked: 502}},
		"no redirect":                     {},
		"its board with an error":         {to: map[string]string{asked: failed}, closed: true},
		"its embedded board":              {to: map[string]string{asked: "https://job-boards.greenhouse.io/embed/job_board?for=acme&error=true"}, closed: true},
		"a closed board that moves on":    {to: map[string]string{asked: failed, board: "https://careers.example.com/"}, closed: true},
		"a status nobody follows":         {code: 304, to: map[string]string{asked: failed}},
		"an error naming no board":        {to: map[string]string{asked: "https://job-boards.greenhouse.io/embed/job_board?for=&error=true"}},
		"a look-alike with an error":      {to: map[string]string{asked: "https://notgreenhouse.io/acme?error=true"}},
		"another job with an error":       {to: map[string]string{asked: board + "/jobs/999?error=true"}},
		"another job that is gone":        {to: map[string]string{asked: board + "/jobs/999"}, status: map[string]int{board + "/jobs/999": 404}},
		"a page elsewhere that is gone":   {to: map[string]string{asked: "https://elsewhere.example/x"}, status: map[string]int{"https://elsewhere.example/x": 404}},
		"a closed board by way elsewhere": {to: map[string]string{asked: "https://elsewhere.example/x", "https://elsewhere.example/x": failed}},
		"the job, open":                   {to: map[string]string{asked: job}},
		"the job, with an error":          {to: map[string]string{asked: job + "?error=true"}},
		"the job, gone":                   {to: map[string]string{asked: job}, status: map[string]int{job: 404, api: 404}, closed: true},
	} {
		web := &answers{status: tc.status, to: tc.to, code: tc.code}
		_, err := ats.NewReader().WithClient(&http.Client{Transport: web}).Fetch(context.Background(), link)
		if got := errors.Is(err, ats.ErrNotFound); got != tc.closed {
			t.Errorf("%s, the reader: gone=%v (%v), want %v", name, got, err, tc.closed)
		}
		checker := NewLinkChecker(true)
		checker.client.Transport = web
		if closed, _, _, err := checker.Check(context.Background(), link, ""); err != nil || closed != tc.closed {
			t.Errorf("%s, the link check: closed=%v (%v), want %v", name, closed, err, tc.closed)
		}
	}
}

// Where Greenhouse's page for a job and its board API disagree, each side goes by
// what it asks: the link check by the page an applicant sees, also where the
// closed board moves on, and the reader by the form it read.
func TestAPostingSentBackToItsBoardIsClosed(t *testing.T) {
	const job, board = "https://job-boards.greenhouse.io/acme/jobs/123", "https://job-boards.greenhouse.io/acme"
	checker := NewLinkChecker(true)
	checker.client.Transport = &answers{to: map[string]string{job: board + "?error=true", board: "https://careers.example.com/"}}
	if closed, reason, _, err := checker.Check(context.Background(), job, ""); err != nil || !closed || reason != ReasonBoard {
		t.Errorf("closed=%v %q (%v)", closed, reason, err)
	}
	const link, lookup = "https://careers.example.com/?gh_jid=123", "https://boards.greenhouse.io/embed/job_app"
	web := &answers{
		to:   map[string]string{lookup: job, job: board + "?error=true", board: "https://careers.example.com/"},
		body: map[string]string{"https://boards-api.greenhouse.io/v1/boards/acme/jobs/123": `{"id":123,"title":"Go Engineer","questions":[{"label":"First Name","required":true,"fields":[{"name":"first_name","type":"input_text"}]}]}`},
	}
	form, err := ats.NewReader().WithClient(&http.Client{Transport: web}).Fetch(context.Background(), link)
	if err != nil || len(form.Fields) != 1 {
		t.Errorf("the reader: %d fields (%v)", len(form.Fields), err)
	}
	checker.client.Transport = web
	if closed, reason, _, err := checker.Check(context.Background(), link, ""); err != nil || !closed || reason != ReasonBoard {
		t.Errorf("by way of the lookup: closed=%v %q (%v)", closed, reason, err)
	}
}
