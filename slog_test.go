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

type nilableError struct{ code int }

// Error dereferences its receiver, so it panics on a nil *nilableError.
func (e *nilableError) Error() string { return "code " + string(rune('0'+e.code)) }

// log/slog prints a nil pointer in an error attribute as "<nil>". The
// handler does not panic on it, and it is not an error to report.
func TestSlogHandlerTakesNilAndPanickingErrorAttributes(t *testing.T) {
	srv := captureServer(t)
	log := slog.New(NewSlogHandler(nil, &SlogOptions{EventLevel: slog.LevelError}))
	ctx := ContextWithScope(context.Background(), NewScope())
	var typedNil *nilableError

	log.InfoContext(ctx, "lookup", "err", typedNil)
	log.ErrorContext(ctx, "charge failed", "err", typedNil)
	log.ErrorContext(ctx, "refund failed", "err", panickyError{})

	envelopes := srv.Envelopes(t)
	if len(envelopes) != 2 {
		t.Fatalf("got %d events", len(envelopes))
	}
	first := envelopes[0].Event
	if first["exception"] != nil || first["message"].(map[string]any)["formatted"] != "charge failed" || first["extra"].(map[string]any)["err"] != "<nil>" {
		t.Errorf("a nil error attribute was not sent as a message with <nil>: exception %v message %v extra %v", first["exception"] != nil, first["message"], first["extra"])
	}
	crumbs := first["breadcrumbs"].(map[string]any)["values"].([]any)
	if len(crumbs) != 1 || crumbs[0].(map[string]any)["data"].(map[string]any)["err"] != "<nil>" {
		t.Errorf("breadcrumbs %v", crumbs)
	}
	if values := sentExceptions(t, envelopes[1].Event); values[0]["value"] != "<unprintable cronitor.panickyError>" {
		t.Errorf("exception %v", values[0])
	}
}
