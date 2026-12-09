package cronitor

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func servePanic(t *testing.T) (map[string]any, *http.Request) {
	t.Helper()
	srv := captureServer(t)
	var routed *http.Request
	mux := http.NewServeMux()
	mux.HandleFunc("/orders/", func(w http.ResponseWriter, r *http.Request) {
		routed = r
		SetUser(User{ID: "u_1"})
		nilMapWrite()
	})
	req := httptest.NewRequest(http.MethodGet, "/orders/7?expand=items&token=s3cret", nil)
	req.Header.Set("Authorization", "Bearer abc")
	req.Header.Set("Cookie", "session=xyz; theme=dark")
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	req.Header.Set("X-Request-Id", "req-1")
	func() {
		defer func() { _ = recover() }()
		Middleware(mux).ServeHTTP(httptest.NewRecorder(), req)
		t.Error("the panic was not re-raised")
	}()
	return onlyEvent(t, srv), routed
}

func TestMiddlewareSendsUnhandledPanicWithRequest(t *testing.T) {
	ev, routed := servePanic(t)
	values := sentExceptions(t, ev)
	mech := values[len(values)-1]["mechanism"].(map[string]any)
	if mech["type"] != "panic" || mech["handled"] != false || ev["level"] != "fatal" {
		t.Errorf("mechanism %v level %v", mech, ev["level"])
	}
	req := ev["request"].(map[string]any)
	if req["method"] != "GET" || req["url"] != "http://example.com/orders/7" || req["headers"].(map[string]any)["X-Request-Id"] != "req-1" {
		t.Errorf("request %v", req)
	}
	if ev["user"].(map[string]any)["id"] != "u_1" {
		t.Errorf("user %v", ev["user"])
	}
	if requestPattern(routed) != "" && ev["transaction"] != "GET /orders/" {
		t.Errorf("transaction %v", ev["transaction"])
	}
}

func TestRequestCarriesNoPersonalDataByDefault(t *testing.T) {
	ev, _ := servePanic(t)
	req := ev["request"].(map[string]any)
	headers := req["headers"].(map[string]any)
	if req["cookies"] != nil || req["env"] != nil || headers["Cookie"] != nil || headers["X-Forwarded-For"] != nil {
		t.Errorf("personal data sent: %v", req)
	}
	if headers["Authorization"] != filtered || req["query_string"] != "expand=items&token="+filtered {
		t.Errorf("credentials sent: %v", req)
	}
	if _, ok := ev["user"].(map[string]any)["ip_address"]; ok {
		t.Errorf("user address sent: %v", ev["user"])
	}

	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
	ev, _ = servePanic(t)
	req = ev["request"].(map[string]any)
	if req["cookies"] != "session="+filtered+"; theme=dark" || req["env"].(map[string]any)["REMOTE_ADDR"] != "192.0.2.1" {
		t.Errorf("SendDefaultPII request %v", req)
	}
	if ev["user"].(map[string]any)["ip_address"] != "192.0.2.1" {
		t.Errorf("SendDefaultPII user %v", ev["user"])
	}
}
