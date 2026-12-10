package cronitor

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
)

// SendDefaultPII controls whether events carry personal data that the SDK
// collects on its own: request cookies, the client address, the forwarding
// headers that hold it, and the values of query parameters, in the query
// string of the request and in the URLs its headers hold. Without it a
// query is sent as its names: "email=[Filtered]&page=[Filtered]". Without
// it, e-mail and IP addresses in log breadcrumbs and in events made from
// log records are sent as "[Filtered]"; see WithLogRecord. Data you
// set yourself, such as SetUser, is always sent. Credentials in headers,
// cookies and query strings are filtered either way.
var SendDefaultPII = false

const filtered = "[Filtered]"

// Request is the HTTP request an event happened in.
type Request struct {
	Method string
	// URL is the scheme, host and path, without the query string.
	URL string
	// QueryString is the query as the client wrote it. Its values are
	// sent only when SendDefaultPII is true; see SendDefaultPII.
	QueryString string
	Headers     http.Header
	// RemoteAddr is the client address, sent only when SendDefaultPII is
	// true.
	RemoteAddr string
}

// RequestFromHTTP describes r as a Request.
func RequestFromHTTP(r *http.Request) Request {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if host == "" && r.URL != nil {
		host = r.URL.Host
	}
	req := Request{Method: r.Method, Headers: r.Header.Clone(), RemoteAddr: r.RemoteAddr}
	if host != "" {
		if req.Headers == nil {
			req.Headers = http.Header{}
		}
		req.Headers.Set("Host", host)
	}
	if r.URL != nil {
		path, query := r.URL.EscapedPath(), r.URL.RawQuery
		// A "#" that a client wrote in the request target starts a
		// fragment, which is no part of a request. net/http keeps it: in
		// the query (newRequestPayload cuts it there) or, with no query
		// before it, in the path as it was written.
		if i := strings.IndexByte(r.URL.RawPath, '#'); i >= 0 {
			path, query = r.URL.RawPath[:i], ""
			if unescaped, err := url.PathUnescape(path); err == nil {
				path = (&url.URL{Path: unescaped, RawPath: path}).EscapedPath()
			}
		}
		req.URL = scheme + "://" + host + path
		req.QueryString = query
	}
	return req
}

// httpRequestRef is the request a router records its route pattern on. The
// router writes the pattern on the goroutine serving the request, so only
// that goroutine reads it: the one whose binding is owner. Others see the
// pattern it read last, which is the final one once the handler returned.
type httpRequestRef struct {
	r      *http.Request
	method string
	owner  atomic.Pointer[binding]
	seen   atomic.Pointer[string]
}

// remember reads the pattern, for the owner, and keeps it for the others.
func (h *httpRequestRef) remember() string {
	pattern := requestPattern(h.r)
	if seen := h.seen.Load(); (seen == nil && pattern != "") || (seen != nil && *seen != pattern) {
		h.seen.Store(&pattern)
	}
	return pattern
}

// transaction is "METHOD pattern" when the router recorded a pattern.
// current is the binding of the calling goroutine, or nil.
func (h *httpRequestRef) transaction(current *binding) string {
	var pattern string
	if current != nil && h.owner.Load() == current {
		pattern = h.remember()
	} else if seen := h.seen.Load(); seen != nil {
		pattern = *seen
	}
	if pattern == "" {
		return ""
	}
	if strings.Contains(pattern, " ") {
		return pattern
	}
	return h.method + " " + pattern
}

// Middleware wraps h so that every request has its own scope: the request,
// the route as the transaction, and the user and breadcrumbs set while it is
// served. The scope is on the request's context (see ScopeFromContext) and
// is the CurrentScope of the goroutine serving the request, until h
// returns. A panic is sent as an unhandled fatal event with the request, and
// then re-panics so the server or an outer recovery middleware still
// handles it. The request is held up to PanicFlushTimeout while the event is
// sent; a server can set that to 0.
//
// A handler that runs h on a goroutine of its own, as http.TimeoutHandler
// does, takes that goroutine out of the scope. Wrap what it runs:
// http.TimeoutHandler(cronitor.Middleware(h), d, msg). A Middleware nested
// in another one, on the same goroutine or not, shares its scope.
//
// Middleware works with net/http, http.ServeMux patterns and routers that
// set Request.Pattern, such as chi (r.Use(cronitor.Middleware)).
func Middleware(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope := ScopeFromContext(r.Context())
		if !scope.routeFrom(r) {
			scope = NewScope()
			r = r.WithContext(ContextWithScope(r.Context(), scope))
			scope.SetHTTPRequest(r)
		}
		RunWithScope(scope, func() { h.ServeHTTP(w, r) })
	})
}

