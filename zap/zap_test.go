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
