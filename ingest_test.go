package cronitor

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const fakeIngestKey = "0123456789abcdef0123456789abcdef"

var rfc3339Micro = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{6}Z$`)

// parsedEnvelope is an envelope decoded the way the server reads it: a header
// line, then one item header line and a payload of `length` bytes.
type parsedEnvelope struct {
	Header     map[string]any
	ItemHeader map[string]any
	Payload    []byte
	Event      map[string]any
}

func parseEnvelope(t *testing.T, raw []byte, compressed bool) parsedEnvelope {
	t.Helper()
	if compressed {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("envelope is not gzip: %v", err)
		}
		if raw, err = io.ReadAll(zr); err != nil {
			t.Fatalf("envelope gzip is corrupt: %v", err)
		}
	}
	var env parsedEnvelope
	header, rest, _ := bytes.Cut(raw, []byte("\n"))
	if err := json.Unmarshal(header, &env.Header); err != nil {
		t.Fatalf("envelope header is not JSON: %v", err)
	}
	itemHeader, rest, _ := bytes.Cut(rest, []byte("\n"))
	if err := json.Unmarshal(itemHeader, &env.ItemHeader); err != nil {
		t.Fatalf("item header is not JSON: %v", err)
	}
	length := int(env.ItemHeader["length"].(float64))
	if len(rest) != length+1 || rest[length] != '\n' {
		t.Fatalf("item length %d does not match the %d payload bytes that follow", length, len(rest)-1)
	}
	env.Payload = rest[:length]
	if err := json.Unmarshal(env.Payload, &env.Event); err != nil {
		t.Fatalf("event is not JSON: %v", err)
	}
	return env
}

func TestIngestCredentials(t *testing.T) {
	valid := []struct{ key, ingestURL, wantURL, wantDSN string }{
		{"ing_abc123", "", "https://ingest.monitor.io/e", "https://ing_abc123@ingest.monitor.io/1"},
		{" ing_abc123 ", "https://eu.cronitor.link/", "https://eu.cronitor.link/e", "https://ing_abc123@eu.cronitor.link/1"},
		{"dev_key", "http://localhost:9100", "http://localhost:9100/e", "http://dev_key@localhost:9100/1"},
		{"dev_key", "relay.example.com/cronitor/", "https://relay.example.com/cronitor/e", "https://dev_key@relay.example.com/cronitor/1"},
		{"dev_key", "http://[::1]:9100", "http://[::1]:9100/e", "http://dev_key@[::1]:9100/1"},
	}
	for _, c := range valid {
		got, ok := ingestCredentialsFor(c.key, c.ingestURL)
		if !ok || got.url != c.wantURL || got.dsn != c.wantDSN || got.key != strings.TrimSpace(c.key) {
			t.Errorf("key %q url %q: got %+v ok=%v, want %s %s", c.key, c.ingestURL, got, ok, c.wantURL, c.wantDSN)
		}
	}
	invalid := []struct{ key, ingestURL string }{
		{"", ""},
		{"  ", ""},
		{"https://abc@cronitor.link/1", ""},
		{"abc@cronitor.link", ""},
		{"abc\ndef", ""},
		{"abc", "ftp://cronitor.link"},
		{"abc", "https://"},
		{"abc", "https://bad host"},
	}
	for _, c := range invalid {
		if got, ok := ingestCredentialsFor(c.key, c.ingestURL); ok {
			t.Errorf("key %q url %q should be invalid, got %+v", c.key, c.ingestURL, got)
		}
	}
}

func TestEventEnvelopeLayout(t *testing.T) {
	payload := []byte(`{"event_id":"` + strings.Repeat("a", 32) + `","body":"café ☃"}`)
	sentAt := time.Date(2026, 10, 29, 21, 0, 0, 123456000, time.FixedZone("CET", 3600))
	raw := eventEnvelope(payload, strings.Repeat("a", 32), sentAt, "https://key@cronitor.link/1")

	want := `{"event_id":"` + strings.Repeat("a", 32) + `","sent_at":"2026-10-29T20:00:00.123456Z",` +
		`"sdk":{"name":"cronitor-go","version":"` + Version + `"},"dsn":"https://key@cronitor.link/1"}` + "\n" +
		fmt.Sprintf(`{"type":"event","content_type":"application/json","length":%d}`, len(payload)) + "\n" +
		string(payload) + "\n"
	if string(raw) != want {
		t.Errorf("unexpected envelope\n got: %s\nwant: %s", raw, want)
	}
}

func sizedEvent(exceptions, frames int, line string, extra map[string]any) *event {
	ev := &event{EventID: strings.Repeat("a", 32), Level: "error", Platform: "go", Tags: map[string]string{}, Extra: extra}
	ev.Exception = &exceptionList{}
	for i := 0; i < exceptions; i++ {
		st := &stacktrace{}
		for n := 0; n < frames; n++ {
			st.Frames = append(st.Frames, frame{
				Filename: "app/main.go", Function: fmt.Sprintf("f%d", n), Lineno: n + 1, ContextLine: line,
				PreContext: []string{strings.Repeat("p", 100)}, PostContext: []string{strings.Repeat("q", 100)},
			})
		}
		ev.Exception.Values = append(ev.Exception.Values, exceptionValue{Type: "*errors.errorString", Value: fmt.Sprint("v", i), Stacktrace: st})
	}
	return ev
}

func TestOversizedEventIsTrimmedInSteps(t *testing.T) {
	decode := func(ev *event) map[string]any {
		t.Helper()
		payload, err := eventBytes(ev)
		if err != nil {
			t.Fatalf("eventBytes failed: %v", err)
		}
		// The server stores 256 KiB of an event and above that removes
		// parts of it in an order of its own; the SDK stays under it.
		if len(payload) > 200*1024 {
			t.Fatalf("event is %d bytes, over 200 KB", len(payload))
		}
		var out map[string]any
		if err := json.Unmarshal(payload, &out); err != nil {
			t.Fatalf("event is not JSON: %v", err)
		}
		return out
	}
	frames := func(ev map[string]any, i int) []any {
		value := ev["exception"].(map[string]any)["values"].([]any)[i].(map[string]any)
		return value["stacktrace"].(map[string]any)["frames"].([]any)
	}

	small := decode(sizedEvent(1, 5, "x", map[string]any{"rows": 3}))
	if extra := small["extra"].(map[string]any); len(extra) != 1 || len(frames(small, 0)) != 5 {
		t.Errorf("a small event should be sent unchanged, got extra %v", extra)
	}

	// 400 KB: the server would cut this one itself.
	noContext := decode(sizedEvent(10, 100, strings.Repeat("x", 60), map[string]any{"rows": 3}))
	first := frames(noContext, 0)[0].(map[string]any)
	if _, ok := first["pre_context"]; ok || first["context_line"] != strings.Repeat("x", 60) || len(frames(noContext, 0)) != 100 {
		t.Errorf("source context should be dropped first and the context line kept, got %v", first)
	}
	if got := noContext["extra"].(map[string]any); got["rows"] != float64(3) || got["_trimmed"] != "source context dropped: event over 200 KB" {
		t.Errorf("unexpected extra after dropping source context: %v", got)
	}

	noExtra := decode(&event{EventID: strings.Repeat("a", 32), Message: &eventMessage{Formatted: "hi"},
		Extra: map[string]any{"blob": strings.Repeat("x", 2000000), "rows": 3}})
	if got := noExtra["extra"].(map[string]any); len(got) != 1 || got["_trimmed"] != "extra dropped: event over 200 KB" {
		t.Errorf("a huge extra should be dropped, got %v", got)
	}

	original := sizedEvent(10, 100, strings.Repeat("x", 600), map[string]any{"rows": 3})
	cut := decode(original)
	for i := 0; i < 10; i++ {
		got := frames(cut, i)
		if len(got) != 20 || got[0].(map[string]any)["function"] != "f80" || got[19].(map[string]any)["function"] != "f99" {
			t.Fatalf("exception %d should keep its last 20 frames, got %d", i, len(got))
		}
		if got[19].(map[string]any)["context_line"] != strings.Repeat("x", 600) {
			t.Fatalf("exception %d should keep the source line of its frames", i)
		}
	}
	wantNote := "source context dropped; extra dropped; frames cut to the last 20 per exception: event over 200 KB"
	if got := cut["extra"].(map[string]any); len(got) != 1 || got["_trimmed"] != wantNote {
		t.Errorf("unexpected trim note: %v", got)
	}

	// 20 frames of 10 errors with the longest source lines are still over
	// 200 KB; the lines go last.
	noLines := decode(sizedEvent(10, 100, strings.Repeat("x", 1000), map[string]any{"rows": 3}))
	for i := 0; i < 10; i++ {
		got := frames(noLines, i)
		last := got[len(got)-1].(map[string]any)
		if _, ok := last["context_line"]; ok || len(got) != 20 || last["function"] != "f99" || last["lineno"] != float64(100) {
			t.Fatalf("exception %d should keep 20 frames without their source lines, got %d: %v", i, len(got), last)
		}
	}
	if got := noLines["extra"].(map[string]any); got["_trimmed"] != wantNote[:strings.Index(wantNote, ":")]+"; source lines dropped: event over 200 KB" {
		t.Errorf("unexpected trim note: %v", got)
	}
	if len(original.Extra) != 1 || len(original.Exception.Values[0].Stacktrace.Frames) != 100 || original.Exception.Values[0].Stacktrace.Frames[0].PreContext == nil {
		t.Error("trimming must not change the caller's event")
	}
}

func testEvent() *event {
	return &event{EventID: newEventID(), Level: "error", Platform: "go", Tags: map[string]string{}, Extra: map[string]any{},
		Message: &eventMessage{Formatted: "hi"}}
}

// statusServer answers every request with the status returned by status().
func statusServer(t *testing.T, status func() int) *testServer {
	return newTestServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status()) })
}

func TestEventIsPostedGzippedWithSentryAuth(t *testing.T) {
	srv := newTestServer(t, nil)
	logs := captureLog(t)
	IngestKey = fakeIngestKey
	IngestURL = srv.URL + "/relay"
	APIKey = fakeAPIKey

	ev := testEvent()
	if !ingest.submit(ev) {
		t.Fatal("the event should be queued")
	}
	envelopes := srv.Envelopes(t)
	reqs := srv.Requests()
	if len(reqs) != 1 || len(envelopes) != 1 {
		t.Fatalf("expected one envelope and nothing else, got %d requests", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodPost || r.Path != "/relay/e" {
		t.Errorf("want POST /relay/e, got %s %s", r.Method, r.Path)
	}
	wantHeaders := map[string]string{
		"Content-Type":     "application/x-sentry-envelope",
		"Content-Encoding": "gzip",
		"User-Agent":       "cronitor-go",
		"X-Sentry-Auth":    "Sentry sentry_key=" + fakeIngestKey + ", sentry_version=7, sentry_client=cronitor-go/" + Version,
	}
	for name, want := range wantHeaders {
		if got := r.Header.Get(name); got != want {
			t.Errorf("header %s: want %q, got %q", name, want, got)
		}
	}
	if r.Header.Get("Authorization") != "" {
		t.Error("the api key must not be sent with an envelope")
	}
	env := envelopes[0]
	host := strings.TrimPrefix(srv.URL, "http://")
	if want := "http://" + fakeIngestKey + "@" + host + "/relay/1"; env.Header["dsn"] != want {
		t.Errorf("want dsn %s, got %v", want, env.Header["dsn"])
	}
	if env.Header["event_id"] != ev.EventID || env.Event["event_id"] != ev.EventID || !rfc3339Micro.MatchString(fmt.Sprint(env.Header["sent_at"])) {
		t.Errorf("unexpected envelope header %v", env.Header)
	}
	if logs.Len() != 0 {
		t.Errorf("a sent event should log nothing, got %q", logs.String())
	}
}

func TestSubmitWithoutIngestKeySendsNothingAndLogsOnce(t *testing.T) {
	srv := newTestServer(t, nil)
	logs := captureLog(t)
	APIKey = fakeAPIKey

	for i := 0; i < 3; i++ {
		if ingest.submit(testEvent()) {
			t.Fatal("nothing should be queued without an ingest key")
		}
	}
	if n := len(srv.Envelopes(t)); n != 0 {
		t.Errorf("no envelope should be sent, got %d", n)
	}
	if got := strings.Count(logs.String(), "No ingest key detected"); got != 1 {
		t.Errorf("the missing key should be logged once, got %d in %q", got, logs.String())
	}
}

func TestDSNAsIngestKeyIsInvalidAndReportedOnce(t *testing.T) {
	srv := newTestServer(t, nil)
	logs := captureLog(t)
	IngestKey = "https://" + fakeIngestKey + "@cronitor.link/1"

	for i := 0; i < 3; i++ {
		if ingest.submit(testEvent()) {
			t.Fatal("a DSN is not an ingest key")
		}
	}
	if n := len(srv.Envelopes(t)); n != 0 {
		t.Errorf("no envelope should be sent, got %d", n)
	}
	if got := strings.Count(logs.String(), "\n"); got != 1 || !strings.Contains(logs.String(), "Invalid cronitor.IngestKey or cronitor.IngestURL") {
		t.Errorf("the invalid key should be logged once, got %q", logs.String())
	}
	if strings.Contains(logs.String(), fakeIngestKey) {
		t.Errorf("the log must not contain the ingest key: %q", logs.String())
	}
}

func TestFailedSendsAreLoggedOnceUntilASendSucceeds(t *testing.T) {
	var status atomic.Int32
	status.Store(500)
	statusServer(t, func() int { return int(status.Load()) })
	logs := captureLog(t)
	IngestKey = fakeIngestKey

	send := func(code int32) {
		status.Store(code)
		ingest.submit(testEvent())
		if !Flush(5 * time.Second) {
			t.Fatal("flush timed out")
		}
	}
	send(500)
	send(400)
	send(302)
	if got := strings.Count(logs.String(), "\n"); got != 1 || !strings.Contains(logs.String(), "HTTP 500") {
		t.Fatalf("failed sends should be logged once, got %q", logs.String())
	}
	send(200)
	send(503)
	if got := strings.Count(logs.String(), "\n"); got != 2 || !strings.Contains(logs.String(), "HTTP 503") {
		t.Fatalf("a failure after a success should be logged again, got %q", logs.String())
	}
}

func TestConnectionErrorIsLoggedWithoutTheIngestKey(t *testing.T) {
	srv := newTestServer(t, nil)
	logs := captureLog(t)
	IngestKey = fakeIngestKey
	srv.Close()

	ingest.submit(testEvent())
	if !Flush(5 * time.Second) {
		t.Fatal("flush timed out")
	}
	if got := strings.Count(logs.String(), "\n"); got != 1 || !strings.Contains(logs.String(), "could not send an error event") {
		t.Fatalf("the failed send should be logged once, got %q", logs.String())
	}
	if strings.Contains(logs.String(), fakeIngestKey) {
		t.Errorf("the log must not contain the ingest key: %q", logs.String())
	}
}

func TestRejectedIngestKeyIsReportedOnce(t *testing.T) {
	var status atomic.Int32
	statusServer(t, func() int { return int(status.Load()) })
	logs := captureLog(t)
	IngestKey = fakeIngestKey

	for _, code := range []int32{401, 403, 401} {
		status.Store(code)
		ingest.submit(testEvent())
		Flush(5 * time.Second)
	}
	if got := strings.Count(logs.String(), "\n"); got != 1 || !strings.Contains(logs.String(), "rejected the ingest key (HTTP 401). Check cronitor.IngestKey") {
		t.Fatalf("the rejected key should be reported once, got %q", logs.String())
	}
	if strings.Contains(logs.String(), fakeIngestKey) {
		t.Errorf("the log must not contain the ingest key: %q", logs.String())
	}
}

func TestRateLimitStopsSendingUntilRetryAfter(t *testing.T) {
	var status atomic.Int32
	status.Store(429)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(int(status.Load()))
	})
	logs := captureLog(t)
	IngestKey = fakeIngestKey
	now := time.Now()
	var clock sync.Mutex
	ingest.now = func() time.Time {
		clock.Lock()
		defer clock.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clock.Lock()
		now = now.Add(d)
		clock.Unlock()
	}

	for i := 0; i < 4; i++ {
		ingest.submit(testEvent())
		Flush(5 * time.Second)
	}
	if n := len(srv.Requests()); n != 1 {
		t.Fatalf("events should be dropped while rate limited, got %d requests", n)
	}
	if got := ingest.droppedCount(); got != 3 {
		t.Errorf("want 3 dropped events, got %d", got)
	}
	if got := strings.Count(logs.String(), "\n"); got != 2 || !strings.Contains(logs.String(), "30 seconds") {
		t.Errorf("want one line for the 429 and one for the drops, got %q", logs.String())
	}

	status.Store(200)
	advance(29 * time.Second)
	ingest.submit(testEvent())
	Flush(5 * time.Second)
	advance(2 * time.Second)
	ingest.submit(testEvent())
	Flush(5 * time.Second)
	if n := len(srv.Requests()); n != 2 {
		t.Errorf("sending should resume after Retry-After, got %d requests", n)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	cases := []struct {
		retryAfter, sentryLimits string
		want                     time.Duration
	}{
		{"", "", 60 * time.Second},
		{"12", "", 12 * time.Second},
		{"1.5", "", 1500 * time.Millisecond},
		{"3600", "", 60 * time.Second},
		{"-5", "", 0},
		{"Wed, 21 Oct 2026 07:28:00 GMT", "", 60 * time.Second},
		{"NaN", "", 60 * time.Second},
		{"40", "7:error:organization, 99:transaction:key", 7 * time.Second},
		{"40", "soon:error", 40 * time.Second},
	}
	for _, c := range cases {
		header := http.Header{}
		if c.retryAfter != "" {
			header.Set("Retry-After", c.retryAfter)
		}
		if c.sentryLimits != "" {
			header.Set("X-Sentry-Rate-Limits", c.sentryLimits)
		}
		if got := retryAfter(header); got != c.want {
			t.Errorf("Retry-After %q, X-Sentry-Rate-Limits %q: want %v, got %v", c.retryAfter, c.sentryLimits, c.want, got)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	logs := captureLog(t)
	IngestKey = fakeIngestKey

	ingest.submit(testEvent())
	Flush(5 * time.Second)
	reqs := srv.Requests()
	if len(reqs) != 1 || reqs[0].Path != "/e" {
		t.Fatalf("the redirect must not be followed, got %d requests", len(reqs))
	}
	if !strings.Contains(logs.String(), "HTTP 307") {
		t.Errorf("a redirect is a failed send, got log %q", logs.String())
	}
}

func TestFullQueueDropsAndCounts(t *testing.T) {
	release := make(chan struct{})
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	logs := captureLog(t)
	IngestKey = fakeIngestKey
	ingest = newIngestTransport(2)

	queued := 0
	start := time.Now()
	for i := 0; i < 10; i++ {
		if ingest.submit(testEvent()) {
			queued++
		}
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("submit must not block on a full queue, took %v", elapsed)
	}
	if queued < 2 || queued > 3 || ingest.droppedCount() != 10-queued {
		t.Errorf("want 2 or 3 queued and the rest counted as dropped, got %d queued, %d dropped", queued, ingest.droppedCount())
	}
	if got := strings.Count(logs.String(), "queue is full"); got != 1 {
		t.Errorf("the full queue should be logged once, got %q", logs.String())
	}
	if Flush(20 * time.Millisecond) {
		t.Error("Flush should report false while events are still being sent")
	}
	close(release)
	if n := len(srv.Envelopes(t)); n != queued {
		t.Errorf("want %d envelopes sent after the server answers, got %d", queued, n)
	}
}

func TestFlushWithNothingQueuedReturnsAtOnce(t *testing.T) {
	newTestServer(t, nil)
	start := time.Now()
	if !Flush(5 * time.Second) {
		t.Error("Flush with nothing queued should report true")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Flush with nothing queued took %v", elapsed)
	}
}

func TestEnvelopeUsesIngestTimeout(t *testing.T) {
	release := make(chan struct{})
	newTestServer(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	logs := captureLog(t)
	IngestKey = fakeIngestKey
	IngestTimeout = 50 * time.Millisecond

	ingest.submit(testEvent())
	if !Flush(3 * time.Second) {
		t.Fatal("the send should give up after IngestTimeout")
	}
	if !strings.Contains(logs.String(), "could not send an error event") {
		t.Errorf("the timeout should be logged as a failed send, got %q", logs.String())
	}
}
