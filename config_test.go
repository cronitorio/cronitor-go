package cronitor

import (
	"testing"
	"time"
)

func TestLoadEnvDefaults(t *testing.T) {
	t.Setenv("CRONITOR_API_KEY", "")
	t.Setenv("CRONITOR_API_VERSION", "")
	t.Setenv("CRONITOR_ENVIRONMENT", "")
	t.Setenv("CRONITOR_TIMEOUT", "")
	t.Setenv("CRONITOR_CONFIG", "")
	LoadEnv()
	if APIKey != "" || APIVersion != "" || Environment != "" || ConfigPath != "" {
		t.Fatalf("expected empty settings, got %q %q %q %q", APIKey, APIVersion, Environment, ConfigPath)
	}
	if Timeout != 10*time.Second {
		t.Fatalf("default timeout should be 10s, got %v", Timeout)
	}
}

func TestLoadEnvReadsVariables(t *testing.T) {
	t.Setenv("CRONITOR_API_KEY", "env-key")
	t.Setenv("CRONITOR_API_VERSION", "2020-10-01")
	t.Setenv("CRONITOR_ENVIRONMENT", "staging")
	t.Setenv("CRONITOR_TIMEOUT", "30")
	t.Setenv("CRONITOR_CONFIG", "./testdata/cronitor.yaml")
	LoadEnv()
	t.Cleanup(func() { resetSettings() })

	if APIKey != "env-key" || APIVersion != "2020-10-01" || Environment != "staging" {
		t.Fatalf("settings not loaded from env: %q %q %q", APIKey, APIVersion, Environment)
	}
	if Timeout != 30*time.Second {
		t.Fatalf("timeout should be 30s, got %v", Timeout)
	}
	if ConfigPath != "./testdata/cronitor.yaml" {
		t.Fatalf("config path not loaded: %q", ConfigPath)
	}
}

func TestSettingsWritableInCode(t *testing.T) {
	t.Cleanup(func() { resetSettings() })
	APIKey = "code-key"
	Timeout = 2 * time.Second
	if APIKey != "code-key" || Timeout != 2*time.Second {
		t.Fatal("settings should be writable")
	}
}

func TestLoadEnvIngestDefaults(t *testing.T) {
	for _, name := range []string{"CRONITOR_INGEST_KEY", "CRONITOR_INGEST_URL", "CRONITOR_INGEST_TIMEOUT", "CRONITOR_RELEASE"} {
		t.Setenv(name, "")
	}
	LoadEnv()
	if IngestKey != "" || Release != "" {
		t.Fatalf("expected no ingest key and no release, got %q %q", IngestKey, Release)
	}
	if IngestURL != "https://ingest.monitor.io" {
		t.Fatalf("default ingest url should be https://ingest.monitor.io, got %q", IngestURL)
	}
	if IngestTimeout != 5*time.Second {
		t.Fatalf("default ingest timeout should be 5s, got %v", IngestTimeout)
	}
	if !CaptureExceptions {
		t.Fatal("CaptureExceptions should default to true")
	}
}

func TestLoadEnvReadsIngestVariables(t *testing.T) {
	t.Setenv("CRONITOR_INGEST_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("CRONITOR_INGEST_URL", "https://eu.cronitor.link")
	t.Setenv("CRONITOR_INGEST_TIMEOUT", "2.5")
	t.Setenv("CRONITOR_RELEASE", "2.4.1")
	LoadEnv()
	t.Cleanup(func() { resetSettings() })

	if IngestKey != "0123456789abcdef0123456789abcdef" || IngestURL != "https://eu.cronitor.link" || Release != "2.4.1" {
		t.Fatalf("ingest settings not loaded from env: %q %q %q", IngestKey, IngestURL, Release)
	}
	if IngestTimeout != 2500*time.Millisecond {
		t.Fatalf("ingest timeout should be 2.5s, got %v", IngestTimeout)
	}
}

func TestInvalidIngestTimeoutGivesTheDefault(t *testing.T) {
	t.Cleanup(func() { resetSettings() })
	captureLog(t)
	for _, raw := range []string{"abc", "0", "-3", "NaN", "Inf", "-Inf", "1e30", " "} {
		t.Setenv("CRONITOR_INGEST_TIMEOUT", raw)
		LoadEnv()
		if IngestTimeout != 5*time.Second {
			t.Errorf("CRONITOR_INGEST_TIMEOUT=%q: want 5s, got %v", raw, IngestTimeout)
		}
	}
	for _, set := range []time.Duration{0, -time.Second} {
		IngestTimeout = set
		if got := ingestTimeout(); got != 5*time.Second {
			t.Errorf("IngestTimeout=%v: want 5s in use, got %v", set, got)
		}
	}
}
