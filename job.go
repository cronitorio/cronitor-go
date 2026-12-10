package cronitor

import (
	"fmt"
	"sync"
	"time"
)

// jobConfig holds the options of a monitored job.
type jobConfig struct {
	env        string
	logOutput  bool
	attributes map[string]any
	capture    *bool
}

// JobOption customises Job, NewJob and RunJob.
type JobOption func(*jobConfig)

// WithJobEnv sends the job's pings with the given environment instead of the
// package-level Environment.
func WithJobEnv(env string) JobOption {
	return func(c *jobConfig) { c.env = env }
}

// WithLogOutput controls whether the function's return value is sent as the
// message of the complete ping. It defaults to true.
func WithLogOutput(enabled bool) JobOption {
	return func(c *jobConfig) { c.logOutput = enabled }
}

// WithCaptureExceptions controls whether a failure of this job is sent as an
// error event. It overrides the package-level CaptureExceptions.
func WithCaptureExceptions(enabled bool) JobOption {
	return func(c *jobConfig) { c.capture = &enabled }
}

// WithAttributes queues monitor attributes (schedule, notify, ...) for the
// job's monitor. They are sent to the Monitor API by SyncMonitors; see
// https://cronitor.io/docs/monitor-api#attributes for the available fields.
func WithAttributes(attributes map[string]any) JobOption {
	return func(c *jobConfig) { c.attributes = attributes }
}

// captures reports whether a failure of the job is sent as an error event.
func (c jobConfig) captures() bool {
	enabled := CaptureExceptions
	if c.capture != nil {
		enabled = *c.capture
	}
	return enabled && ingestConfigured()
}

// jobEventWait is how long a failed job waits for its error event to be sent
// before it returns, so the event is not lost when the process exits next.
var jobEventWait = 2 * time.Second

// captureJobFailure sends err as an unhandled event bound to one run of the
// monitor key, and waits up to jobEventWait for it to be sent. An error that
// was captured while run was active is not sent again.
func captureJobFailure(run *jobRun, err error, frames []frame, level Level, key, series, env string) (sent bool) {
	var id string
	defer recoverCapture(&id)
	if wasCaptured(run, err) {
		return false
	}
	cfg := captureConfig{monitor: key, series: series, env: env, level: level}
	id, done := captureExceptionTracked(err, frames, mechanism{Type: "cronitor.job", Handled: false}, cfg)
	if done == nil {
		return false
	}
	timer := time.NewTimer(jobEventWait)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
	return true
}

// Job runs fn as a monitored job. A run ping is sent before fn is called;
// afterwards a complete ping (with the stringified return value as message
// unless WithLogOutput(false) is set) or, if fn returns an error or panics,
// a fail ping carrying the error text. Both carry a duration metric and share
// a series equal to the start timestamp. The function's result and error are
// returned unchanged; panics are re-raised after the fail ping.
//
// When IngestKey is set, a failure is also sent as an error event bound to
// the monitor and the run series, after the fail ping, and the job waits up
// to 2 seconds for it to be sent. An error captured earlier in the run is
// not sent again. See CaptureExceptions and WithCaptureExceptions.
func Job(key string, fn func() (any, error), opts ...JobOption) (any, error) {
	return RunJob(key, fn, opts...)
}

// NewJob wraps fn so that every invocation of the returned function is
// monitored exactly like Job. It is the closest equivalent to a decorator.
func NewJob(key string, fn func() (any, error), opts ...JobOption) func() (any, error) {
	cfg := jobConfig{logOutput: true}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.attributes != nil {
		queueMonitorAttributes(key, cfg.attributes)
	}
	return func() (any, error) { return RunJob(key, fn, opts...) }
}

// RunJob is the generic form of Job, preserving the return type of fn.
func RunJob[T any](key string, fn func() (T, error), opts ...JobOption) (T, error) {
	cfg := jobConfig{logOutput: true}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.attributes != nil {
		queueMonitorAttributes(key, cfg.attributes)
	}

	var monitorOpts []MonitorOption
	if cfg.env != "" {
		monitorOpts = append(monitorOpts, WithEnv(cfg.env))
	}
	monitor := NewMonitor(key, monitorOpts...)

	start := time.Now()
	// The series ties run/fail/complete pings of this invocation together.
	series := formatStamp(start)
	duration := func() map[string]float64 {
		return map[string]float64{"duration": time.Since(start).Seconds()}
	}

	monitor.Ping(PingOptions{State: StateRun, Series: series}) //nolint:errcheck
	var run *jobRun
	if ingestConfigured() {
		run = &jobRun{monitor: key, series: series, env: monitor.Env()}
		defer bindRun(run)()
	}

	var (
		out T
		err error
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				monitor.Ping(PingOptions{State: StateFail, Message: fmt.Sprint(r), Metrics: duration(), Series: series}) //nolint:errcheck
				all := currentStack().runtimeFrames()
				// sent is whether the panic was sent: by a job or a
				// RecoverAndRepanic inside this one, or else by this job.
				sent := raisedAgain(all)
				if !sent && cfg.captures() {
					sent = captureJobFailure(run, panicAsError(r), panicFrames(all), LevelFatal, key, series, monitor.Env())
				}
				if sent {
					// An outer RecoverAndRepanic, Middleware, integration
					// or Go does not send it again.
					repanic(r)
				}
				panic(r)
			}
		}()
		out, err = fn()
	}()

	if err != nil {
		monitor.Ping(PingOptions{State: StateFail, Message: errorText(err), Metrics: duration(), Series: series}) //nolint:errcheck
		if cfg.captures() {
			captureJobFailure(run, err, currentStack().frames(), LevelError, key, series, monitor.Env())
		}
		return out, err
	}

	var message string
	if cfg.logOutput {
		if v := any(out); v != nil {
			message = fmt.Sprint(v)
		}
	}
	monitor.Ping(PingOptions{State: StateComplete, Message: message, Metrics: duration(), Series: series}) //nolint:errcheck
	return out, nil
}

var (
	attributesMu      sync.Mutex
	monitorAttributes []map[string]any
)

// queueMonitorAttributes records attributes for key, replacing any earlier
// entry for the same key.
func queueMonitorAttributes(key string, attributes map[string]any) {
	entry := make(map[string]any, len(attributes)+1)
	for k, v := range attributes {
		entry[k] = v
	}
	entry["key"] = key

	attributesMu.Lock()
	defer attributesMu.Unlock()
	for i, existing := range monitorAttributes {
		if existing["key"] == key {
			monitorAttributes[i] = entry
			return
		}
	}
	monitorAttributes = append(monitorAttributes, entry)
}

// QueuedMonitorAttributes returns a copy of the monitor attributes queued by
// WithAttributes that have not been synced yet.
func QueuedMonitorAttributes() []map[string]any {
	attributesMu.Lock()
	defer attributesMu.Unlock()
	out := make([]map[string]any, len(monitorAttributes))
	copy(out, monitorAttributes)
	return out
}

func clearMonitorAttributes() {
	attributesMu.Lock()
	monitorAttributes = nil
	attributesMu.Unlock()
}

// SyncMonitors sends the monitor attributes queued by WithAttributes to the
// Monitor API with PutMonitors and clears the queue on success. Call it once
// your jobs are registered, for example at process start. It does nothing
// when the queue is empty.
func SyncMonitors() error {
	queued := QueuedMonitorAttributes()
	if len(queued) == 0 {
		return nil
	}
	if _, err := PutMonitors(queued, PutOptions{}); err != nil {
		return err
	}
	clearMonitorAttributes()
	return nil
}
