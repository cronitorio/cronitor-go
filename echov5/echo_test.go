package cronitorechov5_test

import (
	"encoding/json"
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
	if ev["transaction"] != "GET /orders/:id" || req["method"] != "GET" || req["url"] != "http://example.com/orders/7" || req["query_string"] != "x=[Filtered]" {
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

// A message that a handler sends itself has the request, the route and what
// the handler put on the scope, as a panic has. The next request has none
// of it.
func TestMessageInARequestHasTheRequestAndItsScope(t *testing.T) {
	sink := cronitortest.NewServer(t)
	e := echo.New()
	e.Use(middleware.Recover(), cronitorechov5.New())
	e.GET("/orders/:id", func(c *echo.Context) error {
		if c.Param("id") == "7" {
			cronitor.SetTag("order", "7")
			cronitor.AddBreadcrumb(cronitor.Breadcrumb{Category: "db", Message: "loaded order 7"})
		}
		cronitor.CaptureMessage("slow order "+c.Param("id"), cronitor.WithLevel(cronitor.LevelWarning))
		return c.NoContent(http.StatusNoContent)
	})
	var events []map[string]any
	for i, id := range []string{"7", "8"} {
		req := httptest.NewRequest(http.MethodGet, "/orders/"+id+"?x=1", nil)
		req.Header.Set("Cookie", "theme=dark-7c1")
		req.Header.Set("X-Forwarded-For", "198.51.100.9")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status %d", rec.Code)
		}
		if events = sink.Events(t); len(events) != i+1 {
			t.Fatalf("got %d events after request %d", len(events), i+1)
		}
		ev := events[i]
		message, _ := ev["message"].(map[string]any)
		sent, _ := ev["request"].(map[string]any)
		if message["formatted"] != "slow order "+id || ev["level"] != "warning" {
			t.Errorf("event %d: message %v level %v", i, ev["message"], ev["level"])
		}
		if ev["transaction"] != "GET /orders/:id" || sent["method"] != "GET" || sent["url"] != "http://example.com/orders/"+id || sent["query_string"] != "x=[Filtered]" {
			t.Errorf("event %d: transaction %v request %v", i, ev["transaction"], sent)
		}
		// No error, and neither the cookie nor an address of the client:
		// 192.0.2.1 is the RemoteAddr of httptest.NewRequest.
		raw, _ := json.Marshal(ev)
		for _, absent := range []string{`"exception"`, `"mechanism"`, `"stacktrace"`, "dark-7c1", "198.51.100.9", "192.0.2.1"} {
			if strings.Contains(string(raw), absent) {
				t.Errorf("event %d has %s: %s", i, absent, raw)
			}
		}
	}
	first, second := events[0], events[1]
	list, _ := first["breadcrumbs"].(map[string]any)
	crumbs, _ := list["values"].([]any)
	if tags, _ := first["tags"].(map[string]any); tags["order"] != "7" || len(crumbs) != 1 || crumbs[0].(map[string]any)["message"] != "loaded order 7" {
		t.Errorf("the first event has tags %v breadcrumbs %v", first["tags"], first["breadcrumbs"])
	}
	if tags, _ := second["tags"].(map[string]any); tags["order"] != nil || second["breadcrumbs"] != nil {
		t.Errorf("the second request has the tag or the breadcrumb of the first: tags %v breadcrumbs %v", second["tags"], second["breadcrumbs"])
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

// The values of a query are personal data: a search, an e-mail address.
// They are sent only with SendDefaultPII; the names are always sent.
func TestQueryValuesAreSentOnlyWithSendDefaultPII(t *testing.T) {
	sink := cronitortest.NewServer(t)
	e := echo.New()
	e.Use(middleware.Recover(), cronitorechov5.New())
	e.GET("/search", func(c *echo.Context) error {
		cronitor.CaptureMessage("searched")
		return c.NoContent(http.StatusNoContent)
	})
	defer func() { cronitor.SendDefaultPII = false }()
	for i, want := range []string{"email=[Filtered]&page=[Filtered]&flag", "email=ada%40example.test&page=2&flag"} {
		cronitor.SendDefaultPII = i == 1
		e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/search?email=ada%40example.test&page=2&flag", nil))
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
