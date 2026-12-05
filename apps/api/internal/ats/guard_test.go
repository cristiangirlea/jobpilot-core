package ats

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// boardReaders are the readers that ask a board's own API, each with a link
// it reads, the answer its API gives, and how a test puts a stub in the
// API's place.
var boardReaders = []struct {
	name, link, answer string
	point              func(*Reader, string)
}{
	{"Greenhouse", "https://boards.greenhouse.io/acme/jobs/123", greenhousePayload,
		func(r *Reader, base string) { r.WithGreenhouseBase(base) }},
	{"Ashby", "https://jobs.ashbyhq.com/acme/6afff2cc/application", ashbyPayload,
		func(r *Reader, base string) { r.WithAshbyBase(base) }},
	{"Recruitee", "https://acme.recruitee.com/o/backend-engineer", recruiteeOfferJSON,
		func(r *Reader, base string) { r.WithRecruiteeBase(base) }},
}

// A board's API that answers with a redirect to another origin is not
// followed there: the target would have served a readable form, and must not
// be asked at all.
func TestBoardRedirectToAnotherOriginIsNotRequested(t *testing.T) {
	for _, c := range boardReaders {
		for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			var hits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Write([]byte(c.answer))
			}))
			board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+r.URL.RequestURI(), status)
			}))
			reader := NewReader()
			c.point(reader, board.URL)
			_, err := reader.Fetch(context.Background(), c.link)
			board.Close()
			target.Close()
			if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnsupported) {
				t.Errorf("%s, %d: err = %v, want the form unread for now", c.name, status, err)
			}
			if hits.Load() != 0 {
				t.Errorf("%s, %d: the redirect target was asked %d times", c.name, status, hits.Load())
			}
		}
	}
}

// The boundary holds without a configured origin too: the reader's own client
// leaves a hop to another origin unrequested.
func TestBoardClientWithoutAConfiguredOriginKeepsToItsOrigin(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(greenhousePayload))
	}))
	defer target.Close()
	reader, board := testReader(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.RequestURI(), http.StatusFound)
	})
	var payload map[string]any
	err := reader.get(context.Background(), "", board.URL+"/v1/boards/acme/jobs/123", &payload)
	if err == nil || errors.Is(err, ErrNotFound) || hits.Load() != 0 {
		t.Fatalf("err = %v, the redirect target was asked %d times", err, hits.Load())
	}
}

func TestRefusePrivateCoversInwardRanges(t *testing.T) {
	for address, refused := range map[string]bool{
		"127.0.0.1": true, "10.1.2.3": true, "172.16.0.1": true, "192.168.1.1": true, "169.254.169.254": true,
		"0.0.0.0": true, "0.1.2.3": true, "100.64.0.1": true, "100.100.100.200": true, "100.127.255.255": true,
		"192.0.0.8": true, "198.18.0.1": true, "198.19.255.255": true, "240.0.0.1": true, "255.255.255.255": true,
		"224.0.0.1": true, "::1": true, "::": true, "fe80::1": true, "fc00::1": true, "fd12::1": true, "fec0::1": true,
		"ff02::1": true, "::ffff:127.0.0.1": true, "::ffff:10.0.0.1": true, "64:ff9b::a00:1": true,
		"64:ff9b:1::1": true, "2002:a00:1::1": true, "2001:0:a00:1::1": true, "::7f00:1": true,
		"64:ff9b::7f00:1": true, "64:ff9b::6464:c8c8": true, "64:ff9b::5db8:d822": false, "2003::1": false,
		"93.184.216.34": false, "100.63.255.255": false, "100.128.0.1": false, "198.17.255.255": false,
		"198.20.0.1": false, "192.0.1.1": false, "2606:2800:220:1::1": false, "2001:db9::1": false,
	} {
		err := RefusePrivate("tcp", net.JoinHostPort(address, "443"), nil)
		if (err != nil) != refused {
			t.Errorf("%s: refused = %v, want %v", address, err != nil, refused)
		}
	}
	if RefusePrivate("tcp", "not-an-address:443", nil) == nil {
		t.Error("an address that does not parse must be refused")
	}
}

