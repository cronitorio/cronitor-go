package cronitor

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func nilMapWrite() {
	var m map[string]int
	m["x"]++
}

func TestRecoverSendsUnhandledFatalFromPanicSite(t *testing.T) {
	srv := captureServer(t)
	func() {
		defer Recover()
		func() {
			defer RecoverAndRepanic()
			nilMapWrite()
		}()
	}()

	events := srv.Envelopes(t)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	for _, env := range events {
		ev := env.Event
		values := sentExceptions(t, ev)
		last := values[len(values)-1]
		mech := last["mechanism"].(map[string]any)
		if mech["type"] != "panic" || mech["handled"] != false || ev["level"] != "fatal" {
			t.Errorf("mechanism %v level %v", mech, ev["level"])
		}
		frames := valueFrames(last)
		top := frames[len(frames)-1].(map[string]any)
		if top["function"] != "nilMapWrite" || !strings.Contains(top["context_line"].(string), `m["x"]++`) {
			t.Errorf("top frame is %v, want the panic site", top["function"])
		}
	}
}

// stalledIngest is an ingest host that accepts events and does not answer
// until the test ends.
func stalledIngest(t *testing.T) {
	t.Helper()
	release := make(chan struct{})
	newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/e") {
			<-release
		}
	})
	t.Cleanup(func() { close(release) })
	IngestKey = fakeIngestKey
	IngestTimeout = 10 * time.Second
}

// panickingRequest serves one request that panics through Middleware and
// returns how long the panic took to come back out.
func panickingRequest(t *testing.T) time.Duration {
	t.Helper()
	h := Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	start := time.Now()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was not re-raised")
			}
		}()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/explode", nil))
	}()
	return time.Since(start)
}

func TestPanicFlushTimeoutDefaultsToTwoSeconds(t *testing.T) {
	if PanicFlushTimeout != 2*time.Second || DefaultPanicFlushTimeout != 2*time.Second {
		t.Errorf("PanicFlushTimeout is %v, default %v", PanicFlushTimeout, DefaultPanicFlushTimeout)
	}
}

// A server survives the panic of a request, so it can choose not to hold
// the request while the event is sent.
func TestPanicFlushTimeoutSetsOrDisablesTheWait(t *testing.T) {
	stalledIngest(t)

	PanicFlushTimeout = 0
	if took := panickingRequest(t); took > time.Second {
		t.Errorf("with PanicFlushTimeout = 0 the panicking request was held %v", took)
	}
	PanicFlushTimeout = 300 * time.Millisecond
	if took := panickingRequest(t); took < 300*time.Millisecond || took > 1500*time.Millisecond {
		t.Errorf("with PanicFlushTimeout = 300ms the panicking request was held %v", took)
	}
}
