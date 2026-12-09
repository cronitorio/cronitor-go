package cronitor

import (
	"bytes"
	"reflect"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
)

// jobRun is one running invocation of a monitored job. Captures made on the
// goroutine that runs it are bound to its monitor, series and environment.
type jobRun struct {
	monitor string
	series  string
	env     string
	// captured holds the values captured on this goroutine while the run was
	// active, newest last, so the job does not send them a second time.
	captured []any
}

// maxCapturedPerRun bounds jobRun.captured; the oldest entries go first.
const maxCapturedPerRun = 100

// Go has no goroutine-local storage, so running jobs are kept per goroutine
// id. The id is only looked up while at least one job is running.
var (
	runsMu      sync.Mutex
	runsByGID   = map[uint64][]*jobRun{}
	runningJobs atomic.Int64
)

// goroutineID is the id of the calling goroutine, read from the first line
// of its stack trace ("goroutine 18 [running]:"), or 0 if it cannot be read.
func goroutineID() uint64 {
	var buf [64]byte
	line := bytes.TrimPrefix(buf[:runtime.Stack(buf[:], false)], []byte("goroutine "))
	end := bytes.IndexByte(line, ' ')
	if end < 0 {
		return 0
	}
	id, err := strconv.ParseUint(string(line[:end]), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// bindRun makes run the innermost job of the calling goroutine until the
// returned function is called.
func bindRun(run *jobRun) (unbind func()) {
	gid := goroutineID()
	if gid == 0 {
		return func() {}
	}
	runsMu.Lock()
	runsByGID[gid] = append(runsByGID[gid], run)
	runsMu.Unlock()
	runningJobs.Add(1)

	return func() {
		runsMu.Lock()
		runs := runsByGID[gid]
		for i := len(runs) - 1; i >= 0; i-- {
			if runs[i] == run {
				runs = append(runs[:i:i], runs[i+1:]...)
				break
			}
		}
		if len(runs) == 0 {
			delete(runsByGID, gid)
		} else {
			runsByGID[gid] = runs
		}
		runsMu.Unlock()
		runningJobs.Add(-1)
	}
}

// currentRuns returns the jobs running on the calling goroutine, outermost
// first.
func currentRuns() []*jobRun {
	if runningJobs.Load() == 0 {
		return nil
	}
	gid := goroutineID()
	runsMu.Lock()
	defer runsMu.Unlock()
	runs := runsByGID[gid]
	out := make([]*jobRun, len(runs))
	copy(out, runs)
	return out
}

// currentRun is the innermost job running on the calling goroutine, or nil.
func currentRun() *jobRun {
	if runs := currentRuns(); len(runs) > 0 {
		return runs[len(runs)-1]
	}
	return nil
}

// markCaptured records that err was sent, in every job running on the calling
// goroutine.
func markCaptured(err error) {
	key, ok := identity(capturedValue(err))
	if !ok {
		return
	}
	runs := currentRuns()
	if len(runs) == 0 {
		return
	}
	runsMu.Lock()
	defer runsMu.Unlock()
	for _, run := range runs {
		if len(run.captured) >= maxCapturedPerRun {
			run.captured = run.captured[1:]
		}
		run.captured = append(run.captured, key)
	}
}

// wasCaptured reports whether err was sent while run was active.
func wasCaptured(run *jobRun, err error) bool {
	key, ok := identity(capturedValue(err))
	if run == nil || !ok {
		return false
	}
	runsMu.Lock()
	defer runsMu.Unlock()
	for _, seen := range run.captured {
		if seen == key {
			return true
		}
	}
	return false
}

// capturedValue is the value that identifies a captured error: the panic
// value for a panic, otherwise the error itself.
func capturedValue(err error) any {
	if p, ok := err.(panicError); ok {
		return p.value
	}
	return err
}

// identity returns v when == on it can never panic: its dynamic type holds
// no interface, map, slice or func, so two errors of that type compare
// without looking inside other values. Pointers compare by address.
func identity(v any) (any, bool) {
	if v == nil || !safelyComparable(reflect.TypeOf(v)) {
		return nil, false
	}
	return v, true
}

func safelyComparable(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Interface, reflect.Map, reflect.Slice, reflect.Func:
		return false
	case reflect.Array:
		return safelyComparable(t.Elem())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if !safelyComparable(t.Field(i).Type) {
				return false
			}
		}
	}
	return true
}

// CurrentJob returns the monitor key and run series of the job running on
// the calling goroutine. Captures made on that goroutine are bound to it
// automatically; pass the two values with WithMonitor and WithSeries to
// captures made on goroutines the job starts. ok is false outside a job, and
// in a job that started while IngestKey was not set.
func CurrentJob() (key, series string, ok bool) {
	if run := currentRun(); run != nil {
		return run.monitor, run.series, true
	}
	return "", "", false
}

// Goroutines writing one of this SDK's log lines, by id.
var (
	sdkLogMu   sync.Mutex
	sdkLogGIDs = map[uint64]int{}
	sdkLogging atomic.Int64
)

// markSDKLog marks the calling goroutine as writing an SDK log line until
// the returned function is called.
func markSDKLog() (unmark func()) {
	gid := goroutineID()
	sdkLogMu.Lock()
	sdkLogGIDs[gid]++
	sdkLogMu.Unlock()
	sdkLogging.Add(1)
	return func() {
		sdkLogMu.Lock()
		if sdkLogGIDs[gid]--; sdkLogGIDs[gid] <= 0 {
			delete(sdkLogGIDs, gid)
		}
		sdkLogMu.Unlock()
		sdkLogging.Add(-1)
	}
}

func writingSDKLog() bool {
	if sdkLogging.Load() == 0 {
		return false
	}
	gid := goroutineID()
	sdkLogMu.Lock()
	defer sdkLogMu.Unlock()
	return sdkLogGIDs[gid] > 0
}

// creatorGoroutineID is the id of the goroutine that started the calling
// one, read from the "created by ... in goroutine N" line that ends its
// stack trace, or 0.
func creatorGoroutineID() uint64 {
	buf := make([]byte, 4096)
	for {
		n := runtime.Stack(buf, false)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		if len(buf) >= 1<<20 {
			return 0
		}
		buf = make([]byte, 2*len(buf))
	}
	at := bytes.LastIndex(buf, []byte(" in goroutine "))
	if at < 0 || !bytes.Contains(buf[bytes.LastIndexByte(buf[:at], '\n')+1:at], []byte("created by ")) {
		return 0
	}
	digits := buf[at+len(" in goroutine "):]
	if end := bytes.IndexByte(digits, '\n'); end >= 0 {
		digits = digits[:end]
	}
	id, err := strconv.ParseUint(string(bytes.TrimSpace(digits)), 10, 64)
	if err != nil {
		return 0
	}
	return id
}
