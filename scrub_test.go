package cronitor

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestScrubText(t *testing.T) {
	for in, want := range map[string]string{
		// Bearer and Basic tokens.
		"upstream said 401 for Bearer abc.def-123":   "upstream said 401 for Bearer " + filtered,
		"sent basic dXNlcjpwYXNz, got 403":           "sent basic " + filtered + ", got 403",
		"Authorization: Bearer abc.def":              "Authorization: Bearer " + filtered,
		"Authorization: token ghp_abc123 was denied": "Authorization: token " + filtered,
		"Proxy-Authorization: opaque-value-1":        "Proxy-Authorization: " + filtered,
		`curl -H "Authorization: Bearer abc" x`:      `curl -H "Authorization: Bearer ` + filtered + `" x`,
		"token: Bearer abc":                          "token: Bearer " + filtered,
		// URL userinfo.
		"dial postgres://app:hunter2@db.internal:5432/shop failed": "dial postgres://" + filtered + "@db.internal:5432/shop failed",
		"clone ssh://git@example.com/a.git, then https://x:y@h/":   "clone ssh://" + filtered + "@example.com/a.git, then https://" + filtered + "@h/",
		// name=value and name: value.
		"token=abc123 rejected":                     "token=" + filtered + " rejected",
		"fetch failed: token=abc123":                "fetch failed: token=" + filtered,
		"password: hunter2, user: ada":              "password: " + filtered + ", user: ada",
		"login with password = 'two words' failed":  "login with password = '" + filtered + "' failed",
		`body {"api_key": "k-1", "plan": "pro"}`:    `body {"api_key": "` + filtered + `", "plan": "pro"}`,
		`body "{\"clientSecret\":\"s-1\",\"n\":1}"`: `body "{\"clientSecret\":\"` + filtered + `\",\"n\":1}"`,
		`secret="a \"quoted\" one" next`:            `secret="` + filtered + `" next`,
		"DB_PASSWORD=hunter2 accessToken=abc X-Api-Key: k-2 user.otp=123456": "DB_PASSWORD=" + filtered + " accessToken=" + filtered +
			" X-Api-Key: " + filtered + " user.otp=" + filtered,
		`Get "https://api.example.com/v1?api_key=k-3&page=2&key=k-4": context deadline exceeded`: `Get "https://api.example.com/v1?api_key=` + filtered +
			`&page=2&key=` + filtered + `": context deadline exceeded`,
		"private_key=\"-----BEGIN KEY-----\nMIIE\n-----END KEY-----\" loaded": "private_key=\"" + filtered + "\" loaded",
		"password='unterminated value":                                        "password='" + filtered + " value",
		"pin=1234&ssn=078-05-1120":                                            "pin=" + filtered + "&ssn=" + filtered,
		// Already scrubbed text stays as it is.
		"token=" + filtered + " https://" + filtered + "@h/ Bearer " + filtered + "\nAuthorization: Bearer " + filtered: "token=" + filtered + " https://" + filtered + "@h/ Bearer " + filtered + "\nAuthorization: Bearer " + filtered,
		// A path is no name: this is how the os package words its errors.
		"open /run/secrets/token: permission denied": "open /run/secrets/token: permission denied",
	} {
		if got := scrubText(in); got != want {
			t.Errorf("scrubText(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

// What is no credential stays: words that only contain a credential name,
// status and error codes, e-mail addresses, times and plain prose.
func TestScrubTextKeepsWhatIsNoCredential(t *testing.T) {
	for _, in := range []string{
		"rpc error: code = Unavailable desc = connection refused",
		"exit code: 2",
		"author: Ann, authority: root, max_tokens=4096, sessions: 3, shipping=fast, spinner: on",
		"oauth2: server_error",
		"mail to ada@example.test failed at 12:34:56",
		"open /srv/app/token.txt: no such file or directory",
		"the token expired; bearers and basics; a basic",
		"token: ",
		"password=",
		"see https://example.com/a?page=2#top and //comment@here",
		"",
	} {
		if got := scrubText(in); got != in {
			t.Errorf("scrubText(%q) = %q, want it unchanged", in, got)
		}
	}
}

// Every name the text scrubber knows is a sensitive name for headers,
// query parameters and keys as well.
func TestTextNamesAreSensitiveNames(t *testing.T) {
	for _, name := range []string{
		"auth", "authorization", "token", "secret", "secret_key", "password", "passwd", "pwd", "csrf", "csrf_token", "xsrf", "xsrf-token",
		"credential", "credentials", "api_key", "apikey", "access-key", "private_key", "subscription_key", "signature", "sig", "cookie",
		"cookies", "session_id", "sessionid", "sessid", "sid", "connect.sid", "jwt", "bearer", "otp", "pin", "ssn", "key",
		"X-Auth-Token", "accessToken", "DBPassword", "AWS_SECRET_ACCESS_KEY", "user.password",
	} {
		if !isSensitiveWord(name) {
			t.Errorf("%q is not a credential name in text", name)
		}
		if !isSensitiveName(name) {
			t.Errorf("%q is a credential name in text and not for headers and keys", name)
		}
	}
	for _, name := range []string{"author", "authority", "oauth2", "tokens", "max_tokens", "tokenizer", "sessions", "session", "code", "keys", "monkey", "shipping", "pinned", "passport"} {
		if isSensitiveWord(name) {
			t.Errorf("%q is a credential name in text", name)
		}
	}
}

// hostileTexts are inputs of the given size made to hold up a pattern that
// tries again from every position.
func hostileTexts(size int) map[string]string {
	return map[string]string{
		"names":           strings.Repeat("a", size),
		"pairs":           strings.Repeat("a:", size/2),
		"sensitive pairs": strings.Repeat("token=", size/6),
		"open quotes":     strings.Repeat("token='", size/7),
		"mixed quotes":    "token='" + strings.Repeat(`token="x `, size/9),
		"escapes":         `secret="` + strings.Repeat(`\`, size),
		"authorities":     strings.Repeat("://a", size/4),
		"at signs":        "https://" + strings.Repeat("@", size),
		"schemes":         strings.Repeat("bearer ", size/7),
		"scheme prefixes": strings.Repeat("b", size),
		"blanks":          "token" + strings.Repeat(" ", size) + "=",
		"camel":           strings.Repeat("aB", size/2) + "=x",
		"authorization":   strings.Repeat("Authorization: a\n", size/17),
	}
}

// The scrubber reads its input once, so its time grows with the length of
// the text and no faster. 100 KB takes a few milliseconds. The test also
// runs 1 MB: that takes ten times as long when the scan is linear, well
// under the bound even with the race detector on a slow machine, and a
// hundred times as long, minutes, when a scan starts over from every
// position.
func TestScrubTextIsLinear(t *testing.T) {
	for size, bound := range map[int]time.Duration{100 * 1024: 2 * time.Second, 1024 * 1024: 20 * time.Second} {
		for name, text := range hostileTexts(size) {
			start := time.Now()
			scrubText(text)
			if took := time.Since(start); took > bound {
				t.Errorf("%s: scrubbing %d bytes took %v, over %v", name, len(text), took, bound)
			} else if testing.Verbose() {
				t.Logf("%-16s %8d bytes %v", name, len(text), took)
			}
		}
	}
}

type secretError struct{ cause error }

func (e secretError) Error() string { return "charge: token=tok-secret-2 for " + e.cause.Error() }
func (e secretError) Unwrap() error { return e.cause }

func TestCredentialsInErrorTextMessagesAndBreadcrumbsAreNotSent(t *testing.T) {
	srv := captureServer(t)
	scope := NewScope()
	scope.AddBreadcrumb(Breadcrumb{Category: "log", Message: "calling https://svc:pw-secret-5@pay.internal/charge with Bearer b-secret-6"})
	cause := errors.New("Get \"https://pay.example.com/v1?api_key=k-secret-1\": EOF, ada@example.test notified")
	CaptureException(fmt.Errorf("checkout: %w", secretError{cause}), withScope(scope))
	CaptureMessage("retry with password=pw-secret-3 and Basic b-secret-4 for ada@example.test", withScope(scope))
	func() {
		defer func() { _ = recover() }()
		defer RecoverAndRepanic()
		panic("lost session_id=s-secret-7")
	}()

	envelopes := srv.Envelopes(t)
	if len(envelopes) != 3 {
		t.Fatalf("got %d events", len(envelopes))
	}
	for i, env := range envelopes {
		// The frames hold the source lines of this test.
		for _, value := range sentExceptionsOrNone(env.Event) {
			delete(value, "stacktrace")
		}
		if sent := fmt.Sprint(env.Event); strings.Contains(sent, "-secret-") {
			t.Errorf("event %d holds a credential: %s", i, sent)
		}
	}
	values := sentExceptions(t, envelopes[0].Event)
	if got := values[0]["value"]; got != `Get "https://pay.example.com/v1?api_key=`+filtered+`": EOF, ada@example.test notified` {
		t.Errorf("cause sent as %v", got)
	}
	if got := values[1]["value"]; got != "charge: token="+filtered+` for Get "https://pay.example.com/v1?api_key=`+filtered+`": EOF, ada@example.test notified` {
		t.Errorf("error sent as %v", got)
	}
	crumb := envelopes[0].Event["breadcrumbs"].(map[string]any)["values"].([]any)[0].(map[string]any)
	if crumb["message"] != "calling https://"+filtered+"@pay.internal/charge with Bearer "+filtered {
		t.Errorf("breadcrumb sent as %v", crumb["message"])
	}
	if got := envelopes[1].Event["message"].(map[string]any)["formatted"]; got != "retry with password="+filtered+" and Basic "+filtered+" for ada@example.test" {
		t.Errorf("message sent as %v", got)
	}
	if got := sentExceptions(t, envelopes[2].Event)[0]["value"]; got != "lost session_id="+filtered {
		t.Errorf("panic sent as %v", got)
	}
}

func sentExceptionsOrNone(ev map[string]any) (out []map[string]any) {
	exception, _ := ev["exception"].(map[string]any)
	raw, _ := exception["values"].([]any)
	for _, value := range raw {
		out = append(out, value.(map[string]any))
	}
	return out
}

type secretStringer struct{}

func (secretStringer) String() string { return "dsn postgres://app:pw-secret-4@db/shop" }

// The text of an error in a log field is the text of an error: it is
// scrubbed in the data of a breadcrumb and in extra data as it is in the
// exception itself, and so is every other string value.
func TestCredentialsInStringValuesOfDataAreNotSent(t *testing.T) {
	srv := captureServer(t)
	data := func() map[string]any {
		return map[string]any{
			"err":    errors.New("charge: token=tok-secret-1 rejected"),
			"note":   "sent Bearer b-secret-2",
			"nested": map[string]any{"lines": []string{"password: pw-secret-3", "kept ada@example.test"}},
			"dsn":    secretStringer{},
			"raw":    []byte("api_key=k-secret-5"),
		}
	}
	scope := NewScope()
	scope.AddBreadcrumb(Breadcrumb{Message: "charging", Data: data()})
	scope.SetContext("charge", data())
	CaptureMessage("m", withScope(scope), WithExtra(data()))

	ev := onlyEvent(t, srv)
	crumb := ev["breadcrumbs"].(map[string]any)["values"].([]any)[0].(map[string]any)["data"].(map[string]any)
	for where, got := range map[string]map[string]any{
		"extra": ev["extra"].(map[string]any), "breadcrumb data": crumb, "context": ev["contexts"].(map[string]any)["charge"].(map[string]any),
	} {
		lines, _ := got["nested"].(map[string]any)["lines"].([]any)
		if got["err"] != "charge: token="+filtered+" rejected" || got["note"] != "sent Bearer "+filtered || len(lines) != 2 ||
			lines[0] != "password: "+filtered || lines[1] != "kept ada@example.test" ||
			got["dsn"] != "dsn postgres://"+filtered+"@db/shop" || got["raw"] != "api_key="+filtered {
			t.Errorf("%s: %v", where, got)
		}
	}
}
