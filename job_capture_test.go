package cronitor

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func explode(value any) { panic(value) }

func TestPanickingJobSendsTheStackAtThePanicAndPanicsAgain(t *testing.T) {
	srv := jobServer(t, 0)
	boom := errors.New("boom")

	for _, value := range []any{boom, "kaboom"} {
		func() {
			defer func() {
				if r := recover(); r != value {
					t.Errorf("the job should panic again with %v, got %v", value, r)
				}
			}()
			Job("k", func() (any, error) { explode(value); return nil, nil }) //nolint:errcheck
		}()
	}

	envelopes := srv.Envelopes(t)
	if len(envelopes) != 2 {
		t.Fatalf("want one event per panicking run, got %d", len(envelopes))
	}
	for i, want := range []struct{ typ, value string }{{"*errors.errorString", "boom"}, {"panic", "kaboom"}} {
		ev := envelopes[i].Event
		if ev["tags"].(map[string]any)["cronitor.monitor"] != "k" {
			t.Errorf("event %d should be bound to the job", i)
		}
		v := sentExceptions(t, ev)[0]
		if v["type"] != want.typ || v["value"] != want.value {
			t.Errorf("event %d: want %s %q, got %v %v", i, want.typ, want.value, v["type"], v["value"])
		}
		if m := v["mechanism"].(map[string]any); m["type"] != "cronitor.job" || m["handled"] != false {
			t.Errorf("event %d: a panic is unhandled with mechanism cronitor.job, got %v", i, m)
		}
		frames := valueFrames(v)
		if last := frames[len(frames)-1].(map[string]any); last["function"] != "explode" {
			t.Errorf("event %d: the panicking function should be the last frame, got %v", i, last["function"])
		}
	}
}

func TestCapturesInsideAJobAreBoundToItsRun(t *testing.T) {
	srv := jobServer(t, 0)
	Environment = "production"

	Job("import-orders", func() (any, error) { //nolint:errcheck
		CaptureMessage("inside")
		CaptureException(errors.New("inside"))
		NewMonitor("import-orders").CaptureMessage("same monitor")
		CaptureMessage("other monitor", WithMonitor("billing"))
		return nil, nil
	}, WithJobEnv("staging"))
	CaptureMessage("after")

	series := pingsFor(srv.Requests())[0].Query.Get("series")
	want := []struct{ monitor, series, env any }{
		{"import-orders", series, "staging"},
		{"import-orders", series, "staging"},
		{"import-orders", series, "staging"},
		{"billing", nil, "production"},
		{nil, nil, "production"},
	}
	envelopes := srv.Envelopes(t)
	if len(envelopes) != len(want) {
		t.Fatalf("want %d events, got %d", len(want), len(envelopes))
	}
	for i, w := range want {
		ev := envelopes[i].Event
		tags := ev["tags"].(map[string]any)
		if tags["cronitor.monitor"] != w.monitor || tags["cronitor.series"] != w.series || ev["environment"] != w.env {
			t.Errorf("event %d: want %v %v %v, got %v %v", i, w.monitor, w.series, w.env, tags, ev["environment"])
		}
	}
}

type codeError struct{ code int }

func (e codeError) Error() string { return "code " + strconv.Itoa(e.code) }

func TestAnErrorIsSentOncePerRun(t *testing.T) {
	sentinel := errors.New("sentinel")
	cases := []struct {
		name   string
		run    func()
		events int
	}{
		{"captured then returned", func() {
			Job("k", func() (any, error) { CaptureException(sentinel); return nil, sentinel }) //nolint:errcheck
		}, 1},
		{"comparable value captured then returned", func() {
			Job("k", func() (any, error) { CaptureException(codeError{7}); return nil, codeError{7} }) //nolint:errcheck
		}, 1},
		{"uncomparable value captured then returned", func() {
			err := uncomparableError{parts: []string{"a"}}
			Job("k", func() (any, error) { CaptureException(err); return nil, err }) //nolint:errcheck
		}, 2},
		{"explicit captures always send", func() {
			CaptureException(sentinel)
			CaptureException(sentinel)
		}, 2},
		{"captured in an earlier run", func() {
			Job("k", func() (any, error) { CaptureException(sentinel); return nil, nil }) //nolint:errcheck
			Job("k", func() (any, error) { return nil, sentinel })                        //nolint:errcheck
		}, 2},
		{"nested jobs", func() {
			Job("outer", func() (any, error) { //nolint:errcheck
				return Job("inner", func() (any, error) { return nil, sentinel })
			})
		}, 1},
		{"nested panics", func() {
			defer func() { recover() }()       //nolint:errcheck
			Job("outer", func() (any, error) { //nolint:errcheck
				return Job("inner", func() (any, error) { panic("kaboom") })
			})
		}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := jobServer(t, 0)
			c.run()
			envelopes := srv.Envelopes(t)
			if len(envelopes) != c.events {
				t.Fatalf("want %d events, got %d", c.events, len(envelopes))
			}
			if tags := envelopes[0].Event["tags"].(map[string]any); strings.HasPrefix(c.name, "nested") && tags["cronitor.monitor"] != "inner" {
				t.Errorf("the event should be bound to the inner job, got %v", tags)
			}
		})
	}
}

