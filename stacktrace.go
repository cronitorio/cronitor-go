package cronitor

import (
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
)

const (
	maxFrames      = 100
	maxLineLength  = 1000
	contextLines   = 5
	maxStackDepth  = 8192
	maxSourceBytes = 2 << 20
)

var (
	// ownPackage is the import path of this package.
	ownPackage = reflect.TypeOf(event{}).PkgPath()
	// stdlibDir is the directory of the standard library sources this binary
	// was built from, with a trailing slash. It is empty in a -trimpath build.
	stdlibDir = findStdlibDir()
	// mainModule is the path of the main module, when the binary records it.
	mainModule = findMainModule()
)

func findStdlibDir() string {
	file, _ := runtime.FuncForPC(reflect.ValueOf(runtime.Callers).Pointer()).FileLine(0)
	dir := path.Dir(path.Dir(file))
	if dir == "." || dir == "/" {
		return ""
	}
	return dir + "/"
}

func findMainModule() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Path
	}
	return ""
}

// callStack is the program counters of a goroutine's stack, newest call first.
type callStack []uintptr

// currentStack returns the stack of the calling goroutine.
func currentStack() callStack {
	pcs := make([]uintptr, 64)
	for {
		n := runtime.Callers(1, pcs)
		if n < len(pcs) || len(pcs) >= maxStackDepth {
			return pcs[:n]
		}
		pcs = make([]uintptr, 2*len(pcs))
	}
}

// each calls visit for every function on the stack, newest first.
func (s callStack) each(visit func(runtime.Frame)) {
	if len(s) == 0 {
		return
	}
	frames := runtime.CallersFrames(s)
	for {
		fr, more := frames.Next()
		if fr.Function != "" {
			visit(fr)
		}
		if !more {
			return
		}
	}
}

// frames returns the stack oldest call first, without the frames of this
// SDK and its integrations and without the frames of package runtime. A
// stack taken while a panic unwinds starts where the first panic happened.
// A stack deeper than maxFrames keeps both ends.
func (s callStack) frames() []frame {
	var all []runtime.Frame
	s.each(func(fr runtime.Frame) { all = append(all, fr) })
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Function == "runtime.gopanic" {
			all = all[i+1:]
			break
		}
	}
	var kept []runtime.Frame
	for _, fr := range all {
		pkg, _ := splitFunction(fr.Function)
		if pkg == "runtime" || (isOwnPackage(pkg) && !strings.HasSuffix(fr.File, "_test.go")) {
			continue
		}
		kept = append(kept, fr)
	}
	if len(kept) > maxFrames {
		half := maxFrames / 2
		kept = append(kept[:half:half], kept[len(kept)-half:]...)
	}

	sources := sourceCache{}
	out := make([]frame, 0, len(kept))
	for i := len(kept) - 1; i >= 0; i-- {
		fr := kept[i]
		pkg, fn := splitFunction(fr.Function)
		filename := path.Base(fr.File)
		if pkg != "" {
			filename = pkg + "/" + filename
		}
		pre, line, post := sources.context(fr.File, fr.Line)
		out = append(out, frame{
			Filename:    filename,
			AbsPath:     fr.File,
			Function:    fn,
			Module:      pkg,
			Lineno:      fr.Line,
			ContextLine: line,
			PreContext:  pre,
			PostContext: post,
			InApp:       inApp(fr.File, pkg),
		})
	}
	return out
}

// ownModule is the import path prefix of this SDK's packages and of its
// integration modules.
var ownModule = strings.TrimSuffix(ownPackage, "/v2") + "/"

func isOwnPackage(pkg string) bool {
	return pkg == ownPackage || strings.HasPrefix(pkg, ownModule)
}

// errorStack is the stack an error recorded where it was created, for
// errors that carry one: a StackTrace or Callers method returning program
// counters, as errors from github.com/pkg/errors and
// github.com/go-errors/errors have. A method that panics gives none.
func errorStack(err error) (stack callStack) {
	defer func() {
		if recover() != nil {
			stack = nil
		}
	}()
	if e, ok := err.(interface{ Callers() []uintptr }); ok {
		return callStack(e.Callers())
	}
	method := reflect.ValueOf(err).MethodByName("StackTrace")
	if !method.IsValid() || method.Type().NumIn() != 0 || method.Type().NumOut() != 1 {
		return nil
	}
	out := method.Type().Out(0)
	if out.Kind() != reflect.Slice || out.Elem().Kind() != reflect.Uintptr {
		return nil
	}
	pcs := method.Call(nil)[0]
	stack = make(callStack, pcs.Len())
	for i := range stack {
		stack[i] = uintptr(pcs.Index(i).Uint())
	}
	return stack
}

// splitFunction splits a runtime function name such as
// "github.com/acme/app/jobs.(*Runner).Run" into its package import path and
// the function name within the package.
func splitFunction(name string) (pkg, fn string) {
	slash := strings.LastIndex(name, "/")
	dot := strings.Index(name[slash+1:], ".")
	if dot < 0 {
		return "", name
	}
	dot += slash + 1
	// The linker writes a dot in the last element of an import path as %2e.
	return strings.ReplaceAll(name[:dot], "%2e", "."), name[dot+1:]
}

// inApp reports whether a frame belongs to the application: not the standard
// library, not a module from the module cache and not a vendored package.
func inApp(file, pkg string) bool {
	if strings.Contains(file, "/pkg/mod/") || strings.Contains(path.Dir(file), "@v") {
		return false
	}
	if strings.Contains("/"+pkg+"/", "/vendor/") {
		return false
	}
	if stdlibDir != "" {
		return !strings.HasPrefix(file, stdlibDir)
	}
	// In a -trimpath build a standard library file is "<import path>/<name>".
	first, _, _ := strings.Cut(pkg, "/")
	if strings.Contains(first, ".") || file != pkg+"/"+path.Base(file) {
		return true
	}
	return mainModule != "" && (pkg == mainModule || strings.HasPrefix(pkg, mainModule+"/"))
}

// sourceCache holds the lines of the source files read for one stack.
type sourceCache map[string][]string

// context returns the source line at lineno with up to contextLines lines
// before and after it. All three are empty when the file cannot be read.
func (c sourceCache) context(file string, lineno int) (pre []string, line string, post []string) {
	lines, seen := c[file]
	if !seen {
		lines = readSourceLines(file)
		c[file] = lines
	}
	if lineno < 1 || lineno > len(lines) {
		return nil, "", nil
	}
	clip := func(from, to int) []string {
		if from >= to {
			return nil
		}
		out := make([]string, 0, to-from)
		for _, l := range lines[from:to] {
			out = append(out, truncate(l, maxLineLength))
		}
		return out
	}
	index := lineno - 1
	return clip(max(0, index-contextLines), index), truncate(lines[index], maxLineLength), clip(index+1, min(len(lines), index+1+contextLines))
}

func readSourceLines(file string) []string {
	if !filepath.IsAbs(file) {
		return nil
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSourceBytes {
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

// truncate cuts s to at most limit characters.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	count := 0
	for i := range s {
		if count == limit {
			return s[:i]
		}
		count++
	}
	return s
}
