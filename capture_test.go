package cronitor

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// captureServer is a loopback server with an ingest key configured.
func captureServer(t *testing.T) *testServer {
	t.Helper()
	srv := newTestServer(t, nil)
	IngestKey = fakeIngestKey
	return srv
}

// onlyEvent returns the single event the server received.
func onlyEvent(t *testing.T, srv *testServer) map[string]any {
	t.Helper()
	envelopes := srv.Envelopes(t)
	if len(envelopes) != 1 {
		t.Fatalf("expected one event, got %d", len(envelopes))
	}
	if n := len(envelopes[0].Payload); n > maxEventBytes {
		t.Fatalf("event is %d bytes, over the %d limit", n, maxEventBytes)
	}
	if !utf8.Valid(envelopes[0].Payload) {
		t.Fatal("event is not valid UTF-8")
	}
	return envelopes[0].Event
}

func sentExceptions(t *testing.T, ev map[string]any) []map[string]any {
	t.Helper()
	exception, _ := ev["exception"].(map[string]any)
	raw, _ := exception["values"].([]any)
	if len(raw) == 0 {
		t.Fatalf("event has no exception values: %v", ev)
	}
	out := make([]map[string]any, len(raw))
	for i := range raw {
		out[i] = raw[i].(map[string]any)
	}
	return out
}

func valueFrames(value map[string]any) []any {
	st, _ := value["stacktrace"].(map[string]any)
	frames, _ := st["frames"].([]any)
	return frames
}

type panickyError struct{}

func (panickyError) Error() string { panic("no text for you") }

type panickyStringer struct{}

func (panickyStringer) String() string { panic("no text for you") }

type selfCause struct{}

func (e selfCause) Error() string { return "it is me" }
func (e selfCause) Unwrap() error { return e }

type uncomparableError struct{ parts []string }

func (e uncomparableError) Error() string { return strings.Join(e.parts, " ") }

type nilReceiverError struct{ text string }

func (e *nilReceiverError) Error() string { return e.text }

type genericError[T any] struct{}

func (*genericError[T]) Error() string { return "generic" }

func TestCaptureExceptionEvent(t *testing.T) {
	srv := captureServer(t)

	id := CaptureException(errors.New("disk is full"))
	ev := onlyEvent(t, srv)
	if !hex32.MatchString(id) || ev["event_id"] != id {
		t.Fatalf("want the event id returned, got %q and %v", id, ev["event_id"])
	}
	host, _ := os.Hostname()
	want := map[string]any{"platform": "go", "level": "error", "server_name": host}
	for key, value := range want {
		if ev[key] != value {
			t.Errorf("%s: want %v, got %v", key, value, ev[key])
		}
	}
	if !rfc3339Micro.MatchString(fmt.Sprint(ev["timestamp"])) {
		t.Errorf("unexpected timestamp %v", ev["timestamp"])
	}
	if sdk := ev["sdk"].(map[string]any); sdk["name"] != "cronitor-go" || sdk["version"] != Version {
		t.Errorf("unexpected sdk %v", sdk)
	}
	if tags, extra := ev["tags"].(map[string]any), ev["extra"].(map[string]any); len(tags) != 0 || len(extra) != 0 {
		t.Errorf("tags and extra should be empty objects, got %v %v", tags, extra)
	}
	for _, absent := range []string{"release", "environment", "fingerprint", "message"} {
		if _, ok := ev[absent]; ok {
			t.Errorf("%s must be omitted when unset", absent)
		}
	}

	values := sentExceptions(t, ev)
	if len(values) != 1 {
		t.Fatalf("want one exception value, got %d", len(values))
	}
	v := values[0]
	if v["type"] != "*errors.errorString" || v["value"] != "disk is full" || v["module"] != "errors" {
		t.Errorf("unexpected exception %v %v %v", v["type"], v["value"], v["module"])
	}
	if m := v["mechanism"].(map[string]any); m["type"] != "generic" || m["handled"] != true {
		t.Errorf("a manual capture is handled, got %v", m)
	}
	frames := valueFrames(v)
	last := frames[len(frames)-1].(map[string]any)
	if last["function"] != "TestCaptureExceptionEvent" || last["in_app"] != true || !strings.Contains(fmt.Sprint(last["context_line"]), "CaptureException(") {
		t.Errorf("the capture call site should be the last frame, got %v", last)
	}
	if _, ok := last["vars"]; ok {
		t.Error("local variables must not be sent")
	}
}

