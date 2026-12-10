package cronitor

import (
	"context"
	"log/slog"
	"reflect"
	"strings"
)

// SlogOptions configures NewSlogHandler.
type SlogOptions struct {
	// BreadcrumbLevel is the lowest level recorded as a breadcrumb. It
	// defaults to slog.LevelInfo.
	BreadcrumbLevel slog.Leveler
	// EventLevel is the lowest level also sent as an event: an exception
	// event when the record has an error attribute, else a message event.
	// Nil, the default, sends no events.
	EventLevel slog.Leveler
}

// NewSlogHandler returns a slog.Handler that records log lines as
// breadcrumbs of the current scope, and passes every record on to next
// (which may be nil). Records logged with a context use the scope on it,
// such as a request's scope. Sending records as events is opt-in; see
// SlogOptions.EventLevel.
//
//	logger := slog.New(cronitor.NewSlogHandler(slog.NewJSONHandler(os.Stderr, nil), nil))
func NewSlogHandler(next slog.Handler, opts *SlogOptions) slog.Handler {
	h := &slogHandler{next: next, breadcrumbs: slog.LevelInfo}
	if opts != nil {
		if opts.BreadcrumbLevel != nil {
			h.breadcrumbs = opts.BreadcrumbLevel
		}
		h.events = opts.EventLevel
	}
	return h
}

type slogHandler struct {
	next        slog.Handler
	breadcrumbs slog.Leveler
	events      slog.Leveler
	attrs       []slog.Attr
	group       string
}

func (h *slogHandler) records(level slog.Level) bool {
	return level >= h.breadcrumbs.Level() || (h.events != nil && level >= h.events.Level())
}

func (h *slogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.records(level) || (h.next != nil && h.next.Enabled(ctx, level))
}

func (h *slogHandler) Handle(ctx context.Context, record slog.Record) error {
	if h.records(record.Level) {
		h.record(ctx, record)
	}
	if h.next != nil && h.next.Enabled(ctx, record.Level) {
		return h.next.Handle(ctx, record)
	}
	return nil
}

func (h *slogHandler) record(ctx context.Context, record slog.Record) {
	defer func() { _ = recover() }()
	data := map[string]any{}
	var err error
	collect := func(prefix string, attr slog.Attr) {
		flattenAttr(data, prefix, attr, &err)
	}
	for _, attr := range h.attrs {
		collect("", attr)
	}
	record.Attrs(func(attr slog.Attr) bool {
		collect(h.group, attr)
		return true
	})
	level := slogLevel(record.Level)
	scope := ScopeFromContext(ctx)
	if scope == nil {
		scope = CurrentScope()
	}
	if record.Level >= h.breadcrumbs.Level() {
		defer scope.AddBreadcrumb(Breadcrumb{
			Type: "default", Category: logCategory, Message: record.Message,
			Level: level, Data: data, Timestamp: record.Time,
		})
	}
	if h.events == nil || record.Level < h.events.Level() {
		return
	}
	opts := []CaptureOption{WithLevel(level), WithExtra(data), WithContext(ctx), WithLogRecord()}
	if err != nil {
		CaptureException(err, opts...)
		return
	}
	CaptureMessage(record.Message, opts...)
}

// flattenAttr adds attr to data as "group.key", and keeps the first error
// value in err.
func flattenAttr(data map[string]any, prefix string, attr slog.Attr, err *error) {
	attr.Value = attr.Value.Resolve()
	key := attr.Key
	if prefix != "" {
		key = prefix + "." + key
	}
	if attr.Value.Kind() == slog.KindGroup {
		if attr.Key == "" {
			key = prefix
		}
		for _, inner := range attr.Value.Group() {
			flattenAttr(data, key, inner, err)
		}
		return
	}
	if attr.Key == "" {
		return
	}
	value := attr.Value.Any()
	if e, ok := value.(error); ok {
		if rv := reflect.ValueOf(e); rv.Kind() == reflect.Pointer && rv.IsNil() {
			// A nil pointer in the interface: log/slog prints it as
			// "<nil>", and it is no error to report.
			value = "<nil>"
		} else {
			if *err == nil {
				*err = e
			}
			value = errorText(e)
		}
	}
	data[key] = value
}

func (h *slogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	clone := *h
	clone.attrs = append(append([]slog.Attr{}, h.attrs...), prefixAttrs(h.group, attrs)...)
	if h.next != nil {
		clone.next = h.next.WithAttrs(attrs)
	}
	return &clone
}

func (h *slogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := *h
	clone.group = strings.TrimPrefix(h.group+"."+name, ".")
	if h.next != nil {
		clone.next = h.next.WithGroup(name)
	}
	return &clone
}

// prefixAttrs puts attrs under group, so attributes added after WithGroup
// keep the group they were added in.
func prefixAttrs(group string, attrs []slog.Attr) []slog.Attr {
	if group == "" {
		return attrs
	}
	out := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		out = append(out, slog.Attr{Key: group, Value: slog.GroupValue(attr)})
	}
	return out
}

func slogLevel(level slog.Level) Level {
	switch {
	case level >= slog.LevelError:
		return LevelError
	case level >= slog.LevelWarn:
		return LevelWarning
	case level >= slog.LevelInfo:
		return LevelInfo
	}
	return LevelDebug
}
