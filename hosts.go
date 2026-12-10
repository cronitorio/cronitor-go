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
// IngestURL with a scheme and without a trailing slash.
func pingHosts(base string) []string { return hostsFor(base, usPingHosts) }

// errorHosts is pingHosts for error events.
func errorHosts(base string) []string { return hostsFor(base, usErrorHosts) }

// hostsFor returns us or euHosts when base is one of Cronitor's ingest hosts
// of that region, and base alone when it is any other URL, such as a proxy
// or a test server.
func hostsFor(base string, us []string) []string {
	switch strings.ToLower(base) {
	case usPingHosts[0], usPingHosts[1]:
		return us
	case euHosts[0], euHosts[1]:
		return euHosts
	}
	return []string{base}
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

// fallbackStart is the index in hosts that a request starts at: the one of
// the fallback host while fallbackTTL lasts, otherwise 0.
func fallbackStart(hosts []string) int {
	fallback.mu.Lock()
	defer fallback.mu.Unlock()
	if time.Since(fallback.at) < fallbackTTL {
		for i, base := range hosts {
			if base == fallback.base {
				return i
			}
		}
	}
	return 0
}

func rememberFallback(base string) {
	fallback.mu.Lock()
	defer fallback.mu.Unlock()
	fallback.base, fallback.at = base, time.Now()
}

// sendToHosts calls send with each base URL of hosts in turn until one gets
// an HTTP response, whatever its status, and returns what that call
// returned. A call that fails without a response (the host cannot be
// reached or does not answer in time) is followed by the next host; last
// tells send that there is none. The walk starts at the fallback host when
// it is in hosts, and a host it moved on to that answers becomes the
// fallback host.
func sendToHosts(hosts []string, send func(base string, last bool) (*http.Response, error)) (resp *http.Response, err error) {
	hosts = hosts[fallbackStart(hosts):]
	for i, base := range hosts {
		resp, err = send(base, i == len(hosts)-1)
		if resp != nil {
			if i > 0 {
				rememberFallback(base)
			}
			break
		}
	}
	return resp, err
}
