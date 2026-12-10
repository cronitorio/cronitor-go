package cronitor

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

// Cronitor's ingest hosts, in the order a request tries them. cronitor.io
// takes pings but not error events. A request never leaves its region.
var (
	usPingHosts  = []string{DefaultIngestURL, "https://cronitor.link", "https://cronitor.io"}
	usErrorHosts = []string{DefaultIngestURL, "https://cronitor.link"}
	euHosts      = []string{"https://eu.ingest.monitor.io", "https://eu.cronitor.link"}
)

// pingHosts returns the base URLs a ping is sent to, in order. base is
// IngestURL as ingestBaseURL gives it.
func pingHosts(base string) []string { return hostsFor(base, base, usPingHosts) }

// errorHosts is pingHosts for error events. own is the base URL that
// ingestCredentialsFor built from base.
func errorHosts(base, own string) []string { return hostsFor(base, own, usErrorHosts) }

// hostsFor returns us or euHosts when base is one of Cronitor's ingest hosts
// of that region. Any other URL, such as a proxy or a test server, has no
// other host: own alone is returned.
func hostsFor(base, own string, us []string) []string {
	switch strings.ToLower(base) {
	case usPingHosts[0], usPingHosts[1]:
		return us
	case euHosts[0], euHosts[1]:
		return euHosts
	}
	return []string{own}
}

// fallbackTTL is how long requests start at a host that answered in place of
// an earlier one, before they start at the first host of their list again.
const fallbackTTL = 5 * time.Minute

// fallback is the base URL of the host that last answered in place of an
// earlier one, and when it did. Pings and error events share it.
var fallback struct {
	mu   sync.Mutex
	base string
	at   time.Time
}

// walkOrder is hosts in the order a request tries them: the fallback host
// first while fallbackTTL lasts, then the others in the order of hosts.
func walkOrder(hosts []string) []string {
	fallback.mu.Lock()
	defer fallback.mu.Unlock()
	if time.Since(fallback.at) < fallbackTTL {
		for i, base := range hosts {
			if base == fallback.base && i > 0 {
				order := append([]string{base}, hosts[:i]...)
				return append(order, hosts[i+1:]...)
			}
		}
	}
	return hosts
}

// rememberFallback makes base the fallback host for fallbackTTL. An empty
// base leaves none.
func rememberFallback(base string) {
	fallback.mu.Lock()
	defer fallback.mu.Unlock()
	fallback.base, fallback.at = base, time.Now()
}

// sendToHosts calls send with each base URL of hosts in turn until one gets
// an HTTP response, whatever its status, and returns what that call
// returned. A call that fails without a response (the host cannot be
// reached or does not answer in time) is followed by the next host, and no
// host gets the request twice: retry tells send whether to retry such a
// failure on the same host, which it does only when base is the one host
// there is. The fallback host, when it is in hosts, is tried first. When a
// host after the first one tried answers, it becomes the fallback host,
// unless it is the first of hosts: then there is none.
func sendToHosts(hosts []string, send func(base string, retry bool) (*http.Response, error)) (resp *http.Response, err error) {
	order := walkOrder(hosts)
	for i, base := range order {
		resp, err = send(base, len(hosts) == 1)
		if resp != nil {
			if i > 0 {
				if base == hosts[0] {
					base = ""
				}
				rememberFallback(base)
			}
			break
		}
	}
	return resp, err
}
