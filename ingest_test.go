package cronitor

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"
)

const fakeIngestKey = "0123456789abcdef0123456789abcdef"

var rfc3339Micro = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{6}Z$`)

// parsedEnvelope is an envelope decoded the way the server reads it: a header
// line, then one item header line and a payload of `length` bytes.
type parsedEnvelope struct {
	Header     map[string]any
	ItemHeader map[string]any
	Payload    []byte
	Event      map[string]any
}

func parseEnvelope(t *testing.T, raw []byte, compressed bool) parsedEnvelope {
	t.Helper()
	if compressed {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("envelope is not gzip: %v", err)
		}
		if raw, err = io.ReadAll(zr); err != nil {
			t.Fatalf("envelope gzip is corrupt: %v", err)
		}
	}
	var env parsedEnvelope
	header, rest, _ := bytes.Cut(raw, []byte("\n"))
	if err := json.Unmarshal(header, &env.Header); err != nil {
		t.Fatalf("envelope header is not JSON: %v", err)
	}
	itemHeader, rest, _ := bytes.Cut(rest, []byte("\n"))
	if err := json.Unmarshal(itemHeader, &env.ItemHeader); err != nil {
		t.Fatalf("item header is not JSON: %v", err)
	}
	length := int(env.ItemHeader["length"].(float64))
	if len(rest) != length+1 || rest[length] != '\n' {
		t.Fatalf("item length %d does not match the %d payload bytes that follow", length, len(rest)-1)
	}
	env.Payload = rest[:length]
	if err := json.Unmarshal(env.Payload, &env.Event); err != nil {
		t.Fatalf("event is not JSON: %v", err)
	}
	return env
}

func TestIngestCredentials(t *testing.T) {
	valid := []struct{ key, ingestURL, wantURL, wantDSN string }{
		{"ing_abc123", "", "https://cronitor.link/e", "https://ing_abc123@cronitor.link/1"},
		{" ing_abc123 ", "https://eu.cronitor.link/", "https://eu.cronitor.link/e", "https://ing_abc123@eu.cronitor.link/1"},
		{"dev_key", "http://localhost:9100", "http://localhost:9100/e", "http://dev_key@localhost:9100/1"},
		{"dev_key", "relay.example.com/cronitor/", "https://relay.example.com/cronitor/e", "https://dev_key@relay.example.com/cronitor/1"},
		{"dev_key", "http://[::1]:9100", "http://[::1]:9100/e", "http://dev_key@[::1]:9100/1"},
	}
	for _, c := range valid {
		got, ok := ingestCredentialsFor(c.key, c.ingestURL)
		if !ok || got.url != c.wantURL || got.dsn != c.wantDSN || got.key != strings.TrimSpace(c.key) {
			t.Errorf("key %q url %q: got %+v ok=%v, want %s %s", c.key, c.ingestURL, got, ok, c.wantURL, c.wantDSN)
		}
	}
	invalid := []struct{ key, ingestURL string }{
		{"", ""},
		{"  ", ""},
		{"https://abc@cronitor.link/1", ""},
		{"abc@cronitor.link", ""},
		{"abc\ndef", ""},
		{"abc", "ftp://cronitor.link"},
		{"abc", "https://"},
		{"abc", "https://bad host"},
	}
	for _, c := range invalid {
		if got, ok := ingestCredentialsFor(c.key, c.ingestURL); ok {
			t.Errorf("key %q url %q should be invalid, got %+v", c.key, c.ingestURL, got)
		}
	}
}

func TestEventEnvelopeLayout(t *testing.T) {
	payload := []byte(`{"event_id":"` + strings.Repeat("a", 32) + `","body":"café ☃"}`)
	sentAt := time.Date(2026, 10, 29, 21, 0, 0, 123456000, time.FixedZone("CET", 3600))
	raw := eventEnvelope(payload, strings.Repeat("a", 32), sentAt, "https://key@cronitor.link/1")

	want := `{"event_id":"` + strings.Repeat("a", 32) + `","sent_at":"2026-10-29T20:00:00.123456Z",` +
		`"sdk":{"name":"cronitor-go","version":"` + Version + `"},"dsn":"https://key@cronitor.link/1"}` + "\n" +
		fmt.Sprintf(`{"type":"event","content_type":"application/json","length":%d}`, len(payload)) + "\n" +
		string(payload) + "\n"
	if string(raw) != want {
		t.Errorf("unexpected envelope\n got: %s\nwant: %s", raw, want)
	}
}

func sizedEvent(exceptions, frames int, line string, extra map[string]any) *event {
	ev := &event{EventID: strings.Repeat("a", 32), Level: "error", Platform: "go", Tags: map[string]string{}, Extra: extra}
	ev.Exception = &exceptionList{}
	for i := 0; i < exceptions; i++ {
		st := &stacktrace{}
		for n := 0; n < frames; n++ {
			st.Frames = append(st.Frames, frame{
				Filename: "app/main.go", Function: fmt.Sprintf("f%d", n), Lineno: n + 1, ContextLine: line,
				PreContext: []string{strings.Repeat("p", 100)}, PostContext: []string{strings.Repeat("q", 100)},
			})
		}
		ev.Exception.Values = append(ev.Exception.Values, exceptionValue{Type: "*errors.errorString", Value: fmt.Sprint("v", i), Stacktrace: st})
	}
	return ev
}

func TestOversizedEventIsTrimmedInSteps(t *testing.T) {
	decode := func(ev *event) map[string]any {
		t.Helper()
		payload, err := eventBytes(ev)
		if err != nil {
			t.Fatalf("eventBytes failed: %v", err)
		}
		if len(payload) > maxEventBytes {
			t.Fatalf("event is %d bytes, over the %d limit", len(payload), maxEventBytes)
		}
		var out map[string]any
		if err := json.Unmarshal(payload, &out); err != nil {
			t.Fatalf("event is not JSON: %v", err)
		}
		return out
	}
	frames := func(ev map[string]any, i int) []any {
		value := ev["exception"].(map[string]any)["values"].([]any)[i].(map[string]any)
		return value["stacktrace"].(map[string]any)["frames"].([]any)
	}

	small := decode(sizedEvent(1, 5, "x", map[string]any{"rows": 3}))
	if extra := small["extra"].(map[string]any); len(extra) != 1 || len(frames(small, 0)) != 5 {
		t.Errorf("a small event should be sent unchanged, got extra %v", extra)
	}

	noContext := decode(sizedEvent(10, 100, strings.Repeat("x", 600), map[string]any{"rows": 3}))
	first := frames(noContext, 0)[0].(map[string]any)
	if _, ok := first["pre_context"]; ok || first["context_line"] != strings.Repeat("x", 600) || len(frames(noContext, 0)) != 100 {
		t.Errorf("source context should be dropped first and the context line kept, got %v", first)
	}
	if got := noContext["extra"].(map[string]any); got["rows"] != float64(3) || got["_trimmed"] != "source context dropped: event over 900 KB" {
		t.Errorf("unexpected extra after dropping source context: %v", got)
	}

	noExtra := decode(&event{EventID: strings.Repeat("a", 32), Message: &eventMessage{Formatted: "hi"},
		Extra: map[string]any{"blob": strings.Repeat("x", 2000000), "rows": 3}})
	if got := noExtra["extra"].(map[string]any); len(got) != 1 || got["_trimmed"] != "extra dropped: event over 900 KB" {
		t.Errorf("a huge extra should be dropped, got %v", got)
	}

	original := sizedEvent(10, 100, strings.Repeat("x", 1000), map[string]any{"rows": 3})
	cut := decode(original)
	for i := 0; i < 10; i++ {
		got := frames(cut, i)
		if len(got) != 20 || got[0].(map[string]any)["function"] != "f80" || got[19].(map[string]any)["function"] != "f99" {
			t.Fatalf("exception %d should keep its last 20 frames, got %d", i, len(got))
		}
	}
	wantNote := "source context dropped; extra dropped; frames cut to the last 20 per exception: event over 900 KB"
	if got := cut["extra"].(map[string]any); len(got) != 1 || got["_trimmed"] != wantNote {
		t.Errorf("unexpected trim note: %v", got)
	}
	if len(original.Extra) != 1 || len(original.Exception.Values[0].Stacktrace.Frames) != 100 || original.Exception.Values[0].Stacktrace.Frames[0].PreContext == nil {
		t.Error("trimming must not change the caller's event")
	}
}
