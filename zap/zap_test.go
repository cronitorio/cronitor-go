package cronitorzap_test

import (
	"errors"
	"fmt"
	"strings"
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

type login struct{ token, plan string }

func (l login) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("token", l.token)
	enc.AddString("plan", l.plan)
	return nil
}

// Fields whose names are those of credentials are filtered in the
// breadcrumb and in the extra data of the event, also inside an object, a
// namespace and a field added with With.
func TestCredentialFieldsAreFiltered(t *testing.T) {
	sink := cronitortest.NewServer(t)
	events := zapcore.ErrorLevel
	log := zap.New(cronitorzap.NewCore(cronitorzap.Options{EventLevel: &events})).With(zap.String("api_key", "k-secret-0"))

	fields := []zap.Field{
		zap.String("password", "pw-secret-1"), zap.String("note", "kept-1"),
		zap.Object("user", login{token: "tok-secret-2", plan: "kept-2"}),
		zap.Namespace("request"), zap.String("session_id", "s-secret-3"), zap.String("path", "kept-3"),
	}
	cronitor.RunWithScope(cronitor.NewScope(), func() {
		log.Info("signed in", fields...)
		log.Error("charge failed", fields...)
	})

	got := sink.Events(t)
	if len(got) != 1 {
		t.Fatalf("got %d events", len(got))
	}
	crumb := got[0]["breadcrumbs"].(map[string]any)["values"].([]any)[0].(map[string]any)["data"].(map[string]any)
	for where, data := range map[string]map[string]any{"breadcrumb data": crumb, "extra": got[0]["extra"].(map[string]any)} {
		user, _ := data["user"].(map[string]any)
		request, _ := data["request"].(map[string]any)
		if data["api_key"] != "[Filtered]" || data["password"] != "[Filtered]" || user["token"] != "[Filtered]" || request["session_id"] != "[Filtered]" ||
			data["note"] != "kept-1" || user["plan"] != "kept-2" || request["path"] != "kept-3" {
			t.Errorf("%s: %v", where, data)
		}
	}
	if sent := fmt.Sprint(got[0]); strings.Contains(sent, "-secret-") {
		t.Errorf("a credential was sent: %s", sent)
	}
}

// Without SendDefaultPII, e-mail and IP addresses in log lines are masked:
// in the breadcrumb and in the message of an event made from a log line.
func TestPersonalDataInLogLinesIsMasked(t *testing.T) {
	sink := cronitortest.NewServer(t)
	events := zapcore.WarnLevel
	log := zap.New(cronitorzap.NewCore(cronitorzap.Options{EventLevel: &events}))

	cronitor.RunWithScope(cronitor.NewScope(), func() {
		log.Info("signed in ada@example.test from 192.0.2.1", zap.String("who", "bob@example.test"))
		log.Warn("no account for carl@example.test")
	})

	got := sink.Events(t)
	if len(got) != 1 {
		t.Fatalf("got %d events", len(got))
	}
	crumb := got[0]["breadcrumbs"].(map[string]any)["values"].([]any)[0].(map[string]any)
	if crumb["message"] != "signed in [Filtered] from [Filtered]" || crumb["data"].(map[string]any)["who"] != "[Filtered]" {
		t.Errorf("breadcrumb %v", crumb)
	}
	if msg := got[0]["message"].(map[string]any)["formatted"]; msg != "no account for [Filtered]" {
		t.Errorf("message %v", msg)
	}
}
