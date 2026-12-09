package cronitorzap_test

import (
	"errors"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
	cronitorzap "github.com/cronitorio/cronitor-go/zap"
)

func TestBreadcrumbsAndOptInEvent(t *testing.T) {
	sink := cronitortest.NewServer(t)
	events := zapcore.ErrorLevel
	log := zap.New(cronitorzap.NewCore(cronitorzap.Options{EventLevel: &events}))
	scope := cronitor.NewScope()

	cronitor.RunWithScope(scope, func() {
		log.Info("charging", zap.Int("order", 7))
		log.Warn("retrying")
		log.Error("charge failed", zap.Error(errors.New("card declined")))
	})

	got := sink.Events(t)
	if len(got) != 1 {
		t.Fatalf("got %d events", len(got))
	}
	ev := got[0]
	exc := ev["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)
	mech := exc["mechanism"].(map[string]any)
	if exc["value"] != "card declined" || mech["handled"] != true || ev["level"] != "error" {
		t.Errorf("exception %v level %v", exc, ev["level"])
	}
	crumbs := ev["breadcrumbs"].(map[string]any)["values"].([]any)
	if len(crumbs) != 2 || crumbs[0].(map[string]any)["message"] != "charging" || crumbs[1].(map[string]any)["level"] != "warning" {
		t.Errorf("breadcrumbs %v", crumbs)
	}
}

type codeError struct{ code int }

// Error dereferences its receiver, so it panics on a nil *codeError.
func (e *codeError) Error() string { return "code " + string(rune('0'+e.code)) }

// zap prints a nil pointer in an error field as "<nil>". The core must not
// panic on it, and it is not an error to report.
func TestCoreNeverPanicsOnNilErrorFields(t *testing.T) {
	sink := cronitortest.NewServer(t)
	events := zapcore.ErrorLevel
	log := zap.New(cronitorzap.NewCore(cronitorzap.Options{EventLevel: &events}))
	var typedNil *codeError

	cronitor.RunWithScope(cronitor.NewScope(), func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("the core panicked into the caller: %v", r)
			}
		}()
		log.Info("lookup", zap.Error(typedNil))
		log.Error("charge failed", zap.Error(typedNil), zap.NamedError("cause", typedNil))
	})

	got := sink.Events(t)
	if len(got) != 1 {
		t.Fatalf("got %d events", len(got))
	}
	ev := got[0]
	if ev["exception"] != nil || ev["message"].(map[string]any)["formatted"] != "charge failed" || ev["extra"].(map[string]any)["error"] != "<nil>" {
		t.Errorf("a nil error field was not sent as a message with <nil>: exception %v message %v extra %v", ev["exception"] != nil, ev["message"], ev["extra"])
	}
	crumbs := ev["breadcrumbs"].(map[string]any)["values"].([]any)
	if len(crumbs) != 1 || crumbs[0].(map[string]any)["data"].(map[string]any)["error"] != "<nil>" {
		t.Errorf("breadcrumbs %v", crumbs)
	}
}

// A field that panics while it is encoded panics in zap's own cores too,
// but never through this one.
func TestCoreWriteRecoversFromAPanickingField(t *testing.T) {
	cronitortest.NewServer(t)
	core := cronitorzap.NewCore(cronitorzap.Options{})
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Write panicked into the caller: %v", r)
		}
	}()
	field := zap.Object("order", zapcore.ObjectMarshalerFunc(func(zapcore.ObjectEncoder) error { panic("no fields for you") }))
	if err := core.Write(zapcore.Entry{Level: zapcore.InfoLevel, Message: "charging"}, []zapcore.Field{field}); err != nil {
		t.Errorf("Write returned %v", err)
	}
}
