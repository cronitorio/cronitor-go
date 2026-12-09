package cronitor

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// A request through Middleware, with breadcrumbs, a user and an event, never
// reads a goroutine id: that takes runtime.Stack, which formats the stack.
func TestRequestScopeTakesNoGoroutineIDRead(t *testing.T) {
	srv := captureServer(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/orders/", func(w http.ResponseWriter, r *http.Request) {
		SetUser(User{ID: "u_1"})
		AddBreadcrumb(Breadcrumb{Message: "loaded"})
		CaptureMessage("slow order")
	})
	handler := Middleware(mux)
	inFlight, release := make(chan struct{}), make(chan struct{})
	go RunWithScope(NewScope(), func() { close(inFlight); <-release })
	<-inFlight
	defer close(release)

	before := goroutineIDReads.Load()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/orders/7", nil))
	AddBreadcrumb(Breadcrumb{Message: "outside a request"})
	globalScope.ClearBreadcrumbs()
	if reads := goroutineIDReads.Load() - before; reads != 0 {
		t.Errorf("%d goroutine id reads on the request path, want 0", reads)
	}
	if ev := onlyEvent(t, srv); eventUserID(ev) != "u_1" || ev["breadcrumbs"] == nil {
		t.Errorf("event lost its scope: user %v breadcrumbs %v", ev["user"], ev["breadcrumbs"])
	}
}

func TestMarkersAreDistinctFunctions(t *testing.T) {
	if !marksUsable || len(markValues) != len(markDigits)+1 {
		t.Fatalf("%d marker functions resolved, want %d", len(markValues), len(markDigits)+1)
	}
}

// Many scopes bound at once, so that their numbers take one, two and three
// marker frames; each goroutine finds its own, also from a deep stack.
func TestEveryBoundGoroutineFindsItsOwnScope(t *testing.T) {
	const n = 300
	var ready, checked sync.WaitGroup
	release := make(chan struct{})
	wrong := make(chan int, n)
	ready.Add(n)
	checked.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer checked.Done()
			scope := NewScope()
			RunWithScope(scope, func() {
				ready.Done()
				<-release
				atDepth(i, func() {
					if CurrentScope() != scope {
						wrong <- i
					}
				})
			})
		}(i)
	}
	ready.Wait()
	close(release)
	checked.Wait()
	close(wrong)
	for i := range wrong {
		t.Errorf("goroutine %d did not find its own scope", i)
	}
	if CurrentScope() != globalScope || boundCount.Load() != 0 {
		t.Errorf("%d scopes still bound after every RunWithScope returned", boundCount.Load())
	}
}

func TestInnermostBoundScopeWins(t *testing.T) {
	outer, inner := NewScope(), NewScope()
	RunWithScope(outer, func() {
		RunWithScope(inner, func() {
			if CurrentScope() != inner {
				t.Error("inner scope not current")
			}
		})
		if CurrentScope() != outer {
			t.Error("outer scope not current after the inner one returned")
		}
	})
}

// While a panic unwinds, the marker frames of the scope it left are still on
// the stack when outer deferred functions run. Its number must not lead to
// a scope bound after it: here, to the one another goroutine binds next.
func TestScopeLeftByAPanicIsNeverReadAsALaterOne(t *testing.T) {
	var during *Scope
	func() {
		defer func() { _ = recover() }()
		defer func() {
			bound, release := make(chan struct{}), make(chan struct{})
			go RunWithScope(NewScope(), func() { close(bound); <-release })
			<-bound
			during = CurrentScope()
			close(release)
		}()
		RunWithScope(NewScope(), func() { panic("boom") })
	}()
	if during != globalScope {
		t.Error("a deferred function outside a scope that panicked resolved to a scope bound later")
	}
}
