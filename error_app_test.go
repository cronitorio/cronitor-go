package cronitor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"testing"
)

func basicAuthUser(r recordedRequest) string {
	req := http.Request{Header: r.Header}
	user, _, _ := req.BasicAuth()
	return user
}

func TestErrorAppLifecycle(t *testing.T) {
	app := map[string]any{"key": "app_1", "name": "Billing API", "ingest_key": "ik_1"}
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/error-apps/app_1/rotate-key" {
			app["ingest_key"] = "ik_2"
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(app) //nolint:errcheck
	})
	APIKey = fakeMonitorAPIKey

	created, err := CreateErrorApp("Billing API", map[string]any{"environments": []string{"production"}})
	if err != nil || created.Key != "app_1" {
		t.Fatalf("create: %v %v", created, err)
	}
	if data, _ := created.Data(); data.GetString("ingest_key") != "ik_1" {
		t.Errorf("create should keep the returned document, got %v", data)
	}
	fetched, err := NewErrorApp("app_1").Fetch()
	if err != nil || fetched.Name() != "Billing API" {
		t.Errorf("fetch: %v %v", fetched, err)
	}
	if _, err := created.Update(map[string]any{"name": "Payments API"}); err != nil {
		t.Errorf("update: %v", err)
	}
	if data, err := created.RotateKey(); err != nil || data.GetString("ingest_key") != "ik_2" {
		t.Errorf("rotate should return the new ingest key, got %v %v", data, err)
	}
	if data, _ := created.Data(); data.GetString("ingest_key") != "ik_2" {
		t.Errorf("rotate should refresh the app, got %v", data)
	}
	if err := created.Delete(); err != nil {
		t.Errorf("delete: %v", err)
	}

	want := []struct{ method, path, body string }{
		{"POST", "/api/error-apps", `{"environments":["production"],"name":"Billing API"}`},
		{"GET", "/api/error-apps/app_1", ""},
		{"PATCH", "/api/error-apps/app_1", `{"name":"Payments API"}`},
		{"POST", "/api/error-apps/app_1/rotate-key", ""},
		{"DELETE", "/api/error-apps/app_1", ""},
	}
	reqs := srv.Requests()
	if len(reqs) != len(want) {
		t.Fatalf("want %d requests, got %d", len(want), len(reqs))
	}
	for i, w := range want {
		r := reqs[i]
		if r.Method != w.method || r.Path != w.path || r.Body != w.body || basicAuthUser(r) != fakeMonitorAPIKey {
			t.Errorf("request %d: want %s %s %s, got %s %s %s", i, w.method, w.path, w.body, r.Method, r.Path, r.Body)
		}
	}
}

func TestListErrorAppsFetchesEveryPage(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
		rows := []any{}
		for n := (page - 1) * size; n < page*size && n < 450; n++ {
			rows = append(rows, map[string]any{"key": fmt.Sprintf("app_%d", n)})
		}
		json.NewEncoder(w).Encode(map[string]any{"error_apps": rows}) //nolint:errcheck
	})
	APIKey = fakeMonitorAPIKey

	apps, err := ListErrorApps(ErrorAppListOptions{PageSize: 500, AutoPaginate: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 450 || apps[449].Key != "app_449" {
		t.Fatalf("want every row, got %d", len(apps))
	}
	if q := srv.Requests()[0].Query; q.Get("pageSize") != "200" || q.Get("page") != "1" {
		t.Errorf("a page size above 200 is sent as 200, got %v", q)
	}
	if one, _ := ListErrorApps(ErrorAppListOptions{}); len(one) != 50 {
		t.Errorf("one page of 50 by default, got %d", len(one))
	}
}

func TestErrorAPIFailures(t *testing.T) {
	status := http.StatusNotFound
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })

	if _, err := NewErrorApp("app_1").Fetch(); !errors.Is(err, ErrAuthentication) || len(srv.Requests()) != 0 {
		t.Errorf("no api key: want ErrAuthentication before any request, got %v", err)
	}
	APIKey = fakeMonitorAPIKey
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusNotFound, ErrErrorAppNotFound},
		{http.StatusUnauthorized, ErrAuthentication},
		{http.StatusForbidden, ErrAuthentication},
		{http.StatusUnprocessableEntity, ErrAPIValidation},
		{http.StatusBadRequest, ErrAPIValidation},
		{http.StatusInternalServerError, ErrAPI},
	}
	for _, c := range cases {
		status = c.status
		if err := NewErrorApp("app_1").Delete(); !errors.Is(err, c.want) {
			t.Errorf("HTTP %d: want %v, got %v", c.status, c.want, err)
		}
	}
}
