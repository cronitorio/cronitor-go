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

// clientAddressHeaderNames are headers in which proxies, load balancers and
// hosting platforms pass the address of the end user.
var clientAddressHeaderNames = []string{
	"Akamai-Client-Ip", "CF-Connecting-IP", "CF-Connecting-IPv6", "CF-Pseudo-IPv4", "CloudFront-Viewer-Address",
	"Do-Connecting-Ip", "Fastly-Client-Ip", "Fly-Client-IP", "Forwarded", "Forwarded-For", "True-Client-Ip",
	"X-Appengine-User-Ip", "X-Azure-ClientIP", "X-Azure-SocketIP", "X-Client-Ip", "X-Client-Real-Ip",
	"X-Cluster-Client-Ip", "X-Coming-From", "X-Envoy-External-Address", "X-Forwarded", "X-Forwarded-Client-Ip",
	"X-Forwarded-For", "X-Nf-Client-Connection-Ip", "X-Original-Forwarded-For", "X-Original-Remote-Addr",
	"X-ProxyUser-Ip", "X-Real-Ip", "X-Remote-Addr", "X-Remote-Ip", "X-Vercel-Forwarded-For", "X-Vercel-Ip-City",
}

func requestWithHeaders(t *testing.T, headers map[string]string) map[string]any {
	t.Helper()
	srv := captureServer(t)
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	scope := NewScope()
	scope.SetHTTPRequest(req)
	CaptureMessage("m", withScope(scope))
	sent, _ := onlyEvent(t, srv)["request"].(map[string]any)["headers"].(map[string]any)
	return sent
}

func TestClientAddressHeadersAreSentOnlyWithSendDefaultPII(t *testing.T) {
	other := map[string]string{
		"X-Request-Id": "req-1", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "shop.example.com", "Accept-Language": "pt",
		"X-Zip": "1", "X-Membership": "gold", "Cf-Ray": "8a1", "X-Amzn-Trace-Id": "Root=1", "Sec-Fetch-User": "?1", "User-Agent": "curl",
	}
	headers := map[string]string{}
	for name, value := range other {
		headers[name] = value
	}
	for _, name := range clientAddressHeaderNames {
		headers[name] = "203.0.113.7"
	}

	sent := requestWithHeaders(t, headers)
	for _, name := range clientAddressHeaderNames {
		if value, ok := sent[http.CanonicalHeaderKey(name)]; ok {
			t.Errorf("%s: %v sent with SendDefaultPII = false", name, value)
		}
	}
	for name := range other {
		if sent[name] != headers[name] {
			t.Errorf("%s was not sent, it holds no client address", name)
		}
	}

	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
	sent = requestWithHeaders(t, headers)
	for _, name := range clientAddressHeaderNames {
		if sent[http.CanonicalHeaderKey(name)] != "203.0.113.7" {
			t.Errorf("%s not sent with SendDefaultPII = true", name)
		}
	}
}

func TestRefererIsFilteredLikeTheRequestURL(t *testing.T) {
	for referer, want := range map[string]string{
		"https://app.example.com/reset?token=reset-secret-1&step=2": "https://app.example.com/reset?token=" + filtered + "&step=2",
		"https://ada:hunter2@app.example.com/orders?page=2#top":     "https://app.example.com/orders?page=2#top",
		"https://app.example.com/reset?api_key=k1#access_token=t1":  "https://app.example.com/reset?api_key=" + filtered + "#access_token=" + filtered,
		"https://app.example.com/orders":                            "https://app.example.com/orders",
		"android-app://com.example.shop":                            "android-app://com.example.shop",
	} {
		if got := requestWithHeaders(t, map[string]string{"Referer": referer})["Referer"]; got != want {
			t.Errorf("Referer %q sent as %q, want %q", referer, got, want)
		}
	}
}