func TestCaptureWithoutIngestKeyReturnsNoID(t *testing.T) {
	srv := newTestServer(t, nil)
	captureLog(t)

	if id := CaptureException(errors.New("boom")); id != "" {
		t.Errorf("want no event id without an ingest key, got %q", id)
	}
	if id := CaptureMessage("hello"); id != "" {
		t.Errorf("want no event id without an ingest key, got %q", id)
	}
	if n := len(srv.Envelopes(t)); n != 0 {
		t.Errorf("nothing should be sent, got %d envelopes", n)
	}
}

func TestErrorChainIsSentOldestCauseFirst(t *testing.T) {
	srv := captureServer(t)

	cause := &fs.PathError{Op: "open", Path: "/data/orders.csv", Err: syscall.ENOENT}
	CaptureException(fmt.Errorf("import orders: %w", cause))
	values := sentExceptions(t, onlyEvent(t, srv))
	var types []string
	for _, v := range values {
		types = append(types, fmt.Sprint(v["type"]))
	}
	if got := strings.Join(types, ", "); got != "syscall.Errno, *fs.PathError, *fmt.wrapError" {
		t.Fatalf("want the oldest cause first and the captured error last, got %s", got)
	}
	if values[1]["module"] != "io/fs" || values[2]["value"] != "import orders: open /data/orders.csv: no such file or directory" {
		t.Errorf("unexpected values %v", values)
	}
	if len(valueFrames(values[2])) == 0 || len(valueFrames(values[0])) != 0 || len(valueFrames(values[1])) != 0 {
		t.Error("only the captured error carries the stack of the capture call site")
	}
}

func TestJoinedErrorsAreSentAheadOfTheJoin(t *testing.T) {
	srv := captureServer(t)

	CaptureException(errors.Join(errors.New("first"), nil, errors.New("second")))
	values := sentExceptions(t, onlyEvent(t, srv))
	if len(values) != 3 || values[0]["value"] != "second" || values[1]["value"] != "first" || values[2]["type"] != "*errors.joinError" {
		t.Errorf("want second, first, then the join, got %v", values)
	}
}

func TestErrorChainIsCutToTenNearestTheCapturedError(t *testing.T) {
	srv := captureServer(t)

	err := errors.New("level 0")
	for i := 1; i < 15; i++ {
		err = fmt.Errorf("level %d: %w", i, err)
	}
	CaptureException(err)
	values := sentExceptions(t, onlyEvent(t, srv))
	if len(values) != 10 || !strings.HasPrefix(fmt.Sprint(values[9]["value"]), "level 14:") || !strings.HasPrefix(fmt.Sprint(values[0]["value"]), "level 5:") {
		t.Errorf("want the 10 errors nearest the captured one, got %d values", len(values))
	}
}

