package cronitor

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// MaxBreadcrumbs is how many breadcrumbs each scope keeps, oldest dropped
// first. An event carries at most this many.
var MaxBreadcrumbs = 100

// User identifies the user an event happened to.
type User struct {
	ID        string
	Email     string
	Username  string
	IPAddress string
}

func (u User) isZero() bool { return u == User{} }

// Breadcrumb is something that happened before an event: a log line, a
// query, a navigation. Breadcrumbs are sent with the next event of their
// scope.
type Breadcrumb struct {
	Type     string
	Category string
	Message  string
	Level    Level
	Data     map[string]any
	// Timestamp defaults to the time AddBreadcrumb is called.
	Timestamp time.Time
}

// Scope holds what is attached to every event captured within it: user,
// tags, contexts, breadcrumbs, and the request and transaction of a web
// request. Events merge the global scope, the scope bound to the capturing
// goroutine (see Middleware) and the scope passed with WithContext, in that
// order, and then the options of the capture. A nil *Scope ignores every
// call.
type Scope struct {
	mu          sync.Mutex
	user        User
	tags        map[string]string
	contexts    map[string]map[string]any
	breadcrumbs []breadcrumb
	request     *Request
	httpRequest *httpRequestRef
	transaction string
	// sentPanic identifies the last panic value sent with this scope by
	// RunWithScope, when it can be compared safely (see identity).
	sentPanic any
}

