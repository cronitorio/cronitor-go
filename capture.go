package cronitor

import (
	"context"
	"fmt"
	"math"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Tags that bind an event to a monitor and to one run of it.
const (
	monitorTag = "cronitor.monitor"
	seriesTag  = "cronitor.series"
)

// Limits on the fields of an event.
const (
	maxValueLength           = 4000
	maxTags                  = 50
	maxTagKeyLength          = 64
	maxTagValueLength        = 400
	maxFingerprintParts      = 32
	maxFingerprintPartLength = 1024
	maxFieldLength           = 255
	maxTypeLength            = 128
	maxMechanismLength       = 64
	maxChainedErrors         = 10
	maxExtraDepth            = 10
)

// Level is the severity of a captured event.
type Level string

// Event levels. CaptureException defaults to LevelError and CaptureMessage to
// LevelInfo.
const (
	LevelFatal   Level = "fatal"
	LevelError   Level = "error"
	LevelWarning Level = "warning"
	LevelInfo    Level = "info"
	LevelDebug   Level = "debug"
)

var levelNames = map[string]string{
	"fatal": "fatal", "critical": "fatal", "error": "error", "warning": "warning",
	"warn": "warning", "info": "info", "debug": "debug",
}

// normalizeLevel returns the level name sent for level: fallback when it is
// unset and "error" when it is not a known level.
func normalizeLevel(level, fallback Level) string {
	if level == "" {
		level = fallback
	}
	if name, ok := levelNames[strings.ToLower(strings.TrimSpace(string(level)))]; ok {
		return name
	}
	return string(LevelError)
}

// captureConfig holds the options of one capture.
type captureConfig struct {
	monitor        string
	series         string
	env            string
	level          Level
	tags           map[string]string
	extra          map[string]any
	fingerprint    []string
	hasFingerprint bool
	user           *User
	ctx            context.Context
	scope          *Scope
	panicStack     []byte
	logRecord      bool
}

// CaptureOption customises CaptureException and CaptureMessage.
type CaptureOption func(*captureConfig)

// WithMonitor binds the event to the monitor with the given key.
func WithMonitor(key string) CaptureOption {
	return func(c *captureConfig) { c.monitor = key }
}

// WithSeries binds the event to one run of its monitor: the series sent with
// the run's pings.
func WithSeries(series string) CaptureOption {
	return func(c *captureConfig) { c.series = series }
}

// WithLevel sets the severity of the event.
func WithLevel(level Level) CaptureOption {
	return func(c *captureConfig) { c.level = level }
}

// WithTags adds tags to the event. At most 50 tags are sent, with keys cut to
// 64 characters and values to 400.
func WithTags(tags map[string]string) CaptureOption {
	return func(c *captureConfig) { c.tags = tags }
}

// WithExtra attaches arbitrary data to the event. Values are copied when the
// event is captured: strings are cut to 4000 characters and nesting to 10
// levels. A value whose key looks like a credential ("password", "token",
// "api_key"), at any depth, is sent as "[Filtered]".
func WithExtra(extra map[string]any) CaptureOption {
	return func(c *captureConfig) { c.extra = extra }
}

// WithFingerprint groups the event by the given parts in place of Cronitor's
// default grouping. At most 32 parts of 1024 characters are sent.
func WithFingerprint(parts ...string) CaptureOption {
	return func(c *captureConfig) { c.fingerprint, c.hasFingerprint = parts, true }
}

// WithUser sets the user of the event, in place of the user of its scope.
func WithUser(user User) CaptureOption {
	return func(c *captureConfig) { c.user = &user }
}

// WithContext merges the scope ctx carries (see ScopeFromContext) into the
// event. Inside Middleware or a framework integration, pass the request's
// context to capture from a goroutine other than the one serving it.
func WithContext(ctx context.Context) CaptureOption {
	return func(c *captureConfig) { c.ctx = ctx }
}

// WithStackTrace gives a panic event the stack in trace, a goroutine stack
// trace as runtime/debug.Stack formats it, for a panic a framework recovered
// and reports after its deferred function returned. A panic captured while
// it is still unwinding keeps the stack it is captured with. The source
// lines around each frame are read from the files the trace names, when
// they are Go source files (".go") on this machine.
func WithStackTrace(trace []byte) CaptureOption {
	return func(c *captureConfig) { c.panicStack = trace }
}

// WithLogRecord marks the event as made from a record of the application's
// log output, for logging integrations: without SendDefaultPII, e-mail and
// IP addresses in the text of a message event are sent as "[Filtered]", as
// they are in log breadcrumbs. The slog handler and the logrus and zap
// integrations set it.
func WithLogRecord() CaptureOption {
	return func(c *captureConfig) { c.logRecord = true }
}

// logCategory is the category of the breadcrumbs of log lines.
const logCategory = "log"

// withScope merges s into the event, as WithContext merges the scope of a
// context.
func withScope(s *Scope) CaptureOption {
	return func(c *captureConfig) { c.scope = s }
}

func newCaptureConfig(opts []CaptureOption) captureConfig {
	var cfg captureConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// CaptureException sends err as an error event with the stack of the calling
// goroutine. It returns the event id, or "" when nothing was queued: err is
// nil, IngestKey is not set or the queue is full. The event is sent in the
// background; see Flush.
func CaptureException(err error, opts ...CaptureOption) (id string) {
	defer recoverCapture(&id)
	return captureException(err, currentStack().frames(), mechanism{Type: "generic", Handled: true}, newCaptureConfig(opts))
}

// CaptureMessage sends message as an event. It returns the event id, or ""
// when nothing was queued.
func CaptureMessage(message string, opts ...CaptureOption) (id string) {
	defer recoverCapture(&id)
	return captureMessage(message, newCaptureConfig(opts))
}

// CaptureException sends err as an error event bound to this monitor and its
// environment. See the package-level CaptureException.
func (m *Monitor) CaptureException(err error, opts ...CaptureOption) (id string) {
	defer recoverCapture(&id)
	cfg := newCaptureConfig(opts)
	cfg.monitor, cfg.env = m.Key, m.env
	return captureException(err, currentStack().frames(), mechanism{Type: "generic", Handled: true}, cfg)
}

// CaptureMessage sends message as an event bound to this monitor and its
// environment. See the package-level CaptureMessage.
func (m *Monitor) CaptureMessage(message string, opts ...CaptureOption) (id string) {
	defer recoverCapture(&id)
	cfg := newCaptureConfig(opts)
	cfg.monitor, cfg.env = m.Key, m.env
	return captureMessage(message, cfg)
}

// recoverCapture keeps a panic in the capture path away from the application.
func recoverCapture(id *string) {
	if r := recover(); r != nil {
		*id = ""
		logger().Printf("could not capture an event: panic of type %T", r)
	}
}

func captureException(err error, frames []frame, mech mechanism, cfg captureConfig) string {
	id, _ := captureExceptionTracked(err, frames, mech, cfg)
	return id
}

// captureExceptionTracked is captureException that also returns a channel
// closed once the event was sent or dropped, or nil when nothing was queued.
func captureExceptionTracked(err error, frames []frame, mech mechanism, cfg captureConfig) (string, <-chan struct{}) {
	if err == nil {
		return "", nil
	}
	ev := newEvent(cfg, LevelError)
	ev.Exception = &exceptionList{Values: exceptionValues(err, mech, frames)}
	id, done := submitEvent(ev, EventHint{Err: err})
	if id != "" {
		markCaptured(err)
	}
	return id, done
}

func captureMessage(message string, cfg captureConfig) string {
	ev := newEvent(cfg, LevelInfo)
	text := scrubbed(message, maxValueLength)
	if cfg.logRecord && !SendDefaultPII {
		text = maskPersonalText(text)
	}
	ev.Message = &eventMessage{Formatted: text}
	id, _ := submitEvent(ev, EventHint{})
	return id
}

// submitEvent runs BeforeSend on ev and queues what it returns.
func submitEvent(ev *event, hint EventHint) (string, <-chan struct{}) {
	if ev.EventID == "" || writingSDKLog() {
		return "", nil
	}
	if ev = applyBeforeSend(ev, hint); ev == nil {
		return "", nil
	}
	done, ok := ingest.submitTracked(ev)
	if !ok {
		return "", nil
	}
	return ev.EventID, done
}

// newEvent builds the fields common to error and message events. An event
// with no monitor, or with the monitor of the job running on this goroutine,
// takes that job's series and environment unless the options set them.
func newEvent(cfg captureConfig, defaultLevel Level) *event {
	monitor, series := cfg.monitor, cfg.series
	if monitor == "" {
		monitor = cfg.tags[monitorTag]
	}
	if series == "" {
		series = cfg.tags[seriesTag]
	}
	env := cfg.env
	if run := currentRun(); run != nil && (monitor == "" || monitor == run.monitor) {
		monitor = run.monitor
		if series == "" {
			series = run.series
		}
		if env == "" {
			env = run.env
		}
	}
	if env == "" {
		env = Environment
	}

	scopes := []*Scope{globalScope}
	current := currentBinding()
	if current != nil {
		scopes = append(scopes, current.scope)
	}
	if cfg.ctx != nil {
		scopes = append(scopes, ScopeFromContext(cfg.ctx))
	}
	scopes = append(scopes, cfg.scope)
	snap := snapshot(scopes, current)

	tags := make(map[string]string, len(cfg.tags)+len(snap.tags)+2)
	if monitor != "" {
		tags[monitorTag] = truncate(monitor, maxTagValueLength)
	}
	if series != "" {
		tags[seriesTag] = truncate(series, maxTagValueLength)
	}
	addTags := func(from map[string]string) {
		for _, key := range sortedKeys(from) {
			short := truncate(key, maxTagKeyLength)
			if _, taken := tags[short]; taken || short == "" || len(tags) >= maxTags {
				continue
			}
			tags[short] = truncate(from[key], maxTagValueLength)
		}
	}
	addTags(cfg.tags)
	addTags(snap.tags)

	user := snap.user
	if cfg.user != nil {
		user = *cfg.user
	}

	host, _ := os.Hostname()
	ev := &event{
		EventID:     newEventID(),
		Timestamp:   formatTimestamp(time.Now()),
		Platform:    "go",
		Level:       normalizeLevel(cfg.level, defaultLevel),
		ServerName:  truncate(host, maxFieldLength),
		Tags:        tags,
		Extra:       safeExtra(cfg.extra),
		SDK:         currentSDK(),
		Release:     truncate(Release, maxFieldLength),
		Environment: truncate(env, maxFieldLength),
		Transaction: truncate(snap.transaction, maxFieldLength),
		Contexts:    eventContexts(snap.contexts),
		Request:     newRequestPayload(snap.request),
		User:        newUserPayload(user, snap.request),
	}
	if len(snap.breadcrumbs) > 0 {
		ev.Breadcrumbs = &breadcrumbList{Values: snap.breadcrumbs}
	}
	if cfg.hasFingerprint {
		parts := cfg.fingerprint
		if len(parts) > maxFingerprintParts {
			parts = parts[:maxFingerprintParts]
		}
		for _, part := range parts {
			ev.Fingerprint = append(ev.Fingerprint, truncate(part, maxFingerprintPartLength))
		}
	}
	return ev
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// exceptionValues lists err and the errors it wraps, oldest cause first and
// err last. An error that recorded its own stack (see errorStack) is sent
// with it. err gets frames, the stack of the capture call site, when it has
// none of its own.
func exceptionValues(err error, mech mechanism, frames []frame) []exceptionValue {
	chain := errorChain(err)
	mech.Type = truncate(mech.Type, maxMechanismLength)
	values := make([]exceptionValue, 0, len(chain))
	for i := len(chain) - 1; i >= 0; i-- {
		typ, module := typeName(chain[i]), typePackage(chain[i])
		if _, ok := chain[i].(panicError); ok {
			typ, module = "panic", ""
		}
		value := exceptionValue{
			Type:      truncate(typ, maxTypeLength),
			Value:     scrubbed(errorText(chain[i]), maxValueLength),
			Module:    module,
			Mechanism: mech,
		}
		if own := errorStack(chain[i]).frames(); len(own) > 0 {
			value.Stacktrace = &stacktrace{Frames: own}
		}
		values = append(values, value)
	}
	if last := &values[len(values)-1]; len(frames) > 0 && last.Stacktrace == nil {
		last.Stacktrace = &stacktrace{Frames: frames}
	}
	return values
}

// panicError carries a panic value that is not an error. It is sent with
// the exception type "panic".
type panicError struct{ value any }

func (p panicError) Error() string { return fmt.Sprint(p.value) }

// panicAsError is the error a recovered panic value is captured as.
func panicAsError(value any) error {
	if err, ok := value.(error); ok {
		return err
	}
	return panicError{value}
}

// errorChain walks err and what it wraps, newest first, and returns at most
// maxChainedErrors errors. After each error come the members of a joined
// error (Unwrap() []error) or its cause (Unwrap() error).
func errorChain(err error) []error {
	var chain []error
	seen := map[valueID]bool{}
	pending := []error{err}
	for len(pending) > 0 && len(chain) < maxChainedErrors {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if current == nil {
			continue
		}
		if id, ok := pointerID(current); ok {
			if seen[id] {
				continue
			}
			seen[id] = true
		}
		chain = append(chain, current)
		wrapped := unwrap(current)
		for i := len(wrapped) - 1; i >= 0; i-- {
			pending = append(pending, wrapped[i])
		}
	}
	return chain
}

// unwrap returns the errors err wraps directly. An Unwrap method that panics
// gives none.
func unwrap(err error) (wrapped []error) {
	defer func() {
		if recover() != nil {
			wrapped = nil
		}
	}()
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		return e.Unwrap()
	case interface{ Unwrap() error }:
		if cause := e.Unwrap(); cause != nil {
			return []error{cause}
		}
	}
	return nil
}

// valueID identifies a value without comparing it to another value, which
// can panic for types that are not comparable.
type valueID struct {
	typ reflect.Type
	ptr uintptr
}

// pointerID identifies a non-nil pointer by its type and address.
func pointerID(v any) (valueID, bool) {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Kind() != reflect.Pointer || rv.IsNil() {
		return valueID{}, false
	}
	return valueID{typ: rv.Type(), ptr: rv.Pointer()}, true
}

func typeName(v any) string {
	if t := reflect.TypeOf(v); t != nil {
		return t.String()
	}
	return "nil"
}

// typePackage is the import path of the package that defines v's type.
func typePackage(v any) string {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return ""
	}
	return t.PkgPath()
}

// errorText is err.Error(), or a placeholder when Error panics.
func errorText(err error) string {
	if text, ok := callText(err.Error); ok {
		return text
	}
	return "<unprintable " + typeName(err) + ">"
}

// callText calls a String or Error method and reports whether it returned.
func callText(method func() string) (text string, ok bool) {
	defer func() {
		if recover() != nil {
			text, ok = "", false
		}
	}()
	return method(), true
}

// safeExtra copies extra into plain JSON values: maps, slices, strings,
// numbers, booleans and nil. The copy cannot fail to encode, whatever extra
// holds, and holds at most about maxEventBytes of data. A value whose key,
// at any depth, is the name of a credential is replaced with "[Filtered]".
func safeExtra(extra map[string]any) map[string]any {
	out := make(map[string]any, len(extra))
	c := &extraCopier{budget: maxEventBytes}
	for key, value := range extra {
		if c.budget <= 0 {
			break
		}
		if isSensitiveKey(key) {
			out[c.text(key)] = c.text(filtered)
			continue
		}
		out[c.text(key)] = c.topLevel(value)
	}
	return out
}

// isSensitiveKey is isSensitiveName for the keys of extra data, contexts
// and breadcrumb data, and the names of struct fields in them. A key can be
// any text, so only its first maxFieldLength bytes are looked at.
func isSensitiveKey(key string) bool {
	if len(key) > maxFieldLength {
		key = key[:maxFieldLength]
	}
	return isSensitiveName(key)
}

type extraCopier struct {
	// budget is the number of bytes the copy may still hold.
	budget int
}

func (c *extraCopier) text(s string) string {
	s = truncate(s, maxValueLength)
	c.budget -= len(s) + 8
	return s
}

// value is text for a string that is a value, not a key: credentials in it
// are scrubbed as they are in the text of an error.
func (c *extraCopier) value(s string) string {
	return c.text(scrubbed(s, maxValueLength))
}

func (c *extraCopier) topLevel(value any) (out any) {
	defer func() {
		if recover() != nil {
			out = "<unprintable " + typeName(value) + ">"
		}
	}()
	return c.copy(reflect.ValueOf(value), 0)
}

func (c *extraCopier) copy(v reflect.Value, depth int) any {
	if !v.IsValid() {
		return nil
	}
	if v.Kind() != reflect.Interface && v.CanInterface() {
		switch x := v.Interface().(type) {
		case error:
			if text, ok := callText(x.Error); ok {
				return c.value(text)
			}
		case fmt.Stringer:
			if text, ok := callText(x.String); ok {
				return c.value(text)
			}
		}
	}

	c.budget -= 8
	switch v.Kind() {
	case reflect.Bool:
		return v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint()
	case reflect.Float32, reflect.Float64:
		if f := v.Float(); !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
		return strconv.FormatFloat(v.Float(), 'g', -1, 64)
	case reflect.Complex64, reflect.Complex128:
		return fmt.Sprint(v.Complex())
	case reflect.String:
		return c.value(v.String())
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		if depth >= maxExtraDepth {
			return placeholder(v)
		}
		return c.copy(v.Elem(), depth+1)
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		if depth >= maxExtraDepth {
			return placeholder(v)
		}
		out := map[string]any{}
		for iter := v.MapRange(); c.budget > 0 && iter.Next(); {
			key := keyText(iter.Key())
			if isSensitiveKey(key) {
				out[c.text(key)] = c.text(filtered)
				continue
			}
			out[c.text(key)] = c.copy(iter.Value(), depth+1)
		}
		return out
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return c.value(strings.ToValidUTF8(string(v.Bytes()), "�"))
		}
		if depth >= maxExtraDepth {
			return placeholder(v)
		}
		out := []any{}
		for i := 0; i < v.Len() && c.budget > 0; i++ {
			out = append(out, c.copy(v.Index(i), depth+1))
		}
		return out
	case reflect.Struct:
		if depth >= maxExtraDepth {
			return placeholder(v)
		}
		out := map[string]any{}
		for i := 0; i < v.NumField() && c.budget > 0; i++ {
			field := v.Type().Field(i)
			switch {
			case !field.IsExported():
			case isSensitiveKey(field.Name):
				out[field.Name] = c.text(filtered)
			default:
				out[field.Name] = c.copy(v.Field(i), depth+1)
			}
		}
		return out
	default:
		return placeholder(v)
	}
}

// placeholder stands for a value that is not copied: a channel, a function,
// or anything nested deeper than maxExtraDepth.
func placeholder(v reflect.Value) string {
	return "<" + v.Type().String() + ">"
}

// keyText renders a map key as an object key.
func keyText(key reflect.Value) string {
	for key.Kind() == reflect.Interface && !key.IsNil() {
		key = key.Elem()
	}
	switch key.Kind() {
	case reflect.String:
		return key.String()
	case reflect.Bool:
		return strconv.FormatBool(key.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(key.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(key.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(key.Float(), 'g', -1, 64)
	}
	return placeholder(key)
}
