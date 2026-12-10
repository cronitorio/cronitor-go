// Package cronitorlaravel reports errors from Laravel Go (go.laravel.com)
// apps to Cronitor.
package cronitorlaravel

import (
	"context"
	"errors"
	"sync/atomic"

	"go.laravel.com/web"

	cronitor "github.com/cronitorio/cronitor-go/v2"
)

// warned is set once Report has logged that a request did not pass through
// Middleware.
var warned atomic.Bool

// boundKey marks the context of a request that passed through Middleware.
type boundKey struct{}

// Report is a web.Errors.Report hook that sends server errors to Cronitor.
// Use it together with Middleware:
//
//	laravel.New(laravel.Options{
//		Middleware: func(m *laravel.Middleware, _ *config.Config) {
//			m.Web.Append(cronitorlaravel.Middleware{})
//			m.API.Append(cronitorlaravel.Middleware{})
//		},
//		Errors: web.Errors{Report: cronitorlaravel.Report},
//	})
//
// A recovered panic, in a handler or in background work, is sent as an
// unhandled fatal event whose stack starts where it panicked; an error a
// handler returned with web.Fail is sent as a handled error. During a
// request the event carries the request and the route ("POST /orders/{id}")
// as the transaction.
//
// Report alone does not keep requests apart. Laravel Go runs the handler of
// a route on a goroutine of its own, and without Middleware that goroutine
// is in no request: cronitor.SetUser, SetTag, SetContext and AddBreadcrumb
// in a handler then change the global scope, and the user of one request is
// sent with the events of every other one. The first time Report gets an
// error of a routed request that did not pass through Middleware it logs a
// warning to cronitor.Logger.
func Report(ctx context.Context, err error) {
	opts := []cronitor.CaptureOption{cronitor.WithContext(ctx)}
	if r, ok := ctx.(*web.Request); ok {
		scope := cronitor.ScopeFromContext(r)
		if scope == nil {
			scope = cronitor.NewScope()
			scope.SetHTTPRequest(r.Request)
			opts = append(opts, cronitor.WithContext(cronitor.ContextWithScope(ctx, scope)))
		}
		route := r.Route().URI
		if route != "" {
			scope.SetTransaction(r.Method + " " + route)
		}
		if bound, _ := r.Context().Value(boundKey{}).(bool); !bound && route != "" {
			warnUnbound(r.Method + " " + route)
		}
	}
	var panicked *web.PanicError
	if errors.As(err, &panicked) {
		cronitor.CapturePanic(panicked.Value, append(opts, cronitor.WithStackTrace(panicked.Stack))...)
		return
	}
	cronitor.CaptureException(err, opts...)
}

// warnUnbound logs, once per process, that the request of the given route
// did not pass through Middleware.
func warnUnbound(route string) {
	logger := cronitor.Logger
	if logger == nil || !warned.CompareAndSwap(false, true) {
		return
	}
	logger.Printf("cronitorlaravel.Report: the request %s did not pass through cronitorlaravel.Middleware{}. "+
		"Without it, what a handler sets with cronitor.SetUser, SetTag, SetContext and AddBreadcrumb goes to the global scope "+
		"and is sent with the events of other requests. Add cronitorlaravel.Middleware{} to the web and API middleware stacks. "+
		"This is logged once.", route)
}

// Middleware gives the handlers of a route their request's Cronitor scope
// with the route ("POST /orders/{id}") as the transaction, so that the
// events a handler sends itself have the route as well. Add it to the web
// and API stacks, where the route is known:
//
//	laravel.New(laravel.Options{
//		Middleware: func(m *laravel.Middleware, _ *config.Config) {
//			m.Web.Append(cronitorlaravel.Middleware{})
//			m.API.Append(cronitorlaravel.Middleware{})
//		},
//		Errors: web.Errors{Report: cronitorlaravel.Report},
//	})
//
// Laravel Go runs the handler of a route with a time limit on a goroutine of
// its own. Middleware makes the scope the current one there, so SetUser,
// SetTag and AddBreadcrumb in a handler stay with its request. It uses the
// scope of cronitor.Middleware when the app is wrapped in it, and makes one
// for the request otherwise.
type Middleware struct{}

// Handle implements web.Middleware.
func (Middleware) Handle(r *web.Request, next web.Next) (res *web.Response) {
	scope := cronitor.ScopeFromContext(r)
	ctx := context.WithValue(r.Context(), boundKey{}, true)
	if scope == nil {
		scope = cronitor.NewScope()
		scope.SetHTTPRequest(r.Request)
		ctx = cronitor.ContextWithScope(ctx, scope)
	}
	r = r.WithContext(ctx)
	if route := r.Route().URI; route != "" {
		scope.SetTransaction(r.Method + " " + route)
	}
	cronitor.RunWithScope(scope, func() { res = next(r) })
	return res
}