func TestNilLoggerNeverBreaksAJob(t *testing.T) {
	newTestServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	IngestKey = fakeIngestKey
	Logger = nil
	boom := errors.New("expected")

	if _, err := Job("k", func() (any, error) { return nil, boom }); err != boom {
		t.Fatalf("job should return its own error, got %v", err)
	}
	IngestKey = ""
	CaptureMessage("no ingest key")
	Flush(5 * time.Second)
}

func TestCurrentJobGivesTheRunToPassToOtherGoroutines(t *testing.T) {
	srv := jobServer(t, 0)
	if _, _, ok := CurrentJob(); ok {
		t.Error("no job is running")
	}
	var key, series string
	Job("k", func() (any, error) { //nolint:errcheck
		key, series, _ = CurrentJob()
		return nil, nil
	})
	if key != "k" || series != pingsFor(srv.Requests())[0].Query.Get("series") {
		t.Errorf("want the job's key and run series, got %q %q", key, series)
	}
}

// A job that panics inside a layer that reports panics itself sends one
// event, the job's, and the outer layer does not wait a second time.
func TestPanickingJobUnderARecoverLayerIsSentOnce(t *testing.T) {
	layers := map[string]func(fn func()){
		"RecoverAndRepanic": func(fn func()) {
			defer RecoverAndRepanic()
			fn()
		},
		"Middleware": func(fn func()) {
			h := Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { fn() }))
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/cron/nightly", nil))
		},
		"RecoverAndRepanic around an outer Job": func(fn func()) {
			defer RecoverAndRepanic()
			Job("outer", func() (any, error) { fn(); return nil, nil }) //nolint:errcheck
		},
		"Go": func(fn func()) {
			scope := NewScope()
			RunWithScope(scope, func() { (&binding{scope: scope, fn: fn}).call() })
		},
	}
	for name, layer := range layers {
		t.Run(name, func(t *testing.T) {
			srv := jobServer(t, 0)
			func() {
				defer func() {
					if r := recover(); r != "boom in job" {
						t.Errorf("the panic should reach the caller unchanged, got %v", r)
					}
				}()
				layer(func() { Job("nightly", func() (any, error) { panic("boom in job") }) }) //nolint:errcheck
			}()

			ev := onlyEvent(t, srv)
			values := sentExceptions(t, ev)
			if m := values[0]["mechanism"].(map[string]any); m["type"] != "cronitor.job" || ev["tags"].(map[string]any)["cronitor.monitor"] != "nightly" {
				t.Errorf("the one event should be the job's, got mechanism %v tags %v", m, ev["tags"])
			}
		})
	}
}

// With capture turned off for the job, or when the job did not send the
// panic, the outer layer still reports it.
func TestPanickingJobThatSentNothingIsReportedByTheOuterLayer(t *testing.T) {
	srv := jobServer(t, 0)
	func() {
		defer func() { _ = recover() }()
		defer RecoverAndRepanic()
		Job("nightly", func() (any, error) { panic("boom in job") }, WithCaptureExceptions(false)) //nolint:errcheck
	}()
	values := sentExceptions(t, onlyEvent(t, srv))
	if m := values[0]["mechanism"].(map[string]any); m["type"] != "panic" {
		t.Errorf("mechanism %v, want the outer layer's", m)
	}
}
