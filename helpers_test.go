package cronitor

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// resetSettings restores the package-level settings to their zero/default
// values and forgets the fallback host, so tests do not leak state into each
// other.
func resetSettings() {
	APIKey = ""
	APIVersion = ""
	Environment = ""
	ConfigPath = ""
	Timeout = DefaultTimeout
	IngestKey = ""
	IngestURL = DefaultIngestURL
	IngestTimeout = DefaultIngestTimeout
	Release = ""
	CaptureExceptions = true
	PanicFlushTimeout = DefaultPanicFlushTimeout
	MonitorAPIURL = DefaultMonitorAPIURL
	Logger = log.New(io.Discard, "", 0)
	BeforeSend = nil
	resetIngest()
	fallback.mu.Lock()
	fallback.base, fallback.at = "", time.Time{}
	fallback.mu.Unlock()
}

// resetIngest waits for queued events and replaces the package transport, so
// no event, log flag or rate limit carries over to the next test.
func resetIngest() *ingestTransport {
	ingest.flush(5 * time.Second)
	ingest = newIngestTransport(maxQueueSize)
	return ingest
}

// recordedRequest is a snapshot of a request received by the test server.
type recordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   string
}

// testServer wraps an httptest.Server that records every request it receives
// and points the package base URLs at itself.
type testServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *testServer {
	t.Helper()
	ts := &testServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts.mu.Lock()
		ts.requests = append(ts.requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.Query(),
			Header: r.Header.Clone(),
			Body:   string(body),
		})
		ts.mu.Unlock()
		if handler != nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			handler(w, r)
		}
	}))
	resetSettings()
	IngestURL = ts.URL
	MonitorAPIURL = ts.URL + "/api/monitors"
	retryBackoff = time.Millisecond
	t.Cleanup(func() {
		ts.Close()
		resetSettings()
		retryBackoff = defaultRetryBackoff
	})
	return ts
}

// Envelopes returns the decoded envelopes posted to /e, after waiting for the
// transport to send what is queued.
func (ts *testServer) Envelopes(t *testing.T) []parsedEnvelope {
	t.Helper()
	if !Flush(5 * time.Second) {
		t.Fatal("queued events were not sent within 5 seconds")
	}
	var out []parsedEnvelope
	for _, r := range ts.Requests() {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/e") {
			out = append(out, parseEnvelope(t, []byte(r.Body), true))
		}
	}
	return out
}

func (ts *testServer) Requests() []recordedRequest {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	out := make([]recordedRequest, len(ts.requests))
	copy(out, ts.requests)
	return out
}

// captureLog swaps Logger for one writing into a buffer for the test's lifetime.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := Logger
	Logger = log.New(buf, "", 0)
	t.Cleanup(func() { Logger = prev })
	return buf
}

// asError is a tiny wrapper around errors.As to keep test call sites short.
func asError[T any](err error, target *T) bool { return errors.As(err, target) }
