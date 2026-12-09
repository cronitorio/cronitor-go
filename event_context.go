package cronitor

import "runtime"

type breadcrumbList struct {
	Values []breadcrumb `json:"values"`
}

type userPayload struct {
	ID        string `json:"id,omitempty"`
	Email     string `json:"email,omitempty"`
	Username  string `json:"username,omitempty"`
	IPAddress string `json:"ip_address,omitempty"`
}

// newUserPayload is user as sent. With SendDefaultPII, a user without an
// address gets the client address of the request.
func newUserPayload(user User, req *Request) *userPayload {
	if user.IPAddress == "" && SendDefaultPII && req != nil {
		user.IPAddress = clientHost(req.RemoteAddr)
	}
	if user.isZero() {
		return nil
	}
	return &userPayload{
		ID:        truncate(user.ID, maxFieldLength),
		Email:     truncate(user.Email, maxFieldLength),
		Username:  truncate(user.Username, maxFieldLength),
		IPAddress: truncate(user.IPAddress, maxFieldLength),
	}
}

// eventContexts is the os, runtime and device contexts of this process,
// overlaid with the contexts set on the event's scopes.
func eventContexts(custom map[string]map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{
		"os":      {"name": runtime.GOOS},
		"runtime": {"name": "go", "version": runtime.Version()},
		"device":  {"arch": runtime.GOARCH, "num_cpu": runtime.NumCPU()},
	}
	for name, values := range custom {
		out[truncate(name, maxFieldLength)] = values
	}
	return out
}
