//go:build go1.23

// The go directive of this module is 1.21, and with it http.ServeMux in the
// tests is the one of Go 1.21, which does not record the pattern on the
// request. An application on go 1.22 or later has the one that does, so
// the tests run with that one where Request.Pattern exists.
//
// The empty line after the directive is for go vet of Go 1.21.

//go:debug httpmuxgo121=0

package cronitor