// A redirect that stays on the board's origin is still followed.
func TestBoardRedirectWithinItsOriginIsFollowed(t *testing.T) {
	for _, c := range boardReaders {
		board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/moved") {
				http.Redirect(w, r, "/moved"+r.URL.RequestURI(), http.StatusTemporaryRedirect)
				return
			}
			w.Write([]byte(c.answer))
		}))
		reader := NewReader()
		c.point(reader, board.URL)
		form, err := reader.Fetch(context.Background(), c.link)
		board.Close()
		if err != nil || len(form.Fields) == 0 {
			t.Errorf("%s: form = %+v, err = %v", c.name, form, err)
		}
	}
}

func TestSameOriginIsTheRedirectBoundary(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://boards-api.greenhouse.io/v1/boards/acme/jobs/1", nil)
	for target, follow := range map[string]bool{
		"https://boards-api.greenhouse.io/v1/elsewhere":      true,
		"http://boards-api.greenhouse.io/v1/elsewhere":       false,
		"https://boards-api.greenhouse.io:8443/v1/elsewhere": false,
		"https://user@boards-api.greenhouse.io/v1/elsewhere": false,
		"https://boards-api.greenhouse.io.example.test/v1":   false,
		"https://example.test/v1/boards/acme/jobs/1":         false,
		"https://127.0.0.1/v1/boards/acme/jobs/1":            false,
	} {
		next, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := sameOrigin(next, []*http.Request{first}) == nil; got != follow {
			t.Errorf("%s: followed = %v, want %v", target, got, follow)
		}
	}
	next, _ := http.NewRequest(http.MethodGet, "https://boards-api.greenhouse.io/v1/again", nil)
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = first
	}
	if sameOrigin(next, via) == nil {
		t.Error("a tenth redirect must not be followed")
	}
}

// Every reader's own host is dialled only at a public address. The reader's
// dialer is used as it is, with the address a name would resolve to swapped
// for a local listener's, as a DNS answer pointing inward would do.
func TestReadersRefuseAHostThatResolvesToAPrivateAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var accepted atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			conn.Close()
		}
	}()

	for name, link := range map[string]string{
		"Greenhouse":                     "https://boards.greenhouse.io/acme/jobs/123",
		"Greenhouse on an employer site": "https://careers.example.com/?gh_jid=123",
		"Ashby":                          "https://jobs.ashbyhq.com/acme/6afff2cc/application",
		"Recruitee":                      "https://acme.recruitee.com/o/backend-engineer",
		"Recruitee on an employer site":  "https://careers.example.com/o/backend-engineer",
		"Personio":                       "https://acme.jobs.personio.de/job/42",
	} {
		reader := NewReader()
		inward := func(client *http.Client) *http.Client {
			transport := client.Transport.(*http.Transport).Clone()
			dial := transport.DialContext
			transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dial(ctx, network, listener.Addr().String())
			}
			return &http.Client{Timeout: client.Timeout, Transport: transport}
		}
		reader.client = inward(reader.client)
		reader.public = inward(reader.publicClient())
		_, err := reader.Fetch(context.Background(), link)
		if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "private address") {
			t.Errorf("%s: err = %v, want the connection refused as private", name, err)
		}
	}
	if accepted.Load() != 0 {
		t.Fatalf("a private address was dialled %d times", accepted.Load())
	}
}

// An origin from configuration may be local: that is how a test stack serves
// the boards itself.
func TestConfiguredOriginMayBeLocal(t *testing.T) {
	for _, c := range boardReaders {
		board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(c.answer))
		}))
		reader := NewReader()
		c.point(reader, board.URL)
		form, err := reader.Fetch(context.Background(), c.link)
		board.Close()
		if err != nil || len(form.Fields) == 0 {
			t.Errorf("%s: form = %+v, err = %v", c.name, form, err)
		}
	}
}