// RunWithScope runs fn with s as the CurrentScope of the calling goroutine,
// for framework integrations. A panic in fn is sent as an unhandled fatal
// event with s, and then re-panics. Goroutines that fn starts are not in the
// scope; see Go.
func RunWithScope(s *Scope, fn func()) {
	(&binding{scope: s, fn: fn, serving: true}).call()
}

// Headers that carry the address of the client are sent only with
// SendDefaultPII. Proxies, load balancers and hosting platforms each have
// their own, so they are recognised by the parts of their name, not from a
// list: a part that is "ip", "ipv4", "ipv6", "addr" or "address", alone or
// after a word such as "client" (Fly-Client-IP, CF-Connecting-IPv6,
// X-Azure-ClientIP, CloudFront-Viewer-Address, X-Remote-Addr), and any name
// with "forwarded" in it (Forwarded, X-Vercel-Forwarded-For) except those
// that describe the proxied request instead of the client.
var (
	clientAddressName   = regexp.MustCompile(`(^|[-_])([a-z]*(client|socket|remote|real|user|source|peer))?(ip|ipv4|ipv6|addr|address)($|[-_])`)
	forwardedNoAddress  = regexp.MustCompile(`[-_](proto|protocol|scheme|ssl|host|port|server|prefix|uri|path|method)$`)
	otherAddressHeaders = map[string]bool{"x-coming-from": true}
)

func isClientAddressHeader(name string) bool {
	name = strings.ToLower(name)
	if strings.Contains(name, "forwarded") {
		return !forwardedNoAddress.MatchString(name)
	}
	return otherAddressHeaders[name] || clientAddressName.MatchString(name)
}

// sensitiveName matches header, cookie and query names whose values are
// credentials. The short names of one-time codes and identity numbers
// ("otp", "pin", "ssn") count as a whole word of the name ("user_otp",
// "X-Login-Pin"), not inside one ("shipping").
var sensitiveName = regexp.MustCompile(`(?i)(auth|token|secret|passw|pwd|session|cookie|csrf|xsrf|signature|api[-_]?key|access[-_]?key|private[-_]?key|subscription[-_]?key|credential|jwt|bearer|sessid|^sid$|\.sid$|^sig$|(^|[^a-z0-9])(otp|pin|ssn)($|[^a-z0-9]))`)

// A name longer than maxFieldLength, the length a name is sent with, is not
// looked at: nobody chose such a name for a header, a cookie or a
// parameter, and its value is filtered. That bounds what the patterns cost
// for a request made to be expensive.
func isSensitiveName(name string) bool {
	return len(name) > maxFieldLength || strings.EqualFold(name, "key") || sensitiveName.MatchString(name)
}

// isSensitiveQueryName is isSensitiveName for the parameters of a query
// string. There "code" is a credential too: the authorization code of an
// OAuth redirect. Elsewhere it names a status or an error code.
func isSensitiveQueryName(name string) bool {
	return strings.EqualFold(name, "code") || isSensitiveName(name)
}

// requestPayload is the request as sent: credentials filtered, and cookies
// and client addresses only with SendDefaultPII.
type requestPayload struct {
	URL         string            `json:"url,omitempty"`
	Method      string            `json:"method,omitempty"`
	QueryString string            `json:"query_string,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Cookies     string            `json:"cookies,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
}

func newRequestPayload(req *Request) *requestPayload {
	if req == nil {
		return nil
	}
	// A fragment is no part of a request. A client can still write one in
	// the request target, and net/http keeps it in the query.
	query, _, _ := strings.Cut(req.QueryString, "#")
	// Each value is cut to the length it is sent with before it is
	// filtered, and again after it: a filter never reads more than that.
	out := &requestPayload{
		URL:         truncate(filterURL(truncate(req.URL, maxValueLength)), maxValueLength),
		Method:      truncate(req.Method, maxFieldLength),
		QueryString: truncate(filterQuery(truncate(query, maxValueLength)), maxValueLength),
	}
	for name, values := range req.Headers {
		canonical := http.CanonicalHeaderKey(name)
		var value string
		switch {
		case canonical == "Cookie":
			if SendDefaultPII {
				out.Cookies = truncate(filterCookies(truncate(strings.Join(values, ", "), maxValueLength)), maxValueLength)
			}
			continue
		case isSensitiveName(canonical):
			value = filtered
		case isClientAddressHeader(canonical) && !SendDefaultPII:
			continue
		default:
			value = joinHeaderValues(values)
		}
		if out.Headers == nil {
			out.Headers = map[string]string{}
		}
		out.Headers[truncate(canonical, maxFieldLength)] = truncate(value, maxValueLength)
	}
	if SendDefaultPII {
		if host := clientHost(req.RemoteAddr); host != "" {
			out.Env = map[string]string{"REMOTE_ADDR": host}
		}
	}
	return out
}

