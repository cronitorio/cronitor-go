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
func New() fiber.Handler {
	return func(c *fiber.Ctx) (err error) {
		scope := cronitor.NewScope()
		c.SetUserContext(cronitor.ContextWithScope(c.UserContext(), scope))
		scope.SetRequest(request(c))
		cronitor.RunWithScope(scope, func() {
			defer func() {
				if r := recover(); r != nil {
					scope.SetTransaction(strings.Clone(c.Method() + " " + c.Route().Path))
					panic(r)
				}
			}()
			err = c.Next()
		})
		return err
	}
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
