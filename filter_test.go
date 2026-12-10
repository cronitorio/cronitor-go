package cronitor

import (
	"context"
	"log/slog"
	"strings"
	"testing"
)

// hostileData is extra data and breadcrumb data with credentials at every
// place a name can stand: a key, a key of a nested map, a map in a slice
// and a field of a struct.
func hostileData() map[string]any {
	type account struct {
		Name     string
		Password string
	}
	return map[string]any{
		"password": "pw-secret-1",
		"note":     "kept-1",
		"user": map[string]any{
			"token": "tok-secret-2",
			"plan":  "kept-2",
			"keys":  []any{map[string]string{"api_key": "k-secret-3", "region": "kept-3"}},
		},
		"account":       account{Name: "kept-4", Password: "pw-secret-4"},
		"Authorization": []string{"Bearer b-secret-5"},
		"otp":           "o-secret-6",
		"code":          502,
		"shipping":      "kept-7",
	}
}

func checkFilteredData(t *testing.T, where string, data map[string]any) {
	t.Helper()
	user, _ := data["user"].(map[string]any)
	keys, _ := user["keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("%s: %v", where, data)
	}
	key, _ := keys[0].(map[string]any)
	account, _ := data["account"].(map[string]any)
	for name, got := range map[string]any{
		"password": data["password"], "user.token": user["token"], "user.keys.api_key": key["api_key"],
		"account.Password": account["Password"], "Authorization": data["Authorization"], "otp": data["otp"],
	} {
		if got != filtered {
			t.Errorf("%s: %s sent as %v", where, name, got)
		}
	}
	for name, got := range map[string][2]any{
		"note": {data["note"], "kept-1"}, "user.plan": {user["plan"], "kept-2"}, "user.keys.region": {key["region"], "kept-3"},
		"account.Name": {account["Name"], "kept-4"}, "code": {data["code"], float64(502)}, "shipping": {data["shipping"], "kept-7"},
	} {
		if got[0] != got[1] {
			t.Errorf("%s: %s sent as %v, want %v", where, name, got[0], got[1])
		}
	}
}

func TestCredentialNamesAreFilteredInExtraAndBreadcrumbData(t *testing.T) {
	srv := captureServer(t)
	scope := NewScope()
	scope.AddBreadcrumb(Breadcrumb{Message: "signed in", Data: hostileData()})
	scope.SetContext("login", hostileData())
	CaptureMessage("m", withScope(scope), WithExtra(hostileData()))

	envelopes := srv.Envelopes(t)
	if len(envelopes) != 1 {
		t.Fatalf("got %d events", len(envelopes))
	}
	ev := envelopes[0].Event
	checkFilteredData(t, "extra", ev["extra"].(map[string]any))
	checkFilteredData(t, "breadcrumb data", ev["breadcrumbs"].(map[string]any)["values"].([]any)[0].(map[string]any)["data"].(map[string]any))
	checkFilteredData(t, "context", ev["contexts"].(map[string]any)["login"].(map[string]any))
	if strings.Contains(string(envelopes[0].Payload), "-secret-") {
		t.Errorf("a credential was sent: %s", envelopes[0].Payload)
	}
}

// The slog handler writes a group as "group.key". A credential in a group,
// or added with With after WithGroup, is filtered by its own name.
func TestSlogHandlerFiltersCredentialAttributes(t *testing.T) {
	srv := captureServer(t)
	log := slog.New(NewSlogHandler(nil, &SlogOptions{EventLevel: slog.LevelError}))
	ctx := ContextWithScope(context.Background(), NewScope())

	log.InfoContext(ctx, "signed in", "password", "pw-secret-1", "note", "kept-1",
		slog.Group("user", "token", "tok-secret-2", "plan", "kept-2"))
	log.WithGroup("request").With("session_id", "s-secret-3", "path", "kept-3").
		ErrorContext(ctx, "charge failed", "api_key", "k-secret-4", "attempt", 2)

	envelopes := srv.Envelopes(t)
	if len(envelopes) != 1 {
		t.Fatalf("got %d events", len(envelopes))
	}
	ev := envelopes[0].Event
	crumb := ev["breadcrumbs"].(map[string]any)["values"].([]any)[0].(map[string]any)["data"].(map[string]any)
	if crumb["password"] != filtered || crumb["user.token"] != filtered || crumb["note"] != "kept-1" || crumb["user.plan"] != "kept-2" {
		t.Errorf("breadcrumb data %v", crumb)
	}
	extra := ev["extra"].(map[string]any)
	if extra["request.session_id"] != filtered || extra["request.api_key"] != filtered || extra["request.path"] != "kept-3" || extra["request.attempt"] != float64(2) {
		t.Errorf("extra %v", extra)
	}
	if strings.Contains(string(envelopes[0].Payload), "-secret-") {
		t.Errorf("a credential was sent: %s", envelopes[0].Payload)
	}
}