func TestCaptureOptions(t *testing.T) {
	srv := captureServer(t)
	Release = "2.4.1"
	Environment = "production"

	CaptureException(errors.New("boom"),
		WithMonitor("import-orders"),
		WithSeries("run-7"),
		WithLevel(LevelFatal),
		WithTags(map[string]string{"region": "us-east-1"}),
		WithExtra(map[string]any{"batch": 42, "rows": []int{1, 2}, "meta": map[string]any{"ok": true}}),
		WithFingerprint("import-orders", "timeout"),
	)
	ev := onlyEvent(t, srv)
	if ev["level"] != "fatal" || ev["release"] != "2.4.1" || ev["environment"] != "production" {
		t.Errorf("unexpected level, release or environment: %v %v %v", ev["level"], ev["release"], ev["environment"])
	}
	tags := ev["tags"].(map[string]any)
	if len(tags) != 3 || tags["cronitor.monitor"] != "import-orders" || tags["cronitor.series"] != "run-7" || tags["region"] != "us-east-1" {
		t.Errorf("unexpected tags %v", tags)
	}
	extra := ev["extra"].(map[string]any)
	if extra["batch"] != float64(42) || fmt.Sprint(extra["rows"]) != "[1 2]" || extra["meta"].(map[string]any)["ok"] != true {
		t.Errorf("unexpected extra %v", extra)
	}
	if fmt.Sprint(ev["fingerprint"]) != "[import-orders timeout]" {
		t.Errorf("unexpected fingerprint %v", ev["fingerprint"])
	}
}

func TestMonitorAndSeriesTagsBindTheEvent(t *testing.T) {
	srv := captureServer(t)

	CaptureMessage("hi", WithTags(map[string]string{"cronitor.monitor": "from-tags", "cronitor.series": "s1"}), WithFingerprint("one"))
	ev := onlyEvent(t, srv)
	if tags := ev["tags"].(map[string]any); tags["cronitor.monitor"] != "from-tags" || tags["cronitor.series"] != "s1" {
		t.Errorf("unexpected tags %v", tags)
	}
	if fmt.Sprint(ev["fingerprint"]) != "[one]" {
		t.Errorf("a single fingerprint string is sent as a list of one, got %v", ev["fingerprint"])
	}
}

func TestCaptureMessageEvent(t *testing.T) {
	srv := captureServer(t)

	id := CaptureMessage("Disk 90% full")
	ev := onlyEvent(t, srv)
	if ev["event_id"] != id || ev["level"] != "info" || ev["message"].(map[string]any)["formatted"] != "Disk 90% full" {
		t.Errorf("unexpected message event %v", ev)
	}
	if _, ok := ev["exception"]; ok {
		t.Error("a message event has no exception")
	}
}

func TestLevelNames(t *testing.T) {
	cases := map[Level]string{
		LevelFatal: "fatal", LevelError: "error", LevelWarning: "warning", LevelInfo: "info", LevelDebug: "debug",
		"critical": "fatal", "WARN": "warning", " Info ": "info", "loud": "error",
	}
	for level, want := range cases {
		if got := normalizeLevel(level, LevelInfo); got != want {
			t.Errorf("level %q: want %q, got %q", level, want, got)
		}
	}
	if got := normalizeLevel("", LevelInfo); got != "info" {
		t.Errorf("an unset level should give the default, got %q", got)
	}
}

func TestMonitorCaptureBindsItsKeyAndEnvironment(t *testing.T) {
	srv := captureServer(t)
	Environment = "production"
	m := NewMonitor("import-orders", WithEnv("staging"))

	m.CaptureException(errors.New("boom"), WithMonitor("ignored"), WithSeries("run-1"))
	m.CaptureMessage("finished with warnings", WithLevel(LevelWarning))
	envelopes := srv.Envelopes(t)
	if len(envelopes) != 2 {
		t.Fatalf("want two events, got %d", len(envelopes))
	}
	for _, env := range envelopes {
		if tags := env.Event["tags"].(map[string]any); tags["cronitor.monitor"] != "import-orders" || env.Event["environment"] != "staging" {
			t.Errorf("the event should carry the monitor's key and environment, got %v %v", tags, env.Event["environment"])
		}
	}
	if tags := envelopes[0].Event["tags"].(map[string]any); tags["cronitor.series"] != "run-1" || envelopes[1].Event["level"] != "warning" {
		t.Errorf("series and level options should apply, got %v", tags)
	}
}

