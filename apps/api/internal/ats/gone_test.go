package ats

import (
	"net/url"
	"testing"
)

func TestGreenhouseClosedWantsItsOwnBoard(t *testing.T) {
	for page, want := range map[string]bool{
		"https://job-boards.greenhouse.io/acme?error=true":                             true,
		"https://boards.eu.greenhouse.io/acme?error=true":                              true,
		"https://Boards.Greenhouse.IO/acme?error=true":                                 true,
		"https://greenhouse.io/acme?error=true":                                        true,
		"https://job-boards.greenhouse.io/acme/?error=true":                            true,
		"https://job-boards.greenhouse.io/acme/jobs/123?error=true":                    false,
		"https://job-boards.greenhouse.io/embed/job_app?for=acme&token=123&error=true": false,
		"https://job-boards.greenhouse.io/embed/job_board?for=acme&error=true":         true,
		"https://job-boards.greenhouse.io/embed/job_board?for=&error=true":             false,
		"https://job-boards.greenhouse.io/?error=true":                                 false,
		"https://job-boards.greenhouse.io/acme?error=false":                            false,
		"https://job-boards.greenhouse.io/acme":                                        false,
		"https://notgreenhouse.io/acme?error=true":                                     false,
		"https://boards.notgreenhouse.io/acme?error=true":                              false,
		"https://greenhouse.io.example.com/acme?error=true":                            false,
		"https://example.com/greenhouse.io?error=true":                                 false,
		"http://job-boards.greenhouse.io/acme?error=true":                              false,
		"https://job-boards.greenhouse.io:8443/acme?error=true":                        false,
		"https://user@job-boards.greenhouse.io/acme?error=true":                        false,
	} {
		parsed, err := url.Parse(page)
		if err != nil {
			t.Fatal(err)
		}
		if got := GreenhouseClosed(parsed); got != want {
			t.Errorf("GreenhouseClosed(%s) = %v, want %v", page, got, want)
		}
	}
	if GreenhouseClosed(nil) {
		t.Error("no page is no evidence")
	}
}

func TestAskPostingNormalisesOnlyCareerSites(t *testing.T) {
	for link, want := range map[string]string{
		"https://acme.jobs.personio.de/job/42?language=de": "https://acme.jobs.personio.de/job/42?language=de",
		" http://user@acme.jobs.personio.com/job/42 ":      "https://acme.jobs.personio.com/job/42",
		"http://acme.jobs.personio.com:8080/job/42":        "http://acme.jobs.personio.com:8080/job/42",
		// Any other link is asked as it is.
		"https://www.personio.com/":                       "https://www.personio.com/",
		"https://jobs.personio.de/job/42":                 "https://jobs.personio.de/job/42",
		"http://acme.jobs.personio.de.example.com/job/42": "http://acme.jobs.personio.de.example.com/job/42",
		"http://acme.jobs.notpersonio.de/job/42":          "http://acme.jobs.notpersonio.de/job/42",
		"http://acme.jobs.person\u0131o.de/job/42":        "http://acme.jobs.person\u0131o.de/job/42",
		"https://careers.example.com/?gh_jid=123":         "https://boards.greenhouse.io/embed/job_app?token=123",
		"": "",
	} {
		if got, _ := AskPosting(link); got != want {
			t.Errorf("AskPosting(%q) asks %q, want %q", link, got, want)
		}
	}
}
