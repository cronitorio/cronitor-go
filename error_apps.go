package cronitor

import (
	"net/http"
	"net/url"
	"strconv"
	"sync"
)

// ErrorApp is a handle on an Error App, the project that error events are
// sent to with its ingest key. It is managed with your REST API key.
type ErrorApp struct {
	Key string

	client errorAPIClient
	mu     sync.Mutex
	data   ErrorData
}

// ErrorAppListOptions control ListErrorApps.
type ErrorAppListOptions struct {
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

// NewErrorApp returns a handle on the Error App with the given key. Pass
// WithAPIKey or WithAPIVersion to override the package settings.
func NewErrorApp(key string, opts ...MonitorOption) *ErrorApp {
	return &ErrorApp{Key: key, client: newErrorAPIClient(opts)}
}

func errorAppsURL(key string) string {
	if key == "" {
		return apiBaseURL() + "/error-apps"
	}
	return apiBaseURL() + "/error-apps/" + url.PathEscape(key)
}

// CreateErrorApp creates an Error App named name. attributes holds any other
// fields of the Errors API and may be nil. The returned app holds the
// created document, including its ingest key.
func CreateErrorApp(name string, attributes map[string]any, opts ...MonitorOption) (*ErrorApp, error) {
	payload := make(map[string]any, len(attributes)+1)
	for k, v := range attributes {
		payload[k] = v
	}
	payload["name"] = name
	client := newErrorAPIClient(opts)
	body, err := client.call(http.MethodPost, errorAppsURL(""), payload, nil)
	if err != nil {
		return nil, err
	}
	data, err := document(body)
	if err != nil {
		return nil, err
	}
	app := &ErrorApp{Key: data.Key(), client: client}
	app.setData(data)
	return app, nil
}

// ListErrorApps returns one page of Error Apps, or every page with
// AutoPaginate. Each app has its data pre-populated.
func ListErrorApps(opts ErrorAppListOptions) ([]*ErrorApp, error) {
	client := errorAPIClient{apiKey: opts.APIKey, apiVersion: opts.APIVersion}
	all, err := fetchPages(opts.Page, opts.PageSize, opts.AutoPaginate, func(page, pageSize int) ([]ErrorData, error) {
		params := url.Values{}
		params.Set("page", strconv.Itoa(page))
		params.Set("pageSize", strconv.Itoa(pageSize))
		body, err := client.call(http.MethodGet, errorAppsURL("")+"?"+params.Encode(), nil, nil)
		if err != nil {
			return nil, err
		}
		return rows(body, "error_apps", "apps", "data")
	})
	if err != nil {
		return nil, err
	}
	apps := make([]*ErrorApp, 0, len(all))
	for _, data := range all {
		app := &ErrorApp{Key: data.Key(), client: client}
		app.setData(data)
		apps = append(apps, app)
	}
	return apps, nil
}

// Data returns the app document, fetching it on first use.
func (a *ErrorApp) Data() (ErrorData, error) {
	a.mu.Lock()
	cached := a.data
	a.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	return a.Fetch()
}

// Fetch retrieves the app document and caches it. It returns
// ErrorAppNotFoundError for an unknown key.
func (a *ErrorApp) Fetch() (ErrorData, error) {
	return a.store(a.client.call(http.MethodGet, errorAppsURL(a.Key), nil, a.notFound()))
}

// Update changes the given fields of the app, such as "name", and returns
// the updated document.
func (a *ErrorApp) Update(attributes map[string]any) (ErrorData, error) {
	if attributes == nil {
		attributes = map[string]any{}
	}
	return a.store(a.client.call(http.MethodPatch, errorAppsURL(a.Key), attributes, a.notFound()))
}

// RotateKey gives the app a new ingest key and returns the updated document.
// The old ingest key stops working at once.
func (a *ErrorApp) RotateKey() (ErrorData, error) {
	return a.store(a.client.call(http.MethodPost, errorAppsURL(a.Key)+"/rotate-key", nil, a.notFound()))
}

// Delete destroys the app.
func (a *ErrorApp) Delete() error {
	_, err := a.client.call(http.MethodDelete, errorAppsURL(a.Key), nil, a.notFound())
	return err
}

func (a *ErrorApp) notFound() error { return &ErrorAppNotFoundError{Key: a.Key} }

func (a *ErrorApp) store(body []byte, err error) (ErrorData, error) {
	if err != nil {
		return nil, err
	}
	data, err := document(body)
	if err != nil {
		return nil, err
	}
	a.setData(data)
	return data, nil
}

func (a *ErrorApp) setData(data ErrorData) {
	a.mu.Lock()
	a.data = data
	a.mu.Unlock()
}
