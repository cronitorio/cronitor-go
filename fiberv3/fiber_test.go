package cronitorfiberv3_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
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
	if ev["transaction"] != "GET /orders/:id" || req["method"] != "GET" || req["url"] != "http://example.com/orders/7" || req["query_string"] != "x=[Filtered]" {
		t.Errorf("transaction %v request %v", ev["transaction"], req)
	}
	if ev["user"].(map[string]any)["id"] != "u_1" {
		t.Errorf("user %v", ev["user"])
	}
	frames := exc["stacktrace"].(map[string]any)["frames"].([]any)
	for _, f := range frames {
		if fr := f.(map[string]any); strings.HasSuffix(fr["abs_path"].(string), "/fiberv3/fiber.go") {
			t.Errorf("the stack has a frame of the integration itself: %v", fr["function"])
		}
	}
	if top := frames[len(frames)-1].(map[string]any); !strings.HasPrefix(top["function"].(string), "TestPanicIsUnhandledWithRequest.") {
		t.Errorf("the newest frame is %v, want the handler that panicked", top["function"])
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

func funcName(fn any) string {
	return runtime.FuncForPC(reflect.ValueOf(fn).Pointer()).Name()
}

// New is inlined into the application that calls it. A closure made there
// is compiled as a function of the application, so its frame is not known
// as the SDK's and stays in stack traces. The handler has to be a function
// of this package wherever New is called from.
func TestHandlerIsAFunctionOfThisPackage(t *testing.T) {
	names := []string{funcName(cronitorfiberv3.New())}
	for _, name := range names {
		if !strings.HasPrefix(name, "github.com/cronitorio/cronitor-go/fiberv3.") {
			t.Errorf("the handler is %s, not a function of this package", name)
		}
	}
}

// The values of a query are personal data: a search, an e-mail address.
// They are sent only with SendDefaultPII; the names are always sent.
func TestQueryValuesAreSentOnlyWithSendDefaultPII(t *testing.T) {
	sink := cronitortest.NewServer(t)
	app := fiber.New()
	app.Use(recover.New(), cronitorfiberv3.New())
	app.Get("/search", func(c fiber.Ctx) error {
		cronitor.CaptureMessage("searched", cronitor.WithContext(c.Context()))
		return c.SendStatus(http.StatusNoContent)
	})
	defer func() { cronitor.SendDefaultPII = false }()
	for i, want := range []string{"email=[Filtered]&page=[Filtered]&flag", "email=ada%40example.test&page=2&flag"} {
		cronitor.SendDefaultPII = i == 1
		res, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?email=ada%40example.test&page=2&flag", nil))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		events := sink.Events(t)
		if len(events) != i+1 {
			t.Fatalf("got %d events after request %d", len(events), i+1)
		}
		req, _ := events[i]["request"].(map[string]any)
		if req["query_string"] != want || req["url"] != "http://example.com/search" {
			t.Errorf("SendDefaultPII %v: url %v query string %v, want %v", cronitor.SendDefaultPII, req["url"], req["query_string"], want)
		}
	}
}
