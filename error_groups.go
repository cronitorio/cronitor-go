package cronitor

import (
	"net/http"
	"net/url"
	"strconv"
	"sync"
)

// ErrorGroup is a handle on an Error Group: the events Cronitor grouped as
// one error. It is managed with your REST API key.
type ErrorGroup struct {
	Key string

	client errorAPIClient
	mu     sync.Mutex
	data   ErrorData
}

// ErrorGroupListOptions control ListErrorGroups. Empty filters are omitted.
type ErrorGroupListOptions struct {
	// Filters.
	App     string
	Env     string
	Status  string
	Level   string
	Start   string
	End     string
	Q       string
	OrderBy string

	// Page is the page to fetch (default 1).
	Page int
	// PageSize is the number of rows per page (default 50). The API returns
	// at most 200 rows in a page, so a larger value is sent as 200.
	PageSize int
	// AutoPaginate keeps fetching pages until one is not full.
	AutoPaginate bool

	// APIKey overrides the package-level APIKey for this call.
	APIKey string
	// APIVersion overrides the package-level APIVersion for this call.
	APIVersion string
}

// ErrorEventOptions control ErrorGroup.Events. Empty fields are omitted.
type ErrorEventOptions struct {
	Env    string
	App    string
	Cursor string
	// Limit is the number of events to return (default 50).
	Limit int
}

// NewErrorGroup returns a handle on the Error Group with the given key. Pass
// WithAPIKey or WithAPIVersion to override the package settings.
func NewErrorGroup(key string, opts ...MonitorOption) *ErrorGroup {
	return &ErrorGroup{Key: key, client: newErrorAPIClient(opts)}
}

func errorGroupsURL(key string) string {
	if key == "" {
		return apiBaseURL() + "/errors"
	}
	return apiBaseURL() + "/errors/" + url.PathEscape(key)
}

// ListErrorGroups returns one page of Error Groups, or every page with
// AutoPaginate. Each group has its data pre-populated.
func ListErrorGroups(opts ErrorGroupListOptions) ([]*ErrorGroup, error) {
	client := errorAPIClient{apiKey: opts.APIKey, apiVersion: opts.APIVersion}
	filters := url.Values{}
	for _, f := range []struct{ name, value string }{
		{"app", opts.App}, {"env", opts.Env}, {"status", opts.Status}, {"level", opts.Level},
		{"start", opts.Start}, {"end", opts.End}, {"q", opts.Q}, {"orderBy", opts.OrderBy},
	} {
		if f.value != "" {
			filters.Set(f.name, f.value)
		}
	}
	all, err := fetchPages(opts.Page, opts.PageSize, opts.AutoPaginate, func(page, pageSize int) ([]ErrorData, error) {
		filters.Set("page", strconv.Itoa(page))
		filters.Set("pageSize", strconv.Itoa(pageSize))
		body, err := client.call(http.MethodGet, errorGroupsURL("")+"?"+filters.Encode(), nil, nil)
		if err != nil {
			return nil, err
		}
		return rows(body, "errors", "data", "groups")
	})
	if err != nil {
		return nil, err
	}
	groups := make([]*ErrorGroup, 0, len(all))
	for _, data := range all {
		group := &ErrorGroup{Key: data.Key(), client: client}
		group.setData(data)
		groups = append(groups, group)
	}
	return groups, nil
}

// Data returns the group document, fetching it on first use.
func (g *ErrorGroup) Data() (ErrorData, error) {
	g.mu.Lock()
	cached := g.data
	g.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	return g.Fetch()
}

// Fetch retrieves the group document and caches it. It returns
// ErrorGroupNotFoundError for an unknown key.
func (g *ErrorGroup) Fetch() (ErrorData, error) {
	body, err := g.client.call(http.MethodGet, errorGroupsURL(g.Key), nil, g.notFound(""))
	return g.store(body, err)
}

// Update sets the status of the group ("open", "resolved" or "ignored"),
// in one environment when env is not empty, and returns the updated document.
func (g *ErrorGroup) Update(status, env string) (ErrorData, error) {
	payload := map[string]any{"status": status}
	if env != "" {
		payload["env"] = env
	}
	body, err := g.client.call(http.MethodPatch, errorGroupsURL(g.Key), payload, g.notFound(""))
	return g.store(body, err)
}

// Events returns one page of the group's events. The document holds the
// events under "data" and the cursor of the next page under "next_cursor".
func (g *ErrorGroup) Events(opts ErrorEventOptions) (ErrorData, error) {
	params := url.Values{}
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	params.Set("limit", strconv.Itoa(limit))
	for _, f := range []struct{ name, value string }{{"env", opts.Env}, {"app", opts.App}, {"cursor", opts.Cursor}} {
		if f.value != "" {
			params.Set(f.name, f.value)
		}
	}
	body, err := g.client.call(http.MethodGet, errorGroupsURL(g.Key)+"/events?"+params.Encode(), nil, g.notFound(""))
	if err != nil {
		return nil, err
	}
	return document(body)
}

// Event returns one event of the group.
func (g *ErrorGroup) Event(eventID string) (ErrorData, error) {
	body, err := g.client.call(http.MethodGet, errorGroupsURL(g.Key)+"/events/"+url.PathEscape(eventID), nil, g.notFound(eventID))
	if err != nil {
		return nil, err
	}
	return document(body)
}

func (g *ErrorGroup) notFound(eventID string) error {
	return &ErrorGroupNotFoundError{Key: g.Key, EventID: eventID}
}

func (g *ErrorGroup) store(body []byte, err error) (ErrorData, error) {
	if err != nil {
		return nil, err
	}
	data, err := document(body)
	if err != nil {
		return nil, err
	}
	g.setData(data)
	return data, nil
}

func (g *ErrorGroup) setData(data ErrorData) {
	g.mu.Lock()
	g.data = data
	g.mu.Unlock()
}
