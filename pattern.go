//go:build go1.23

package cronitor

import "net/http"

func requestPattern(r *http.Request) string { return r.Pattern }
