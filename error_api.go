package cronitor

import (
	"encoding/json"
	"net/http"
	"strings"
)

// maxErrorPageSize is the most rows the Error App and Error Group APIs
// return in one page, whatever pageSize asks for.
const maxErrorPageSize = 200

// defaultErrorPageSize is the page size of ListErrorApps and ListErrorGroups.
const defaultErrorPageSize = 50

// ErrorData is the parsed JSON document of an Error App, an Error Group or a
// page of error events. It has the accessors of MonitorData.
type ErrorData = MonitorData

const noErrorAPIKeyMessage = "No API key detected. Set cronitor.APIKey or pass WithAPIKey."

// apiBaseURL is MonitorAPIURL without its last path segment
// (https://cronitor.io/api by default).
func apiBaseURL() string {
	base := strings.TrimRight(MonitorAPIURL, "/")
	if i := strings.LastIndex(base, "/"); i > strings.Index(base, "://")+2 {
		return base[:i]
	}
	return base
}

// errorAPIClient holds the credentials of Error App and Error Group calls.
type errorAPIClient struct {
	apiKey     string
	apiVersion string
}

func newErrorAPIClient(opts []MonitorOption) errorAPIClient {
	m := NewMonitor("", opts...)
	return errorAPIClient{apiKey: m.apiKey, apiVersion: m.apiVersion}
}

func (c errorAPIClient) withDefaults() errorAPIClient {
	if c.apiKey == "" {
		c.apiKey = APIKey
	}
	if c.apiVersion == "" {
		c.apiVersion = APIVersion
	}
	return c
}

// call performs a request and returns the body of a 2xx response. notFound
// is returned for a 404 when it is not nil.
func (c errorAPIClient) call(method, url string, payload any, notFound error) ([]byte, error) {
	c = c.withDefaults()
	if c.apiKey == "" {
		return nil, &AuthenticationError{Message: noErrorAPIKeyMessage}
	}
	req := apiRequest{method: method, url: url, apiKey: c.apiKey, apiVersion: c.apiVersion}
	if payload != nil {
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, &APIError{Err: err}
		}
		req.body, req.contentType = body, "application/json"
	}
	resp, err := doAPI(req)
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return resp.Body, nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &AuthenticationError{Message: string(resp.Body)}
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity:
		return nil, &APIValidationError{Body: string(resp.Body)}
	case resp.StatusCode == http.StatusNotFound && notFound != nil:
		return nil, notFound
	default:
		return nil, resp.unexpected()
	}
}

// document decodes a JSON object response.
func document(body []byte) (ErrorData, error) {
	var data ErrorData
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, &APIError{StatusCode: http.StatusOK, Body: string(body), Err: err}
	}
	return data, nil
}

// rows decodes a list response: a JSON array, or an object holding the array
// under the first of keys that is present.
func rows(body []byte, keys ...string) ([]ErrorData, error) {
	var list []ErrorData
	if err := json.Unmarshal(body, &list); err == nil {
		return list, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		return nil, &APIError{StatusCode: http.StatusOK, Body: string(body), Err: err}
	}
	for _, key := range keys {
		if raw, ok := object[key]; ok {
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, &APIError{StatusCode: http.StatusOK, Body: string(body), Err: err}
			}
			return list, nil
		}
	}
	return []ErrorData{}, nil
}

// pageSizeFor is the page size sent for a list call.
func pageSizeFor(size int) int {
	if size <= 0 {
		return defaultErrorPageSize
	}
	return min(size, maxErrorPageSize)
}

// fetchPages calls fetch for page, page+1, ... while autoPaginate is set and
// each page is full, and returns every row.
func fetchPages(page, pageSize int, autoPaginate bool, fetch func(page, pageSize int) ([]ErrorData, error)) ([]ErrorData, error) {
	if page <= 0 {
		page = 1
	}
	pageSize = pageSizeFor(pageSize)
	all := []ErrorData{}
	for {
		result, err := fetch(page, pageSize)
		if err != nil {
			return nil, err
		}
		all = append(all, result...)
		if !autoPaginate || len(result) < pageSize {
			return all, nil
		}
		page++
	}
}
