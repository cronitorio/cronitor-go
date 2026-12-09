package cronitor

import (
	"context"
	"net/http"
	"time"
)

// panicFlushWait is how long a panic that is re-raised waits for its event
// to be sent, so it is not lost when the panic ends the process.
var panicFlushWait = 2 * time.Second

// Recover captures a panic as an unhandled fatal event and stops it. Defer
// it directly; called from another deferred function it recovers nothing:
//
//	defer cronitor.Recover()
func Recover(opts ...CaptureOption) {
	if value := recover(); value != nil {
		capturePanic(value, false, newCaptureConfig(opts))
	}
}

// RecoverWithContext is Recover with the scope ctx carries.
func RecoverWithContext(ctx context.Context, opts ...CaptureOption) {
	if value := recover(); value != nil {
		capturePanic(value, false, newCaptureConfig(append(opts, WithContext(ctx))))
	}
}

// RecoverAndRepanic captures a panic like Recover, waits up to 2 seconds for
// the event to be sent, and panics again with the same value, so the program
// behaves as if it was not there. Defer it directly.
func RecoverAndRepanic(opts ...CaptureOption) {
	if value := recover(); value != nil {
		capturePanic(value, true, newCaptureConfig(opts))
		panic(value)
	}
}

// RecoverAndRepanicWithContext is RecoverAndRepanic with the scope ctx
// carries.
func RecoverAndRepanicWithContext(ctx context.Context, opts ...CaptureOption) {
	if value := recover(); value != nil {
		capturePanic(value, true, newCaptureConfig(append(opts, WithContext(ctx))))
		panic(value)
	}
}

// CapturePanic sends a value already recovered from a panic as an unhandled
// fatal event, for frameworks that recover panics themselves and hand you
// the value. Called while the panic is unwinding (in the deferred function
// or a hook it calls), the stack starts where the panic happened. It
// returns the event id, or "" when nothing was queued.
func CapturePanic(value any, opts ...CaptureOption) (id string) {
	defer recoverCapture(&id)
	if value == nil {
		return ""
	}
	id, _ = capturePanicTracked(value, newCaptureConfig(opts))
	return id
}

// Go runs fn on a new goroutine that shares the calling goroutine's request
// scope. A panic in fn is captured like RecoverAndRepanic and then crashes
// the program, as it would without Go.
func Go(fn func()) {
	scope := boundScope()
	go func() {
		defer bindScope(scope)()
		defer RecoverAndRepanic()
		fn()
	}()
}

func capturePanic(value any, wait bool, cfg captureConfig) {
	var id string
	defer recoverCapture(&id)
	var done <-chan struct{}
	id, done = capturePanicTracked(value, cfg)
	if !wait || done == nil {
		return
	}
	timer := time.NewTimer(panicFlushWait)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func capturePanicTracked(value any, cfg captureConfig) (string, <-chan struct{}) {
	if value == http.ErrAbortHandler {
		return "", nil
	}
	if cfg.level == "" {
		cfg.level = LevelFatal
	}
	return captureExceptionTracked(panicAsError(value), currentStack(), mechanism{Type: "panic", Handled: false}, cfg)
}
