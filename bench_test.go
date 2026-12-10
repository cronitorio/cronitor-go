package cronitor

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The benchmarks measure what an application pays on requests and log lines
// that never produce an event. No ingest key is set.

type discardResponse struct{ header http.Header }

func (w discardResponse) Header() http.Header         { return w.header }
func (w discardResponse) Write(b []byte) (int, error) { return len(b), nil }
func (w discardResponse) WriteHeader(int)             {}

func benchmarkRequest() *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/orders/7?x=1", nil)
	for _, name := range []string{"Accept", "Accept-Encoding", "Accept-Language", "Cookie", "User-Agent", "Referer", "X-Request-Id", "X-Forwarded-For", "Authorization", "Cache-Control"} {
		r.Header.Set(name, "some-typical-header-value-0123456789")
	}
	return r
}

func benchmarkServe(b *testing.B, h http.Handler) {
	resetSettings()
	r, w := benchmarkRequest(), discardResponse{http.Header{}}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			h.ServeHTTP(w, r)
		}
	})
}

func benchmarkMux(breadcrumbs int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/orders/", func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < breadcrumbs; i++ {
			AddBreadcrumb(Breadcrumb{Category: "log", Message: "line"})
		}
		w.Write([]byte("ok")) //nolint:errcheck
	})
	return mux
}

// BenchmarkBareHandler is the baseline of BenchmarkMiddleware.
func BenchmarkBareHandler(b *testing.B) { benchmarkServe(b, benchmarkMux(0)) }

// BenchmarkMiddleware is one request through Middleware.
func BenchmarkMiddleware(b *testing.B) { benchmarkServe(b, Middleware(benchmarkMux(0))) }

// BenchmarkMiddlewareBreadcrumbs is a request whose handler records ten
// breadcrumbs with the package-level AddBreadcrumb, as ten log lines do
// through the zap core.
func BenchmarkMiddlewareBreadcrumbs(b *testing.B) { benchmarkServe(b, Middleware(benchmarkMux(10))) }

//go:noinline
func atDepth(n int, fn func()) {
	if n > 0 {
		atDepth(n-1, fn)
		return
	}
	fn()
}

// BenchmarkAddBreadcrumbBackground is AddBreadcrumb on a goroutine that
// serves no request, such as a background worker that logs: while the server
// is idle, and while a request is in flight on another goroutine.
func BenchmarkAddBreadcrumbBackground(b *testing.B) {
	for _, bench := range []struct {
		name            string
		depth           int
		requestInFlight bool
	}{
		{"idle/depth=10", 10, false},
		{"request-in-flight/depth=10", 10, true},
		{"request-in-flight/depth=50", 50, true},
	} {
		b.Run(bench.name, func(b *testing.B) {
			resetSettings()
			release, served := make(chan struct{}), make(chan struct{})
			if bench.requestInFlight {
				started := make(chan struct{})
				go func() {
					defer close(served)
					RunWithScope(NewScope(), func() { close(started); <-release })
				}()
				<-started
			} else {
				close(served)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				atDepth(bench.depth, func() {
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						AddBreadcrumb(Breadcrumb{Category: "log", Message: "line"})
					}
					b.StopTimer()
				})
			}()
			<-done
			close(release)
			<-served
			globalScope = NewScope()
		})
	}
}
