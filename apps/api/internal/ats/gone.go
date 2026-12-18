package ats

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// What proves that a posting is gone. The form readers and the link check share
// these, so neither closes a job on an answer the other would leave open.

// Gone tells whether a status says that the page asked for no longer exists.
func Gone(status int) bool {
	return status == http.StatusNotFound || status == http.StatusGone
}

// GreenhouseClosed tells whether a page is the one Greenhouse sends a closed
// posting to: its board, with error=true. An error page that names no board
// says only that Greenhouse did not know what it was asked, and a posting's own
// page is not its board.
func GreenhouseClosed(page *url.URL) bool {
	if page == nil || !plainHTTPS(page) || page.Query().Get("error") != "true" {
		return false
	}
	host := strings.ToLower(page.Hostname())
	if host != "greenhouse.io" && !strings.HasSuffix(host, ".greenhouse.io") {
		return false
	}
	path := strings.Trim(page.Path, "/")
	if path == "embed/job_board" {
		return page.Query().Get("for") != ""
	}
	return path != "" && path != "embed" && !strings.Contains(path, "/")
}

// AskPosting tells how to ask whether a link's posting still exists: the page to
// request, and which redirects to follow. The response it ends on is for Gone
// and SentAway. Links to a Personio career site, and to a Greenhouse job that
// names no board, are asked as the form reader asks them; the reader takes no
// link with a port for a career site, so neither does this.
func AskPosting(link string) (page string, follow func(*http.Request, []*http.Request) error) {
	if jobID, ok := greenhouseJobID(link); ok {
		page, _ = GreenhouseLookup(link)
		return page, func(next *http.Request, via []*http.Request) error {
			if _, named := greenhouseBoardIn(next.URL, jobID); len(via) == 1 && !named {
				return http.ErrUseLastResponse
			}
			return followUntilClosed(next, via)
		}
	}
	if parsed, err := url.Parse(strings.TrimSpace(link)); err == nil && personioHost(parsed.Host) {
		parsed.Scheme, parsed.User = "https", nil
		return parsed.String(), func(next *http.Request, via []*http.Request) error {
			return followWithin(personioCareerPage, next, via)
		}
	}
	return link, followUntilClosed
}

// SentAway tells whether the redirect AskPosting stopped at closes the posting:
// Greenhouse sending it back to its board, or a Personio career site sending it
// to Personio's home page.
func SentAway(response *http.Response) bool {
	if personioCareerPage(response.Request.URL) {
		return personioGone(response)
	}
	location, ok := redirectedTo(response)
	return ok && GreenhouseClosed(location)
}

// followUntilClosed stops at a closed Greenhouse board, whatever it redirects to.
func followUntilClosed(next *http.Request, via []*http.Request) error {
	return followWithin(func(page *url.URL) bool { return !GreenhouseClosed(page) }, next, via)
}

// followWithin follows redirects to the pages site accepts; any other is not
// requested, and the redirect to it is the answer.
func followWithin(site func(*url.URL) bool, next *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !site(next.URL) {
		return http.ErrUseLastResponse
	}
	return nil
}

// redirectedTo reads where a response sends the client. A 3xx status Go's client
// never follows is no redirect.
func redirectedTo(response *http.Response) (*url.URL, bool) {
	switch response.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location, err := response.Location()
		return location, err == nil
	}
	return nil, false
}

// personioGone tells whether a career site sends to Personio's own home page, as
// Personio does with a company it no longer hosts: none of its postings exist. A
// redirect anywhere else says nothing about the job.
func personioGone(response *http.Response) bool {
	location, ok := redirectedTo(response)
	return ok && plainHTTPS(location) && personioHomepage(location)
}

func plainHTTPS(page *url.URL) bool {
	return page.Scheme == "https" && page.User == nil && page.Port() == ""
}
