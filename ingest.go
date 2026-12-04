package cronitor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	sdkName = "cronitor-go"

	// The server drops event items over 1 MB; larger events are trimmed to
	// maxEventBytes.
	maxEventBytes = 900 * 1024
	trimmedFrames = 20

	eventContentType = "application/json"
)

type sdkInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func currentSDK() sdkInfo { return sdkInfo{Name: sdkName, Version: Version} }

// event is the JSON payload of an error or message event.
type event struct {
	EventID     string            `json:"event_id"`
	Timestamp   string            `json:"timestamp"`
	Platform    string            `json:"platform"`
	Level       string            `json:"level"`
	ServerName  string            `json:"server_name"`
	Tags        map[string]string `json:"tags"`
	Extra       map[string]any    `json:"extra"`
	SDK         sdkInfo           `json:"sdk"`
	Fingerprint []string          `json:"fingerprint,omitempty"`
	Release     string            `json:"release,omitempty"`
	Environment string            `json:"environment,omitempty"`
	Exception   *exceptionList    `json:"exception,omitempty"`
	Message     *eventMessage     `json:"message,omitempty"`
}

type eventMessage struct {
	Formatted string `json:"formatted"`
}

type exceptionList struct {
	Values []exceptionValue `json:"values"`
}

type exceptionValue struct {
	Type       string      `json:"type"`
	Value      string      `json:"value"`
	Module     string      `json:"module,omitempty"`
	Mechanism  mechanism   `json:"mechanism"`
	Stacktrace *stacktrace `json:"stacktrace,omitempty"`
}

type mechanism struct {
	Type    string `json:"type"`
	Handled bool   `json:"handled"`
}

type stacktrace struct {
	Frames []frame `json:"frames"`
}

type frame struct {
	Filename    string   `json:"filename"`
	AbsPath     string   `json:"abs_path"`
	Function    string   `json:"function"`
	Module      string   `json:"module,omitempty"`
	Lineno      int      `json:"lineno"`
	ContextLine string   `json:"context_line,omitempty"`
	PreContext  []string `json:"pre_context,omitempty"`
	PostContext []string `json:"post_context,omitempty"`
	InApp       bool     `json:"in_app"`
}

// ingestCredentials is what one envelope needs: the ingest key, the URL it is
// posted to and the DSN written in its header.
type ingestCredentials struct {
	key string
	url string
	dsn string
}

// ingestCredentialsFor builds the credentials from an ingest key and an ingest
// URL. ok is false when the key is not a bare token or the URL is not an
// http(s) URL with a host.
func ingestCredentialsFor(key, ingestURL string) (creds ingestCredentials, ok bool) {
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, "/@") || strings.IndexFunc(key, isSpaceOrControl) >= 0 {
		return creds, false
	}
	raw := strings.TrimSpace(ingestURL)
	if raw == "" {
		raw = DefaultIngestURL
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return creds, false
	}
	host := parsed.Hostname()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := parsed.Port(); port != "" {
		host += ":" + port
	}
	prefix := strings.Trim(parsed.Path, "/")
	if prefix != "" {
		prefix = "/" + prefix
	}
	return ingestCredentials{
		key: key,
		url: fmt.Sprintf("%s://%s%s/e", parsed.Scheme, host, prefix),
		dsn: fmt.Sprintf("%s://%s@%s%s/1", parsed.Scheme, key, host, prefix),
	}, true
}

func isSpaceOrControl(r rune) bool { return r <= ' ' || r == 0x7f }

// formatTimestamp renders t as RFC 3339 in UTC with microseconds.
func formatTimestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

