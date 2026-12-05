# Changelog

All notable changes to this project will be documented in this file.

## 1.1.0

- Error tracking: `CaptureException` and `CaptureMessage`, also on `Monitor`, send errors and messages to an Error App from a background goroutine. Options: `WithMonitor`, `WithSeries`, `WithLevel`, `WithTags`, `WithExtra` and `WithFingerprint`. `Flush` waits for queued events.
- `Job`, `NewJob` and `RunJob` send an error event bound to the monitor and run series when the job returns an error or panics, after the `fail` ping, and wait up to 2 seconds for it. An error already captured during the run is not sent again. Turn it off with `CaptureExceptions` or `WithCaptureExceptions`. Nothing changes without an ingest key.
- Captures made on the goroutine that runs a job are bound to its run. `CurrentJob` returns the run for other goroutines.
- `ErrorApp` (`CreateErrorApp`, `ListErrorApps`, `NewErrorApp`) and `ErrorGroup` (`ListErrorGroups`, `NewErrorGroup`) manage Error Apps and Error Groups through the REST API.
- New settings: `IngestKey`, `IngestURL`, `IngestTimeout`, `Release` and `CaptureExceptions`, read from `CRONITOR_INGEST_KEY`, `CRONITOR_INGEST_URL`, `CRONITOR_INGEST_TIMEOUT` and `CRONITOR_RELEASE`.
- Pings go to `{IngestURL}/p` (default `https://cronitor.link`), so EU accounts set one host for pings and error events. `PingURL` and `DefaultPingURL` are removed.
- Pings use `IngestTimeout` (default 5 seconds, as before). `DefaultPingTimeout` is removed; use `DefaultIngestTimeout`.
- `ValidateConfig` and `ApplyConfig` count monitors under the `errors` key of `cronitor.yaml`.
- Errors returned by `Ping` no longer contain the API key.
- A job that returns an error whose `Error` method panics returns that error, and a nil `Logger` silences the package.

## 1.0.1

- The `User-Agent` header now includes the package version, for example `cronitor-go/1.0.1`.
- Added `cronitor.Version`.

## 1.0.0

Initial release.

- Telemetry pings via `Monitor.Ping` with state, message, series, host, metrics and env parameters.
- `Job`, `NewJob` and `RunJob` wrappers that send run/complete/fail pings with a duration metric.
- Monitor API support: `Fetch`/`Data`, `Delete`, `Pause`/`Unpause`, `ListMonitors`, `PutMonitors`, `PutMonitorsYAML` and `AsYAML`.
- YAML configuration helpers: `ReadConfig`, `ValidateConfig`, `ApplyConfig` and `GenerateConfig`.
- Package configuration from `CRONITOR_API_KEY`, `CRONITOR_API_VERSION`, `CRONITOR_ENVIRONMENT`, `CRONITOR_TIMEOUT` and `CRONITOR_CONFIG`.
- Automatic retries with exponential backoff on connection errors and 5xx responses.
