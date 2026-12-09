package cronitorlogrus_test

import (
	"context"
	"errors"
	"io"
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
