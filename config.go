package cronitor

import (
	"io"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// Package-level settings. Each is initialised from the matching environment
// variable when the package is loaded and can be overridden in code.
var (
	// APIKey authenticates requests to Cronitor (CRONITOR_API_KEY).
	APIKey string
	// APIVersion pins the Monitor API version, sent as the Cronitor-Version
	// header when set (CRONITOR_API_VERSION).
	APIVersion string
	// Environment is sent as the `env` ping parameter when set
	// (CRONITOR_ENVIRONMENT).
	Environment string
	// Timeout applies to Monitor API calls (CRONITOR_TIMEOUT, in seconds).
	// Defaults to 10 seconds.
	Timeout = DefaultTimeout
	// ConfigPath is the path to a cronitor.yaml file (CRONITOR_CONFIG).
	ConfigPath string

	// IngestKey is the ingest key of an Error App (CRONITOR_INGEST_KEY).
	// CaptureException and CaptureMessage send nothing until it is set. It is
	// a bare key: a URL or DSN is not accepted.
	IngestKey string
	// IngestURL is the host that telemetry pings and error events are sent
	// to (CRONITOR_INGEST_URL). Pings go to {IngestURL}/p/{api_key}/{monitor_key}
	// and error events to {IngestURL}/e. A value without a scheme gets
	// https:// and a path prefix is kept. EU accounts set it to
	// https://eu.cronitor.link.
	IngestURL = DefaultIngestURL
	// IngestTimeout applies to every telemetry ping and every error event
	// (CRONITOR_INGEST_TIMEOUT, in seconds). Defaults to 5 seconds; a value
	// that is not positive gives the default.
	IngestTimeout = DefaultIngestTimeout
	// Release is sent as the release of captured events (CRONITOR_RELEASE).
	Release string
	// CaptureExceptions controls whether Job, NewJob and RunJob send an error
	// event when the job fails. WithCaptureExceptions overrides it per job.
	CaptureExceptions = true

	// PingURL is the base URL of the telemetry API. When it is changed from
	// its default, pings are sent to {PingURL}/{api_key}/{monitor_key}.
	//
	// Deprecated: set IngestURL, which moves pings and error events together.
	PingURL = DefaultPingURL
	// MonitorAPIURL is the base URL of the Monitor API. Override it to point
	// at a test server. Error App and Error Group calls use the same URL
	// without its last path segment.
	MonitorAPIURL = DefaultMonitorAPIURL

	// Logger receives diagnostic messages. Set it to log.New(io.Discard, "", 0)
	// or nil to silence the package.
	Logger = log.New(os.Stderr, "cronitor: ", log.LstdFlags)
)

// Defaults for the package-level settings.
const (
	DefaultTimeout       = 10 * time.Second
	DefaultIngestTimeout = 5 * time.Second
	DefaultIngestURL     = "https://cronitor.link"
	DefaultPingURL       = "https://cronitor.link/p"
	DefaultMonitorAPIURL = "https://cronitor.io/api/monitors"

	// DefaultPingTimeout is the default of IngestTimeout.
	//
	// Deprecated: use DefaultIngestTimeout.
	DefaultPingTimeout = DefaultIngestTimeout
)

func init() {
	LoadEnv()
}

// LoadEnv (re)reads the package settings from the CRONITOR_* environment
// variables. It is called automatically when the package is initialised.
func LoadEnv() {
	APIKey = os.Getenv("CRONITOR_API_KEY")
	APIVersion = os.Getenv("CRONITOR_API_VERSION")
	Environment = os.Getenv("CRONITOR_ENVIRONMENT")
	ConfigPath = os.Getenv("CRONITOR_CONFIG")
	Timeout = envSeconds("CRONITOR_TIMEOUT", DefaultTimeout)
	IngestKey = os.Getenv("CRONITOR_INGEST_KEY")
	IngestURL = os.Getenv("CRONITOR_INGEST_URL")
	if IngestURL == "" {
		IngestURL = DefaultIngestURL
	}
	IngestTimeout = envSeconds("CRONITOR_INGEST_TIMEOUT", DefaultIngestTimeout)
	Release = os.Getenv("CRONITOR_RELEASE")
}

// envSeconds reads a duration in seconds from the environment variable name.
// A value that is not a positive, finite number is logged and gives fallback.
func envSeconds(name string, fallback time.Duration) time.Duration {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	secs, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || !(secs > 0) || secs > math.MaxInt64/float64(time.Second) {
		logger().Printf("ignoring invalid %s %q", name, raw)
		return fallback
	}
	return time.Duration(secs * float64(time.Second))
}

var discardLogger = log.New(io.Discard, "", 0)

// logger is Logger, or a logger that discards everything when Logger is nil.
func logger() *log.Logger {
	if l := Logger; l != nil {
		return l
	}
	return discardLogger
}

// ingestTimeout is the time allowed for one ping or one error event.
func ingestTimeout() time.Duration {
	if IngestTimeout <= 0 {
		return DefaultIngestTimeout
	}
	return IngestTimeout
}

// ingestBaseURL is IngestURL with a scheme and without a trailing slash.
func ingestBaseURL() string {
	raw := strings.TrimSpace(IngestURL)
	if raw == "" {
		raw = DefaultIngestURL
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	return strings.TrimRight(raw, "/")
}

// pingBaseURL is the URL pings are sent under: PingURL when it was changed
// from its default, otherwise {IngestURL}/p.
func pingBaseURL() string {
	if custom := strings.TrimSpace(PingURL); custom != "" && custom != DefaultPingURL {
		return strings.TrimRight(custom, "/")
	}
	return ingestBaseURL() + "/p"
}
