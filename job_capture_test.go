package cronitor

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// jobServer is a loopback server with an api key and an ingest key, whose
// envelope endpoint answers after delay.
func jobServer(t *testing.T, delay time.Duration) *testServer {
	t.Helper()
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/e") {
			time.Sleep(delay)
		}
	})
	APIKey = fakeAPIKey
	IngestKey = fakeIngestKey
	return srv
}

func TestFailedJobSendsFailPingThenOneUnhandledEvent(t *testing.T) {
	srv := jobServer(t, 100*time.Millisecond)
	boom := errors.New("import failed")

	_, err := Job("import-orders", func() (any, error) { return nil, boom }, WithJobEnv("staging"))
	if err != boom {
		t.Fatalf("job should return its own error, got %v", err)
	}
	ingest.mu.Lock()
	pending := ingest.pending
	ingest.mu.Unlock()
	if pending != 0 {
		t.Error("the job should return once its event was sent")
	}

	reqs := srv.Requests()
	if len(reqs) != 3 || reqs[1].Query.Get("state") != "fail" || reqs[2].Path != "/e" {
		t.Fatalf("want run ping, fail ping, then the envelope, got %+v", reqs)
	}
	ev := onlyEvent(t, srv)
	tags := ev["tags"].(map[string]any)
	if tags["cronitor.monitor"] != "import-orders" || tags["cronitor.series"] != reqs[0].Query.Get("series") {
		t.Errorf("the event should be bound to the job's monitor and series, got %v", tags)
	}
	if ev["environment"] != "staging" || ev["level"] != "error" {
		t.Errorf("unexpected environment or level: %v %v", ev["environment"], ev["level"])
	}
	values := sentExceptions(t, ev)
	if m := values[0]["mechanism"].(map[string]any); m["type"] != "cronitor.job" || m["handled"] != false {
		t.Errorf("a job failure is unhandled with mechanism cronitor.job, got %v", m)
	}
	for _, f := range valueFrames(values[0]) {
		if fr := f.(map[string]any); strings.HasPrefix(fr["function"].(string), "RunJob") || strings.HasPrefix(fr["function"].(string), "Job") {
			t.Errorf("the wrapper's own frames must be left out, got %v", fr["function"])
		}
	}
}

func TestJobCaptureCanBeTurnedOff(t *testing.T) {
	srv := jobServer(t, 0)
	failing := func() (any, error) { return nil, errors.New("expected") }

	Job("k", failing, WithCaptureExceptions(false)) //nolint:errcheck
	CaptureExceptions = false
	Job("k", failing)                              //nolint:errcheck
	Job("k", failing, WithCaptureExceptions(true)) //nolint:errcheck

	if n := len(srv.Envelopes(t)); n != 1 {
		t.Errorf("only the job that turns capture back on should send an event, got %d", n)
	}
}

func TestFailedJobWithoutIngestKeyDoesNothingNew(t *testing.T) {
	srv := jobServer(t, 0)
	logs := captureLog(t)
	IngestKey = ""

	Job("k", func() (any, error) { return nil, errors.New("expected") }) //nolint:errcheck
	func() {
		defer func() { recover() }()                        //nolint:errcheck
		Job("k", func() (any, error) { panic("expected") }) //nolint:errcheck
	}()

	if n := len(srv.Requests()); n != 4 {
		t.Errorf("want only the run and fail pings, got %d requests", n)
	}
	ingest.mu.Lock()
	running := ingest.running
	ingest.mu.Unlock()
	if running || logs.Len() != 0 {
		t.Errorf("no goroutine and no log line without an ingest key, got running=%v log %q", running, logs.String())
	}
}

func TestFailedJobWaitsAtMostJobEventWait(t *testing.T) {
	release := make(chan struct{})
	newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/e") {
			<-release
		}
	})
	t.Cleanup(func() { close(release) })
	APIKey = fakeAPIKey
	IngestKey = fakeIngestKey
	IngestTimeout = 10 * time.Second
	jobEventWait = 200 * time.Millisecond
	t.Cleanup(func() { jobEventWait = 2 * time.Second })
	boom := errors.New("expected")

	start := time.Now()
	_, err := Job("k", func() (any, error) { return nil, boom })
	elapsed := time.Since(start)
	if err != boom {
		t.Fatalf("job should return its own error, got %v", err)
	}
	if elapsed < 200*time.Millisecond || elapsed > 2*time.Second {
		t.Errorf("the job should wait for its event about jobEventWait, took %v", elapsed)
	}
}
