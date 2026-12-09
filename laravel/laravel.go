// Package cronitorlaravel reports errors from Laravel Go (go.laravel.com)
// apps to Cronitor.
package cronitorlaravel

import (
	"context"
	"errors"

	"go.laravel.com/web"

	cronitor "github.com/cronitorio/cronitor-go/v2"
)

// Report is a web.Errors.Report hook that sends server errors to Cronitor:
//
//	laravel.New(laravel.Options{Errors: web.Errors{Report: cronitorlaravel.Report}})
//
// A recovered panic, in a handler or in background work, is sent as an
// unhandled fatal event whose stack starts where it panicked; an error a
// handler returned with web.Fail is sent as a handled error. During a
// request the event carries the request and the route ("POST /orders/{id}")
// as the transaction. Wrap the app in cronitor.Middleware so that the user,
// tags and breadcrumbs a handler sets stay with its request.
func Report(ctx context.Context, err error) {
	opts := []cronitor.CaptureOption{cronitor.WithContext(ctx)}
	if r, ok := ctx.(*web.Request); ok {
		scope := cronitor.ScopeFromContext(r)
		if scope == nil {
			scope = cronitor.NewScope()
			scope.SetHTTPRequest(r.Request)
			opts = append(opts, cronitor.WithContext(cronitor.ContextWithScope(ctx, scope)))
		}
		if route := r.Route().URI; route != "" {
			scope.SetTransaction(r.Method + " " + route)
		}
	}
	var panicked *web.PanicError
	if errors.As(err, &panicked) {
		cronitor.CapturePanic(panicked.Value, append(opts, cronitor.WithStackTrace(panicked.Stack))...)
		return
	}
	cronitor.CaptureException(err, opts...)
}
