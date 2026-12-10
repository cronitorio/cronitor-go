# Changelog

All notable changes to this project will be documented in this file.

## Unreleased

### Added

- Pings are sent with `IngestKey` when no API key is set, so the ingest key of an Error App alone sends error events and job pings. An API key, of the package or of the monitor (`WithAPIKey`), is still used first. Monitor sync, `ApplyConfig` and the REST API need an API key as before.
- A ping or an error event that gets no HTTP response from Cronitor's first ingest host is sent at once to the next one: `https://ingest.monitor.io`, `https://cronitor.link`, then `https://monitor.io`; with an EU `IngestURL`, `https://eu.ingest.monitor.io` then `https://eu.cronitor.link`. When a later host answers, requests go to it first for 5 minutes, and to the others when it does not answer. Any HTTP response ends the search. Any other `IngestURL`, such as a proxy, gets no fallback.

### Changed

- `IngestURL` defaults to `https://ingest.monitor.io` (`DefaultIngestURL`). EU accounts set it to `https://eu.ingest.monitor.io`. `https://cronitor.link` and `https://eu.cronitor.link` still work and are treated the same as the new host of their region, so requests go to the new host first.
- The REST API is called at `https://monitor.io/api`, not `https://cronitor.io/api`: `MonitorAPIURL` defaults to `https://monitor.io/api/monitors` (`DefaultMonitorAPIURL`). Paths and authentication are the same, and a `MonitorAPIURL` you set is used as before. REST API calls have no fallback host.
- A ping or an error event that gets no HTTP response from one of Cronitor's ingest hosts is not sent to that host again: each host gets it once, and it fails when none answers. A `5xx` response is retried as before, and so is a connection error on any other `IngestURL`.
- With all of Cronitor's ingest hosts unreachable, a ping or an error event can take up to `IngestTimeout` for each host before it fails.
- Without an API key and without an ingest key, `Ping` logs "No API key or ingest key detected."

## 2.1.0

### Added

- `Recover`, `RecoverWithContext`, `RecoverAndRepanic`, `RecoverAndRepanicWithContext`, `CapturePanic` and `Go` send panics as unhandled `fatal` events (mechanism `panic`) with the stack from where the panic happened.
- Scopes: `SetUser`, `SetTag`, `SetContext`, `AddBreadcrumb`, `CurrentScope`, `NewScope`, `ContextWithScope`, `ScopeFromContext`, `RunWithScope`, and the capture options `WithUser` and `WithContext`. Events carry `user`, `breadcrumbs`, `contexts` (including `os`, `runtime` and `device`), `request` and `transaction`.
- `Middleware` for net/http and chi: a scope per request with the request and the route as the transaction. The scope belongs to the goroutine serving the request until the handler returns. Goroutines a handler starts have the global scope unless they are started with `Go` or use the request's context; wrap the handler given to `http.TimeoutHandler` in `Middleware`.
- `WithStackTrace` gives a panic reported after it was recovered the stack its framework kept. Source lines are read only from files whose name ends in `.go`.
- Integration modules for gin, Echo v4 and v5, Fiber v2 and v3, Laravel Go, logrus and zap; `NewSlogHandler` for `log/slog`. The Laravel Go module has a `Report` hook and a route `Middleware` that keeps what a handler sets with its request and gives its events the route. Use both: `Report` logs a warning, once, when a request did not pass through the `Middleware`. The integration modules have their own tags (`gin/v0.1.0`) and require this release of the core module, so they are tagged after it; see `RELEASING.md`.
- `SendDefaultPII` (default `false`) and `MaxBreadcrumbs` (default 100). Without `SendDefaultPII`, cookies, the client address and every header that carries one (recognised by name, such as `X-Forwarded-For`, `CF-Connecting-IPv6` or `Fly-Client-IP`) are left out, and the values of query parameters are replaced: a query is sent as `email=[Filtered]&page=[Filtered]`, in the request and in the URLs its headers hold. Credentials in headers, cookies, the query string and every header value that holds a URL (`Referer`, `Origin`, `X-Original-Url` and others, recognised by the value) are always filtered, by name: `token`, `password`, `api_key` and similar, the one-time codes `otp` and `pin`, `ssn`, and `code` in a query string. A `#fragment` is not sent: not the one a client wrote in the request target, and not the one of a URL in a header.
- Values in `WithExtra`, `SetContext` and breadcrumb data whose key looks like a credential (`password`, `token`, `api_key`, `otp` and similar) are sent as `[Filtered]`, at any depth. This covers the attributes and fields of log records from `NewSlogHandler`, the logrus hook and the zap core.
- Credentials in the text of errors, panics, messages and breadcrumbs, and in the string values of extra data, contexts and breadcrumb data, are replaced with `[Filtered]` before the event is sent: the token after `Bearer` or `Basic`, the userinfo of a URL, and the value of `name=value` or `name: value` when the name is that of a credential.
- Without `SendDefaultPII`, e-mail addresses and IP addresses in log output are sent as `[Filtered]`: in the message and the data strings of breadcrumbs of the category `log`, and in the message of an event made from a log record. The slog handler and the logrus and zap integrations mark those events with the new capture option `WithLogRecord`. Error text, `CaptureMessage` text and extra data are not changed.
- The message of a ping is scrubbed like the text of an error event before it is sent: the token after `Bearer` or `Basic`, the userinfo of a URL and the value of `name=value` with the name of a credential become `[Filtered]`. This covers the messages `Job` builds from a panic, an error or the return value, and messages passed to `Ping`.
- `BeforeSend` and `EventHint`: a function that gets every error and message event as a map, after the SDK's own filters, and returns it, changed or not, or `nil` to drop it. It is not called for pings. A `BeforeSend` that panics drops the event and logs a warning.
- `PanicFlushTimeout` (default 2 seconds, `DefaultPanicFlushTimeout`) sets how long a panic that is raised again waits for its event. Web servers can set it to `0` so that a panicking request is not held while Cronitor is slow.
- `cronitortest.NewServer` receives events in tests.