func TestEventFieldsAreCapped(t *testing.T) {
	srv := captureServer(t)
	huge := strings.Repeat("\x01é", 1500000)
	Release = huge
	Environment = huge

	tags := map[string]string{}
	for i := 0; i < 80; i++ {
		tags[fmt.Sprintf("%03d-%s", i, huge[:300])] = huge
	}
	fingerprint := make([]string, 50)
	for i := range fingerprint {
		fingerprint[i] = huge
	}
	var err error = &genericError[genericError[genericError[genericError[genericError[genericError[genericError[int]]]]]]]{}
	for i := 0; i < 15; i++ {
		err = fmt.Errorf("%s %d: %w", huge, i, err)
	}

	CaptureException(err, WithMonitor(huge), WithSeries(huge), WithTags(tags), WithFingerprint(fingerprint...),
		WithExtra(map[string]any{"a": huge, "b": []string{huge, huge}, "c": map[string]any{huge: huge}}))
	// Every field is at its cap here and every other character takes six
	// bytes of JSON. The fields that are left after the trim (the errors,
	// the tags and the fingerprint) are more than maxEventBytes then; they
	// are what the event is grouped and found by and stay whole, well
	// under the 1 MiB that the server takes.
	const mostOfCappedFields = 400 * 1024
	first := srv.Envelopes(t)
	if len(first) != 1 || len(first[0].Payload) > mostOfCappedFields || !utf8.Valid(first[0].Payload) {
		t.Fatalf("expected one event of valid UTF-8 under %d bytes, got %d", mostOfCappedFields, len(first))
	}
	ev := first[0].Event
	if note, _ := ev["extra"].(map[string]any)["_trimmed"].(string); !strings.HasPrefix(note, "source context dropped; extra dropped") {
		t.Errorf("the event should be trimmed of what can go, got %q", note)
	}

	runes := func(v any) int { return utf8.RuneCountInString(fmt.Sprint(v)) }
	if runes(ev["release"]) != 255 || runes(ev["environment"]) != 255 {
		t.Errorf("release and environment are capped at 255, got %d %d", runes(ev["release"]), runes(ev["environment"]))
	}
	gotTags := ev["tags"].(map[string]any)
	if len(gotTags) != 50 || runes(gotTags["cronitor.monitor"]) != 400 || runes(gotTags["cronitor.series"]) != 400 {
		t.Errorf("want 50 tags with the monitor and series kept, got %d", len(gotTags))
	}
	for key, value := range gotTags {
		if utf8.RuneCountInString(key) > 64 || runes(value) > 400 {
			t.Fatalf("tag over its cap: key %d, value %d", utf8.RuneCountInString(key), runes(value))
		}
	}
	gotFingerprint := ev["fingerprint"].([]any)
	if len(gotFingerprint) != 32 || runes(gotFingerprint[0]) != 1024 {
		t.Errorf("fingerprint is capped at 32 parts of 1024, got %d of %d", len(gotFingerprint), runes(gotFingerprint[0]))
	}
	values := sentExceptions(t, ev)
	if len(values) != 10 || runes(values[9]["value"]) != 4000 {
		t.Errorf("want 10 values of at most 4000 characters, got %d and %d", len(values), runes(values[9]["value"]))
	}

	CaptureException(&genericError[genericError[genericError[genericError[genericError[genericError[genericError[int]]]]]]]{})
	CaptureMessage(huge, WithExtra(map[string]any{"a": huge}))
	envelopes := srv.Envelopes(t)
	if got := runes(sentExceptions(t, envelopes[1].Event)[0]["type"]); got != 128 {
		t.Errorf("exception type is capped at 128, got %d", got)
	}
	if got := runes(envelopes[2].Event["message"].(map[string]any)["formatted"]); got != 4000 {
		t.Errorf("message is capped at 4000, got %d", got)
	}
	if got := runes(envelopes[2].Event["extra"].(map[string]any)["a"]); got != 4000 {
		t.Errorf("extra strings are capped at 4000, got %d", got)
	}
	for i, env := range envelopes[1:] {
		if len(env.Payload) > maxEventBytes {
			t.Errorf("event %d is %d bytes, over the %d limit", i+1, len(env.Payload), maxEventBytes)
		}
	}
}

