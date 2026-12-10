package cronitor

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestBeforeSendCanChangeTheEventAndGetsTheError(t *testing.T) {
	srv := captureServer(t)
	var hints []EventHint
	BeforeSend = func(event map[string]any, hint EventHint) map[string]any {
		hints = append(hints, hint)
		delete(event["extra"].(map[string]any), "ssn")
		event["tags"].(map[string]any)["scrubbed"] = "yes"
		return event
	}
	boom := errors.New("lookup failed")
	id := CaptureException(boom, WithExtra(map[string]any{"ssn": "078-05-1120", "batch": 1}))

	ev := onlyEvent(t, srv)
	if ev["event_id"] != id || id == "" {
		t.Errorf("event id %v, CaptureException returned %q", ev["event_id"], id)
	}
	if extra := ev["extra"].(map[string]any); len(extra) != 1 || extra["batch"] != float64(1) {
		t.Errorf("extra sent as %v", extra)
	}
	if ev["tags"].(map[string]any)["scrubbed"] != "yes" {
		t.Errorf("tags sent as %v", ev["tags"])
	}
	if len(hints) != 1 || !errors.Is(hints[0].Err, boom) {
		t.Errorf("hints %v", hints)
	}
}

func TestBeforeSendReturningNilDropsTheEvent(t *testing.T) {
	srv := captureServer(t)
	BeforeSend = func(event map[string]any, _ EventHint) map[string]any {
		if event["level"] == "info" {
			return nil
		}
		return event
	}
	if id := CaptureMessage("noise"); id != "" {
		t.Errorf("a dropped event returned the id %q", id)
	}
	if id := CaptureMessage("signal", WithLevel(LevelWarning)); id == "" {
		t.Error("an event that was kept returned no id")
	}
	if got := onlyEvent(t, srv)["message"].(map[string]any)["formatted"]; got != "signal" {
		t.Errorf("sent %v", got)
	}
}

// A hook that panics drops the event, fail closed: it is where an
// application removes what must not be sent. The application goes on, and
// the SDK logs one warning per dropped event, without the panic's text.
func TestBeforeSendThatPanicsDropsTheEvent(t *testing.T) {
	srv := captureServer(t)
	logs := captureLog(t)
	BeforeSend = func(event map[string]any, _ EventHint) map[string]any {
		delete(event, "extra")
		panic("scrubber bug near 078-05-1120")
	}
	boom := errors.New("x")
	if id := CaptureMessage("lookup failed", WithExtra(map[string]any{"ssn": "078-05-1120"})); id != "" {
		t.Errorf("CaptureMessage returned %q", id)
	}
	if id := CaptureException(boom, WithExtra(map[string]any{"ssn": "078-05-1120"})); id != "" {
		t.Errorf("CaptureException returned %q", id)
	}
	Flush(0)
	if n := len(srv.Envelopes(t)); n != 0 {
		t.Errorf("%d events were sent", n)
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "BeforeSend panicked, the event was dropped") {
		t.Errorf("log %q", logs.String())
	}
	if strings.Contains(logs.String(), "078-05-1120") {
		t.Errorf("the log holds the text of the panic: %q", logs.String())
	}
}

// A hook that returns what JSON cannot hold drops the event as well.
func TestBeforeSendThatReturnsWhatCannotBeSentDropsTheEvent(t *testing.T) {
	srv := captureServer(t)
	logs := captureLog(t)
	BeforeSend = func(event map[string]any, _ EventHint) map[string]any {
		event["extra"] = map[string]any{"ch": make(chan int)}
		return event
	}
	if id := CaptureMessage("m"); id != "" {
		t.Errorf("CaptureMessage returned %q", id)
	}
	Flush(0)
	if n := len(srv.Envelopes(t)); n != 0 || !strings.Contains(logs.String(), "the event was dropped") {
		t.Errorf("%d events sent, log %q", n, logs.String())
	}
}

// The hook runs once for every event, also the events of log records and
// of panics, and never for a ping.
func TestBeforeSendRunsOnceForEveryEventAndNotForPings(t *testing.T) {
	srv := captureServer(t)
	APIKey = fakeAPIKey
	var seen []string
	BeforeSend = func(event map[string]any, hint EventHint) map[string]any {
		kind := "message"
		if _, ok := event["exception"]; ok {
			kind = "exception"
		}
		seen = append(seen, kind)
		return event
	}
	log := slog.New(NewSlogHandler(nil, &SlogOptions{EventLevel: slog.LevelError}))
	ctx := ContextWithScope(context.Background(), NewScope())
	log.ErrorContext(ctx, "charge failed")
	log.ErrorContext(ctx, "charge failed", "err", errors.New("declined"))
	func() {
		defer func() { _ = recover() }()
		defer RecoverAndRepanic()
		panic("boom")
	}()
	NewMonitor("before-send-ping").Ping(PingOptions{State: StateOK}) //nolint:errcheck
	Flush(0)

	if strings.Join(seen, ",") != "message,exception,exception" {
		t.Errorf("hook ran for %v", seen)
	}
	if n := len(srv.Envelopes(t)); n != 3 {
		t.Errorf("%d events sent", n)
	}
	if n := len(pingsFor(srv.Requests())); n != 1 {
		t.Errorf("%d pings sent", n)
	}
}
