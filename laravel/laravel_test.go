package cronitorlaravel_test

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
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
	if ev["transaction"] != "GET /api/orders/{id}" || req["method"] != "GET" || req["query_string"] != "x=[Filtered]" {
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
		if ev["transaction"] != "GET /api/orders/{id}" || req["query_string"] != "x=[Filtered]" {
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
		if ev["transaction"] != "GET /api/orders/{id}" || req["query_string"] != "x=[Filtered]" || user["id"] != "u_1" {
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

// serveOrders starts an app with the routes GET /api/orders/{id}, which
// fails, and GET /api/health, and sends it the given requests.
func serveOrders(t *testing.T, wrap func(http.Handler) http.Handler, stacks func(*laravel.Middleware, *config.Config), paths ...string) {
	t.Helper()
	t.Setenv("APP_KEY", "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("APP_ENV", "production")
	t.Setenv("APP_DEBUG", "false")
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	t.Setenv("APP_URL", "http://"+srv.Listener.Addr().String())
	app, err := laravel.New(laravel.Options{
		Routes: laravel.Routes{API: func(route *routing.Router, _ *config.Config) {
			route.Get("/orders/{id}", func(r *web.Request) *web.Response {
				cronitor.SetUser(cronitor.User{ID: "u_" + r.PathValue("id")})
				return web.Fail(errors.New("card declined"))
			})
			route.Get("/health", func(r *web.Request) *web.Response { return web.Text("ok") })
		}},
		Middleware: stacks,
		Errors:     web.Errors{Report: cronitorlaravel.Report},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = wrap(app)
	srv.Start()
	for _, path := range paths {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
}

// sdkLog collects what the SDK logs during the test.
func sdkLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := cronitor.Logger
	cronitor.Logger = log.New(buf, "", 0)
	cronitorlaravel.ResetWarning()
	t.Cleanup(func() {
		cronitor.Logger = prev
		cronitorlaravel.ResetWarning()
		// The handlers of these tests set a user without the middleware.
		cronitor.SetUser(cronitor.User{})
	})
	return buf
}

// Without cronitorlaravel.Middleware a handler is not in the scope of its
// request, and what it sets reaches the events of other requests. Report
// cannot keep that from happening; it says so, once.
func TestReportWarnsOnceAboutARequestWithoutTheMiddleware(t *testing.T) {
	plain := func(h http.Handler) http.Handler { return h }
	for name, wrap := range map[string]func(http.Handler) http.Handler{"Report alone": plain, "Report and cronitor.Middleware": cronitor.Middleware} {
		sink := cronitortest.NewServer(t)
		logged := sdkLog(t)
		serveOrders(t, wrap, nil, "/api/health", "/api/orders/7", "/api/orders/8")
		if got := len(sink.Events(t)); got != 2 {
			t.Fatalf("%s: got %d events", name, got)
		}
		text := logged.String()
		if strings.Count(text, "\n") != 1 || !strings.Contains(text, "cronitorlaravel.Middleware{}") || !strings.Contains(text, "GET /api/orders/{id}") {
			t.Errorf("%s: want one warning that names the middleware and the route, got %q", name, text)
		}
	}
}

func TestReportDoesNotWarnWithTheMiddleware(t *testing.T) {
	stacks := func(m *laravel.Middleware, _ *config.Config) {
		m.Web.Append(cronitorlaravel.Middleware{})
		m.API.Append(cronitorlaravel.Middleware{})
	}
	plain := func(h http.Handler) http.Handler { return h }
	for name, wrap := range map[string]func(http.Handler) http.Handler{"alone": plain, "inside cronitor.Middleware": cronitor.Middleware} {
		sink := cronitortest.NewServer(t)
		logged := sdkLog(t)
		serveOrders(t, wrap, stacks, "/api/orders/7", "/api/orders/8")
		events := sink.Events(t)
		if len(events) != 2 {
			t.Fatalf("%s: got %d events", name, len(events))
		}
		for i, id := range []string{"u_7", "u_8"} {
			if user, _ := events[i]["user"].(map[string]any); user["id"] != id {
				t.Errorf("%s: event %d has user %v", name, i, events[i]["user"])
			}
		}
		if logged.Len() != 0 {
			t.Errorf("%s: logged %q", name, logged.String())
		}
	}
}

// The values of a query are personal data: a search, an e-mail address.
// They are sent only with SendDefaultPII; the names are always sent.
func TestQueryValuesAreSentOnlyWithSendDefaultPII(t *testing.T) {
	defer func() { cronitor.SendDefaultPII = false }()
	for i, want := range []string{"email=[Filtered]&page=[Filtered]&flag", "email=ada%40example.test&page=2&flag"} {
		sink := cronitortest.NewServer(t)
		cronitor.SendDefaultPII = i == 1
		serveOrders(t, cronitor.Middleware, func(m *laravel.Middleware, _ *config.Config) { m.API.Append(cronitorlaravel.Middleware{}) },
			"/api/orders/7?email=ada%40example.test&page=2&flag")
		events := sink.Events(t)
		if len(events) != 1 {
			t.Fatalf("got %d events", len(events))
		}
		if req, _ := events[0]["request"].(map[string]any); req["query_string"] != want {
			t.Errorf("SendDefaultPII %v: query string %v, want %v", cronitor.SendDefaultPII, req["query_string"], want)
		}
	}
}
