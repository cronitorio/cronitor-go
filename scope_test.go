package cronitor

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// keepAliveClient sends every request on one connection, as the upstream
// pool of a reverse proxy does for requests of different users. net/http
// serves a connection on one goroutine.
func keepAliveClient() *http.Client {
	return &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1, MaxIdleConnsPerHost: 1}}
}

func get(t *testing.T, c *http.Client, url string) {
	t.Helper()
	res, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
}

// messageEvents returns the message events the server received, by message.
func messageEvents(t *testing.T, srv *testServer) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, env := range srv.Envelopes(t) {
		message, _ := env.Event["message"].(map[string]any)
		text, _ := message["formatted"].(string)
		out[text] = env.Event
	}
	return out
}

func eventUserID(ev map[string]any) any {
	user, _ := ev["user"].(map[string]any)
	return user["id"]
}

func eventRequestURL(ev map[string]any) any {
	req, _ := ev["request"].(map[string]any)
	return req["url"]
}

// resetGlobalScope empties the global scope when the test ends.
func resetGlobalScope(t *testing.T) {
	t.Cleanup(func() { globalScope = NewScope() })
}

// A goroutine that request A starts with a plain go statement is still
// running when the same connection goroutine serves request B. It must not
// become part of B: it resolves to the global scope.
func TestGoroutineOfOneRequestNeverResolvesToAnotherRequest(t *testing.T) {
	srv := captureServer(t)
	resetGlobalScope(t)

	inB, backgroundDone := make(chan struct{}), make(chan struct{})
	var resolved, scopeOfB *Scope
	mux := http.NewServeMux()
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) {
		SetUser(User{ID: "alice"})
		go func() {
			defer close(backgroundDone)
			<-inB
			resolved = CurrentScope()
			AddBreadcrumb(Breadcrumb{Message: "alice: receipt job started"})
			SetTag("receipt_for", "alice")
			CaptureMessage("receipt job of alice failed")
		}()
	})
	mux.HandleFunc("/b", func(w http.ResponseWriter, r *http.Request) {
		SetUser(User{ID: "bob"})
		scopeOfB = ScopeFromContext(r.Context())
		close(inB)
		<-backgroundDone
		CaptureMessage("bob's own event")
	})
	server := httptest.NewServer(Middleware(mux))
	defer server.Close()
	client := keepAliveClient()
	get(t, client, server.URL+"/a")
	get(t, client, server.URL+"/b?card=4111")

	events := messageEvents(t, srv)
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	if ev := events["receipt job of alice failed"]; eventUserID(ev) == "bob" || ev["request"] != nil {
		t.Errorf("the goroutine of request A sent an event with the user and request of B: user %v request %v", ev["user"], ev["request"])
	}
	if resolved != globalScope {
		t.Errorf("the goroutine of request A resolved to a request scope (the scope of B: %v), want the global scope", resolved == scopeOfB)
	}
	scopeOfB.mu.Lock()
	defer scopeOfB.mu.Unlock()
	if len(scopeOfB.tags) != 0 || len(scopeOfB.breadcrumbs) != 0 {
		t.Errorf("the goroutine of request A wrote to the scope of B: tags %v, %d breadcrumbs", scopeOfB.tags, len(scopeOfB.breadcrumbs))
	}
	if eventUserID(events["bob's own event"]) != "bob" {
		t.Errorf("request B lost its own user: %v", events["bob's own event"]["user"])
	}
}

// A goroutine started with Go keeps the scope of the request that started
// it, also while its connection goroutine serves the next request.
func TestGoKeepsTheScopeOfTheRequestThatStartedIt(t *testing.T) {
	srv := captureServer(t)
	resetGlobalScope(t)

	inB, backgroundDone := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) {
		SetUser(User{ID: "alice"})
		Go(func() {
			defer close(backgroundDone)
			<-inB
			SetTag("receipt_for", "alice")
			CaptureMessage("receipt job of alice failed")
		})
	})
	mux.HandleFunc("/b", func(w http.ResponseWriter, r *http.Request) {
		SetUser(User{ID: "bob"})
		close(inB)
		<-backgroundDone
		CaptureMessage("bob's own event")
	})
	server := httptest.NewServer(Middleware(mux))
	defer server.Close()
	client := keepAliveClient()
	get(t, client, server.URL+"/a")
	get(t, client, server.URL+"/b")

	events := messageEvents(t, srv)
	alice, bob := events["receipt job of alice failed"], events["bob's own event"]
	if alice == nil || bob == nil {
		t.Fatalf("got events %v", events)
	}
	if eventUserID(alice) != "alice" || eventRequestURL(alice) != server.URL+"/a" || alice["tags"].(map[string]any)["receipt_for"] != "alice" {
		t.Errorf("the event of A's goroutine: user %v request %v tags %v", alice["user"], alice["request"], alice["tags"])
	}
	if eventUserID(bob) != "bob" || eventRequestURL(bob) != server.URL+"/b" || bob["tags"].(map[string]any)["receipt_for"] != nil {
		t.Errorf("the event of B: user %v request %v tags %v", bob["user"], bob["request"], bob["tags"])
	}
}

