// Package cronitorgin reports errors from gin apps to Cronitor.
package cronitorgin

import (
	"github.com/gin-gonic/gin"

	cronitor "github.com/cronitorio/cronitor-go/v2"
)

// New returns middleware that gives every request its own Cronitor scope,
// with the request and the route ("GET /orders/:id") as the transaction. The
// scope is on c.Request.Context(). A panic is sent as an unhandled fatal
// event and re-panics, so register New after gin.Recovery:
//
//	r.Use(gin.Recovery(), cronitorgin.New())
func New() gin.HandlerFunc { return handle }

// handle is a function of this package, not a closure made in New: New is
// inlined into the application, and a closure would be compiled as one of
// the application's own functions and show up in its stack traces.
func handle(c *gin.Context) {
	scope := cronitor.NewScope()
	c.Request = c.Request.WithContext(cronitor.ContextWithScope(c.Request.Context(), scope))
	scope.SetHTTPRequest(c.Request)
	if route := c.FullPath(); route != "" {
		scope.SetTransaction(c.Request.Method + " " + route)
	}
	cronitor.RunWithScope(scope, c.Next)
}
