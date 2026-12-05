package cronitor

import (
	"bytes"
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
}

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
