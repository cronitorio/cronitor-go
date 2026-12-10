package cronitorlaravel

// ResetWarning lets the next unbound request be warned about again: the
// warning is logged once per process.
func ResetWarning() { warned.Store(false) }
