package cronitorlaravel_test

import (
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
