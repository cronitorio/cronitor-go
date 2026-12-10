package cronitor

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sdkName = "cronitor-go"

	maxQueueSize    = 1000
	envelopeRetries = 1
	maxRetryAfter   = 60 * time.Second

	// The server stores 256 KiB of an event and removes parts of a larger
	// one in an order of its own (it keeps the source context and cuts
	// frames); larger events are trimmed here to maxEventBytes.
	maxEventBytes = 200 * 1024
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
	EventID     string                    `json:"event_id"`
	Timestamp   string                    `json:"timestamp"`
	Platform    string                    `json:"platform"`
	Level       string                    `json:"level"`
	ServerName  string                    `json:"server_name"`
	Tags        map[string]string         `json:"tags"`
	Extra       map[string]any            `json:"extra"`
	SDK         sdkInfo                   `json:"sdk"`
	Fingerprint []string                  `json:"fingerprint,omitempty"`
	Release     string                    `json:"release,omitempty"`
	Environment string                    `json:"environment,omitempty"`
	Exception   *exceptionList            `json:"exception,omitempty"`
	Message     *eventMessage             `json:"message,omitempty"`
	Transaction string                    `json:"transaction,omitempty"`
	User        *userPayload              `json:"user,omitempty"`
	Request     *requestPayload           `json:"request,omitempty"`
	Contexts    map[string]map[string]any `json:"contexts,omitempty"`
	Breadcrumbs *breadcrumbList           `json:"breadcrumbs,omitempty"`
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
// posted to, the DSN written in its header and the ingest URL both are built
// from, as ingestBaseURL gives it.
type ingestCredentials struct {
	key  string
	url  string
	dsn  string
	base string
}

// ingestCredentialsFor builds the credentials from an ingest key and an ingest
// URL. ok is false when the key is not a bare token or the URL is not an
// http(s) URL with a host.
func ingestCredentialsFor(key, ingestURL string) (creds ingestCredentials, ok bool) {
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, "/@") || strings.IndexFunc(key, isSpaceOrControl) >= 0 {
		return creds, false
	}
	base := ingestBaseURL(ingestURL)
	parsed, err := url.Parse(base)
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
		key:  key,
		url:  fmt.Sprintf("%s://%s%s/e", parsed.Scheme, host, prefix),
		dsn:  fmt.Sprintf("%s://%s@%s%s/1", parsed.Scheme, key, host, prefix),
		base: base,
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
	{"breadcrumbs dropped", dropBreadcrumbs},
	{"source context dropped", dropSourceContext},
	{"extra dropped", dropExtra},
	{"request headers and cookies dropped", dropRequestHeaders},
	{fmt.Sprintf("frames cut to the last %d per exception", trimmedFrames), keepLastFrames},
	{"source lines dropped", dropSourceLines},
}

// eventBytes encodes ev, trimmed to at most maxEventBytes. An oversized event
// loses its breadcrumbs, then every frame's surrounding source lines, then
// extra and custom contexts, then request headers and cookies, then all but the
// last 20 frames of each exception, then the source line of each frame;
// extra["_trimmed"] says what was dropped.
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

func dropBreadcrumbs(ev *event) bool {
	if ev.Breadcrumbs == nil {
		return false
	}
	ev.Breadcrumbs = nil
	return true
}

func dropRequestHeaders(ev *event) bool {
	if ev.Request == nil || (len(ev.Request.Headers) == 0 && ev.Request.Cookies == "") {
		return false
	}
	req := *ev.Request
	req.Headers, req.Cookies = nil, ""
	ev.Request = &req
	return true
}

func dropExtra(ev *event) bool {
	dropped := false
	for name := range ev.Contexts {
		if name != "os" && name != "runtime" && name != "device" {
			dropped = true
		}
	}
	if dropped {
		ev.Contexts = eventContexts(nil)
	}
	for key := range ev.Extra {
		if key != "_trimmed" {
			ev.Extra = map[string]any{}
			return true
		}
	}
	return dropped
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

func dropSourceLines(ev *event) bool {
	dropped := false
	for _, st := range ownFrames(ev) {
		for i := range st.Frames {
			if st.Frames[i].ContextLine != "" {
				st.Frames[i].ContextLine = ""
				dropped = true
			}
		}
	}
	return dropped
}

// newEventID returns a random UUID (version 4) as 32 hex characters.
func newEventID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return ""
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return hex.EncodeToString(id[:])
}

