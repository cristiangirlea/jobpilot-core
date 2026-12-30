package discovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/store"
)

// Why a job was closed, in words the job page shows as they are.
const (
	ReasonGone     = "its link now returns 410 Gone"
	ReasonNotFound = "its link now returns 404 Not Found"
	ReasonBoard    = "the employer's board no longer shows it"
	ReasonUnlisted = "it is no longer listed on the employer's board"
	// ReasonReposted closes an older copy of an opening a board reposted.
	// Seeing the old posting again does not reopen it.
	ReasonReposted = "a later posting of the same opening replaces it"
	// ReasonReported closes a posting that enough people reported gone when
	// its link could not confirm it.
	ReasonReported = store.ReasonReported
)

// LinkChecker tells whether a posting's link still leads to the posting, and
// where an aggregator's posting hands over to the employer.
type LinkChecker struct {
	client *http.Client
	// once makes a single request and reports a redirect instead of following
	// it, so the Location an aggregator names is read, not fetched.
	once *http.Client
}

// NewLinkChecker builds a checker. Links come from job feeds and from users,
// so unless allowPrivate is set the checker refuses to connect to loopback,
// private and link-local addresses. The check runs on the address being
// dialled, after DNS, so a public name that resolves inward is refused too.
// Tests set allowPrivate to reach httptest servers.
func NewLinkChecker(allowPrivate bool) *LinkChecker {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		dialer.Control = ats.RefusePrivate
	}
	transport := &http.Transport{Proxy: nil, DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second}
	return &LinkChecker{
		client: &http.Client{Transport: transport, Timeout: 20 * time.Second},
		once: &http.Client{Transport: transport, Timeout: 20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// Check fetches link and reports whether the posting called title has closed. Only a
// definite answer closes a job. Without one, problem says why in words for the
// user, and nothing is known: an error means "unknown", never "closed".
func (c *LinkChecker) Check(ctx context.Context, link, title string) (closed bool, reason, problem string, err error) {
	client := *c.client
	asked := link
	link, client.CheckRedirect = ats.AskPosting(link)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return false, "", "its link is not a web address", err
	}
	req.Header.Set("User-Agent", "JobPilot link check (self-hosted job tracker)")
	res, err := client.Do(req)
	if err != nil {
		return false, "", unreachable(err), err
	}
	defer res.Body.Close()
	page, readErr := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	closed, reason = closedBy(res.StatusCode, res.Request.URL)
	if !closed && ats.SentAway(res) {
		closed, reason = true, ReasonBoard
	}
	if !closed {
		problem = noAnswer(res, asked, title, page)
		if problem == "" && readErr != nil {
			problem = unreachable(readErr)
		}
	}
	return closed, reason, problem, nil
}

// noAnswer is why a response that does not close the posting does not show it
// either; empty when it does.
func noAnswer(res *http.Response, asked, job string, page []byte) string {
	title, text, password := readPage(page)
	// A page may offer a login beside its posting. One that asks for a password
	// or a proof of being human without naming the job shows no posting.
	job = plain(job)
	named := job != "" && strings.Contains(strings.ToLower(text), strings.ToLower(job))
	switch code := res.StatusCode; {
	case code == http.StatusUnauthorized || code < 300 && (signInTitle.MatchString(title) || sentToSignIn(asked, res.Request.URL) || !named && password):
		return "the site asks to sign in"
	case code < 300 && (challengeTitle.MatchString(title) || !named && challengeText.MatchString(text)):
		return "the site refuses automated checks"
	case code >= 200 && code < 300:
		return ""
	case code == http.StatusForbidden || code == 999:
		return "the site refuses automated checks"
	case code == http.StatusTooManyRequests:
		return "the site limits how often it may be asked"
	case code >= 500:
		return fmt.Sprintf("the site had an error (%d)", code)
	default:
		return fmt.Sprintf("the site gave no clear answer (%d)", code)
	}
}

// What pages that stand in for a posting are titled. A posting's own title may
// hold the same words, so each has to be all there is, or be set off.
var (
	signInTitle    = regexp.MustCompile(`(?i)^(please )?(sign[ -]?in|log[ -]?in)( required)?($| to | ?[|:·•–—-] )`)
	challengeTitle = regexp.MustCompile(`(?i)^(just a moment|attention required|access denied|pardon our interruption|security (check|verification)|(robot|bot|human|captcha) (check|verification)|captcha|are you (a robot|human)|(please )?verify(ing)?( that)? you are( a)? human)[.!? …]*($| ?[|:·•–—-] )`)
)

var challengeText = regexp.MustCompile(`(?i)(are you|(verify|confirm|prove)( that)? you( are|'re|’re))( a)? (human|(not )?a (ro)?bot)|javascript and cookies to continue|checking your browser|unusual traffic from your`)

func plain(text string) string { return strings.Join(strings.Fields(html.UnescapeString(text)), " ") }

// unshown are the elements whose content is read as text and that a browser
// running scripts does not show.
var unshown = []string{"title", "script", "style", "noscript", "iframe", "noembed", "noframes"}

// readPage returns a page's title, the text it shows, and whether it shows a
// field for a password. It reads tags as a browser does: a script, or another
// part not shown, that never ends in what was read hides the rest.
func readPage(page []byte) (title, text string, password bool) {
	var heading, shown strings.Builder
	titles, templates, inside := 0, 0, ""
	for tokens := html.NewTokenizer(bytes.NewReader(page)); ; {
		switch kind := tokens.Next(); kind {
		case html.ErrorToken:
			return plain(heading.String()), plain(shown.String()), password
		case html.TextToken:
			switch {
			case inside == "title" && titles == 1:
				heading.Write(tokens.Text())
			case templates == 0 && !slices.Contains(unshown, inside):
				shown.Write(tokens.Text())
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			shown.WriteByte(' ')
			tag := tokens.Token()
			if kind == html.EndTagToken {
				inside = ""
				if tag.Data == "template" && templates > 0 {
					templates--
				}
				continue
			}
			inside = tag.Data
			switch tag.Data {
			case "title":
				titles++
			case "template":
				templates++
			case "input":
				password = password || templates == 0 && slices.ContainsFunc(tag.Attr, func(a html.Attribute) bool {
					return a.Key == "type" && strings.EqualFold(strings.TrimSpace(a.Val), "password")
				})
			}
		}
	}
}

// sentToSignIn tells whether a link ended on a sign-in page it does not name itself.
func sentToSignIn(asked string, final *url.URL) bool {
	link, err := url.Parse(strings.TrimSpace(asked))
	return signIn(final.Path) && (err != nil || link.Path != final.Path)
}

// signIn tells whether a page is where a site sends visitors to sign in.
func signIn(path string) bool {
	for part := range strings.SplitSeq(strings.ToLower(path), "/") {
		switch strings.TrimSuffix(part, ".html") {
		case "login", "log-in", "signin", "sign-in", "authwall", "sso":
			return true
		}
	}
	return false
}

// unreachable puts a failed request into words. Its error names addresses, so
// it is not shown as it is.
func unreachable(err error) string {
	if network := net.Error(nil); errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout() {
		return "the site did not answer in time"
	}
	return "the site could not be reached"
}

// closedBy reads a final response. 404 and 410 are definite; so is Greenhouse
// sending a closed job back to its board with error=true. Everything else,
// including 403 from bot protection, 429 and 5xx, says nothing about the
// posting, and one flaky answer must not hide a live job.
func closedBy(status int, final *url.URL) (bool, string) {
	switch status {
	case http.StatusGone:
		return true, ReasonGone
	case http.StatusNotFound:
		return true, ReasonNotFound
	}
	if ats.GreenhouseClosed(final) {
		return true, ReasonBoard
	}
	return false, ""
}

// employerRedirects names the aggregators whose postings hand over to the
// employer through a redirect, and the path on the posting that does it.
// Arbeitnow's "<posting>/apply" answers 302 with the employer's application
// page. It still does after the posting closes, so the redirect says where to
// apply, never whether the job is open: liveness stays with Check. Remotive
// has no such address or API field, and its terms ask to link to its own page,
// so the employer behind one is never looked for.
var employerRedirects = map[string]string{"arbeitnow": "/apply"}

// RedirectsToEmployer reports whether a provider's postings can be followed to
// the employer's own application page.
func RedirectsToEmployer(provider string) bool {
	_, ok := employerRedirects[provider]
	return ok
}

// redirecting are the providers RedirectsToEmployer is true for.
func redirecting() []string { return slices.Collect(maps.Keys(employerRedirects)) }

// EmployerURL asks an aggregator where its posting applies. It makes one
// request and reads the redirect without following it. An empty answer means
// that it names no employer page, an error that it did not say; neither says
// anything about the posting.
func (c *LinkChecker) EmployerURL(ctx context.Context, provider, link string) (string, error) {
	suffix, ok := employerRedirects[provider]
	if !ok || strings.TrimSpace(link) == "" {
		return "", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(link, "/")+suffix, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "JobPilot link check (self-hosted job tracker)")
	res, err := c.once.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	switch code := res.StatusCode; {
	case code >= 400 && code != http.StatusNotFound && code != http.StatusGone:
		return "", fmt.Errorf("the aggregator answered %d", code)
	case code < 300 || code > 399:
		return "", nil
	}
	location, err := res.Location()
	if err != nil {
		return "", nil
	}
	return employerLink(location, provider), nil
}

// employerLink accepts a redirect target as the employer's page only when it
// is an http or https address off the aggregator. It is shown to the user as
// a link, so any other scheme is refused outright, and a redirect back onto
// the aggregator (a login page, say) is not an employer.
func employerLink(target *url.URL, provider string) string {
	if target == nil || (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" {
		return ""
	}
	for _, label := range strings.Split(strings.ToLower(target.Hostname()), ".") {
		if label == provider {
			return ""
		}
	}
	return target.String()
}