func TestHostileInputIsSentAndNeverPanics(t *testing.T) {
	srv := captureServer(t)
	captureLog(t)

	cyclicMap := map[string]any{"name": "loop"}
	cyclicMap["self"] = cyclicMap
	type node struct {
		Name string
		Next *node
		note string
	}
	cyclicPointer := &node{Name: "a", note: "unexported"}
	cyclicPointer.Next = cyclicPointer
	cyclicSlice := []any{1}
	cyclicSlice[0] = cyclicSlice
	var typedNil *nilReceiverError

	extra := map[string]any{
		"map":      cyclicMap,
		"pointer":  cyclicPointer,
		"slice":    cyclicSlice,
		"nan":      math.NaN(),
		"inf":      math.Inf(-1),
		"chan":     make(chan int),
		"func":     func() {},
		"stringer": panickyStringer{},
		"error":    panickyError{},
		"bytes":    []byte("caf\xc3\xa9 \xff"),
		"badutf8":  "bad \xff\xfe utf8",
		"keys":     map[any]any{1: "int", 2.5: "float", struct{ A int }{1}: "struct"},
		"nil":      nil,
		"typednil": typedNil,
		"complex":  complex(1, 2),
	}
	ids := []string{
		CaptureException(errors.New("with hostile extra"), WithExtra(extra)),
		CaptureException(panickyError{}),
		CaptureException(selfCause{}),
		CaptureException(uncomparableError{parts: []string{"not", "comparable"}}),
		CaptureException(typedNil),
		CaptureException(errors.New("bad \xff utf8"), nil, WithTags(map[string]string{"": "empty key", "k\xff": "v\xff"})),
		CaptureMessage("bad \xff utf8", WithExtra(extra), nil),
	}
	for i, id := range ids {
		if !hex32.MatchString(id) {
			t.Errorf("capture %d should be sent, got id %q", i, id)
		}
	}
	if id := CaptureException(nil); id != "" {
		t.Errorf("a nil error is not an event, got %q", id)
	}

	envelopes := srv.Envelopes(t)
	if len(envelopes) != len(ids) {
		t.Fatalf("want %d events, got %d", len(ids), len(envelopes))
	}
	for i, env := range envelopes {
		if !utf8.Valid(env.Payload) {
			t.Errorf("event %d is not valid UTF-8", i)
		}
	}
	got := envelopes[0].Event["extra"].(map[string]any)
	if got["nan"] != "NaN" || got["inf"] != "-Inf" || got["nil"] != nil || got["typednil"] != nil || got["bytes"] != "café �" {
		t.Errorf("unexpected scalars in extra: %v %v %v %v %q", got["nan"], got["inf"], got["nil"], got["typednil"], got["bytes"])
	}
	if got["chan"] != "<chan int>" || got["func"] != "<func()>" || got["complex"] != "(1+2i)" {
		t.Errorf("unexpected placeholders: %v %v %v", got["chan"], got["func"], got["complex"])
	}
	if _, ok := got["stringer"].(map[string]any); !ok {
		t.Errorf("a value whose String panics is sent by its fields, got %v", got["stringer"])
	}
	pointer := got["pointer"].(map[string]any)
	if pointer["Name"] != "a" || pointer["Next"] == nil {
		t.Errorf("exported struct fields should be sent, got %v", pointer)
	}
	if _, ok := pointer["note"]; ok {
		t.Error("unexported struct fields are not sent")
	}
	if keys := got["keys"].(map[string]any); keys["1"] != "int" || keys["2.5"] != "float" {
		t.Errorf("unexpected map keys %v", keys)
	}
	if v := sentExceptions(t, envelopes[1].Event)[0]; v["type"] != "cronitor.panickyError" || v["value"] != "<unprintable cronitor.panickyError>" {
		t.Errorf("an error whose Error panics still gets a value, got %v %v", v["type"], v["value"])
	}
	if n := len(sentExceptions(t, envelopes[2].Event)); n != 10 {
		t.Errorf("an error that is its own cause is cut at 10 values, got %d", n)
	}
}