// jsonBytes encodes v as compact JSON without HTML escaping.
func jsonBytes(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// eventEnvelope wraps an encoded event in an envelope: a header line, an item
// header line carrying the payload's byte length, then the payload.
func eventEnvelope(payload []byte, eventID string, sentAt time.Time, dsn string) []byte {
	header, _ := jsonBytes(struct {
		EventID string  `json:"event_id"`
		SentAt  string  `json:"sent_at"`
		SDK     sdkInfo `json:"sdk"`
		DSN     string  `json:"dsn,omitempty"`
	}{eventID, formatTimestamp(sentAt), currentSDK(), dsn})
	item, _ := jsonBytes(struct {
		Type        string `json:"type"`
		ContentType string `json:"content_type"`
		Length      int    `json:"length"`
	}{"event", eventContentType, len(payload)})

	var buf bytes.Buffer
	buf.Grow(len(header) + len(item) + len(payload) + 3)
	buf.Write(header)
	buf.WriteByte('\n')
	buf.Write(item)
	buf.WriteByte('\n')
	buf.Write(payload)
	buf.WriteByte('\n')
	return buf.Bytes()
}

// eventTrims are applied in order to an event over maxEventBytes until it
// fits. Each returns false when it had nothing to remove.
var eventTrims = []struct {
	note string
	trim func(*event) bool
}{
	{"source context dropped", dropSourceContext},
	{"extra dropped", dropExtra},
	{fmt.Sprintf("frames cut to the last %d per exception", trimmedFrames), keepLastFrames},
}

// eventBytes encodes ev, trimmed to at most maxEventBytes. An oversized event
// loses every frame's surrounding source lines, then extra, then all but the
// last 20 frames of each exception; extra["_trimmed"] says what was dropped.
// ev itself is not changed.
func eventBytes(ev *event) ([]byte, error) {
	payload, err := jsonBytes(ev)
	if err != nil || len(payload) <= maxEventBytes {
		return payload, err
	}
	trimmed := *ev
	var dropped []string
	for _, step := range eventTrims {
		if !step.trim(&trimmed) {
			continue
		}
		dropped = append(dropped, step.note)
		extra := make(map[string]any, len(trimmed.Extra)+1)
		for k, v := range trimmed.Extra {
			extra[k] = v
		}
		extra["_trimmed"] = fmt.Sprintf("%s: event over %d KB", strings.Join(dropped, "; "), maxEventBytes/1024)
		trimmed.Extra = extra
		if payload, err = jsonBytes(&trimmed); err != nil || len(payload) <= maxEventBytes {
			break
		}
	}
	return payload, err
}

// ownFrames gives ev its own copy of the exception values and their frames,
// so a trim does not write to the caller's event.
func ownFrames(ev *event) []*stacktrace {
	if ev.Exception == nil {
		return nil
	}
	values := make([]exceptionValue, len(ev.Exception.Values))
	copy(values, ev.Exception.Values)
	var stacks []*stacktrace
	for i := range values {
		if values[i].Stacktrace == nil || len(values[i].Stacktrace.Frames) == 0 {
			continue
		}
		frames := make([]frame, len(values[i].Stacktrace.Frames))
		copy(frames, values[i].Stacktrace.Frames)
		values[i].Stacktrace = &stacktrace{Frames: frames}
		stacks = append(stacks, values[i].Stacktrace)
	}
	ev.Exception = &exceptionList{Values: values}
	return stacks
}

func dropSourceContext(ev *event) bool {
	dropped := false
	for _, st := range ownFrames(ev) {
		for i := range st.Frames {
			if st.Frames[i].PreContext != nil || st.Frames[i].PostContext != nil {
				st.Frames[i].PreContext, st.Frames[i].PostContext = nil, nil
				dropped = true
			}
		}
	}
	return dropped
}

func dropExtra(ev *event) bool {
	for key := range ev.Extra {
		if key != "_trimmed" {
			ev.Extra = map[string]any{}
			return true
		}
	}
	return false
}

func keepLastFrames(ev *event) bool {
	cut := false
	for _, st := range ownFrames(ev) {
		if len(st.Frames) > trimmedFrames {
			st.Frames = st.Frames[len(st.Frames)-trimmedFrames:]
			cut = true
		}
	}
	return cut
}