type breadcrumb struct {
	Timestamp string         `json:"timestamp"`
	Type      string         `json:"type,omitempty"`
	Category  string         `json:"category,omitempty"`
	Message   string         `json:"message,omitempty"`
	Level     string         `json:"level,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
	at        time.Time
}

// NewScope returns an empty scope. Attach it to a context with
// ContextWithScope, or pass it to captures with WithContext.
func NewScope() *Scope { return &Scope{} }

// SetUser sets the user of the scope's events. A zero User clears it.
func (s *Scope) SetUser(user User) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.user = user
	s.mu.Unlock()
}

// SetTag sets a tag on the scope's events. An empty value removes the tag.
func (s *Scope) SetTag(key, value string) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if value == "" {
		delete(s.tags, key)
		return
	}
	if s.tags == nil {
		s.tags = map[string]string{}
	}
	s.tags[key] = value
}

// SetContext sets a named context, such as "order" or "tenant", shown on
// the event page. Values are copied like WithExtra values. Nil values remove
// the context.
func (s *Scope) SetContext(name string, values map[string]any) {
	if s == nil || name == "" {
		return
	}
	copied := safeExtra(values)
	s.mu.Lock()
	defer s.mu.Unlock()
	if values == nil {
		delete(s.contexts, name)
		return
	}
	if s.contexts == nil {
		s.contexts = map[string]map[string]any{}
	}
	s.contexts[name] = copied
}

// AddBreadcrumb records b on the scope. The scope keeps the last
// MaxBreadcrumbs breadcrumbs.
func (s *Scope) AddBreadcrumb(b Breadcrumb) {
	if s == nil || MaxBreadcrumbs <= 0 {
		return
	}
	at := b.Timestamp
	if at.IsZero() {
		at = time.Now()
	}
	crumb := breadcrumb{
		Timestamp: formatTimestamp(at),
		Type:      truncate(b.Type, maxFieldLength),
		Category:  truncate(b.Category, maxFieldLength),
		Message:   truncate(b.Message, maxValueLength),
		Data:      safeExtra(b.Data),
		at:        at,
	}
	if b.Level != "" {
		crumb.Level = normalizeLevel(b.Level, LevelInfo)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if over := len(s.breadcrumbs) + 1 - MaxBreadcrumbs; over > 0 {
		s.breadcrumbs = append(s.breadcrumbs[:0], s.breadcrumbs[over:]...)
	}
	s.breadcrumbs = append(s.breadcrumbs, crumb)
}

// ClearBreadcrumbs removes the scope's breadcrumbs.
func (s *Scope) ClearBreadcrumbs() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.breadcrumbs = nil
	s.mu.Unlock()
}

// SetTransaction names what the scope's events happened in, such as the
// route "GET /orders/{id}". It is shown as the culprit of the event.
func (s *Scope) SetTransaction(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.transaction = name
	s.mu.Unlock()
}

// SetRequest attaches the HTTP request the scope's events happened in.
// Headers and query values that hold credentials are always filtered;
// cookies and client addresses are only sent when SendDefaultPII is true.
func (s *Scope) SetRequest(req Request) {
	if s == nil {
		return
	}
	req.Headers = req.Headers.Clone()
	s.mu.Lock()
	s.request, s.httpRequest = &req, nil
	s.mu.Unlock()
}

// SetHTTPRequest attaches r like SetRequest. The transaction defaults to the
// method and the route pattern the router recorded on r, read when an event
// is captured.
func (s *Scope) SetHTTPRequest(r *http.Request) {
	if s == nil || r == nil {
		return
	}
	req := RequestFromHTTP(r)
	s.mu.Lock()
	s.request, s.httpRequest = &req, &httpRequestRef{r: r, method: r.Method, owner: goroutineID()}
	s.mu.Unlock()
}

// routeFrom makes r the request the transaction is read from, when the
// scope has a request already: a handler nested in the one that called
// SetHTTPRequest got its own copy of the request, and the router records
// the route on that copy. It reports whether the scope had a request.
func (s *Scope) routeFrom(r *http.Request) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.httpRequest == nil {
		return false
	}
	if s.httpRequest.r != r {
		s.httpRequest = &httpRequestRef{r: r, method: r.Method, owner: goroutineID()}
	}
	return true
}

// panicSent reports whether value was sent with this scope already: by a
// RunWithScope on another goroutine, from which something in between, such
// as http.TimeoutHandler, carried the panic over to this one.
func (s *Scope) panicSent(value any) bool {
	key, ok := identity(value)
	if s == nil || !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sentPanic == key
}

func (s *Scope) markPanicSent(value any) {
	if key, ok := identity(value); s != nil && ok {
		s.mu.Lock()
		s.sentPanic = key
		s.mu.Unlock()
	}
}

// scopeSnapshot is what a set of scopes adds to one event.
type scopeSnapshot struct {
	user        User
	tags        map[string]string
	contexts    map[string]map[string]any
	breadcrumbs []breadcrumb
	request     *Request
	transaction string
}

// mergeInto adds the scope to snap, overriding what earlier scopes set.
func (s *Scope) mergeInto(snap *scopeSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.user.isZero() {
		snap.user = s.user
	}
	for k, v := range s.tags {
		if snap.tags == nil {
			snap.tags = map[string]string{}
		}
		snap.tags[k] = v
	}
	for k, v := range s.contexts {
		if snap.contexts == nil {
			snap.contexts = map[string]map[string]any{}
		}
		snap.contexts[k] = v
	}
	snap.breadcrumbs = append(snap.breadcrumbs, s.breadcrumbs...)
	if s.request != nil {
		snap.request = s.request
	}
	if s.transaction != "" {
		snap.transaction = s.transaction
	} else if s.httpRequest != nil {
		if name := s.httpRequest.transaction(); name != "" {
			snap.transaction = name
		}
	}
}

// snapshot merges the scopes in order, keeping the newest MaxBreadcrumbs
// breadcrumbs of all of them.
func snapshot(scopes []*Scope) scopeSnapshot {
	var snap scopeSnapshot
	seen := map[*Scope]bool{}
	for _, s := range scopes {
		if s == nil || seen[s] {
			continue
		}
		seen[s] = true
		s.mergeInto(&snap)
	}
	sort.SliceStable(snap.breadcrumbs, func(i, j int) bool {
		return snap.breadcrumbs[i].at.Before(snap.breadcrumbs[j].at)
	})
	if over := len(snap.breadcrumbs) - MaxBreadcrumbs; over > 0 {
		snap.breadcrumbs = snap.breadcrumbs[over:]
	}
	return snap
}

var globalScope = NewScope()

// Scopes bound to goroutines, looked up by goroutine id only while at least
// one is bound.
var (
	scopesMu    sync.Mutex
	scopesByGID = map[uint64][]*Scope{}
	boundScopes atomic.Int64
	scopeKey    = &struct{ name string }{"cronitor.scope"}
)

// bindScope makes s the scope of the calling goroutine until the returned
// function is called.
func bindScope(s *Scope) (unbind func()) {
	gid := goroutineID()
	if gid == 0 || s == nil {
		return func() {}
	}
	scopesMu.Lock()
	scopesByGID[gid] = append(scopesByGID[gid], s)
	scopesMu.Unlock()
	boundScopes.Add(1)
	return func() {
		scopesMu.Lock()
		list := scopesByGID[gid]
		for i := len(list) - 1; i >= 0; i-- {
			if list[i] == s {
				list = append(list[:i:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(scopesByGID, gid)
		} else {
			scopesByGID[gid] = list
		}
		scopesMu.Unlock()
		boundScopes.Add(-1)
	}
}

// boundScope is the innermost scope bound to the calling goroutine, or nil.
// The goroutine that started the calling one is never consulted: nothing
// says which request it was serving when it did, and it may be serving
// another one by now.
func boundScope() *Scope {
	if boundScopes.Load() == 0 {
		return nil
	}
	return scopeBoundTo(goroutineID())
}

func scopeBoundTo(gid uint64) *Scope {
	scopesMu.Lock()
	defer scopesMu.Unlock()
	if list := scopesByGID[gid]; len(list) > 0 {
		return list[len(list)-1]
	}
	return nil
}

// CurrentScope is the scope that package-level SetUser, SetTag, SetContext
// and AddBreadcrumb change: the scope of the request the calling goroutine
// is serving (see Middleware), or else the global scope. A goroutine that a
// handler starts with a go statement is not serving the request, so it gets
// the global scope: start it with Go, or use ScopeFromContext with the
// request's context, to stay in the scope of the request.
func CurrentScope() *Scope {
	if s := boundScope(); s != nil {
		return s
	}
	return globalScope
}

// ContextWithScope returns a copy of ctx that carries s.
func ContextWithScope(ctx context.Context, s *Scope) context.Context {
	return context.WithValue(ctx, scopeKey, s)
}

// ScopeFromContext returns the scope ctx carries, or nil. The scope of a
// request served through Middleware or a framework integration is on the
// request's context.
func ScopeFromContext(ctx context.Context) *Scope {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(scopeKey).(*Scope)
	return s
}

// SetUser sets the user on CurrentScope.
func SetUser(user User) { CurrentScope().SetUser(user) }

// SetTag sets a tag on CurrentScope.
func SetTag(key, value string) { CurrentScope().SetTag(key, value) }

// SetContext sets a named context on CurrentScope.
func SetContext(name string, values map[string]any) { CurrentScope().SetContext(name, values) }

// AddBreadcrumb records b on CurrentScope.
func AddBreadcrumb(b Breadcrumb) { CurrentScope().AddBreadcrumb(b) }