// queuedEvent is one encoded event with everything the worker needs to send
// it. The settings are read when the event is queued, so the worker never
// reads a package setting.
type queuedEvent struct {
	creds   ingestCredentials
	eventID string
	payload []byte
	timeout time.Duration
	logger  sdkLogger
	// done is closed once the event was sent or dropped by the worker.
	done chan struct{}
}

// ingestTransport sends events from one background goroutine, which runs only
// while events are queued. The queue is bounded: when it is full, new events
// are dropped and counted.
type ingestTransport struct {
	queue chan queuedEvent
	now   func() time.Time

	mu      sync.Mutex
	running bool
	pending int
	idle    []chan struct{}
	dropped int

	rateLimitedUntil    time.Time
	reportedRateLimit   bool
	reportedMissingKey  bool
	reportedInvalidKey  bool
	reportedRejectedKey bool
	reportedSendFailure bool
}

func newIngestTransport(size int) *ingestTransport {
	return &ingestTransport{queue: make(chan queuedEvent, size), now: time.Now}
}

// ingest is the transport used by the capture functions.
var ingest = newIngestTransport(maxQueueSize)

// ingestConfigured reports whether an ingest key is set, valid or not.
func ingestConfigured() bool { return IngestKey != "" }

// Flush waits up to timeout for the queued error events to be sent. It
// reports whether the queue was emptied in time. Call it before the process
// exits, or at the end of a serverless handler, when events may still be
// queued.
func Flush(timeout time.Duration) bool {
	return ingest.flush(timeout)
}

// once reports whether flag was unset, and sets it.
func (t *ingestTransport) once(flag *bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if *flag {
		return false
	}
	*flag = true
	return true
}

// submit encodes ev and queues it. It reports whether the event was queued.
func (t *ingestTransport) submit(ev *event) bool {
	_, ok := t.submitTracked(ev)
	return ok
}

// submitTracked is submit that also returns a channel closed once the worker
// has sent or dropped the event.
func (t *ingestTransport) submitTracked(ev *event) (<-chan struct{}, bool) {
	logger := logger()
	if !ingestConfigured() {
		if t.once(&t.reportedMissingKey) {
			logger.Print("No ingest key detected. Set cronitor.IngestKey to capture exceptions and messages.")
		}
		return nil, false
	}
	creds, ok := ingestCredentialsFor(IngestKey, IngestURL)
	if !ok {
		if t.once(&t.reportedInvalidKey) {
			logger.Print("Invalid cronitor.IngestKey or cronitor.IngestURL.")
		}
		return nil, false
	}
	payload, err := eventBytes(ev)
	if err != nil {
		logger.Printf("could not encode an error event: %v", err)
		return nil, false
	}
	item := queuedEvent{creds: creds, eventID: ev.EventID, payload: payload, timeout: ingestTimeout(), logger: logger, done: make(chan struct{})}

	t.mu.Lock()
	select {
	case t.queue <- item:
		t.pending++
		if !t.running {
			t.running = true
			go t.run()
		}
		t.mu.Unlock()
		return item.done, true
	default:
		t.dropped++
		dropped := t.dropped
		t.mu.Unlock()
		if dropped == 1 || dropped%1000 == 0 {
			logger.Printf("error event queue is full, %d event(s) dropped so far.", dropped)
		}
		return nil, false
	}
}

// flush waits up to timeout for every queued event to be sent or dropped.
func (t *ingestTransport) flush(timeout time.Duration) bool {
	t.mu.Lock()
	if t.pending == 0 {
		t.mu.Unlock()
		return true
	}
	done := make(chan struct{})
	t.idle = append(t.idle, done)
	t.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (t *ingestTransport) droppedCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dropped
}

// run sends queued events and returns when the queue is empty.
func (t *ingestTransport) run() {
	for {
		select {
		case item := <-t.queue:
			t.deliver(item)
			close(item.done)
			t.mu.Lock()
			t.pending--
			if t.pending == 0 {
				for _, done := range t.idle {
					close(done)
				}
				t.idle = nil
			}
			t.mu.Unlock()
		default:
			t.mu.Lock()
			if len(t.queue) == 0 {
				t.running = false
				t.mu.Unlock()
				return
			}
			t.mu.Unlock()
		}
	}
}

