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
// as the transaction. Add Middleware to the route stacks so that the user,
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
	if scope == nil {
		scope = cronitor.NewScope()
		scope.SetHTTPRequest(r.Request)
		r = r.WithContext(cronitor.ContextWithScope(r.Context(), scope))
	}
	if route := r.Route().URI; route != "" {
		scope.SetTransaction(r.Method + " " + route)
	}
	cronitor.RunWithScope(scope, func() { res = next(r) })
	return res
}
