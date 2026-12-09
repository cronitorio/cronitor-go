package cronitorfiber_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"

	cronitorfiber "github.com/cronitorio/cronitor-go/fiber"
	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

func TestPanicIsUnhandledWithRequest(t *testing.T) {
	sink := cronitortest.NewServer(t)
	app := fiber.New()
	app.Use(recover.New(), cronitorfiber.New())
	app.Get("/orders/:id", func(c *fiber.Ctx) error {
		cronitor.ScopeFromContext(c.UserContext()).SetUser(cronitor.User{ID: "u_1"})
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
	frames := exc["stacktrace"].(map[string]any)["frames"].([]any)
	for _, f := range frames {
		if fr := f.(map[string]any); strings.HasSuffix(fr["abs_path"].(string), "/fiber/fiber.go") {
			t.Errorf("the stack has a frame of the integration itself: %v", fr["function"])
		}
	}
	if top := frames[len(frames)-1].(map[string]any); !strings.HasPrefix(top["function"].(string), "TestPanicIsUnhandledWithRequest.") {
		t.Errorf("the newest frame is %v, want the handler that panicked", top["function"])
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
	names := []string{funcName(cronitorfiber.New())}
	for _, name := range names {
		if !strings.HasPrefix(name, "github.com/cronitorio/cronitor-go/fiber.") {
			t.Errorf("the handler is %s, not a function of this package", name)
		}
	}
}
