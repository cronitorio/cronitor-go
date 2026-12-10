package cronitor

import (
	"encoding/json"
	"errors"
	"fmt"
)

// EventHint is what BeforeSend gets besides the event.
type EventHint struct {
	// Err is the error the event was captured for: the error passed to
	// CaptureException, the error a Job returned, or the panic of a panic
	// event (an error that wraps the panic value, or that value when it is
	// an error). It is nil for a message event.
	Err error
}

// BeforeSend, when set, is called with every error and message event before
// it is sent: events of CaptureException, CaptureMessage, panics, jobs and
// log records, each once. It is not called for telemetry pings.
//
// The event is the JSON object Cronitor receives, as a map, after the SDK's
// own filters and before it is trimmed to its size limit. The keys are
// those of the event as sent: "event_id", "level", "message", "exception",
// "extra", "tags", "user", "request", "contexts", "breadcrumbs" and others.
// Return the event, changed or not, to send it, or nil to drop it. What the
// SDK does not know in the returned map, such as a new top-level key, is
// not sent.
//
// BeforeSend runs on the goroutine that captures the event. It fails
// closed: when it panics, or returns what cannot be sent as an event, the
// event is dropped and a warning is logged to Logger. It never crashes the
// application.
//
//	cronitor.BeforeSend = func(event map[string]any, hint cronitor.EventHint) map[string]any {
//		if extra, ok := event["extra"].(map[string]any); ok {
//			delete(extra, "customer_note")
//		}
//		return event
//	}
var BeforeSend func(event map[string]any, hint EventHint) map[string]any

// applyBeforeSend runs BeforeSend on ev. It returns the event to send, or
// nil when the event is dropped.
func applyBeforeSend(ev *event, hint EventHint) *event {
	hook := BeforeSend
	if hook == nil {
		return ev
	}
	in, err := eventAsMap(ev)
	if err != nil {
		logger().Printf("could not pass an event to BeforeSend, the event was dropped: %v", err)
		return nil
	}
	out, panicked := callBeforeSend(hook, in, hint)
	if panicked != nil {
		logger().Printf("BeforeSend panicked, the event was dropped: panic of type %T", panicked)
		return nil
	}
	if out == nil {
		return nil
	}
	changed, err := eventFromMap(out)
	if err != nil {
		logger().Printf("BeforeSend returned an event that cannot be sent, the event was dropped: %v", err)
		return nil
	}
	if changed.EventID == "" {
		changed.EventID = ev.EventID
	}
	return changed
}

func callBeforeSend(hook func(map[string]any, EventHint) map[string]any, in map[string]any, hint EventHint) (out map[string]any, panicked any) {
	defer func() {
		if r := recover(); r != nil {
			out, panicked = nil, r
		}
	}()
	return hook(in, hint), nil
}

func eventAsMap(ev *event) (map[string]any, error) {
	data, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// eventFromMap reads the event a hook returned. A value of the wrong type,
// such as a number for "level", is an error: the hook did not mean to send
// that event.
func eventFromMap(m map[string]any) (ev *event, err error) {
	defer func() {
		// json.Marshal calls methods of the values the hook put in.
		if r := recover(); r != nil {
			ev, err = nil, fmt.Errorf("panic of type %T while encoding it", r)
		}
	}()
	data, err := json.Marshal(m)
	if err != nil {
		return nil, errorType(err)
	}
	ev = &event{}
	if err := json.Unmarshal(data, ev); err != nil {
		return nil, errorType(err)
	}
	return ev, nil
}

// errorType is a short description of an encoding error, without the
// values that the error text can quote.
func errorType(err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return fmt.Errorf("%q is not a %s", typeErr.Field, typeErr.Type)
	}
	var unsupported *json.UnsupportedTypeError
	if errors.As(err, &unsupported) {
		return fmt.Errorf("a value of type %s", unsupported.Type)
	}
	return fmt.Errorf("%T", err)
}
