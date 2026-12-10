package cronitor

import (
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	fakeKey    = "d3x0c1"
	fakeAPIKey = "ping-api-key"
)

func TestPingRequestDefaults(t *testing.T) {
	srv := newTestServer(t, nil)
	APIKey = fakeAPIKey

	if err := NewMonitor(fakeKey).Ping(PingOptions{}); err != nil {
		t.Fatalf("ping failed: %v", err)
	}

	reqs := srv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodGet {
		t.Errorf("ping must be GET, got %s", r.Method)
	}
	if want := "/p/" + fakeAPIKey + "/" + fakeKey; r.Path != want {
		t.Errorf("want path %s, got %s", want, r.Path)
	}
	if r.Header.Get("User-Agent") != "cronitor-go/"+Version {
		t.Errorf("want User-Agent cronitor-go, got %q", r.Header.Get("User-Agent"))
	}
	if r.Header.Get("Authorization") != "" {
		t.Errorf("ping must not send an Authorization header")
	}
	host, _ := os.Hostname()
	if got := r.Query.Get("host"); got != host {
		t.Errorf("host should default to machine hostname %q, got %q", host, got)
	}
	stamp, err := strconv.ParseFloat(r.Query.Get("stamp"), 64)
	if err != nil || stamp < 1e9 {
		t.Errorf("stamp should be unix time in float seconds, got %q", r.Query.Get("stamp"))
	}
	for _, absent := range []string{"state", "message", "series", "metric", "env"} {
		if _, ok := r.Query[absent]; ok {
			t.Errorf("unset param %q must be omitted, got %v", absent, r.Query[absent])
		}
	}
}

func TestPingWithAllParams(t *testing.T) {
	srv := newTestServer(t, nil)
	APIKey = fakeAPIKey

	m := NewMonitor(fakeKey, WithEnv("staging"))
	err := m.Ping(PingOptions{
		State:   StateRun,
		Host:    "foo",
		Message: "test message",
		Series:  "abc",
		Metrics: map[string]float64{"duration": 100, "count": 5, "error_count": 2},
	})
	if err != nil {
		t.Fatalf("ping failed: %v", err)
	}

	q := srv.Requests()[0].Query
	checks := map[string]string{
		"state":   "run",
		"host":    "foo",
		"message": "test message",
		"series":  "abc",
		"env":     "staging",
	}
	for k, want := range checks {
		if got := q.Get(k); got != want {
			t.Errorf("param %s: want %q, got %q", k, want, got)
		}
	}
	metrics := append([]string(nil), q["metric"]...)
	sort.Strings(metrics)
	if want := []string{"count:5", "duration:100", "error_count:2"}; strings.Join(metrics, ",") != strings.Join(want, ",") {
		t.Errorf("want metrics %v, got %v", want, metrics)
	}
}

func TestPingUsesPackageEnvironment(t *testing.T) {
	srv := newTestServer(t, nil)
	APIKey = fakeAPIKey
	Environment = "production"

	if err := NewMonitor(fakeKey).Ping(PingOptions{State: StateComplete}); err != nil {
		t.Fatal(err)
	}
	if got := srv.Requests()[0].Query.Get("env"); got != "production" {
		t.Errorf("want env=production, got %q", got)
	}
}

func TestPingPerMonitorAPIKeyOverride(t *testing.T) {
	srv := newTestServer(t, nil)
	APIKey = fakeAPIKey

	if err := NewMonitor(fakeKey, WithAPIKey("other-key")).Ping(PingOptions{}); err != nil {
		t.Fatal(err)
	}
	if want := "/p/other-key/" + fakeKey; srv.Requests()[0].Path != want {
		t.Errorf("want %s, got %s", want, srv.Requests()[0].Path)
	}
}

func TestPingUsesTheIngestKeyWithoutAnAPIKey(t *testing.T) {
	srv := newTestServer(t, nil)
	m := NewMonitor(fakeKey)

	IngestKey = " Ingest-Key "
	if err := m.Ping(PingOptions{}); err != nil {
		t.Fatal(err)
	}
	APIKey = fakeAPIKey
	if err := m.Ping(PingOptions{}); err != nil {
		t.Fatal(err)
	}

	reqs := srv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 pings, got %d", len(reqs))
	}
	if want := "/p/Ingest-Key/" + fakeKey; reqs[0].Path != want {
		t.Errorf("without an api key: want %s, got %s", want, reqs[0].Path)
	}
	if want := "/p/" + fakeAPIKey + "/" + fakeKey; reqs[1].Path != want {
		t.Errorf("with both keys: want %s, got %s", want, reqs[1].Path)
	}
}