func clientHost(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

// joinHeaderValues is the values of one header as one string. A value that
// holds a URL is filtered like the URL of the request, whatever the name of
// the header: Referer, Origin, X-Original-Url, X-Forwarded-Uri and the
// headers applications make up.
func joinHeaderValues(values []string) string {
	out := make([]string, len(values))
	for i, value := range values {
		value = truncate(value, maxValueLength)
		if holdsURL(value) {
			value = filterURL(value)
		}
		out[i] = value
	}
	return strings.Join(out, ", ")
}

// holdsURL reports whether a header value holds a URL: an absolute one
// anywhere in it, or the path and query of one.
func holdsURL(value string) bool {
	return strings.Contains(value, "://") || (strings.HasPrefix(value, "/") && strings.Contains(value, "?"))
}

// stripUserinfo removes the userinfo of every URL in raw: what stands
// between "://", or a leading "//", and the last "@" of the authority. It
// reads raw as text, so it also works on a URL that does not parse and on
// URLs inside other text.
func stripUserinfo(raw string) string {
	return replaceUserinfo(raw, "", true)
}

// replaceUserinfo puts replacement in the place of "userinfo@" in every URL
// in raw. A URL starts at "://" and, with schemeRelative, at a leading
// "//". It reads each byte of raw once.
func replaceUserinfo(raw, replacement string, schemeRelative bool) string {
	var out strings.Builder
	rest := raw
	start := 0
	if schemeRelative && strings.HasPrefix(rest, "//") {
		start = 2
	} else if i := strings.Index(rest, "://"); i >= 0 {
		start = i + 3
	} else {
		return raw
	}
	for {
		end := start
		at := -1
		for end < len(rest) && !strings.ContainsRune("/?# \t\r\n\"'<>", rune(rest[end])) {
			if rest[end] == '@' {
				at = end
			}
			end++
		}
		if at >= 0 {
			out.WriteString(rest[:start])
			out.WriteString(replacement)
			out.WriteString(rest[at+1 : end])
		} else {
			out.WriteString(rest[:end])
		}
		rest = rest[end:]
		i := strings.Index(rest, "://")
		if i < 0 {
			break
		}
		start = i + 3
	}
	out.WriteString(rest)
	return out.String()
}

// filterURL is a URL, of the request or from a header value such as
// Referer, without userinfo, with its query filtered like the query string
// of the request (see filterQuery), and without its fragment: a fragment is
// no part of a request, and single-page applications keep tokens and
// state in it.
func filterURL(raw string) string {
	rest, _, _ := strings.Cut(raw, "#")
	base, query, hasQuery := strings.Cut(rest, "?")
	out := stripUserinfo(base)
	if hasQuery {
		out += "?" + stripUserinfo(filterQuery(query))
	}
	return out
}

// filterQuery replaces the values of the parameters of a query, keeping
// their names, their order and their encoding: every value without
// SendDefaultPII, and with it the values of credential parameters. A
// parameter that has no "=" stays as it is.
func filterQuery(raw string) string {
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, "&")
	for i, part := range parts {
		name, _, hasValue := strings.Cut(part, "=")
		if !hasValue {
			continue
		}
		decoded := name
		if SendDefaultPII && len(name) <= maxFieldLength {
			if unescaped, err := url.QueryUnescape(name); err == nil {
				decoded = unescaped
			}
		}
		if !SendDefaultPII || isSensitiveQueryName(decoded) {
			parts[i] = name + "=" + filtered
		}
	}
	return strings.Join(parts, "&")
}

func filterCookies(raw string) string {
	parts := strings.Split(raw, ";")
	for i, part := range parts {
		name, _, hasValue := strings.Cut(strings.TrimSpace(part), "=")
		if hasValue && isSensitiveName(name) {
			parts[i] = " " + name + "=" + filtered
			if i == 0 {
				parts[i] = parts[i][1:]
			}
		}
	}
	return strings.Join(parts, ";")
}
