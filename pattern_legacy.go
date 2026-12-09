//go:build !go1.23

package cronitor

import "net/http"

func requestPattern(*http.Request) string { return "" }
