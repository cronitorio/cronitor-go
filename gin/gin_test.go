package cronitorgin_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	cronitorgin "github.com/cronitorio/cronitor-go/gin"
	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

func TestPanicIsUnhandledWithRequest(t *testing.T) {
	sink := cronitortest.NewServer(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.Recovery(), cronitorgin.New())
	r.GET("/orders/:id", func(c *gin.Context) {
		cronitor.SetUser(cronitor.User{ID: "u_1"})
		panic("boom")
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/orders/7?x=1", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}

	events := sink.Events(t)
	if len(events) != 1 {
		t.Fatalf("got %d events", len(events))
	}
	ev := events[0]
	exc := ev["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)
	mech := exc["mechanism"].(map[string]any)
	req := ev["request"].(map[string]any)
	if mech["type"] != "panic" || mech["handled"] != false || ev["level"] != "fatal" {
		t.Errorf("mechanism %v level %v", mech, ev["level"])
	}
	if ev["transaction"] != "GET /orders/:id" || req["method"] != "GET" || req["url"] != "http://example.com/orders/7" || req["query_string"] != "x=1" {
		t.Errorf("transaction %v request %v", ev["transaction"], req)
	}
	if ev["user"].(map[string]any)["id"] != "u_1" {
		t.Errorf("user %v", ev["user"])
	}
}
