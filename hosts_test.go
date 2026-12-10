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

// basesOf is the base URL of each of urls.
func basesOf(urls []string) []string {
	var out []string
	for _, u := range urls {
		out = append(out, u[:strings.Index(u, "/p/")])
	}
	return out
}

func TestPingFallsBackAndRemembersTheHostThatAnswered(t *testing.T) {
	const first, second, third = "https://ingest.monitor.io", "https://cronitor.link", "https://monitor.io"
	status := map[string]int{third: 200}
	requested := fakeNetwork(t, status)
	APIKey = fakeAPIKey
	m := NewMonitor(fakeKey)

	if err := m.Ping(PingOptions{State: StateRun}); err != nil {
		t.Fatalf("ping failed: %v", err)
	}
	urls := requested()
	if len(urls) != 3 {
		t.Fatalf("expected one request to each host, got %v", urls)
	}
	path, query, _ := strings.Cut(strings.TrimPrefix(urls[0], first), "?")
	if path != "/p/"+fakeAPIKey+"/"+fakeKey || !strings.Contains(query, "state=run") {
		t.Fatalf("unexpected first request %s", urls[0])
	}
	want := []string{urls[0], second + path + "?" + query, third + path + "?" + query}
	if !reflect.DeepEqual(urls, want) {
		t.Fatalf("want the same request to each host in order\n got: %v\nwant: %v", urls, want)
	}

	// expect sends a ping while up is the only host that answers, and
	// checks the hosts it went to.
	expect := func(up string, want ...string) {
		t.Helper()
		for host := range status {
			delete(status, host)
		}
		status[up] = 200
		sent := len(requested())
		if err := m.Ping(PingOptions{}); err != nil {
			t.Fatalf("ping failed: %v", err)
		}
		if got := basesOf(requested()[sent:]); !reflect.DeepEqual(got, want) {
			t.Fatalf("with only %s answering: want requests to %v, got %v", up, want, got)
		}
	}
	// The host that answered is tried first, then the others in list order.
	expect(third, third)
	expect(second, third, first, second)
	// An answer from the first host ends the fallback.
	expect(first, second, first)
	expect(second, first, second)

	fallback.mu.Lock()
	fallback.at = fallback.at.Add(-fallbackTTL)
	fallback.mu.Unlock()
	expect(first, first)
}

func TestPingDoesNotFallBackFromAnHTTPError(t *testing.T) {
	requested := fakeNetwork(t, map[string]int{"https://ingest.monitor.io": 500, "https://cronitor.link": 200, "https://monitor.io": 200})
	APIKey = fakeAPIKey

	err := NewMonitor(fakeKey).Ping(PingOptions{})
	var apiErr *APIError
	if !asError(err, &apiErr) || apiErr.StatusCode != 500 {
		t.Fatalf("expected APIError with status 500, got %v", err)
	}
	// The first request and its three retries after a 5xx response.
	const first = "https://ingest.monitor.io"
	if got := basesOf(requested()); !reflect.DeepEqual(got, []string{first, first, first, first}) {
		t.Fatalf("an HTTP error must not go to another host, got %v", got)
	}
}

func TestIngestURLDecidesTheHosts(t *testing.T) {
	// A host of a list gets one request. A host that is alone gets the
	// request and its three retries.
	const proxy, plain, third = "https://proxy.example.com", "http://ingest.monitor.io", "https://monitor.io"
	eu := []string{"https://eu.ingest.monitor.io", "https://eu.cronitor.link"}
	for ingestURL, want := range map[string][]string{
		"https://eu.ingest.monitor.io": eu,
		"EU.Cronitor.Link/":            eu,
		proxy:                          {proxy, proxy, proxy, proxy},
		plain:                          {plain, plain, plain, plain},
		third:                          {third, third, third, third},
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

func TestErrorEventFallsBackThroughTheHostsOfAPing(t *testing.T) {
	requested := fakeNetwork(t, nil)
	logs := captureLog(t)
	IngestKey = fakeIngestKey

	CaptureMessage("no host answers")
	if !Flush(5 * time.Second) {
		t.Fatal("the event was not sent within 5 seconds")
	}
	want := []string{"https://ingest.monitor.io/e", "https://cronitor.link/e", "https://monitor.io/e"}
	if got := requested(); !reflect.DeepEqual(got, want) {
		t.Fatalf("want requests to %v, got %v", want, got)
	}
	if !strings.Contains(logs.String(), "could not send an error event to monitor.io:") {
		t.Errorf("the log should name the last host tried, got %q", logs.String())
	}
}
