package cronitor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

func TestListErrorGroupsWithFiltersAndPages(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
		rows := []any{}
		for n := (page - 1) * size; n < page*size && n < 450; n++ {
			rows = append(rows, map[string]any{"key": fmt.Sprintf("err_%d", n), "title": "ValueError"})
		}
		json.NewEncoder(w).Encode(map[string]any{"errors": rows}) //nolint:errcheck
	})
	APIKey = fakeMonitorAPIKey

	groups, err := ListErrorGroups(ErrorGroupListOptions{
		App: "app_1", Env: "production", Status: "open", Level: "error", Start: "2026-01-01", End: "2026-02-01",
		Q: "ValueError", OrderBy: "last_seen", PageSize: 500, AutoPaginate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 450 || groups[449].Key != "err_449" {
		t.Fatalf("want every row, got %d", len(groups))
	}
	if data, _ := groups[0].Data(); data.GetString("title") != "ValueError" {
		t.Errorf("groups should hold their data, got %v", data)
	}
	want := url.Values{
		"app": {"app_1"}, "env": {"production"}, "status": {"open"}, "level": {"error"}, "start": {"2026-01-01"},
		"end": {"2026-02-01"}, "q": {"ValueError"}, "orderBy": {"last_seen"}, "page": {"1"}, "pageSize": {"200"},
	}
	if r := srv.Requests()[0]; r.Path != "/api/errors" || r.Query.Encode() != want.Encode() {
		t.Errorf("unexpected request %s %v", r.Path, r.Query)
	}
}

func TestErrorGroupUpdateAndEvents(t *testing.T) {
	srv := newTestServer(t, jsonHandler(200, map[string]any{"key": "err_1", "status": "resolved", "data": []any{}}))
	APIKey = fakeMonitorAPIKey
	group := NewErrorGroup("err_1")

	if data, err := group.Update("resolved", "production"); err != nil || data.GetString("status") != "resolved" {
		t.Errorf("update: %v %v", data, err)
	}
	if _, err := group.Events(ErrorEventOptions{Env: "production", App: "app_1", Cursor: "cur1", Limit: 20}); err != nil {
		t.Errorf("events: %v", err)
	}
	if _, err := group.Events(ErrorEventOptions{}); err != nil {
		t.Errorf("events: %v", err)
	}
	if _, err := group.Event("e1"); err != nil {
		t.Errorf("event: %v", err)
	}

	want := []struct{ method, path, query, body string }{
		{"PATCH", "/api/errors/err_1", "", `{"env":"production","status":"resolved"}`},
		{"GET", "/api/errors/err_1/events", "app=app_1&cursor=cur1&env=production&limit=20", ""},
		{"GET", "/api/errors/err_1/events", "limit=50", ""},
		{"GET", "/api/errors/err_1/events/e1", "", ""},
	}
	reqs := srv.Requests()
	for i, w := range want {
		r := reqs[i]
		if r.Method != w.method || r.Path != w.path || r.Query.Encode() != w.query || r.Body != w.body {
			t.Errorf("request %d: want %s %s?%s %s, got %s %s?%s %s", i, w.method, w.path, w.query, w.body, r.Method, r.Path, r.Query.Encode(), r.Body)
		}
	}
}

func TestErrorGroupNotFound(t *testing.T) {
	newTestServer(t, jsonHandler(404, nil))
	APIKey = fakeMonitorAPIKey
	if _, err := NewErrorGroup("err_missing").Data(); !errors.Is(err, ErrErrorGroupNotFound) {
		t.Errorf("want ErrErrorGroupNotFound, got %v", err)
	}
}
