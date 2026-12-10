# Cronitor Go Library
![Test](https://github.com/cronitorio/cronitor-go/workflows/Test/badge.svg)

[Cronitor](https://cronitor.io/) provides end-to-end monitoring for background jobs, websites, APIs, and anything else that can send or receive an HTTP request. This library provides convenient access to the Cronitor API from applications written in Go. See our [API docs](https://cronitor.io/docs/api) for detailed references on configuring monitors and sending telemetry pings.

In this guide:

- [Installation](#installation)
- [Monitoring Background Jobs](#monitoring-background-jobs)
- [Sending Telemetry Events](#sending-telemetry-events)
- [Error Tracking](#error-tracking)
- [Configuring Monitors](#configuring-monitors)
- [Package Configuration & Env Vars](#package-configuration)
- [Upgrading to 2.0](#upgrading-to-20)
- [Roadmap](#roadmap)
- [Contributing](#contributing)

## Installation

```
go get github.com/cronitorio/cronitor-go/v2
```

The package requires Go 1.21 or later and depends only on `gopkg.in/yaml.v3`.

## Monitoring Background Jobs

`cronitor.Job` is a lightweight way to monitor any background task regardless of how it is executed. It sends a telemetry event before calling your function and after it returns. If your function returns an error (or panics) a `fail` event is sent and the error is returned (or the panic re-raised).

```go
package main

import "github.com/cronitorio/cronitor-go/v2"

func main() {
    // your api keys can found here - https://cronitor.io/settings/api
    cronitor.APIKey = "apiKey123"

    // Wrap any function to monitor it.
    // If no monitor matches the provided key, one will be created automatically.
    out, err := cronitor.Job("send-invoices", func() (any, error) {
        return sendInvoices()
    })
    _ = out
    _ = err
}
```

`cronitor.RunJob` is the generic form that preserves the return type of your function, and `cronitor.NewJob` wraps a function once so every invocation is monitored:

```go
count, err := cronitor.RunJob("send-invoices", func() (int, error) {
    return sendInvoices()
})

sendInvoicesJob := cronitor.NewJob("send-invoices", sendInvoices)
sendInvoicesJob() // pings run, then complete or fail
```

Options: `cronitor.WithJobEnv("staging")` sends the pings with a specific environment, `cronitor.WithLogOutput(false)` stops the function's return value being sent as the message of the `complete` event, and `cronitor.WithCaptureExceptions(false)` stops a failure being sent as an error event (see [Error Tracking](#errors-inside-cronitorjob)). The `fail` ping carries the text of the panic or the error, and the `complete` ping the return value; in these messages, as in every ping message, credentials (the token after `Bearer` or `Basic`, the userinfo of a URL, `token=...` and other values named like a credential) are replaced with `[Filtered]`.

#### You can provide monitor attributes that will be synced when your app starts

To sync attributes, provide an API key with monitor:write privileges. Attributes are queued by `cronitor.WithAttributes` and sent to Cronitor with a single call to `cronitor.SyncMonitors()`, so call it once your jobs are registered (there is no background goroutine). `NewJob` queues attributes when the job is wrapped; `Job` and `RunJob` queue them each time they run. The queue holds one entry per monitor key, so the most recent attributes for a key win.

```go
// Copy your SDK Integration key from https://cronitor.io/app/settings/api
cronitor.APIKey = "apiKey123"

sendInvoicesJob := cronitor.NewJob("send-invoices", sendInvoices,
    cronitor.WithAttributes(map[string]any{
        "schedule": "0 8 * * *",
        "notify":   []string{"devops-alerts"},
    }))

if err := cronitor.SyncMonitors(); err != nil {
    log.Printf("could not sync monitors: %v", err)
}
```

## Sending Telemetry Events

If you want to send heartbeat events, or want finer control over when/how [telemetry events](https://cronitor.io/docs/telemetry-api) are sent for your jobs, you can create a monitor instance and call the `Ping` method.

```go
// your api keys can found here - https://cronitor.io/settings/api
cronitor.APIKey = "apiKey123"

// optionally, set an environment
cronitor.Environment = "staging"

monitor := cronitor.NewMonitor("heartbeat-monitor")
monitor.Ping(cronitor.PingOptions{}) // send a heartbeat event

// optional params can be passed in PingOptions.
// for a complete list see https://cronitor.io/docs/telemetry-api#parameters
monitor.Ping(cronitor.PingOptions{
    State:   cronitor.StateRun, // run|complete|fail used to measure lifecycle of a job, ok used for manual reset only.
    Message: "",                // message that will be displayed in alerts as well as monitor activity panel on your dashboard.
    Metrics: map[string]float64{
        "duration":      100,  // how long the job ran (complete|fail only). cronitor will calculate this when not provided
        "count":         4500, // if your job is processing a number of items you can report a count
        "error_count":   10,   // the number of errors that occurred while this job was running
        "queue_depth":   42,
        "quality_score": 0.98,
    },
})
```

`PingOptions.Metrics` accepts any metric name and value.

`Ping` returns an error if the request could not be delivered. If neither an API key nor an ingest key is configured it logs an error and returns `nil` without sending anything, so a missing key never breaks your job.

Per-monitor overrides are available as options: `cronitor.WithAPIKey`, `cronitor.WithAPIVersion` and `cronitor.WithEnv`.

## Error Tracking

Cronitor captures errors and messages natively, with no extra dependency. Events are sent from a background goroutine, so your code never waits on the network: each request times out after `cronitor.IngestTimeout` (default 5 seconds), and no error or panic from the SDK reaches your code. A send that fails is logged once; later failures are not logged until a send succeeds.

Set `cronitor.IngestKey` (or the `CRONITOR_INGEST_KEY` environment variable) to the ingest key of an Error App, created in the Cronitor dashboard or with `cronitor.CreateErrorApp`. `cronitor.IngestURL` is optional and defaults to `https://ingest.monitor.io`. It is the host for both telemetry pings and error events, so setting it once moves both. EU accounts set it to `https://eu.ingest.monitor.io` (`https://eu.cronitor.link` still works and is treated the same):

```go
cronitor.IngestKey = "<ingest_key>"                    // or CRONITOR_INGEST_KEY
// cronitor.IngestURL = "https://eu.ingest.monitor.io" // EU accounts only, or CRONITOR_INGEST_URL
cronitor.Environment = "production"                    // optional, or CRONITOR_ENVIRONMENT
cronitor.Release = "2.4.1"                             // optional, or CRONITOR_RELEASE
```

An ingest key alone sends both errors and job pings: without an API key, `cronitor.Job` and `Ping` send their pings with the ingest key. Syncing monitors (`cronitor.SyncMonitors`, `cronitor.ApplyConfig`) and the REST API need an API key.

#### Capturing errors and messages

```go
if err := importOrders(); err != nil {
    cronitor.CaptureException(err,
        cronitor.WithMonitor("import-orders"),
        cronitor.WithLevel(cronitor.LevelError),
        cronitor.WithTags(map[string]string{"region": "us-east-1"}),
        cronitor.WithExtra(map[string]any{"batch": 42}),
        cronitor.WithFingerprint("import-orders", "timeout"),
    )
}

cronitor.CaptureMessage("Disk 90% full",
    cronitor.WithLevel(cronitor.LevelWarning),
    cronitor.WithTags(map[string]string{"host": "worker-1"}),
    cronitor.WithExtra(map[string]any{"mount": "/var"}),
    cronitor.WithFingerprint("disk-space-warning"),
)

// bound to a monitor and its environment
monitor := cronitor.NewMonitor("import-orders")
monitor.CaptureException(err)
monitor.CaptureMessage("Import finished with warnings", cronitor.WithLevel(cronitor.LevelWarning))
```

`CaptureException` and `CaptureMessage` return the event id, or `""` if nothing was queued (for example when `cronitor.IngestKey` is not set, or the error is `nil`). The default level is `error` for errors and `info` for messages; the levels are `LevelFatal`, `LevelError`, `LevelWarning`, `LevelInfo` and `LevelDebug`. `WithSeries` binds the event to one run of its monitor.

An error event holds the errors it wraps (`errors.Unwrap` and `errors.Join`, at most 10, oldest cause first), the hostname, release, environment and the `os`, `runtime` and `device` contexts. An error that recorded a stack where it was created, through a `StackTrace()` or `Callers()` method returning program counters (as errors from `github.com/pkg/errors` and `github.com/go-errors/errors` do), is sent with that stack. Otherwise the outermost error gets the stack of the goroutine that called `CaptureException`. Frames have five lines of source context where the source file can be read. Local variables are never sent. `WithFingerprint` takes one or more strings for custom grouping; leave it out to use Cronitor's default grouping. Fields are capped (for example 4000 characters for messages and strings in `WithExtra`, 50 tags), and an event over 200 KB loses its breadcrumbs, then the source lines around each frame, then its extra data and custom contexts, then its request headers and cookies, then all but the last 20 frames of each error, then the source line of each frame; `extra._trimmed` says what was dropped. Cronitor stores 256 KB of an event.

Up to 1000 events wait in the queue; more are dropped and counted. Go has no hook that runs when a program exits, so call `cronitor.Flush` before `main` returns, or at the end of a serverless handler. It waits up to the timeout you give and reports whether every queued event was sent:

```go
defer cronitor.Flush(2 * time.Second)
```

#### Panics

`cronitor.Recover` captures a panic as an unhandled `fatal` event whose stack starts where the panic happened, and stops it. `cronitor.RecoverAndRepanic` captures it, waits up to `cronitor.PanicFlushTimeout` (2 seconds by default) for the event to be sent, and panics again with the same value. Defer them directly: called from inside another deferred function they recover nothing. A panic that `RecoverAndRepanic` raises again is not sent a second time by an outer `Recover`, `RecoverAndRepanic` or integration, and `CaptureException` keeps the stack of its own call site even while a panic unwinds.

```go
func worker(ctx context.Context) {
    defer cronitor.RecoverWithContext(ctx) // the program keeps running
    process()
}

func main() {
    defer cronitor.Flush(2 * time.Second)
    defer cronitor.RecoverAndRepanic() // the program still crashes, after the event is sent
    run()
}

// a goroutine that shares the request scope and reports its panic before crashing
cronitor.Go(func() { sendReceipt(order) })
```

`cronitor.CapturePanic(value)` sends a value that a framework already recovered for you, with the same stack when it is called while the panic unwinds. When the framework reports it later, pass the stack it kept: `cronitor.CapturePanic(value, cronitor.WithStackTrace(debugStack))`, where `debugStack` is the output of `runtime/debug.Stack()` taken in the recovering function. `http.ErrAbortHandler` is never sent.

#### Users, tags, contexts and breadcrumbs

Every event merges the global scope, the scope of the request being served (see [Web frameworks](#web-frameworks)), the scope passed with `cronitor.WithContext(ctx)`, and then the options of the capture:

```go
cronitor.SetUser(cronitor.User{ID: "u_42", Email: "ada@example.com"})
cronitor.SetTag("tenant", "acme")
cronitor.SetContext("order", map[string]any{"id": 17, "total": 42.5})
cronitor.AddBreadcrumb(cronitor.Breadcrumb{Category: "payment", Message: "card authorised"})

cronitor.CaptureException(err, cronitor.WithUser(cronitor.User{ID: "u_7"}), cronitor.WithContext(ctx))
```

Inside a request these change the request's scope, so one request's user never reaches another's events. Outside a request they change the global scope, which every event of the process carries. Each scope keeps the last 100 breadcrumbs (`cronitor.MaxBreadcrumbs`).

"Inside a request" means on the goroutine that serves it, from the middleware until the handler returns. A goroutine that a handler starts is outside: it has the global scope, never the scope of whatever request its parent goroutine serves next. Keep it in the request's scope in one of two ways:

```go
// start it with cronitor.Go: it keeps the scope of this request, even after the request ended
cronitor.Go(func() { sendReceipt(order) })

// or take the scope from the request's context
go func(ctx context.Context) {
    cronitor.ScopeFromContext(ctx).AddBreadcrumb(cronitor.Breadcrumb{Message: "receipt queued"})
    cronitor.CaptureException(err, cronitor.WithContext(ctx))
}(r.Context())
```

`cronitor.NewScope` with `cronitor.ContextWithScope` makes a scope of your own.

#### Web frameworks

`cronitor.Middleware` gives each request its own scope with the request (URL, method, query string and headers) and the route as the transaction, such as `GET /orders/{id}`, shown as the culprit of the event. A panic is sent as an unhandled `fatal` event and then re-panics, so your recovery middleware still answers. Register the middleware inside it.

```go
mux := http.NewServeMux()
http.ListenAndServe(":8080", cronitor.Middleware(mux))

r := chi.NewRouter()
r.Use(middleware.Recoverer, cronitor.Middleware)
```

The middleware and the framework integrations wait for the event of a panic before they re-panic, up to `cronitor.PanicFlushTimeout`, 2 seconds by default. That wait is there for a panic that ends the process. A web server survives the panic of a request, and while Cronitor is slow or unreachable every panicking request would be held for the full 2 seconds. In a server, turn the wait off: the event is then sent in the background, like any other.

```go
cronitor.PanicFlushTimeout = 0 // do not hold a panicking request; or a shorter wait, such as 200 * time.Millisecond
```

The setting also applies to `cronitor.RecoverAndRepanic` and `cronitor.Go`, whose panic does end the process, so with the wait off call `cronitor.Flush` where you still want the event of a crash, or keep a wait and make it short.

`http.TimeoutHandler` runs its handler on a goroutine of its own, so wrap the handler you give it: `http.TimeoutHandler(cronitor.Middleware(h), time.Second, "timeout")`. With `cronitor.Middleware` around the server as well, both share one scope and a panic is still sent once. A handler under `http.TimeoutHandler` that is not wrapped this way is outside the request: what it sets goes to the global scope.

The route comes from `Request.Pattern` (Go 1.23 and later, set by `http.ServeMux` and by chi v5.2.3 and later; with an older chi the event has no transaction), on the request `cronitor.Middleware` received. A middleware that passes a copy of the request on, such as chi's `middleware.RequestID`, hides the pattern from it, so register `cronitor.Middleware` after those. Other frameworks have their own module, so the core module depends on none of them:

| Framework | Module | Setup |
|-----------|--------|-------|
| net/http, chi | core | `cronitor.Middleware(handler)` |
| gin | `github.com/cronitorio/cronitor-go/gin` | `r.Use(gin.Recovery(), cronitorgin.New())` |
| Echo v4 | `github.com/cronitorio/cronitor-go/echo` | `e.Use(middleware.Recover(), cronitorecho.New())` |
| Echo v5 | `github.com/cronitorio/cronitor-go/echov5` | `e.Use(middleware.Recover(), cronitorechov5.New())` |
| Fiber v2 | `github.com/cronitorio/cronitor-go/fiber` | `app.Use(recover.New(), cronitorfiber.New())` |
| Fiber v3 | `github.com/cronitorio/cronitor-go/fiberv3` | `app.Use(recover.New(), cronitorfiberv3.New())` |
| Laravel Go | `github.com/cronitorio/cronitor-go/laravel` | `web.Errors{Report: cronitorlaravel.Report}` and `cronitorlaravel.Middleware{}`, see below |

Each integration module is versioned on its own and requires the core release that has the APIs it uses, `v2.1.0` or later; `go get` of the module brings it in.

Echo v5 and Fiber v3 are new major versions with their own import paths. Use the Cronitor module and the framework packages of the same major version; a `v4` or `v2` import next to `echov5` or `fiberv3` does not compile:

```go
// Echo v5
import (
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	cronitorechov5 "github.com/cronitorio/cronitor-go/echov5"
)

// Fiber v3
import (
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
	cronitorfiberv3 "github.com/cronitorio/cronitor-go/fiberv3"
)
```

With Fiber v2 the route is set only on panics. Laravel Go recovers handler panics itself and hands every server error to its `Report` hook: `cronitorlaravel.Report` sends a panic as an unhandled `fatal` event with its stack from where the handler panicked, and an error returned with `web.Fail` as a handled error, both with the request and the route. A panic in background work (`r.Background`) is sent with the stack Laravel Go kept from where it panicked.

Laravel Go runs the handler of a route on a goroutine of its own, to hold it to a time limit. Add `cronitorlaravel.Middleware{}` to the web and API stacks: it makes the request's scope the current one in the handler and sets the route as its transaction, so that the user, tags and breadcrumbs a handler sets stay with its request and the events a handler sends itself have the request and the route. Without it they go to the global scope and reach every later event, of this request and of all others. `cronitorlaravel.Report` logs a warning to `cronitor.Logger`, once per process, when it gets an error of a routed request that did not pass through the middleware.

```go
app, err := laravel.New(laravel.Options{
	Middleware: func(m *laravel.Middleware, _ *config.Config) {
		m.Web.Append(cronitorlaravel.Middleware{})
		m.API.Append(cronitorlaravel.Middleware{})
	},
	Errors: web.Errors{Report: cronitorlaravel.Report},
})
```

The middleware makes a scope for the request when there is none. Wrap the app in `cronitor.Middleware` as well (`http.ListenAndServe(addr, cronitor.Middleware(app))`) to have the same scope in Laravel Go's global middleware, which runs before a route is matched.

#### Logging

`cronitor.NewSlogHandler` records `log/slog` records as breadcrumbs of the scope on the record's context, or of the current scope, and passes them on to your handler. Sending records as events is opt-in:

```go
logger := slog.New(cronitor.NewSlogHandler(slog.NewJSONHandler(os.Stderr, nil), &cronitor.SlogOptions{
    BreadcrumbLevel: slog.LevelInfo, // the default
    EventLevel:      slog.LevelError, // leave nil to send no events
}))
logger.ErrorContext(ctx, "charge failed", "err", err) // an exception event for err, with the attributes as extra
```

A record with an `error` attribute becomes an exception event; others become message events. The line that becomes an event is a breadcrumb of later events, not of its own. For logrus and zap, use `github.com/cronitorio/cronitor-go/logrus` (`logrus.AddHook(cronitorlogrus.NewHook(cronitorlogrus.Options{}))`) and `github.com/cronitorio/cronitor-go/zap` (`zap.New(zapcore.NewTee(core, cronitorzap.NewCore(cronitorzap.Options{})))`), which take the same two levels.

The attributes or fields of a record are the data of its breadcrumb and the extra data of its event. A field whose name looks like a credential (`password`, `token`, `api_key`, also inside a group, a map or an object) is sent as `[Filtered]`; see [Personal data](#personal-data).

#### Personal data

By default events carry no personal data that the SDK collects on its own: no cookies, no client address, no header that holds one, and no value of a query parameter. A query is sent as its names, `email=[Filtered]&page=[Filtered]`, in the query string of the request and in every URL a request header holds; a parameter without a value (`?flag`) stays as it is. Those headers are recognised by their name, not from a fixed list: any name with `forwarded` in it other than the ones that describe the proxied request (`X-Forwarded-Proto`, `-Host`, `-Port` and similar), and any name with a part that is `ip`, `ipv4`, `ipv6`, `addr` or `address`, such as `X-Forwarded-For`, `Forwarded`, `X-Real-Ip`, `CF-Connecting-IPv6`, `Fly-Client-IP`, `X-Azure-ClientIP` or `CloudFront-Viewer-Address`. Set `cronitor.SendDefaultPII = true` to send them; the client address then also becomes the user's address when you set none, and query values are sent except those of credentials. Data you set yourself, such as `cronitor.SetUser`, is always sent. Values of headers, cookies and query parameters whose names look like credentials (`Authorization`, `token`, `session`, `api_key`, `PHPSESSID`, `sig`, `otp`, `pin`, `ssn` and similar) are replaced with `[Filtered]` either way, as is a query parameter named `code` (the authorization code of an OAuth redirect), a header value that holds a URL is filtered like the request's own URL (no userinfo, credential parameters replaced), whatever the header is called (`Referer`, `Origin`, `X-Original-Url`, or a path with a query as in `X-Original-Uri`), and request bodies are never sent. The same names are filtered in the data you attach: a key of `WithExtra`, `SetContext` or a breadcrumb's `Data`, at any depth and as the name of a struct field, has its value replaced with `[Filtered]` (`code` is not one of these names there).

The text of an error or a panic, of a message and of a breadcrumb, and every string value in extra data, contexts and breadcrumb data (such as the text of an error in a log field), is sent as written, except for three shapes of credentials, which are replaced with `[Filtered]` before the event leaves the process: the token after `Bearer` or `Basic`, the userinfo of a URL (`postgres://app:hunter2@db/shop`), and the value of `name=value` or `name: value`, bare or in quotes, when the name is that of a credential (`token=abc`, `"password": "hunter2"`, `Authorization: ...`). Other personal data in that text, such as an e-mail address, is not removed, with one exception: text from your log output. Without `SendDefaultPII`, e-mail addresses and IPv4 and IPv6 addresses are replaced with `[Filtered]` in the message of a log breadcrumb (category `log`, as the slog handler and the logrus and zap integrations record them), in the strings of its data, and in the message of an event made from a log record (`WithLogRecord`). Error text, `CaptureMessage` text, extra data, tags and the user are sent as you wrote them.

To change or drop an event before it leaves the process, set `cronitor.BeforeSend`. It gets every error and message event (from `CaptureException`, `CaptureMessage`, panics, jobs and log records, each once; not telemetry pings) as the JSON object Cronitor receives, after the SDK's own filters, and an `EventHint` whose `Err` is the captured error. Return the event to send it, or `nil` to drop it:

```go
cronitor.BeforeSend = func(event map[string]any, hint cronitor.EventHint) map[string]any {
	if extra, ok := event["extra"].(map[string]any); ok {
		delete(extra, "customer_note")
	}
	return event
}
```

A `BeforeSend` that panics, or returns what cannot be sent as an event, drops the event and logs a warning to `cronitor.Logger`; it never crashes the application.

The SDK's own log lines (`cronitor.Logger`) are never sent as events, even when `cronitor.Logger` writes to a logger with one of the logging integrations.

#### Testing

`cronitortest.NewServer(t)` points the package at a local endpoint for the length of a test, and `Events(t)` returns the events your code sent.

#### Errors inside `cronitor.Job`

When the function given to `cronitor.Job`, `cronitor.RunJob` or `cronitor.NewJob` returns an error or panics, the `fail` ping is sent first, then one unhandled error event bound to the same monitor and run series. For a returned error the event has the stack where the job was called; for a panic, the stack at the panic, with level `fatal`. The job waits up to 2 seconds for the event to be sent, then returns your error unchanged or panics again with the same value. A panic the job sent is not sent a second time, or waited for again, by a `cronitor.RecoverAndRepanic`, `cronitor.Middleware`, integration or `cronitor.Go` around the job. Without an ingest key nothing changes.

Auto-capture is on by default. Turn it off for every job or for one job:

```go
cronitor.CaptureExceptions = false

cronitor.Job("import-orders", importOrders, cronitor.WithCaptureExceptions(false))
```

An error is sent once: if your code passed it to `CaptureException` while the job ran, or an inner `cronitor.Job` captured it, it is not sent again when the job fails with it. Errors are matched by identity: pointers (such as the errors from `errors.New` and `fmt.Errorf`) by address, and other values only when they can be compared safely. An error of a struct type that holds a slice, map, function or interface is sent each time. Explicit `CaptureException` calls always send.

Errors and messages captured on the goroutine that runs a job are bound to its monitor and run automatically. Goroutines started inside the job are not: read the run with `cronitor.CurrentJob()` before you start them and pass it on:

```go
cronitor.Job("import-orders", func() (any, error) {
    key, series, _ := cronitor.CurrentJob()
    go func() {
        if err := importBatch(); err != nil {
            cronitor.CaptureException(err, cronitor.WithMonitor(key), cronitor.WithSeries(series))
        }
    }()
    return importOrders()
})
```

#### Managing Error Apps and Error Groups

Use `cronitor.ErrorApp` and `cronitor.ErrorGroup` with your REST API key (`cronitor.APIKey`):

```go
cronitor.APIKey = "apiKey123"

// Create and manage Error Apps
app, err := cronitor.CreateErrorApp("Billing API", nil)
data, err := app.Data()
fmt.Println(app.Key, data.GetString("ingest_key"), data.GetString("ingest_url"))

apps, err := cronitor.ListErrorApps(cronitor.ErrorAppListOptions{Page: 1, PageSize: 50})
_, err = app.Update(map[string]any{"name": "Payments API"})
_, err = app.RotateKey() // refreshes the ingest key in app.Data(); the old key stops working at once
err = app.Delete()

// Query and triage Error Groups
groups, err := cronitor.ListErrorGroups(cronitor.ErrorGroupListOptions{App: "app_0123456789abcdef", Status: "open", Env: "production"})
group := cronitor.NewErrorGroup("err_0123456789abcdef")
groupData, err := group.Data()
fmt.Println(groupData.GetString("title"))
_, err = group.Update("resolved", "production")

events, err := group.Events(cronitor.ErrorEventOptions{Env: "production", Limit: 25})
event, err := group.Event(events.GetString("data", "0", "event_id"))
```

`ListErrorApps` and `ListErrorGroups` return one page (default 50 rows). Set `AutoPaginate: true` to fetch every page. The API returns at most 200 rows in a page, so a larger `PageSize` is sent as 200. An unknown key gives an error that matches `cronitor.ErrErrorAppNotFound` or `cronitor.ErrErrorGroupNotFound`.

## Configuring Monitors

### YAML Configuration File

You can configure all of your monitors using a single YAML file. This can be version controlled and synced to Cronitor as part of a deployment or build process. For details on all of the attributes that can be set, see the [Monitor API](https://cronitor.io/docs/monitor-api) documentation.

```go
// your api keys can found here - https://cronitor.io/settings/api
cronitor.APIKey = "apiKey123"

config, err := cronitor.ReadConfig("./cronitor.yaml") // parse the yaml file of monitors

err = cronitor.ValidateConfig() // send monitors to Cronitor for configuration validation

err = cronitor.ApplyConfig() // sync the monitors from the config file to Cronitor

err = cronitor.GenerateConfig() // generate a new config file from the Cronitor API
```

The timeout value for `ValidateConfig`, `ApplyConfig` and `GenerateConfig` is 10 seconds by default. The value can be rewritten by setting the environment variable `CRONITOR_TIMEOUT` (in seconds). It can also be rewritten by assigning a value to `cronitor.Timeout`.

```go
cronitor.Timeout = 30 * time.Second
cronitor.ApplyConfig()
```

The `cronitor.yaml` file supports four top level keys: `jobs`, `checks`, `heartbeats` and `errors`. You can configure monitors under each key by defining [monitors](https://cronitor.io/docs/monitor-api#attributes). Monitors under `errors` have type `error`; their `error` object and `error.*` assertions are described in the [Errors API](https://cronitor.io/docs/errors-api#error-alerting-typeerror-monitors) documentation.

```yaml
jobs:
    nightly-database-backup:
        schedule: 0 0 * * *
        notify:
            - devops-alert-pagerduty
        assertions:
            - metric.duration < 5 minutes

    send-welcome-email:
        schedule: every 10 minutes
        assertions:
            - metric.count > 0
            - metric.duration < 30 seconds

checks:
    cronitor-homepage:
        request:
            url: https://cronitor.io
            regions:
                - us-east-1
                - eu-central-1
                - ap-northeast-1
        assertions:
            - response.code = 200
            - response.time < 2s

    cronitor-ping-api:
        request:
            url: https://cronitor.link/ping
        assertions:
            - response.body contains ok
            - response.time < .25s

heartbeats:
    production-deploy:
        notify:
            alerts: ['deploys-slack']
            events: true # send alert when the event occurs

errors:
    billing-errors:
        error: # which error events this monitor watches
            apps:
                - app_0123456789abcdef
            level: [error, fatal]
        assertions: # when it alerts
            - error.new = 0
            - error.group_count < 25 over 5 minutes
        notify:
            - devops-alert-pagerduty

```
#### Async Uploads
If you are working with large YAML files (300+ monitors), you may hit timeouts when trying to sync monitors in a single http request. This workload can be processed asynchronously by adding the key `async: true` to the config file. The request will immediately return a `batch_key`. If a `webhook_url` parameter is included, Cronitor will POST to that URL with the results of the background processing and will include the `batch_key` matching the one returned in the initial response.

### PutMonitors

You can also create and update monitors by calling `cronitor.PutMonitors`. For details on all of the attributes that can be set see the Monitor API [documentation](https://cronitor.io/docs/monitor-api#attributes).

```go
monitors, err := cronitor.PutMonitors([]map[string]any{
    {
        "type":     "job",
        "key":      "send-customer-invoices",
        "schedule": "0 0 * * *",
        "assertions": []string{
            "metric.duration < 5 min",
        },
        "notify": []string{"devops-alerts-slack"},
    },
    {
        "type":     "check",
        "key":      "Cronitor Homepage",
        "schedule": "every 45 seconds",
        "request": map[string]any{
            "url": "https://cronitor.io",
        },
        "assertions": []string{
            "response.code = 200",
            "response.time < 600ms",
        },
    },
}, cronitor.PutOptions{})
```

Pass `cronitor.PutOptions{Rollback: true}` to validate the monitors without saving them. A `400` response is returned as a `*cronitor.APIValidationError`. `cronitor.PutMonitorsYAML` accepts a document in the `cronitor.yaml` shape (`jobs`, `checks`, `heartbeats`, `errors`) and `cronitor.AsYAML` downloads all of your monitors as YAML.

### Listing and Inspecting Monitors

You can fetch multiple monitors using `cronitor.ListMonitors` with optional filtering and pagination:

```go
// Fetch specific monitors by key
monitors, err := cronitor.ListMonitors(cronitor.ListOptions{Keys: []string{"backup-job", "health-check", "send-invoices"}})

// Fetch all monitors (first page, 100 results by default)
monitors, err = cronitor.ListMonitors(cronitor.ListOptions{})

// Fetch monitors with filters
monitors, err = cronitor.ListMonitors(cronitor.ListOptions{Type: "check", State: "failing"})

// Fetch a specific page
monitors, err = cronitor.ListMonitors(cronitor.ListOptions{Type: "job", Page: 2, PageSize: 50})

// Fetch all pages automatically
monitors, err = cronitor.ListMonitors(cronitor.ListOptions{Type: "job", AutoPaginate: true})

// Search monitors
monitors, err = cronitor.ListMonitors(cronitor.ListOptions{Search: "backup"})
```

After fetching a monitor, access its data with `Data()` (cached after the first call; `Fetch()` always hits the API). The result is a `cronitor.MonitorData`, a plain `map[string]any` with typed accessors for common fields and `Get` for nested values:

```go
// Fetch an existing monitor
monitor := cronitor.NewMonitor("send-invoices")
data, err := monitor.Data()
if err != nil {
    // errors.Is(err, cronitor.ErrMonitorNotFound) when the key is unknown
}

// Access monitor attributes
fmt.Println(data.Name())
fmt.Println(data.Type())
fmt.Println(data.Schedule())

// Access nested data
fmt.Println(data.GetString("attributes", "code"))
if stamp, ok := data.Get("latest_event", "stamp"); ok {
    fmt.Println(stamp, data.GetString("latest_event", "event"))
}

// Pretty print the entire monitor as JSON
fmt.Println(data)
```

### Pausing, Resetting, and Deleting

```go
monitor := cronitor.NewMonitor("heartbeat-monitor")

monitor.Pause(24) // pause alerting for 24 hours
monitor.Unpause() // alias for Pause(0)
monitor.OK()      // manually reset to a passing state alias for monitor.Ping(cronitor.PingOptions{State: cronitor.StateOK})
monitor.Delete()  // destroy the monitor
```

### Errors

Every error returned by the package wraps one of the sentinels `cronitor.ErrMonitorNotFound`, `cronitor.ErrErrorAppNotFound`, `cronitor.ErrErrorGroupNotFound`, `cronitor.ErrConfigValidation`, `cronitor.ErrAPIValidation`, `cronitor.ErrAuthentication` and `cronitor.ErrAPI`, so they can be checked with `errors.Is`. The concrete types `*cronitor.MonitorNotFoundError`, `*cronitor.ErrorAppNotFoundError`, `*cronitor.ErrorGroupNotFoundError`, `*cronitor.ConfigValidationError`, `*cronitor.APIValidationError`, `*cronitor.AuthenticationError` and `*cronitor.APIError` carry details (key, HTTP status code, response body) and can be extracted with `errors.As`.

## Package Configuration

The package needs to be configured with your account's `API key` (for pings and the REST API), which is available on the [account settings](https://cronitor.io/settings) page. Pings alone also work with the ingest key of an Error App in place of the API key. You can also optionally specify an `APIVersion` and an `Environment`. If not provided, your account default is used. These can also be supplied using the environment variables `CRONITOR_API_KEY`, `CRONITOR_API_VERSION`, `CRONITOR_ENVIRONMENT`.

```go
// your api keys can found here - https://cronitor.io/settings
cronitor.APIKey = "apiKey123"
cronitor.APIVersion = "2020-10-01"
cronitor.Environment = "cluster_1_prod"
cronitor.IngestKey = "<ingest_key>"
cronitor.Release = "2.4.1"
```

| Setting                       | Environment variable      | Default                          |
|-------------------------------|---------------------------|----------------------------------|
| `cronitor.APIKey`             | `CRONITOR_API_KEY`        |                                  |
| `cronitor.APIVersion`         | `CRONITOR_API_VERSION`    |                                  |
| `cronitor.Environment`        | `CRONITOR_ENVIRONMENT`    |                                  |
| `cronitor.Timeout`            | `CRONITOR_TIMEOUT`        | `10s` (REST API calls)           |
| `cronitor.ConfigPath`         | `CRONITOR_CONFIG`         |                                  |
| `cronitor.IngestKey`          | `CRONITOR_INGEST_KEY`     |                                  |
| `cronitor.IngestURL`          | `CRONITOR_INGEST_URL`     | `https://ingest.monitor.io`      |
| `cronitor.IngestTimeout`      | `CRONITOR_INGEST_TIMEOUT` | `5s` (every ping and error event) |
| `cronitor.Release`            | `CRONITOR_RELEASE`        |                                  |
| `cronitor.CaptureExceptions`  |                           | `true`                           |
| `cronitor.PanicFlushTimeout`  |                           | `2s`                             |
| `cronitor.SendDefaultPII`     |                           | `false`                          |
| `cronitor.MaxBreadcrumbs`     |                           | `100`                            |
| `cronitor.BeforeSend`         |                           | `nil`                            |
| `cronitor.MonitorAPIURL`      |                           | `https://monitor.io/api/monitors` |
| `cronitor.Logger`             |                           | `log.New(os.Stderr, "cronitor: ", log.LstdFlags)` |

- `cronitor.IngestKey`: the ingest key of an Error App. Errors and messages are captured only when it is set. It is a bare key: a URL or a DSN is not accepted. Pings are sent with it when no API key is set.
- `cronitor.IngestURL`: the one host that telemetry pings and error events are sent to. EU accounts set it to `https://eu.ingest.monitor.io` (`https://eu.cronitor.link` still works and is treated the same). A value without a scheme gets `https://`, and a path in the URL is kept. Pings go to `/p/<key>/<monitor>`, where the key is the API key or, without one, the ingest key, and error events to `/e` under this URL. The REST API (`https://monitor.io/api`) is not affected: its requests go to that one host, with no fallback.
- `cronitor.IngestTimeout`: the time allowed for each request to the ingest host, that is every telemetry ping and every error event. A value that is not a positive number gives 5 seconds.
- `cronitor.Timeout`: the time allowed for calls to the REST API. It does not apply to pings or error events.
- `cronitor.Release`: sent as the release of captured events.
- `cronitor.CaptureExceptions`: whether `cronitor.Job` sends an error event when the job fails.
- `cronitor.PanicFlushTimeout`: how long a panic that is raised again (`RecoverAndRepanic`, `Go`, `Middleware`, the framework integrations) waits for its event. `0` turns the wait off. See [Web frameworks](#web-frameworks).
- `cronitor.SendDefaultPII`: whether events carry cookies, client addresses and the values of query parameters. See [Personal data](#personal-data).
- `cronitor.MaxBreadcrumbs`: how many breadcrumbs each scope keeps.
- `cronitor.BeforeSend`: a function that changes or drops each event before it is sent. See [Personal data](#personal-data).
- `cronitor.MonitorAPIURL`: the Monitor API. Error App and Error Group calls use the same URL without its last path segment (`https://monitor.io/api`).

Environment variables are read when the package is initialised; call `cronitor.LoadEnv()` to re-read them. Requests that fail with a connection error or a `5xx` response are retried up to 3 times with exponential backoff. A ping or an error event that one of Cronitor's ingest hosts does not answer is the exception: it goes to the next host instead, as follows.

A ping or an error event that gets no HTTP response from Cronitor's first ingest host (it cannot be reached, or does not answer within `cronitor.IngestTimeout`) is sent at once to the next one: `https://ingest.monitor.io`, then `https://cronitor.link`, then `https://monitor.io`. With an EU `cronitor.IngestURL` the order is `https://eu.ingest.monitor.io`, then `https://eu.cronitor.link`, and nothing is sent to a US host. When a later host answers, requests go to that host first for 5 minutes, and to the others when it does not answer. Each host gets the request once: with every host unreachable, a ping or an error event costs one request to each and fails after at most `cronitor.IngestTimeout` for each. Any HTTP response, whatever its status, ends the search. Any other `cronitor.IngestURL`, such as a proxy, is the only host requests are sent to, and a connection error is retried on it.

## Upgrading to 2.0

Version 2.0 adds error tracking and has these breaking changes for code written against 1.x:

- **The module path is `github.com/cronitorio/cronitor-go/v2`.** Go needs the `/v2` suffix for a major version. Run `go get github.com/cronitorio/cronitor-go/v2` and change `import "github.com/cronitorio/cronitor-go"` to `import "github.com/cronitorio/cronitor-go/v2"`. The package name is still `cronitor`, so the rest of your code compiles as it is.
- **`cronitor.PingURL` and `cronitor.DefaultPingURL` are removed.** Telemetry pings and error events both go to `cronitor.IngestURL` (`CRONITOR_INGEST_URL`), which defaults to `https://ingest.monitor.io`; pings are sent to `{IngestURL}/p/<api_key>/<monitor>`. If you set a custom ping host, set `cronitor.IngestURL` to the host without `/p`. EU accounts use `cronitor.IngestURL = "https://eu.ingest.monitor.io"`. Code that sets `cronitor.PingURL` does not compile.
- **`cronitor.DefaultPingTimeout` is removed.** Pings use `cronitor.IngestTimeout` (`CRONITOR_INGEST_TIMEOUT`, in seconds), which defaults to 5 seconds (`cronitor.DefaultIngestTimeout`) and applies to pings and error events. `cronitor.Timeout` (`CRONITOR_TIMEOUT`) is unchanged and applies to calls to the Cronitor REST API. This includes `Monitor.Pause` and `Unpause`, which used the 5 second ping timeout in 1.x.
- **Errors returned by `Ping` do not contain the API key.** The URL inside the wrapped `*url.Error` shows `<api_key>` in its place.
- **A failed job waits up to 2 seconds for its error event.** With `cronitor.IngestKey` set, a function run by `cronitor.Job`, `cronitor.NewJob` or `cronitor.RunJob` that returns an error or panics sends an error event after the `fail` ping and waits up to 2 seconds for it to be sent before returning the error or panicking again. Turn it off with `cronitor.CaptureExceptions = false` or `cronitor.WithCaptureExceptions(false)`.
- **A nil `cronitor.Logger` is silent.** Setting `cronitor.Logger = nil` discards the package's messages. In 1.x the package panicked on the next message.

Nothing else changes until you set `cronitor.IngestKey` (`CRONITOR_INGEST_KEY`): without it no error events are sent and no background goroutine is started.

## Roadmap

- Integrations with popular cron libraries such as [robfig/cron](https://github.com/robfig/cron), so scheduled functions can be monitored automatically.

## Contributing

Pull requests and features are happily considered! By participating in this project you agree to abide by the [Code of Conduct](http://contributor-covenant.org/version/2/0).

### To contribute

Fork, then clone the repo:

    git clone git@github.com:your-username/cronitor-go.git

Make sure the tests pass:

    go test ./...

**Optional:** Run integration tests against the real Cronitor API:

    export CRONITOR_TEST_API_KEY=your_api_key_here
    go test -run Integration -v ./...

Make your change. Add tests for your change. Make the tests pass:

    gofmt -l .
    go vet ./...
    go test ./...

Push to your fork and [submit a pull request](https://github.com/cronitorio/cronitor-go/compare/)
