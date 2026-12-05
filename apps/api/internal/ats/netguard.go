package ats

import (
	"fmt"
	"net"
	"net/http"
	"syscall"
	"time"
)

// inward are ranges the standard library's checks leave out that still lead
// off the public internet: "this network", carrier-grade NAT (which cloud
// metadata services and overlay networks use), protocol assignments, the
// benchmarking range, addresses that embed an IPv4 one (IPv4-compatible,
// local NAT64, 6to4, Teredo) and the old site-local range.
var inward = func() []*net.IPNet {
	var ranges []*net.IPNet
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4",
		"::/96", "64:ff9b:1::/48", "2001::/32", "2002::/16", "fec0::/10"} {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err)
		}
		ranges = append(ranges, network)
	}
	return ranges
}()

var nat64 = &net.IPNet{IP: net.ParseIP("64:ff9b::"), Mask: net.CIDRMask(96, 128)}

// RefusePrivate is a dialer Control that refuses loopback, private and
// link-local addresses. Links come from job feeds and users, so anything that
// fetches one must not be usable to reach the server's own network. It runs on
// the address being dialled, after DNS, so a public name that resolves inward
// is refused too.
func RefusePrivate(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	// The well-known NAT64 prefix is how an IPv6-only host reaches IPv4
	// sites, so the IPv4 address it carries is the one judged.
	if ip != nil && nat64.Contains(ip) {
		ip = net.IP(ip[12:16])
	}
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return fmt.Errorf("refusing to connect to the private address %s", host)
	}
	for _, network := range inward {
		if network.Contains(ip) {
			return fmt.Errorf("refusing to connect to the private address %s", host)
		}
	}
	return nil
}

// guardedTransport connects only to public addresses, and never through a
// proxy, which would hide the address from the check.
func guardedTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, Control: RefusePrivate}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
}

// publicClient fetches from hosts named only by a job link, such as an
// employer's own careers domain, and refuses private addresses.
var publicClient = &http.Client{Timeout: 20 * time.Second, Transport: guardedTransport()}

// sameOrigin follows a redirect only within the origin first asked, checked
// before the hop is requested. A board's API has no reason to send a reader
// elsewhere, so any other hop is left as the answer, which reads as the form
// being unreadable for now.
func sameOrigin(next *http.Request, via []*http.Request) error {
	first := via[0].URL
	if len(via) >= 10 || next.URL.User != nil || next.URL.Scheme != first.Scheme || next.URL.Host != first.Host {
		return http.ErrUseLastResponse
	}
	return nil
}
