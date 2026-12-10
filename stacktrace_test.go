package cronitor

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

//go:noinline
func stackOuter() []frame { return stackInner() }

//go:noinline
func stackInner() []frame {
	return currentStack().frames()
}

//go:noinline
func stackRecurse(depth int) []frame {
	if depth == 0 {
		return currentStack().frames()
	}
	return stackRecurse(depth - 1)
}

func TestStackIsOldestFirstWithoutSDKAndRuntimeFrames(t *testing.T) {
	frames := stackOuter()
	if len(frames) < 3 {
		t.Fatalf("expected the test's frames, got %d", len(frames))
	}
	inner, outer := frames[len(frames)-1], frames[len(frames)-2]
	if inner.Function != "stackInner" || outer.Function != "stackOuter" {
		t.Fatalf("the capture site should be last and its caller before it, got %q after %q", inner.Function, outer.Function)
	}
	if inner.Module != "github.com/cronitorio/cronitor-go/v2" || inner.Filename != "github.com/cronitorio/cronitor-go/v2/stacktrace_test.go" {
		t.Errorf("unexpected module %q and filename %q", inner.Module, inner.Filename)
	}
	if !filepath.IsAbs(inner.AbsPath) || filepath.Base(inner.AbsPath) != "stacktrace_test.go" || inner.Lineno == 0 || !inner.InApp {
		t.Errorf("unexpected frame %+v", inner)
	}
	if !strings.Contains(inner.ContextLine, "currentStack().frames()") || len(inner.PreContext) != 5 || len(inner.PostContext) != 5 {
		t.Errorf("expected the source line with 5 lines each side, got %q %d %d", inner.ContextLine, len(inner.PreContext), len(inner.PostContext))
	}
	for _, fr := range frames {
		if fr.Module == "runtime" || fr.Function == "currentStack" || strings.HasPrefix(fr.Function, "callStack.") {
			t.Errorf("runtime and SDK frames must be left out, got %s.%s", fr.Module, fr.Function)
		}
		if fr.Module == "testing" && fr.InApp {
			t.Errorf("standard library frame %s.%s must not be in_app", fr.Module, fr.Function)
		}
	}
}

func TestDeepStackKeepsBothEnds(t *testing.T) {
	frames := stackRecurse(400)
	if len(frames) != maxFrames {
		t.Fatalf("want %d frames, got %d", maxFrames, len(frames))
	}
	if frames[0].Module != "testing" || frames[len(frames)-1].Function != "stackRecurse" {
		t.Errorf("the oldest and the newest frames should be kept, got %s.%s ... %s", frames[0].Module, frames[0].Function, frames[len(frames)-1].Function)
	}
}

func TestSplitFunction(t *testing.T) {
	cases := map[string][2]string{
		"main.main": {"main", "main"},
		"github.com/acme/app/jobs.(*Runner).Run.func1":     {"github.com/acme/app/jobs", "(*Runner).Run.func1"},
		"gopkg.in/yaml%2ev3.Marshal":                       {"gopkg.in/yaml.v3", "Marshal"},
		"github.com/cronitorio/cronitor-go/v2.RunJob[...]": {"github.com/cronitorio/cronitor-go/v2", "RunJob[...]"},
		"weird": {"", "weird"},
	}
	for name, want := range cases {
		if pkg, fn := splitFunction(name); pkg != want[0] || fn != want[1] {
			t.Errorf("%s: want %q %q, got %q %q", name, want[0], want[1], pkg, fn)
		}
	}
}

func TestInAppRules(t *testing.T) {
	saved := stdlibDir
	t.Cleanup(func() { stdlibDir = saved })

	stdlibDir = "/usr/local/go/src/"
	cases := []struct {
		file, pkg string
		want      bool
	}{
		{"/srv/app/jobs/nightly.go", "github.com/acme/app/jobs", true},
		{"/srv/app/main.go", "main", true},
		{"/usr/local/go/src/net/http/server.go", "net/http", false},
		{"/home/u/go/pkg/mod/github.com/lib/pq@v1.10.9/conn.go", "github.com/lib/pq", false},
		{"/srv/app/vendor/github.com/lib/pq/conn.go", "github.com/acme/app/vendor/github.com/lib/pq", false},
	}
	for _, c := range cases {
		if got := inApp(c.file, c.pkg); got != c.want {
			t.Errorf("%s (%s): want in_app %v, got %v", c.file, c.pkg, c.want, got)
		}
	}

	stdlibDir = ""
	trimmed := []struct {
		file, pkg string
		want      bool
	}{
		{"net/http/server.go", "net/http", false},
		{"runtime/debug/stack.go", "runtime/debug", false},
		{"github.com/acme/app/jobs/nightly.go", "github.com/acme/app/jobs", true},
		{"github.com/acme/app/main.go", "main", true},
		{"github.com/lib/pq@v1.10.9/conn.go", "github.com/lib/pq", false},
	}
	for _, c := range trimmed {
		if got := inApp(c.file, c.pkg); got != c.want {
			t.Errorf("-trimpath %s (%s): want in_app %v, got %v", c.file, c.pkg, c.want, got)
		}
	}
}

