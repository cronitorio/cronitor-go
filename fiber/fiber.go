// Package cronitorfiber reports errors from Fiber v2 apps to Cronitor.
package cronitorfiber

import (
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v2"

	cronitor "github.com/cronitorio/cronitor-go/v2"
)

// New returns middleware that gives every request its own Cronitor scope,
// with the request. The scope is on c.UserContext(). A panic is sent as an
// unhandled fatal event, with the route ("GET /orders/:id") as the
// transaction, and re-panics, so register New after the recover middleware:
//
//	app.Use(recover.New(), cronitorfiber.New())
func New() fiber.Handler { return handle }

// handle is a function of this package, not a closure made in New: New is
// inlined into the application, and a closure would be compiled as one of
// the application's own functions and show up in its stack traces.
func handle(c *fiber.Ctx) (err error) {
	scope := cronitor.NewScope()
	c.SetUserContext(cronitor.ContextWithScope(c.UserContext(), scope))
	scope.SetRequest(request(c))
	cronitor.RunWithScope(scope, func() {
		returned := false
		// Fiber knows the route once the handler ran. This runs while a
		// panic unwinds and does not recover it, so the panic keeps the
		// stack of where it was raised.
		defer func() {
			if !returned {
				scope.SetTransaction(strings.Clone(c.Method() + " " + c.Route().Path))
			}
		}()
		err = c.Next()
		returned = true
	})
	return err
}

// request copies what Fiber exposes of the request; its strings are only
// valid until the handler returns.
func request(c *fiber.Ctx) cronitor.Request {
	headers := http.Header{}
	for name, values := range c.GetReqHeaders() {
		for _, v := range values {
			headers.Add(strings.Clone(name), strings.Clone(v))
		}
	}
	return cronitor.Request{
		Method:      strings.Clone(c.Method()),
		URL:         strings.Clone(c.Protocol() + "://" + c.Hostname() + c.Path()),
		QueryString: string(c.Request().URI().QueryString()),
		Headers:     headers,
		RemoteAddr:  strings.Clone(c.IP()),
	}
}
