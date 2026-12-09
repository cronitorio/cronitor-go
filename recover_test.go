package cronitor

import (
	"strings"
	"testing"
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
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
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
