package cronitorfiber_test

import (
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v2"

	cronitorfiber "github.com/cronitorio/cronitor-go/fiber"
	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

// fasthttp serves connections on pooled worker goroutines, so the worker
// that served one client's request serves another client's next. A
// goroutine a handler started must not follow the worker into that request.
func TestGoroutineOfOneRequestNeverResolvesToAnotherRequest(t *testing.T) {
	for name, start := range map[string]func(func()){
		"go statement": func(fn func()) { go fn() },
		"cronitor.Go":  cronitor.Go,
	} {
		t.Run(name, func(t *testing.T) {
			sink := cronitortest.NewServer(t)
			inB, backgroundDone := make(chan struct{}), make(chan struct{})
			var resolved, scopeOfA, scopeOfB *cronitor.Scope
			app := fiber.New(fiber.Config{DisableStartupMessage: true})
			app.Use(cronitorfiber.New())
			app.Get("/a", func(c *fiber.Ctx) error {
				cronitor.SetUser(cronitor.User{ID: "alice"})
				scopeOfA = cronitor.CurrentScope()
				start(func() {
					defer close(backgroundDone)
					<-inB
					resolved = cronitor.CurrentScope()
					cronitor.CaptureMessage("receipt job of alice failed")
				})
				return c.SendString("a")
			})
			app.Get("/b", func(c *fiber.Ctx) error {
				cronitor.SetUser(cronitor.User{ID: "bob"})
				scopeOfB = cronitor.CurrentScope()
				close(inB)
				<-backgroundDone
				cronitor.CaptureMessage("bob's own event")
				return c.SendString("b")
			})
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go app.Listener(ln)  //nolint:errcheck
			defer app.Shutdown() //nolint:errcheck
			for _, path := range []string{"/a", "/b"} {
				// A new connection per request: two different clients.
				client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
				res, err := client.Get("http://" + ln.Addr().String() + path)
				if err != nil {
					t.Fatal(err)
				}
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}

			users := map[string]any{}
			for _, ev := range sink.Events(t) {
				user, _ := ev["user"].(map[string]any)
				users[ev["message"].(map[string]any)["formatted"].(string)] = user["id"]
			}
			if resolved == scopeOfB || scopeOfA == scopeOfB {
				t.Error("the goroutine of request A resolved to the scope of request B")
			}
			if name == "cronitor.Go" && (resolved != scopeOfA || users["receipt job of alice failed"] != "alice") {
				t.Errorf("a goroutine started with cronitor.Go lost the scope of its request: user %v", users["receipt job of alice failed"])
			}
			if users["receipt job of alice failed"] == "bob" || users["bob's own event"] != "bob" {
				t.Errorf("users by event: %v", users)
			}
		})
	}
}
