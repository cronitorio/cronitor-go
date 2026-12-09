// Package cronitorlogrus records logrus entries as Cronitor breadcrumbs and,
// optionally, events.
package cronitorlogrus

import (
	"time"

	"github.com/sirupsen/logrus"

	cronitor "github.com/cronitorio/cronitor-go/v2"
)

// Options configures NewHook.
type Options struct {
	// BreadcrumbLevel is the most verbose level recorded as a breadcrumb. It
	// defaults to logrus.InfoLevel.
	BreadcrumbLevel *logrus.Level
	// EventLevel is the most verbose level also sent as an event: an
	// exception event when the entry has an error field, else a message
	// event. Nil, the default, sends no events.
	EventLevel *logrus.Level
}

// Hook is a logrus.Hook. Entries logged WithContext use the scope on the
// context, such as a request's scope; others use cronitor.CurrentScope.
//
//	logrus.AddHook(cronitorlogrus.NewHook(cronitorlogrus.Options{}))
type Hook struct {
	breadcrumbs logrus.Level
	events      *logrus.Level
}

// NewHook returns a Hook configured by opts.
func NewHook(opts Options) *Hook {
	h := &Hook{breadcrumbs: logrus.InfoLevel, events: opts.EventLevel}
	if opts.BreadcrumbLevel != nil {
		h.breadcrumbs = *opts.BreadcrumbLevel
	}
	return h
}

// Levels returns the levels the hook records.
func (h *Hook) Levels() []logrus.Level {
	most := h.breadcrumbs
	if h.events != nil && *h.events > most {
		most = *h.events
	}
	var out []logrus.Level
	for _, level := range logrus.AllLevels {
		if level <= most {
			out = append(out, level)
		}
	}
	return out
}

// Fire records entry.
func (h *Hook) Fire(entry *logrus.Entry) error {
	data := make(map[string]any, len(entry.Data))
	var err error
	for key, value := range entry.Data {
		if e, ok := value.(error); ok {
			if key == logrus.ErrorKey || err == nil {
				err = e
			}
			value = e.Error()
		}
		data[key] = value
	}
	level := cronitorLevel(entry.Level)
	scope := cronitor.CurrentScope()
	if entry.Context != nil {
		if s := cronitor.ScopeFromContext(entry.Context); s != nil {
			scope = s
		}
	}
	if entry.Level <= h.breadcrumbs {
		defer scope.AddBreadcrumb(cronitor.Breadcrumb{
			Type: "default", Category: "log", Message: entry.Message,
			Level: level, Data: data, Timestamp: entry.Time,
		})
	}
	if h.events == nil || entry.Level > *h.events {
		return nil
	}
	opts := []cronitor.CaptureOption{cronitor.WithLevel(level), cronitor.WithExtra(data)}
	if entry.Context != nil {
		opts = append(opts, cronitor.WithContext(entry.Context))
	}
	if err != nil {
		cronitor.CaptureException(err, opts...)
	} else {
		cronitor.CaptureMessage(entry.Message, opts...)
	}
	if entry.Level <= logrus.FatalLevel {
		cronitor.Flush(2 * time.Second)
	}
	return nil
}

func cronitorLevel(level logrus.Level) cronitor.Level {
	switch level {
	case logrus.PanicLevel, logrus.FatalLevel:
		return cronitor.LevelFatal
	case logrus.ErrorLevel:
		return cronitor.LevelError
	case logrus.WarnLevel:
		return cronitor.LevelWarning
	case logrus.InfoLevel:
		return cronitor.LevelInfo
	}
	return cronitor.LevelDebug
}
