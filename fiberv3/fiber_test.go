package cronitorfiberv3_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"

	cronitorfiberv3 "github.com/cronitorio/cronitor-go/fiberv3"
	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

func TestPanicIsUnhandledWithRequest(t *testing.T) {
	sink := cronitortest.NewServer(t)
	app := fiber.New()
	app.Use(recover.New(), cronitorfiberv3.New())
	app.Get("/orders/:id", func(c fiber.Ctx) error {
		cronitor.ScopeFromContext(c.Context()).SetUser(cronitor.User{ID: "u_1"})
		panic("boom")
	})
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/orders/7?x=1", nil))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status %d", res.StatusCode)
	}

	events := sink.Events(t)
	if len(events) != 1 {
		t.Fatalf("got %d events", len(events))
	}
	ev := events[0]
	exc := ev["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)
	mech := exc["mechanism"].(map[string]any)
	req := ev["request"].(map[string]any)
	if mech["type"] != "panic" || mech["handled"] != false || ev["level"] != "fatal" {
		t.Errorf("mechanism %v level %v", mech, ev["level"])
	}
	if ev["transaction"] != "GET /orders/:id" || req["method"] != "GET" || req["url"] != "http://example.com/orders/7" || req["query_string"] != "x=1" {
		t.Errorf("transaction %v request %v", ev["transaction"], req)
	}
	if ev["user"].(map[string]any)["id"] != "u_1" {
		t.Errorf("user %v", ev["user"])
	}
}

// The request URL keeps the port of the Host header, as net/http and the
// other integrations send it.
func TestRequestURLKeepsThePort(t *testing.T) {
	sink := cronitortest.NewServer(t)
	app := fiber.New()
	app.Use(cronitorfiberv3.New())
	app.Get("/orders/:id", func(c fiber.Ctx) error {
		cronitor.CaptureMessage("slow order", cronitor.WithContext(c.Context()))
		return nil
	})
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "http://shop.example.com:8443/orders/7", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	events := sink.Events(t)
	if len(events) != 1 {
		t.Fatalf("got %d events", len(events))
	}
	if req := events[0]["request"].(map[string]any); req["url"] != "http://shop.example.com:8443/orders/7" {
		t.Errorf("request url %v", req["url"])
	}
}
