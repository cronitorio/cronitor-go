package cronitor

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestMaskPersonalTextMasksEmailAndIPAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"signed in as ada.l+shop@example.test":         "signed in as " + filtered,
		"from 192.0.2.1, then 120.0.0.0":               "from " + filtered + ", then " + filtered,
		"peer 2001:0db8:85a3:0000:0000:8a2e:0370:7334": "peer " + filtered,
		"peer 2001:db8::8a2e:370:7334 closed":          "peer " + filtered + " closed",
		"link fe80::1 up":                              "link " + filtered + " up",
		"listening on [::1]:8080":                      "listening on [" + filtered + "]:8080",
		"cafe:beef::dead":                              filtered,
		"<ada@example.test>; 10.0.0.7:5432":            "<" + filtered + ">; " + filtered + ":5432",
	} {
		if got := maskPersonalText(in); got != want {
			t.Errorf("maskPersonalText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Text that only looks a bit like an address stays as it is.
func TestMaskPersonalTextKeepsWhatIsNoAddress(t *testing.T) {
	for _, in := range []string{
		"took 12:34:56",
		"Foo::Bar", "ActiveRecord::Base", "Dead::Beef", "std::vector",
		"version 1.2.3", "go1.21.13",
		"mail user@ or @host", "@everyone",
		"aa:bb:cc:dd:ee:ff",
		"ratio 3:2", "a::b",
		"",
	} {
		if got := maskPersonalText(in); got != in {
			t.Errorf("maskPersonalText(%q) = %q, want it unchanged", in, got)
		}
	}
}

// Each pattern runs in time linear in the length of the text: 100 KB of
// input made to hold one up takes milliseconds.
func TestMaskPersonalTextIsLinear(t *testing.T) {
	const size = 100 * 1024
	for name, text := range map[string]string{
		"at signs":     strings.Repeat("a@", size/2),
		"local parts":  strings.Repeat("a.", size/2) + "@",
		"domains":      "a@" + strings.Repeat("b.", size/2),
		"dots":         strings.Repeat("1.", size/2),
		"digits":       strings.Repeat("1", size),
		"colons":       strings.Repeat(":", size),
		"hex groups":   strings.Repeat("ab:", size/3),
		"double colon": strings.Repeat("a::", size/3),
		"addresses":    strings.Repeat("1.2.3.4 a@b.cd fe80::1 ", size/23),
	} {
		start := time.Now()
		maskPersonalText(text)
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s: masking %d bytes took %v", name, len(text), took)
		}
	}
}

// Without SendDefaultPII, e-mail and IP addresses in what comes from the
// application's log output are masked: the message and the string values
// of the data of a "log" breadcrumb, and the message of an event made from
// a log record. Exception values, CaptureMessage text, extra, tags and
// other breadcrumbs are what the application chose to send, and stay.
func TestPersonalDataInLogTextIsMaskedWithoutSendDefaultPII(t *testing.T) {
	send := func() map[string]any {
		srv := captureServer(t)
		log := slog.New(NewSlogHandler(nil, &SlogOptions{EventLevel: slog.LevelWarn}))
		ctx := ContextWithScope(context.Background(), NewScope())
		ScopeFromContext(ctx).AddBreadcrumb(Breadcrumb{Category: "http", Message: "GET from 192.0.2.10"})
		log.InfoContext(ctx, "signed in ada@example.test from 192.0.2.11",
			"who", "bob@example.test", "nested", slog.GroupValue(slog.String("ip", "2001:db8::12")), "count", 3)
		log.WarnContext(ctx, "lookup for carl@example.test", "peer", "192.0.2.13")
		return onlyEvent(t, srv)
	}

	ev := send()
	crumbs := ev["breadcrumbs"].(map[string]any)["values"].([]any)
	http, logged := crumbs[0].(map[string]any), crumbs[1].(map[string]any)
	if http["message"] != "GET from 192.0.2.10" {
		t.Errorf("a breadcrumb that is no log line was masked: %v", http)
	}
	data := logged["data"].(map[string]any)
	if logged["message"] != "signed in "+filtered+" from "+filtered || data["who"] != filtered || data["nested.ip"] != filtered || data["count"] != float64(3) {
		t.Errorf("log breadcrumb sent as %v", logged)
	}
	if ev["message"].(map[string]any)["formatted"] != "lookup for "+filtered {
		t.Errorf("message of a log event sent as %v", ev["message"])
	}
	if extra := ev["extra"].(map[string]any); extra["peer"] != "192.0.2.13" {
		t.Errorf("extra sent as %v", extra)
	}

	SendDefaultPII = true
	defer func() { SendDefaultPII = false }()
	ev = send()
	sent := fmt.Sprint(ev)
	for _, value := range []string{"ada@example.test", "192.0.2.11", "bob@example.test", "2001:db8::12", "lookup for carl@example.test"} {
		if !strings.Contains(sent, value) {
			t.Errorf("SendDefaultPII: %q was masked: %s", value, sent)
		}
	}
}

func TestCaptureMessageTextIsNotMasked(t *testing.T) {
	srv := captureServer(t)
	CaptureMessage("no account for ada@example.test at 192.0.2.1")
	if got := onlyEvent(t, srv)["message"].(map[string]any)["formatted"]; got != "no account for ada@example.test at 192.0.2.1" {
		t.Errorf("message sent as %v", got)
	}
}

func TestWithLogRecordMasksTheMessage(t *testing.T) {
	srv := captureServer(t)
	CaptureMessage("no account for ada@example.test", WithLogRecord())
	if got := onlyEvent(t, srv)["message"].(map[string]any)["formatted"]; got != "no account for "+filtered {
		t.Errorf("message sent as %v", got)
	}
}
