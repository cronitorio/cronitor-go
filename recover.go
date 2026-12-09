package cronitor

import (
	"context"
	"net/http"
	"runtime"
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
// behaves as if it was not there. Defer it directly. A panic it raises again
// is not captured a second time by an outer Recover or RecoverAndRepanic.
func RecoverAndRepanic(opts ...CaptureOption) {
	if value := recover(); value != nil {
		capturePanic(value, true, newCaptureConfig(opts))
		repanic(value)
	}
}

// RecoverAndRepanicWithContext is RecoverAndRepanic with the scope ctx
// carries.
func RecoverAndRepanicWithContext(ctx context.Context, opts ...CaptureOption) {
	if value := recover(); value != nil {
		capturePanic(value, true, newCaptureConfig(append(opts, WithContext(ctx))))
		repanic(value)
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
// scope, and keeps it when the request has ended and the calling goroutine
// serves another one. A goroutine started with a go statement has the
// global scope instead. A panic in fn is captured like RecoverAndRepanic and
// then crashes the program, as it would without Go.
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

func repanic(value any) {
	panic(value)
}

func capturePanicTracked(value any, cfg captureConfig) (string, <-chan struct{}) {
	if value == http.ErrAbortHandler {
		return "", nil
	}
	all := currentStack().runtimeFrames()
	if raisedAgain(all) || cfg.scope.panicSent(value) {
		return "", nil
	}
	if cfg.level == "" {
		cfg.level = LevelFatal
	}
	frames := panicFrames(all)
	if panicSite(all) < 0 && len(cfg.panicStack) > 0 {
		if parsed := parseGoroutineTrace(cfg.panicStack); len(parsed) > 0 {
			frames = panicFrames(parsed)
		}
	}
	id, done := captureExceptionTracked(panicAsError(value), frames, mechanism{Type: "panic", Handled: false}, cfg)
	if id != "" {
		cfg.scope.markPanicSent(value)
	}
	return id, done
}

// panicFrames is the stack of all, newest first, from where the panic being
// recovered was raised, or all of it when no panic is unwinding.
func panicFrames(all []runtime.Frame) []frame {
	if site := panicSite(all); site >= 0 {
		all = all[site:]
	}
	return toFrames(all)
}
