package cronitor

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNetwork answers every request of the test in place of the network.
// status holds the response status of each host, by base URL; a host that is
// not in it fails to connect. The returned function gives the URLs requested
// so far.
func fakeNetwork(t *testing.T, status map[string]int) (requested func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		urls []string
	)
	prev := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		urls = append(urls, r.URL.String())
		mu.Unlock()
		code, ok := status[r.URL.Scheme+"://"+r.URL.Host]
		if !ok {
			return nil, errors.New("connection refused")
		}
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	})
	resetSettings()
	retryBackoff = 0
	t.Cleanup(func() {
		resetSettings()
		retryBackoff = defaultRetryBackoff
		http.DefaultTransport = prev
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), urls...)
	}
}

// basesOf is the base URL of each of urls, without those that repeat the one
// before.
func basesOf(urls []string) []string {
	var out []string
	for _, u := range urls {
		base := u[:strings.Index(u, "/p/")]
		if len(out) == 0 || out[len(out)-1] != base {
			out = append(out, base)
		}
	}
	return out
}

func TestPingFallsBackAndRemembersTheHostThatAnswered(t *testing.T) {
	requested := fakeNetwork(t, map[string]int{"https://cronitor.io": 200})
	APIKey = fakeAPIKey
	m := NewMonitor(fakeKey)

	if err := m.Ping(PingOptions{State: StateRun}); err != nil {
		t.Fatalf("ping failed: %v", err)
	}
	urls := requested()
	if len(urls) != 3 {
		t.Fatalf("expected one request to each host, got %v", urls)
	}
	path, query, _ := strings.Cut(strings.TrimPrefix(urls[0], "https://ingest.monitor.io"), "?")
	if path != "/p/"+fakeAPIKey+"/"+fakeKey || !strings.Contains(query, "state=run") {
		t.Fatalf("unexpected first request %s", urls[0])
	}
	want := []string{urls[0], "https://cronitor.link" + path + "?" + query, "https://cronitor.io" + path + "?" + query}
	if !reflect.DeepEqual(urls, want) {
		t.Fatalf("want the same request to each host in order\n got: %v\nwant: %v", urls, want)
	}

	if err := m.Ping(PingOptions{}); err != nil {
		t.Fatalf("ping failed: %v", err)
	}
	if urls = requested(); len(urls) != 4 || !strings.HasPrefix(urls[3], "https://cronitor.io/") {
		t.Fatalf("the next ping should start at the host that answered, got %v", urls[3:])
	}

	fallback.mu.Lock()
	fallback.at = fallback.at.Add(-fallbackTTL)
	fallback.mu.Unlock()
	if err := m.Ping(PingOptions{}); err != nil {
		t.Fatalf("ping failed: %v", err)
	}
	if urls = requested(); !strings.HasPrefix(urls[4], "https://ingest.monitor.io/") {
		t.Fatalf("after %v a ping should start at the first host again, got %v", fallbackTTL, urls[4:])
	}
}

func TestPingDoesNotFallBackFromAnHTTPError(t *testing.T) {
	requested := fakeNetwork(t, map[string]int{"https://ingest.monitor.io": 500, "https://cronitor.link": 200, "https://cronitor.io": 200})
	APIKey = fakeAPIKey

	err := NewMonitor(fakeKey).Ping(PingOptions{})
	var apiErr *APIError
	if !asError(err, &apiErr) || apiErr.StatusCode != 500 {
		t.Fatalf("expected APIError with status 500, got %v", err)
	}
	if got := basesOf(requested()); !reflect.DeepEqual(got, []string{"https://ingest.monitor.io"}) {
		t.Fatalf("an HTTP error must not go to another host, got %v", got)
	}
}

func TestIngestURLDecidesTheHosts(t *testing.T) {
	eu := []string{"https://eu.ingest.monitor.io", "https://eu.cronitor.link"}
	for ingestURL, want := range map[string][]string{
		"https://eu.ingest.monitor.io": eu,
		"EU.Cronitor.Link/":            eu,
		"https://proxy.example.com":    {"https://proxy.example.com"},
		"http://ingest.monitor.io":     {"http://ingest.monitor.io"},
	} {
		requested := fakeNetwork(t, nil)
		APIKey = fakeAPIKey
		IngestURL = ingestURL

		if err := NewMonitor(fakeKey).Ping(PingOptions{}); err == nil {
			t.Fatalf("IngestURL=%q: a ping no host answers should fail", ingestURL)
		}
		if got := basesOf(requested()); !reflect.DeepEqual(got, want) {
			t.Errorf("IngestURL=%q: want requests to %v, got %v", ingestURL, want, got)
		}
	}
}

func TestErrorEventFallsBackButNotToCronitorIO(t *testing.T) {
	requested := fakeNetwork(t, nil)
	IngestKey = fakeIngestKey

	CaptureMessage("no host answers")
	if !Flush(5 * time.Second) {
		t.Fatal("the event was not sent within 5 seconds")
	}
	// The second host is the last one, so it gets the retry of a failed send.
	want := []string{"https://ingest.monitor.io/e", "https://cronitor.link/e", "https://cronitor.link/e"}
	if got := requested(); !reflect.DeepEqual(got, want) {
		t.Fatalf("want requests to %v, got %v", want, got)
	}
}
