package cronitor

import (
	"regexp"
	"strings"
)

// The shapes maskPersonalText looks for. Go's regular expressions run in
// time linear in the length of the text; what they cannot say (what stands
// around a match, how many groups an IPv6 address has) is checked on each
// match.
var (
	emailAddress = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`)
	ipv4Address  = regexp.MustCompile(`[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}`)
	ipv6Full     = regexp.MustCompile(`[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4}){7}`)
	ipv6Short    = regexp.MustCompile(`(?:[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4})*)?::(?:[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4})*)?`)
)

// maskPersonalText replaces e-mail addresses and IPv4 and IPv6 addresses
// in s with "[Filtered]". It is for text from the application's log output
// (see SendDefaultPII), not for what the application sends on purpose.
//
// An IPv4 address is four dotted numbers that no other digit, letter or
// dotted number continues ("1.2.3" and "1.2.3.4.5" stay). An IPv6 address
// is the full form of eight groups, or a form with "::" that has a group
// with a digit or at least three groups ("fe80::1", "::1"; not
// "Foo::Bar" or "Dead::Beef").
func maskPersonalText(s string) string {
	if s == "" {
		return s
	}
	s = replaceMatches(s, emailAddress, func(string, int, int) bool { return true })
	s = replaceMatches(s, ipv6Full, standsAlone)
	s = replaceMatches(s, ipv6Short, isShortIPv6)
	return replaceMatches(s, ipv4Address, isIPv4)
}

// replaceMatches replaces each match of re in s that accept takes with
// "[Filtered]".
func replaceMatches(s string, re *regexp.Regexp, accept func(s string, start, end int) bool) string {
	matches := re.FindAllStringIndex(s, -1)
	if matches == nil {
		return s
	}
	var out strings.Builder
	written := 0
	for _, m := range matches {
		if !accept(s, m[0], m[1]) {
			continue
		}
		out.WriteString(s[written:m[0]])
		out.WriteString(filtered)
		written = m[1]
	}
	if written == 0 {
		return s
	}
	out.WriteString(s[written:])
	return out.String()
}

// standsAlone reports whether s[start:end] is not part of a longer word or
// list of groups: no letter, digit, "_" or ":" right before or after it.
func standsAlone(s string, start, end int) bool {
	return (start == 0 || !(isWordByte(s[start-1]) || s[start-1] == ':')) &&
		(end == len(s) || !(isWordByte(s[end]) || s[end] == ':'))
}

func isShortIPv6(s string, start, end int) bool {
	if !standsAlone(s, start, end) {
		return false
	}
	groups, digit := 0, false
	for _, group := range strings.Split(s[start:end], ":") {
		if group == "" {
			continue
		}
		groups++
		digit = digit || strings.ContainsAny(group, "0123456789")
	}
	return groups <= 7 && (digit || groups >= 3)
}

func isIPv4(s string, start, end int) bool {
	if start > 0 && (isWordByte(s[start-1]) || s[start-1] == '.') {
		return false
	}
	if end < len(s) && isWordByte(s[end]) {
		return false
	}
	// "1.2.3.4.5": a fifth number.
	return !(end+1 < len(s) && s[end] == '.' && isDigit(s[end+1]))
}

// maskPersonalData is maskPersonalText on every string in v, a copy made by
// safeExtra: in maps and slices, at any depth. Keys stay.
func maskPersonalData(v any) any {
	switch x := v.(type) {
	case string:
		return maskPersonalText(x)
	case map[string]any:
		for key, value := range x {
			x[key] = maskPersonalData(value)
		}
		return x
	case []any:
		for i, value := range x {
			x[i] = maskPersonalData(value)
		}
		return x
	}
	return v
}
