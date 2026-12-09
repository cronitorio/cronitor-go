package cronitorechov5_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	cronitorechov5 "github.com/cronitorio/cronitor-go/echov5"
	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

func TestPanicIsUnhandledWithRequest(t *testing.T) {
	sink := cronitortest.NewServer(t)
	e := echo.New()
	e.Use(middleware.Recover(), cronitorechov5.New())
	e.GET("/orders/:id", func(c *echo.Context) error {
		cronitor.SetUser(cronitor.User{ID: "u_1"})
		panic("boom")
	})
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/orders/7?x=1", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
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
		if fr := f.(map[string]any); strings.HasSuffix(fr["abs_path"].(string), "/echov5/echo.go") {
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
	names := []string{funcName(cronitorechov5.New()), funcName(cronitorechov5.New()(func(*echo.Context) error { return nil }))}
	for _, name := range names {
		if !strings.HasPrefix(name, "github.com/cronitorio/cronitor-go/echov5.") {
			t.Errorf("the handler is %s, not a function of this package", name)
		}
	}
}