func TestPingStates(t *testing.T) {
	srv := newTestServer(t, nil)
	APIKey = fakeAPIKey
	m := NewMonitor(fakeKey)

	states := []State{StateRun, StateComplete, StateFail, StateOK}
	for _, s := range states {
		if err := m.Ping(PingOptions{State: s}); err != nil {
			t.Fatalf("ping %s: %v", s, err)
		}
	}
	if err := m.OK(); err != nil {
		t.Fatal(err)
	}
	reqs := srv.Requests()
	if len(reqs) != 5 {
		t.Fatalf("expected 5 pings, got %d", len(reqs))
	}
	for i, s := range append(states, StateOK) {
		if got := reqs[i].Query.Get("state"); got != string(s) {
			t.Errorf("ping %d: want state %s, got %s", i, s, got)
		}
	}
}

func TestPingWithoutAPIKeyIsNoOp(t *testing.T) {
	srv := newTestServer(t, nil)
	logs := captureLog(t)
	APIKey = ""

	if err := NewMonitor(fakeKey).Ping(PingOptions{State: StateRun}); err != nil {
		t.Fatalf("ping without api key must not return an error, got %v", err)
	}
	if len(srv.Requests()) != 0 {
		t.Fatal("ping without api key must not send a request")
	}
	if !strings.Contains(logs.String(), "No API key") {
		t.Errorf("expected an error to be logged, got %q", logs.String())
	}
}

func TestPingReturnsAPIErrorOnFailure(t *testing.T) {
	newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	APIKey = fakeAPIKey

	err := NewMonitor(fakeKey).Ping(PingOptions{})
	var apiErr *APIError
	if !asError(err, &apiErr) || apiErr.StatusCode != 404 {
		t.Fatalf("expected APIError with status 404, got %v", err)
	}
}

func TestFormatMetrics(t *testing.T) {
	got := formatMetrics(map[string]float64{"duration": 1.5, "count": 500})
	sort.Strings(got)
	if strings.Join(got, ",") != "count:500,duration:1.5" {
		t.Errorf("unexpected metrics %v", got)
	}
}

func TestPingsFollowIngestURL(t *testing.T) {
	srv := newTestServer(t, nil)
	APIKey = fakeAPIKey
	IngestURL = srv.URL + "/prefix/"

	if err := NewMonitor(fakeKey).Ping(PingOptions{}); err != nil {
		t.Fatalf("ping failed: %v", err)
	}
	if want := "/prefix/p/" + fakeAPIKey + "/" + fakeKey; srv.Requests()[0].Path != want {
		t.Errorf("want path %s, got %s", want, srv.Requests()[0].Path)
	}

	m := NewMonitor(fakeKey)
	for ingestURL, want := range map[string]string{
		"":                               "https://ingest.monitor.io/p/" + fakeAPIKey + "/" + fakeKey,
		"eu.cronitor.link":               "https://eu.cronitor.link/p/" + fakeAPIKey + "/" + fakeKey,
		" http://localhost:8080/relay/ ": "http://localhost:8080/relay/p/" + fakeAPIKey + "/" + fakeKey,
	} {
		IngestURL = ingestURL
		if got := m.pingURL(ingestBaseURL(IngestURL), fakeAPIKey); got != want {
			t.Errorf("IngestURL=%q: want ping url %s, got %s", ingestURL, want, got)
		}
	}
}

func TestPingUsesIngestTimeout(t *testing.T) {
	release := make(chan struct{})
	newTestServer(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	APIKey = fakeAPIKey
	IngestTimeout = 50 * time.Millisecond

	start := time.Now()
	err := NewMonitor(fakeKey).Ping(PingOptions{})
	if err == nil {
		t.Fatal("a ping slower than IngestTimeout should fail")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("ping should stop after IngestTimeout, took %v", elapsed)
	}
}

func TestPingErrorsLeaveOutTheAPIKey(t *testing.T) {
	srv := newTestServer(t, nil)
	APIKey = fakeAPIKey
	retryBackoff = 0
	srv.Close()

	for _, key := range []string{fakeKey, "bad%zzkey"} {
		err := NewMonitor(key).Ping(PingOptions{State: StateFail})
		var apiErr *APIError
		if !asError(err, &apiErr) {
			t.Fatalf("key %q: expected an APIError, got %v", key, err)
		}
		if strings.Contains(err.Error(), fakeAPIKey) {
			t.Errorf("key %q: the error must not contain the api key: %v", key, err)
		}
	}
}

// A ping answered with an error keeps the start of the response body for
// the APIError, not all of it: the body of a broken or hostile host has no
// end.
func TestPingReadsABoundedErrorBody(t *testing.T) {
	chunk := []byte(strings.Repeat("x", 64*1024))
	newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("bad monitor key "))
		for written := 0; written < 64<<20; written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	APIKey = fakeAPIKey

	err := NewMonitor(fakeKey).Ping(PingOptions{})
	var apiErr *APIError
	if !asError(err, &apiErr) || apiErr.StatusCode != 400 {
		t.Fatalf("expected APIError with status 400, got %v", err)
	}
	if len(apiErr.Body) != maxPingErrorBody || !strings.HasPrefix(apiErr.Body, "bad monitor key xxx") {
		t.Errorf("the error holds %d bytes of the body, want the first %d", len(apiErr.Body), maxPingErrorBody)
	}
}