### Changed

- An error with a `StackTrace()` or `Callers()` method returning program counters is sent with that stack, which changes the grouping of such errors.
- An event is trimmed to 200 KB, not 900 KB: Cronitor stores 256 KB of an event and cuts a larger one in its own order. Request headers and cookies are dropped before the frames are cut, and the source line of each frame after it.
- Printing a `*Monitor` with `fmt` (`%v`, `%+v`, `%#v`) shows `[Filtered]` in place of the API key given with `WithAPIKey`, and no longer shows its lock and its cached document.
- A panicking `Job` sends its event with level `fatal`. The panic it raises again is not sent a second time by a `RecoverAndRepanic`, `Middleware`, integration or `Go` around the job.

## 2.0.1

### Breaking changes

- The module path is `github.com/cronitorio/cronitor-go/v2`. Change your imports and run `go get github.com/cronitorio/cronitor-go/v2`.
- `PingURL` and `DefaultPingURL` are removed. Pings go to `{IngestURL}/p`, so one setting moves pings and error events together. EU accounts set `IngestURL = "https://eu.cronitor.link"`.
- `DefaultPingTimeout` is removed. Pings use `IngestTimeout` (`CRONITOR_INGEST_TIMEOUT`, default 5 seconds, `DefaultIngestTimeout`), which also applies to error events. `Timeout` applies to REST API calls.
- Errors returned by `Ping` do not contain the API key: it is masked as `<api_key>` in the URL of the wrapped `*url.Error`.
- With `IngestKey` set, a job run by `Job`, `NewJob` or `RunJob` that returns an error or panics sends an error event after the `fail` ping and waits up to 2 seconds for it before it returns or panics again. Turn it off with `CaptureExceptions = false` or `WithCaptureExceptions(false)`.
- A nil `Logger` silences the package.
- `Pause` and `Unpause` use `Timeout` (`CRONITOR_TIMEOUT`, default 10 seconds), like every other REST API call. In 1.x they used the 5 second ping timeout.

### Added

- Error tracking: `CaptureException` and `CaptureMessage`, also on `Monitor`, send errors and messages to an Error App from a background goroutine. Options: `WithMonitor`, `WithSeries`, `WithLevel`, `WithTags`, `WithExtra` and `WithFingerprint`. `Flush` waits for queued events.
- `Job`, `NewJob` and `RunJob` bind their error event to the monitor and run series. An error already captured during the run is not sent again. Nothing is sent without an ingest key.
- Captures made on the goroutine that runs a job are bound to its run. `CurrentJob` returns the run for other goroutines.
- `ErrorApp` (`CreateErrorApp`, `ListErrorApps`, `NewErrorApp`) and `ErrorGroup` (`ListErrorGroups`, `NewErrorGroup`) manage Error Apps and Error Groups through the REST API.
- New settings: `IngestKey`, `IngestURL`, `IngestTimeout`, `Release` and `CaptureExceptions`, read from `CRONITOR_INGEST_KEY`, `CRONITOR_INGEST_URL`, `CRONITOR_INGEST_TIMEOUT` and `CRONITOR_RELEASE`. `IngestURL` defaults to `https://cronitor.link`.
- `ValidateConfig` and `ApplyConfig` count monitors under the `errors` key of `cronitor.yaml`.

### Fixed

- A job that returns an error whose `Error` method panics returns that error.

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
