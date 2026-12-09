package cronitorlaravel_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	cronitorlaravel "github.com/cronitorio/cronitor-go/laravel"
	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

func TestPanicIsUnhandledWithRequest(t *testing.T) {
	sink := cronitortest.NewServer(t)
	t.Setenv("APP_KEY", "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("APP_ENV", "production")
	t.Setenv("APP_DEBUG", "false")
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	t.Setenv("APP_URL", "http://"+srv.Listener.Addr().String())
	app, err := laravel.New(laravel.Options{
		Routes: laravel.Routes{API: func(route *routing.Router, _ *config.Config) {
			route.Get("/orders/{id}", func(r *web.Request) *web.Response {
				cronitor.ScopeFromContext(r).SetUser(cronitor.User{ID: "u_1"})
				var m map[string]int
				m["x"]++
				return web.Text("unreachable")
			})
		}},
		Errors: web.Errors{Report: cronitorlaravel.Report},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = cronitor.Middleware(app)
	srv.Start()
	res, err := http.Get(srv.URL + "/api/orders/7?x=1")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status %d", res.StatusCode)
	}

	events := sink.Events(t)
	if len(events) != 1 {
		t.Fatalf("got %d events", len(events))
	}
	ev := events[0]
	values := ev["exception"].(map[string]any)["values"].([]any)
	exc := values[len(values)-1].(map[string]any)
	mech := exc["mechanism"].(map[string]any)
	req := ev["request"].(map[string]any)
	if mech["type"] != "panic" || mech["handled"] != false || ev["level"] != "fatal" {
		t.Errorf("mechanism %v level %v", mech, ev["level"])
	}
	frames := exc["stacktrace"].(map[string]any)["frames"].([]any)
	if top := frames[len(frames)-1].(map[string]any); top["function"] != "TestPanicIsUnhandledWithRequest.func1.1" {
		t.Errorf("top frame %v", top["function"])
	}
	if ev["transaction"] != "GET /api/orders/{id}" || req["method"] != "GET" || req["query_string"] != "x=1" {
		t.Errorf("transaction %v request %v", ev["transaction"], req)
	}
	if ev["user"].(map[string]any)["id"] != "u_1" {
		t.Errorf("user %v", ev["user"])
	}
}

// serve starts an app with one API route, GET /api/orders/{id}, and returns
// the status of a request to it.
func serve(t *testing.T, wrap func(http.Handler) http.Handler, handler web.Handler) int {
	t.Helper()
	t.Setenv("APP_KEY", "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("APP_ENV", "production")
	t.Setenv("APP_DEBUG", "false")
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	t.Setenv("APP_URL", "http://"+srv.Listener.Addr().String())
	app, err := laravel.New(laravel.Options{
		Routes: laravel.Routes{API: func(route *routing.Router, _ *config.Config) {
			route.Get("/orders/{id}", handler)
		}},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(cronitorlaravel.Middleware{})
			m.API.Append(cronitorlaravel.Middleware{})
		},
		Errors: web.Errors{Report: cronitorlaravel.Report},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = wrap(app)
	srv.Start()
	res, err := http.Get(srv.URL + "/api/orders/7?x=1")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.StatusCode
}

// An event that a handler sends itself has the route too, not only the
// events that Report sends.
func TestCaptureInAHandlerHasTheRoute(t *testing.T) {
	sink := cronitortest.NewServer(t)
	status := serve(t, cronitor.Middleware, func(r *web.Request) *web.Response {
		cronitor.SetTag("order", "7")
		cronitor.CaptureException(errors.New("card declined"), cronitor.WithContext(r))
		cronitor.CaptureMessage("no context")
		return web.Text("ok")
	})
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	events := sink.Events(t)
	if len(events) != 2 {
		t.Fatalf("got %d events", len(events))
	}
	for i, ev := range events {
		req, _ := ev["request"].(map[string]any)
		if ev["transaction"] != "GET /api/orders/{id}" || req["query_string"] != "x=1" {
			t.Errorf("event %d: transaction %v request %v", i, ev["transaction"], req)
		}
		if tags, _ := ev["tags"].(map[string]any); tags["order"] != "7" {
			t.Errorf("event %d: tags %v", i, ev["tags"])
		}
	}
	// Laravel Go runs the handler on a goroutine of its own; what it set
	// with the package's functions is not in the global scope.
	cronitor.CaptureMessage("later")
	later := sink.Events(t)
	ev := later[len(later)-1]
	if tags, _ := ev["tags"].(map[string]any); tags["order"] != nil || ev["request"] != nil || ev["transaction"] != nil {
		t.Errorf("an event after the request has tags %v request %v transaction %v", ev["tags"], ev["request"], ev["transaction"])
	}
}

// Without cronitor.Middleware around the app the middleware makes the
// request scope itself, and Report uses the same one.
func TestMiddlewareAloneGivesTheRequestItsScope(t *testing.T) {
	sink := cronitortest.NewServer(t)
	plain := func(h http.Handler) http.Handler { return h }
	status := serve(t, plain, func(r *web.Request) *web.Response {
		cronitor.ScopeFromContext(r).SetUser(cronitor.User{ID: "u_1"})
		cronitor.CaptureException(errors.New("card declined"), cronitor.WithContext(r))
		cronitor.CaptureMessage("no context")
		panic("boom")
	})
	if status != http.StatusInternalServerError {
		t.Fatalf("status %d", status)
	}
	events := sink.Events(t)
	if len(events) != 3 {
		t.Fatalf("got %d events", len(events))
	}
	for i, ev := range events {
		req, _ := ev["request"].(map[string]any)
		user, _ := ev["user"].(map[string]any)
		if ev["transaction"] != "GET /api/orders/{id}" || req["query_string"] != "x=1" || user["id"] != "u_1" {
			t.Errorf("event %d: transaction %v request %v user %v", i, ev["transaction"], req, user)
		}
	}
	if ev := events[2]; ev["level"] != "fatal" {
		t.Errorf("the panic has level %v", ev["level"])
	}
	// Nothing of the request is left for the next event.
	cronitor.CaptureMessage("later")
	later := sink.Events(t)
	if ev := later[len(later)-1]; ev["user"] != nil || ev["request"] != nil || ev["transaction"] != nil {
		t.Errorf("an event after the request has user %v request %v transaction %v", ev["user"], ev["request"], ev["transaction"])
	}
}