// deliver sends one event, or drops it while a rate limit is in force. A
// dropped event is not waited out, so the events queued behind it are not
// delayed.
func (t *ingestTransport) deliver(item queuedEvent) {
	defer func() {
		if r := recover(); r != nil {
			item.logger.Print("could not send an error event: the transport panicked.")
		}
	}()

	now := t.now()
	t.mu.Lock()
	left := t.rateLimitedUntil.Sub(now)
	report := false
	if left > 0 {
		t.dropped++
		report = !t.reportedRateLimit
		t.reportedRateLimit = true
	}
	t.mu.Unlock()
	if left > 0 {
		if report {
			item.logger.Printf("rate limited for %.0f more seconds; dropping error events until then.", left.Seconds())
		}
		return
	}

	status, header, err := postEnvelope(item, now)
	switch {
	case err != nil:
		t.reportSendFailure(item, fmt.Sprintf("could not send an error event to %s: %s.", hostOf(err), describeSendError(err)))
	case status == http.StatusTooManyRequests:
		delay := retryAfter(header)
		t.mu.Lock()
		t.rateLimitedUntil = now.Add(delay)
		t.reportedRateLimit = false
		t.mu.Unlock()
		item.logger.Printf("rate limited (HTTP 429); not sending error events for %.0f seconds.", delay.Seconds())
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		if t.once(&t.reportedRejectedKey) {
			item.logger.Printf("Cronitor rejected the ingest key (HTTP %d). Check cronitor.IngestKey.", status)
		}
	case status < 200 || status >= 300:
		t.reportSendFailure(item, fmt.Sprintf("Cronitor rejected an error event with HTTP %d.", status))
	default:
		t.mu.Lock()
		t.reportedSendFailure = false
		t.mu.Unlock()
	}
}

// reportSendFailure logs a failed send, unless one was logged since the last
// send that succeeded.
func (t *ingestTransport) reportSendFailure(item queuedEvent, message string) {
	if t.once(&t.reportedSendFailure) {
		message = strings.ReplaceAll(message, item.creds.key, "<ingest_key>")
		item.logger.Print(message + " Further failures are not logged until a send succeeds.")
	}
}

// postEnvelope posts one gzip-compressed envelope and returns the response
// status and headers. Redirects are not followed. An envelope that
// Cronitor's first ingest host does not answer is posted to the next one.
func postEnvelope(item queuedEvent, sentAt time.Time) (int, http.Header, error) {
	var body bytes.Buffer
	zw := gzip.NewWriter(&body)
	zw.Write(eventEnvelope(item.payload, item.eventID, sentAt, item.creds.dsn)) //nolint:errcheck
	if err := zw.Close(); err != nil {
		return 0, nil, err
	}

	hosts := errorHosts(item.creds.base, strings.TrimSuffix(item.creds.url, "/e"))
	resp, err := sendToHosts(hosts, func(base string, retry bool) (*http.Response, error) {
		req, err := http.NewRequest(http.MethodPost, base+"/e", bytes.NewReader(body.Bytes()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-sentry-envelope")
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("User-Agent", sdkName)
		req.Header.Set("X-Sentry-Auth", fmt.Sprintf("Sentry sentry_key=%s, sentry_version=7, sentry_client=%s/%s", item.creds.key, sdkName, Version))

		client := ingestClient(item.timeout, envelopeRetries, retry)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return client.Do(req)
	})
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024)) //nolint:errcheck
	return resp.StatusCode, resp.Header, nil
}

// describeSendError is the cause of a failed request without the request URL.
func describeSendError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return "the request timed out"
		}
		return urlErr.Err.Error()
	}
	return err.Error()
}

// hostOf is the host of the request that failed with err: of the hosts an
// event was posted to, the last one.
func hostOf(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if parsed, parseErr := url.Parse(urlErr.URL); parseErr == nil && parsed.Host != "" {
			return parsed.Host
		}
	}
	return "the ingest host"
}

// retryAfter is how long to stop sending after a 429, at most maxRetryAfter.
// X-Sentry-Rate-Limits wins over Retry-After: the first field of its first
// entry is the delay in seconds. With neither header it is maxRetryAfter.
func retryAfter(header http.Header) time.Duration {
	delay, ok := 0.0, false
	if limits := header.Get("X-Sentry-Rate-Limits"); limits != "" {
		first, _, _ := strings.Cut(limits, ",")
		first, _, _ = strings.Cut(first, ":")
		delay, ok = parseSeconds(first)
	}
	if !ok {
		delay, ok = parseSeconds(header.Get("Retry-After"))
	}
	if !ok || delay > maxRetryAfter.Seconds() {
		return maxRetryAfter
	}
	if delay < 0 {
		return 0
	}
	return time.Duration(delay * float64(time.Second))
}

func parseSeconds(raw string) (float64, bool) {
	secs, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(secs) || math.IsInf(secs, 0) {
		return 0, false
	}
	return secs, true
}
