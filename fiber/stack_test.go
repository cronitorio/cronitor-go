package cronitorfiber_test

import (
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"

	cronitorfiber "github.com/cronitorio/cronitor-go/fiber"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

// The integration reads the route while a panic unwinds. It must not
// recover the panic and raise it again to do so: the stack of a panic
// starts where it was last raised.
func TestPanicIsNotRaisedAgainByTheIntegration(t *testing.T) {
	cronitortest.NewServer(t)
	var trace string
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		defer func() {
			if recover() != nil {
				trace = string(debug.Stack())
			}
		}()
		return c.Next()
	})
	app.Use(cronitorfiber.New())
	app.Get("/orders/:id", func(c *fiber.Ctx) error { panic("boom") })
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/orders/7", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	// In a goroutine trace the caller of panic follows it: two lines for
	// panic, then the function that raised it and its file.
	lines := strings.Split(trace, "\n")
	raised := 0
	for i, line := range lines {
		if !strings.HasPrefix(line, "panic(") || i+3 >= len(lines) {
			continue
		}
		raised++
		if strings.Contains(lines[i+3], "/fiber/fiber.go:") {
			t.Errorf("the integration raised the panic again: %s at %s", lines[i+2], strings.TrimSpace(lines[i+3]))
		}
	}
	if raised == 0 {
		t.Fatalf("no panic in the trace:\n%s", trace)
	}
}