// http.TimeoutHandler runs its handler on a goroutine of its own, which
// keeps running after the timeout was answered and the connection goroutine
// went on to the next request.
func TestTimedOutHandlerNeverResolvesToTheNextRequest(t *testing.T) {
	layouts := map[string]struct {
		wrap func(http.Handler) http.Handler
		// own is whether the handler goroutine has the scope of its request.
		own bool
	}{
		"Middleware inside": {func(h http.Handler) http.Handler {
			return http.TimeoutHandler(Middleware(h), 50*time.Millisecond, "timeout")
		}, true},
		"Middleware on both sides": {func(h http.Handler) http.Handler {
			return Middleware(http.TimeoutHandler(Middleware(h), 50*time.Millisecond, "timeout"))
		}, true},
		"Middleware outside": {func(h http.Handler) http.Handler {
			return Middleware(http.TimeoutHandler(h, 50*time.Millisecond, "timeout"))
		}, false},
	}
	for name, layout := range layouts {
		t.Run(name, func(t *testing.T) {
			srv := captureServer(t)
			resetGlobalScope(t)

			inB, slowDone := make(chan struct{}), make(chan struct{})
			var resolved *Scope
			mux := http.NewServeMux()
			mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
				defer close(slowDone)
				<-inB // still working after the timeout answered 503
				resolved = CurrentScope()
				if layout.own {
					SetUser(User{ID: "slow-user"})
				}
				CaptureMessage("slow event")
			})
			mux.HandleFunc("/b", func(w http.ResponseWriter, r *http.Request) {
				close(inB)
				<-slowDone
				CaptureMessage("b event")
			})
			server := httptest.NewServer(layout.wrap(mux))
			defer server.Close()
			client := keepAliveClient()
			get(t, client, server.URL+"/slow")
			get(t, client, server.URL+"/b")

			events := messageEvents(t, srv)
			slow, b := events["slow event"], events["b event"]
			if slow == nil || b == nil {
				t.Fatalf("got events %v", events)
			}
			if eventUserID(b) != nil || eventRequestURL(slow) == server.URL+"/b" {
				t.Errorf("the timed-out handler reached /b: user of /b %v, request of the slow event %v", b["user"], slow["request"])
			}
			if !layout.own {
				// Both handlers ran on goroutines that serve no request.
				if resolved != globalScope || slow["request"] != nil || b["request"] != nil {
					t.Errorf("a handler goroutine without a scope of its own did not resolve to the global scope: %v %v", slow["request"], b["request"])
				}
				return
			}
			if eventUserID(slow) != "slow-user" || eventRequestURL(slow) != server.URL+"/slow" {
				t.Errorf("the timed-out handler lost its own scope: user %v request %v", slow["user"], slow["request"])
			}
			if eventRequestURL(b) != server.URL+"/b" {
				t.Errorf("request /b: %v", b["request"])
			}
		})
	}
}

// With Middleware on both sides of http.TimeoutHandler the handler
// goroutine shares the scope of the request, and a panic that the timeout
// handler raises again on the connection goroutine is sent once.
func TestPanicThroughTimeoutHandlerIsSentOnceWithTheRequestScope(t *testing.T) {
	srv := captureServer(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/orders/", func(w http.ResponseWriter, r *http.Request) {
		SetUser(User{ID: "u_1"})
		nilMapWrite()
	})
	authenticate := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			SetTag("tenant", "acme")
			h.ServeHTTP(w, r)
		})
	}
	server := httptest.NewServer(Middleware(authenticate(http.TimeoutHandler(Middleware(mux), time.Minute, "timeout"))))
	defer server.Close()
	if res, err := http.Get(server.URL + "/orders/7"); err == nil {
		res.Body.Close()
	}

	ev := onlyEvent(t, srv)
	values := sentExceptions(t, ev)
	frames := valueFrames(values[len(values)-1])
	if top := frames[len(frames)-1].(map[string]any); top["function"] != "nilMapWrite" {
		t.Errorf("top frame is %v, want the panic site", top["function"])
	}
	if eventUserID(ev) != "u_1" || ev["tags"].(map[string]any)["tenant"] != "acme" || eventRequestURL(ev) != server.URL+"/orders/7" {
		t.Errorf("user %v tags %v request %v", ev["user"], ev["tags"], ev["request"])
	}
}
