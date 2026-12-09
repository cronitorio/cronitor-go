package cronitor

import (
	"context"
	"errors"
	"log/slog"
	"testing"
)

func TestSlogHandlerRecordsBreadcrumbsAndOptInEvents(t *testing.T) {
	srv := captureServer(t)
	log := slog.New(NewSlogHandler(nil, &SlogOptions{EventLevel: slog.LevelError}))
	ctx := ContextWithScope(context.Background(), NewScope())

	log.InfoContext(ctx, "charging", "order", 7)
	log.DebugContext(ctx, "not recorded")
	log.WarnContext(ctx, "retrying")
	log.ErrorContext(ctx, "charge failed", "err", errors.New("card declined"))

	ev := onlyEvent(t, srv)
	values := sentExceptions(t, ev)
	if values[0]["value"] != "card declined" || values[0]["mechanism"].(map[string]any)["handled"] != true || ev["level"] != "error" {
		t.Errorf("event %v level %v", values[0], ev["level"])
	}
	crumbs := ev["breadcrumbs"].(map[string]any)["values"].([]any)
	if len(crumbs) != 2 || crumbs[0].(map[string]any)["message"] != "charging" || crumbs[1].(map[string]any)["level"] != "warning" {
		t.Errorf("breadcrumbs %v", crumbs)
	}
}
