// Package cronitorechov5 reports errors from Echo v5 apps to Cronitor.
package cronitorechov5

import (
	"github.com/labstack/echo/v5"

	cronitor "github.com/cronitorio/cronitor-go/v2"
)

// New returns middleware that gives every request its own Cronitor scope,
// with the request and the route ("GET /orders/:id") as the transaction. The
// scope is on c.Request().Context(). A panic is sent as an unhandled fatal
// event and re-panics, so register New after middleware.Recover:
//
//	e.Use(middleware.Recover(), cronitorechov5.New())
func New() echo.MiddlewareFunc { return middleware }

// middleware is a function of this package, not a closure made in New: New
// is inlined into the application, and a closure would be compiled as one
// of the application's own functions and show up in its stack traces. It is
// not inlined for the same reason: the handler it returns is a closure too.
//
//go:noinline
func middleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) (err error) {
		scope := cronitor.NewScope()
		req := c.Request().WithContext(cronitor.ContextWithScope(c.Request().Context(), scope))
		c.SetRequest(req)
		scope.SetHTTPRequest(req)
		if route := c.Path(); route != "" {
			scope.SetTransaction(req.Method + " " + route)
		}
		cronitor.RunWithScope(scope, func() { err = next(c) })
		return err
	}
}
