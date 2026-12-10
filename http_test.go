package cronitor

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
	if headers["Authorization"] != filtered || req["query_string"] != "expand="+filtered+"&token="+filtered {
		t.Errorf("credentials or query values sent: %v", req)
	}
	if _, ok := ev["user"].(map[string]any)["ip_address"]; ok {
		t.Errorf("user address sent: %v", ev["user"])
	}

	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
	ev, _ = servePanic(t)
	req = ev["request"].(map[string]any)
	if req["cookies"] != "session="+filtered+"; theme=dark" || req["env"].(map[string]any)["REMOTE_ADDR"] != "192.0.2.1" ||
		req["query_string"] != "expand=items&token="+filtered {
		t.Errorf("SendDefaultPII request %v", req)
	}
	if ev["user"].(map[string]any)["ip_address"] != "192.0.2.1" {
		t.Errorf("SendDefaultPII user %v", ev["user"])
	}
}

// A message that a handler sends itself has the request, the route and what
// the handler put on the scope, as a panic has. The next request has none
// of it.
func TestMessageInARequestHasTheRequestAndItsScope(t *testing.T) {
	srv := captureServer(t)
	var routed *http.Request
	mux := http.NewServeMux()
	mux.HandleFunc("/orders/", func(w http.ResponseWriter, r *http.Request) {
		routed = r
		id := strings.TrimPrefix(r.URL.Path, "/orders/")
		if id == "7" {
			SetTag("order", "7")
			AddBreadcrumb(Breadcrumb{Category: "db", Message: "loaded order 7"})
		}
		CaptureMessage("slow order "+id, WithLevel(LevelWarning))
		w.WriteHeader(http.StatusNoContent)
	})
	handler := Middleware(mux)
	var events []parsedEnvelope
	for i, id := range []string{"7", "8"} {
		req := httptest.NewRequest(http.MethodGet, "/orders/"+id+"?x=1", nil)
		req.Header.Set("Cookie", "theme=dark-7c1")
		req.Header.Set("X-Forwarded-For", "198.51.100.9")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status %d", rec.Code)
		}
		if events = srv.Envelopes(t); len(events) != i+1 {
			t.Fatalf("got %d events after request %d", len(events), i+1)
		}
		ev := events[i].Event
		message, _ := ev["message"].(map[string]any)
		sent, _ := ev["request"].(map[string]any)
		if message["formatted"] != "slow order "+id || ev["level"] != "warning" {
			t.Errorf("event %d: message %v level %v", i, ev["message"], ev["level"])
		}
		if sent["method"] != "GET" || sent["url"] != "http://example.com/orders/"+id || sent["query_string"] != "x="+filtered {
			t.Errorf("event %d: request %v", i, sent)
		}
		if requestPattern(routed) != "" && ev["transaction"] != "GET /orders/" {
			t.Errorf("event %d: transaction %v", i, ev["transaction"])
		}
		// No error, and neither the cookie nor an address of the client:
		// 192.0.2.1 is the RemoteAddr of httptest.NewRequest.
		for _, absent := range []string{`"exception"`, `"mechanism"`, `"stacktrace"`, "dark-7c1", "198.51.100.9", "192.0.2.1"} {
			if strings.Contains(string(events[i].Payload), absent) {
				t.Errorf("event %d has %s: %s", i, absent, events[i].Payload)
			}
		}
	}
	first, second := events[0].Event, events[1].Event
	list, _ := first["breadcrumbs"].(map[string]any)
	crumbs, _ := list["values"].([]any)
	if tags, _ := first["tags"].(map[string]any); tags["order"] != "7" || len(crumbs) != 1 || crumbs[0].(map[string]any)["message"] != "loaded order 7" {
		t.Errorf("the first event has tags %v breadcrumbs %v", first["tags"], first["breadcrumbs"])
	}
	if tags, _ := second["tags"].(map[string]any); tags["order"] != nil || second["breadcrumbs"] != nil {
		t.Errorf("the second request has the tag or the breadcrumb of the first: tags %v breadcrumbs %v", second["tags"], second["breadcrumbs"])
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
	// With SendDefaultPII the values of a query are sent, but for those
	// of credentials.
	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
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

func requestWithQuery(t *testing.T, target string) map[string]any {
	t.Helper()
	srv := captureServer(t)
	scope := NewScope()
	scope.SetHTTPRequest(httptest.NewRequest(http.MethodGet, target, nil))
	CaptureMessage("m", withScope(scope))
	sent, _ := onlyEvent(t, srv)["request"].(map[string]any)
	return sent
}

// One-time codes and identity numbers are credentials wherever they are
// named. "code" is one only in a query string: the authorization code of an
// OAuth redirect.
func TestOneTimeCodesAreFilteredByName(t *testing.T) {
	// With SendDefaultPII the values of a query are sent, but for those
	// of credentials.
	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
	sent := requestWithQuery(t, "/cb?code=c-1&otp=o-1&pin=1234&ssn=078-05-1120&user_otp=o-2&PIN-Code=p-2&Code=c-2"+
		"&zipcode=94110&shipping=fast&status_code=200&spinner=1&email=ada%40example.test&q=term")
	want := "code=" + filtered + "&otp=" + filtered + "&pin=" + filtered + "&ssn=" + filtered + "&user_otp=" + filtered +
		"&PIN-Code=" + filtered + "&Code=" + filtered +
		"&zipcode=94110&shipping=fast&status_code=200&spinner=1&email=ada%40example.test&q=term"
	if sent["query_string"] != want {
		t.Errorf("query string sent as\n%v, want\n%v", sent["query_string"], want)
	}

	headers := requestWithHeaders(t, map[string]string{
		"X-Otp": "o-3", "X-Login-Pin": "4321", "Ssn": "078-05-1120",
		"X-Shipping": "fast", "X-Status-Code": "200", "Code": "E42",
		"Referer": "https://app.example.com/cb?code=c-3&otp=o-4&page=2",
	})
	for name, value := range map[string]string{
		"X-Otp": filtered, "X-Login-Pin": filtered, "Ssn": filtered,
		"X-Shipping": "fast", "X-Status-Code": "200", "Code": "E42",
		"Referer": "https://app.example.com/cb?code=" + filtered + "&otp=" + filtered + "&page=2",
	} {
		if headers[name] != value {
			t.Errorf("header %s sent as %v, want %v", name, headers[name], value)
		}
	}

	srv := captureServer(t)
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Cookie", "pin=1234; otp=o-5; theme=dark; shipping=fast")
	scope := NewScope()
	scope.SetHTTPRequest(req)
	CaptureMessage("m", withScope(scope))
	if got := onlyEvent(t, srv)["request"].(map[string]any)["cookies"]; got != "pin="+filtered+"; otp="+filtered+"; theme=dark; shipping=fast" {
		t.Errorf("cookies sent as %v", got)
	}
}

// A header is filtered like a URL because of what its value holds, whatever
// its name: proxies and applications pass URLs in headers of their own.
func TestHeaderValuesThatHoldAURLAreFilteredLikeTheRequestURL(t *testing.T) {
	// With SendDefaultPII the values of a query are sent, but for those
	// of credentials.
	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
	srv := captureServer(t)
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	for name, value := range map[string]string{
		"X-Original-Url":    "https://cbuser:cb-secret-1@cb.example.test/cb?token=tok-secret-2&page=2",
		"Origin":            "https://ada:hunter2@app.example.com",
		"X-Original-Uri":    "/cb?token=tok-secret-3&page=2",
		"X-Rewrite-Url":     "/cb?access_token=tok-secret-4#state",
		"X-Unparsed":        "https://ada:hunter3@app.example.com/a%zz@b?api_key=k-secret-5",
		"X-Note":            "see https://ada:hunter4@app.example.com/orders, then http://bob:hunter5@db.example.com:5432/",
		"User-Agent":        "Mozilla/5.0 (compatible; examplebot/2.1; +http://www.example.com/bot.html?v=2)",
		"X-Forwarded-Proto": "https",
		"X-Path":            "/orders/7",
		"Accept":            "text/html, */*;q=0.8",
	} {
		req.Header.Set(name, value)
	}
	req.Header["X-Callback"] = []string{"https://a.example.com/cb?token=tok-secret-6", "https://eve:hunter6@b.example.com/cb?sig=sig-secret-7&n=1"}
	scope := NewScope()
	scope.SetHTTPRequest(req)
	CaptureMessage("m", withScope(scope))
	envelopes := srv.Envelopes(t)
	if len(envelopes) != 1 {
		t.Fatalf("got %d events", len(envelopes))
	}
	sent := envelopes[0].Event["request"].(map[string]any)["headers"].(map[string]any)
	for name, want := range map[string]string{
		"X-Original-Url":    "https://cb.example.test/cb?token=" + filtered + "&page=2",
		"Origin":            "https://app.example.com",
		"X-Original-Uri":    "/cb?token=" + filtered + "&page=2",
		"X-Rewrite-Url":     "/cb?access_token=" + filtered + "#state",
		"X-Unparsed":        "https://app.example.com/a%zz@b?api_key=" + filtered,
		"X-Note":            "see https://app.example.com/orders, then http://db.example.com:5432/",
		"User-Agent":        "Mozilla/5.0 (compatible; examplebot/2.1; +http://www.example.com/bot.html?v=2)",
		"X-Forwarded-Proto": "https",
		"X-Path":            "/orders/7",
		"Accept":            "text/html, */*;q=0.8",
		"X-Callback":        "https://a.example.com/cb?token=" + filtered + ", https://b.example.com/cb?sig=" + filtered + "&n=1",
	} {
		if sent[name] != want {
			t.Errorf("%s sent as %q, want %q", name, sent[name], want)
		}
	}
	if payload := string(envelopes[0].Payload); strings.Contains(payload, "hunter") || strings.Contains(payload, "-secret-") {
		t.Errorf("a credential of a header URL was sent: %s", payload)
	}
	if req.Header["X-Callback"][0] != "https://a.example.com/cb?token=tok-secret-6" {
		t.Errorf("the headers of the request were changed: %v", req.Header["X-Callback"])
	}
}

// net/http keeps a "#fragment" a client wrote in the request target: in the
// query, or in the path when there is no query before it. It is no part of
// the request and is not sent.
func TestFragmentOfTheRequestTargetIsNotSent(t *testing.T) {
	for target, want := range map[string][2]string{
		"/boom?x=1#frag-9c1":         {"http://example.com/boom", "x=" + filtered},
		"/boom#frag-9c1":             {"http://example.com/boom", ""},
		"/boom#frag-9c1?x=1":         {"http://example.com/boom", ""},
		"/a%20b/boom?x=1&y=2#":       {"http://example.com/a%20b/boom", "x=" + filtered + "&y=" + filtered},
		"/a%20b%23c/boom?x=%23frag2": {"http://example.com/a%20b%23c/boom", "x=" + filtered},
		"/boom?#frag-9c1":            {"http://example.com/boom", ""},
	} {
		srv := captureServer(t)
		scope := NewScope()
		scope.SetHTTPRequest(httptest.NewRequest(http.MethodGet, target, nil))
		CaptureMessage("m", withScope(scope))
		envelopes := srv.Envelopes(t)
		sent := envelopes[0].Event["request"].(map[string]any)
		query, _ := sent["query_string"].(string)
		if sent["url"] != want[0] || query != want[1] {
			t.Errorf("%s sent as url %v query %q, want %v", target, sent["url"], query, want)
		}
		if strings.Contains(string(envelopes[0].Payload), "frag-9c1") {
			t.Errorf("%s: the fragment was sent: %s", target, envelopes[0].Payload)
		}
	}

	// A Request an integration builds by hand.
	srv := captureServer(t)
	scope := NewScope()
	scope.SetRequest(Request{Method: "GET", URL: "http://example.com/boom", QueryString: "x=1#frag-9c1"})
	CaptureMessage("m", withScope(scope))
	if sent := onlyEvent(t, srv)["request"].(map[string]any); sent["query_string"] != "x="+filtered {
		t.Errorf("query string sent as %v", sent["query_string"])
	}
}

// hostileRequest is a request made to cost as much as it can to describe:
// 100 headers with names of 6 KB and a query of 140 KB.
func hostileRequest() *Request {
	headers := http.Header{}
	for i := 0; i < 100; i++ {
		headers[fmt.Sprintf("X-%03d-%s", i, strings.Repeat("a-", 3000))] = []string{"v"}
	}
	query := strings.Repeat("a", 70*1024) + "=1&" + strings.Repeat("b=2&", 70*1024/4)
	return &Request{Method: "GET", URL: "http://example.com/x", QueryString: query, Headers: headers}
}

// The name patterns run on names of the length that is sent, not on what a
// client wrote: a name longer than that is no name anyone chose, and its
// value is filtered without a look at it.
func TestHostileRequestIsDescribedInBoundedTime(t *testing.T) {
	req := hostileRequest()
	req.Headers["X-Token-"+strings.Repeat("a", 300)] = []string{"long-name-secret-1"}
	req.Headers[strings.Repeat("a", 300)+"-Token"] = []string{"long-name-secret-2"}
	req.QueryString = strings.Repeat("a", 300) + "_token=long-name-secret-3&" + req.QueryString

	start := time.Now()
	sent := newRequestPayload(req)
	took := time.Since(start)
	if testing.Verbose() {
		t.Logf("described in %v", took)
	}
	if took > 250*time.Millisecond {
		t.Errorf("describing the request took %v", took)
	}
	if len(sent.Headers) != 102 {
		t.Errorf("%d headers sent", len(sent.Headers))
	}
	for name, value := range sent.Headers {
		if len(name) != maxFieldLength || value != filtered {
			t.Errorf("header of %d bytes sent with %q", len(name), value)
		}
	}
	if len(sent.QueryString) > maxValueLength || strings.Contains(sent.QueryString, "long-name-secret") ||
		!strings.HasPrefix(sent.QueryString, strings.Repeat("a", 300)+"_token="+filtered+"&") {
		t.Errorf("query string sent as %d bytes: %.400s", len(sent.QueryString), sent.QueryString)
	}
}

// The values of a query are what a user typed or what identifies them: a
// search, an e-mail address, a phone number. Without SendDefaultPII none of
// them is sent, wherever the SDK sends a query: the request itself and the
// URLs in its headers. The names stay.
func TestQueryValuesAreSentOnlyWithSendDefaultPII(t *testing.T) {
	send := func() (map[string]any, string) {
		srv := captureServer(t)
		req := httptest.NewRequest(http.MethodGet, "/search?email=ada%40example.test&q=red+shoes&page=2&flag&empty=&token=t-1&code=c-1", nil)
		req.Header.Set("Referer", "https://app.example.com/reset?email=ada%40example.test&step=2#section")
		req.Header.Set("X-Original-Uri", "/cb?phone=5551234&flag")
		req.Header.Set("X-Callback", "https://app.example.com/cb#name=Ada+L&state=s-1")
		scope := NewScope()
		scope.SetHTTPRequest(req)
		CaptureMessage("m", withScope(scope))
		envelopes := srv.Envelopes(t)
		if len(envelopes) != 1 {
			t.Fatalf("got %d events", len(envelopes))
		}
		return envelopes[0].Event["request"].(map[string]any), string(envelopes[0].Payload)
	}

	sent, payload := send()
	headers := sent["headers"].(map[string]any)
	if want := "email=" + filtered + "&q=" + filtered + "&page=" + filtered + "&flag&empty=" + filtered + "&token=" + filtered + "&code=" + filtered; sent["query_string"] != want {
		t.Errorf("query string sent as %v, want %v", sent["query_string"], want)
	}
	if sent["url"] != "http://example.com/search" {
		t.Errorf("url sent as %v", sent["url"])
	}
	for name, want := range map[string]string{
		"Referer":        "https://app.example.com/reset?email=" + filtered + "&step=" + filtered + "#section",
		"X-Original-Uri": "/cb?phone=" + filtered + "&flag",
		"X-Callback":     "https://app.example.com/cb#name=" + filtered + "&state=" + filtered,
	} {
		if headers[name] != want {
			t.Errorf("%s sent as %v, want %v", name, headers[name], want)
		}
	}
	// A Request that was built by hand can have its query in the URL.
	srv := captureServer(t)
	scope := NewScope()
	scope.SetRequest(Request{Method: "GET", URL: "http://example.com/search?email=ada%40example.test&flag#q=red+shoes"})
	CaptureMessage("m", withScope(scope))
	if got, want := onlyEvent(t, srv)["request"].(map[string]any)["url"], "http://example.com/search?email="+filtered+"&flag#q="+filtered; got != want {
		t.Errorf("url sent as %v, want %v", got, want)
	}
	for _, value := range []string{"ada", "red+shoes", "5551234", "Ada+L", "page=2", "step=2", "t-1", "c-1", "s-1"} {
		if strings.Contains(payload, value) {
			t.Errorf("%q was sent without SendDefaultPII: %s", value, payload)
		}
	}

	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
	sent, _ = send()
	headers = sent["headers"].(map[string]any)
	if want := "email=ada%40example.test&q=red+shoes&page=2&flag&empty=&token=" + filtered + "&code=" + filtered; sent["query_string"] != want {
		t.Errorf("SendDefaultPII: query string sent as %v, want %v", sent["query_string"], want)
	}
	for name, want := range map[string]string{
		"Referer":        "https://app.example.com/reset?email=ada%40example.test&step=2#section",
		"X-Original-Uri": "/cb?phone=5551234&flag",
		"X-Callback":     "https://app.example.com/cb#name=Ada+L&state=s-1",
	} {
		if headers[name] != want {
			t.Errorf("SendDefaultPII: %s sent as %v, want %v", name, headers[name], want)
		}
	}
}