func TestSourceContextIsCappedAndOptional(t *testing.T) {
	path := filepath.Join(t.TempDir(), "long.go")
	content := "package x\n" + strings.Repeat("é", 3000) + "\nlast\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := sourceCache{}
	pre, line, post := cache.context(path, 2)
	if len([]rune(line)) != maxLineLength || len(pre) != 1 || pre[0] != "package x" || len(post) != 1 || post[0] != "last" {
		t.Errorf("want a 1000 character line with its neighbours, got %d chars, %q, %q", len([]rune(line)), pre, post)
	}
	if pre, line, post := cache.context(filepath.Join(t.TempDir(), "missing.go"), 1); line != "" || pre != nil || post != nil {
		t.Error("an unreadable file gives no source context")
	}
	if _, line, _ := cache.context(path, 99); line != "" {
		t.Error("a line past the end of the file gives no source context")
	}
}

// A closure of an SDK function that the compiler inlined into the
// application, such as the handler Middleware returns, is named after the
// application's function. It is still a frame of the SDK.
func TestClosuresInlinedIntoTheApplicationAreOwnFrames(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	dir := path.Dir(file)
	inlined := runtime.Frame{Function: "main.main.Middleware.func22", File: dir + "/http.go", Line: 100}
	handler := runtime.Frame{Function: "main.explode", File: "/srv/app/main.go", Line: 7}
	ownTest := runtime.Frame{Function: "main.TestExplode", File: dir + "/http_test.go", Line: 9}
	if !isOwnFrame(inlined) || isOwnFrame(handler) || isOwnFrame(ownTest) {
		t.Errorf("own frames: inlined closure %v, application %v, test file %v; want true, false, false",
			isOwnFrame(inlined), isOwnFrame(handler), isOwnFrame(ownTest))
	}
	frames := toFrames([]runtime.Frame{handler, inlined, {Function: "net/http.HandlerFunc.ServeHTTP", File: "/go/src/net/http/server.go", Line: 1}})
	if len(frames) != 2 || frames[1].Function != "explode" {
		t.Errorf("frames sent: %+v", frames)
	}
	// A panic the inlined closure raised again is not where the panic started.
	all := []runtime.Frame{{Function: "runtime.gopanic"}, inlined, {Function: "runtime.gopanic"}, handler}
	if site := panicSite(all); site != 3 {
		t.Errorf("panic site is frame %d, want the application's", site)
	}
}

// The stack given with WithStackTrace is text, and the files it names are
// read for the source lines around each frame. Only Go source files are:
// text that names another file does not put that file in an event.
func TestStackTraceTextNamesOnlyGoFilesToRead(t *testing.T) {
	srv := captureServer(t)
	dir := t.TempDir()
	content := "line one\nSECRET_KEY=file-secret-1\nline three\n"
	for _, name := range []string{"handler.go", "secret.env", "id_rsa.pem", "notes.go.txt", "noextension"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.go"), 0o700); err != nil {
		t.Fatal(err)
	}
	trace := "goroutine 7 [running]:\n"
	for _, name := range []string{"handler.go", "secret.env", "id_rsa.pem", "notes.go.txt", "noextension", "dir.go"} {
		trace += "main.serve(...)\n\t" + filepath.Join(dir, name) + ":2 +0x1d\n"
	}
	CapturePanic("boom", WithStackTrace([]byte(trace)))

	frames := valueFrames(sentExceptions(t, onlyEvent(t, srv))[0])
	if len(frames) != 6 {
		t.Fatalf("got %d frames", len(frames))
	}
	for _, raw := range frames {
		fr := raw.(map[string]any)
		name := filepath.Base(fr["abs_path"].(string))
		if hasSource := fr["context_line"] != nil || fr["pre_context"] != nil || fr["post_context"] != nil; hasSource != (name == "handler.go") {
			t.Errorf("%s: source lines sent: %v (%v)", name, hasSource, fr["context_line"])
		}
	}
}
