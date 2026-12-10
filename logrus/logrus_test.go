package cronitorlogrus_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"

	cronitorlogrus "github.com/cronitorio/cronitor-go/logrus"
	cronitor "github.com/cronitorio/cronitor-go/v2"
	"github.com/cronitorio/cronitor-go/v2/cronitortest"
)

func TestBreadcrumbsAndOptInEvent(t *testing.T) {
	sink := cronitortest.NewServer(t)
	events := logrus.ErrorLevel
	log := logrus.New()
	log.SetOutput(io.Discard)
	log.AddHook(cronitorlogrus.NewHook(cronitorlogrus.Options{EventLevel: &events}))
	ctx := cronitor.ContextWithScope(context.Background(), cronitor.NewScope())

	log.WithContext(ctx).WithField("order", 7).Info("charging")
	log.WithContext(ctx).Warn("retrying")
	log.WithContext(ctx).WithError(errors.New("card declined")).Error("charge failed")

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

type panickyError struct{}

func (panickyError) Error() string { panic("no text for you") }

// A nil pointer in an error field is a common mistake that logrus itself
// prints as "<nil>". The hook must not turn it into a panic in the
// application, nor an Error method that panics.
func TestHookNeverPanicsOnErrorFields(t *testing.T) {
	sink := cronitortest.NewServer(t)
	events := logrus.ErrorLevel
	log := logrus.New()
	log.SetOutput(io.Discard)
	log.AddHook(cronitorlogrus.NewHook(cronitorlogrus.Options{EventLevel: &events}))
	ctx := cronitor.ContextWithScope(context.Background(), cronitor.NewScope())
	var typedNil *codeError

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("the hook panicked into the caller: %v", r)
			}
		}()
		log.WithContext(ctx).WithError(typedNil).Info("lookup")
		log.WithContext(ctx).WithError(typedNil).Error("charge failed")
		log.WithContext(ctx).WithField("cause", panickyError{}).Error("refund failed")
	}()

	got := sink.Events(t)
	if len(got) != 2 {
		t.Fatalf("got %d events", len(got))
	}
	first := got[0]
	if first["exception"] != nil || first["message"].(map[string]any)["formatted"] != "charge failed" || first["extra"].(map[string]any)["error"] != "<nil>" {
		t.Errorf("a nil error field was not sent as a message with <nil>: exception %v message %v extra %v", first["exception"] != nil, first["message"], first["extra"])
	}
	crumbs := first["breadcrumbs"].(map[string]any)["values"].([]any)
	if len(crumbs) != 1 || crumbs[0].(map[string]any)["data"].(map[string]any)["error"] != "<nil>" {
		t.Errorf("breadcrumbs %v", crumbs)
	}
	exc := got[1]["exception"].(map[string]any)["values"].([]any)[0].(map[string]any)
	if exc["value"] != "<unprintable cronitorlogrus_test.panickyError>" {
		t.Errorf("exception %v", exc)
	}
}

// Fields whose names are those of credentials are filtered in the
// breadcrumb and in the extra data of the event, also inside a map.
func TestCredentialFieldsAreFiltered(t *testing.T) {
	sink := cronitortest.NewServer(t)
	events := logrus.ErrorLevel
	log := logrus.New()
	log.SetOutput(io.Discard)
	log.AddHook(cronitorlogrus.NewHook(cronitorlogrus.Options{EventLevel: &events}))
	ctx := cronitor.ContextWithScope(context.Background(), cronitor.NewScope())

	fields := logrus.Fields{
		"password": "pw-secret-1", "note": "kept-1",
		"user": map[string]any{"token": "tok-secret-2", "plan": "kept-2"},
	}
	log.WithContext(ctx).WithFields(fields).Info("signed in")
	log.WithContext(ctx).WithFields(fields).Error("charge failed")

	got := sink.Events(t)
	if len(got) != 1 {
		t.Fatalf("got %d events", len(got))
	}
	crumb := got[0]["breadcrumbs"].(map[string]any)["values"].([]any)[0].(map[string]any)["data"].(map[string]any)
	for where, data := range map[string]map[string]any{"breadcrumb data": crumb, "extra": got[0]["extra"].(map[string]any)} {
		user, _ := data["user"].(map[string]any)
		if data["password"] != "[Filtered]" || user["token"] != "[Filtered]" || data["note"] != "kept-1" || user["plan"] != "kept-2" {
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
	events := logrus.WarnLevel
	log := logrus.New()
	log.SetOutput(io.Discard)
	log.AddHook(cronitorlogrus.NewHook(cronitorlogrus.Options{EventLevel: &events}))
	ctx := cronitor.ContextWithScope(context.Background(), cronitor.NewScope())

	log.WithContext(ctx).WithField("who", "bob@example.test").Info("signed in ada@example.test from 192.0.2.1")
	log.WithContext(ctx).Warn("no account for carl@example.test")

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
