package cronitor

import (
	"regexp"
	"strings"
)

// scrubLimit is how much of a text is scrubbed: more than any field of an
// event holds after it is cut.
const scrubLimit = 16 * maxValueLength

// scrubbed is s without the credentials scrubText finds, cut to limit
// characters.
func scrubbed(s string, limit int) string {
	return truncate(scrubText(truncate(s, scrubLimit)), limit)
}

// scrubText replaces three shapes of credentials in free text, such as the
// text of an error or a log line, with "[Filtered]":
//
//   - the userinfo of a URL: "postgres://app:hunter2@db/shop";
//   - the value of name=value and name: value, bare or in quotes, when the
//     name is that of a credential: "token=abc", `"password": "hunter2"`,
//     "Authorization: Bearer abc";
//   - the token after "Bearer" and "Basic".
//
// Everything else stays as written: the SDK does not look for e-mail
// addresses or other personal data here. Each step reads the text once, so
// the time it takes grows with the length of the text and no faster.
func scrubText(s string) string {
	if s == "" {
		return s
	}
	return scrubSchemes(scrubPairs(replaceUserinfo(s, filtered+"@", false)))
}

// sensitiveWord matches the names sensitiveName knows, as whole words of a
// name. In text a part of a word is not enough: "author: Ann" and
// "max_tokens=100" are no credentials.
var sensitiveWord = regexp.MustCompile(`(?i)(^|[-_.])(auth(orization)?|token|secret([-_]?key)?|passw(or)?d|pwd|csrf([-_]?token)?|xsrf([-_]?token)?|credentials?|(api|access|private|subscription)[-_]?key|signature|sig|cookies?|session[-_]?id|sessid|sid|jwt|bearer|otp|pin|ssn)($|[-_.])`)

// maxTextNameLength is how much of a name in text is looked at, from its
// end: no credential has a longer name.
const maxTextNameLength = 128

// isSensitiveWord reports whether name, as written in text before "=" or
// ":", is the name of a credential. accessToken and DBPassword are read as
// access_Token and DB_Password.
func isSensitiveWord(name string) bool {
	if len(name) > maxTextNameLength {
		name = name[len(name)-maxTextNameLength:]
	}
	return strings.EqualFold(name, "key") || sensitiveWord.MatchString(splitCamelCase(name))
}

// splitCamelCase puts "_" where a word starts inside name: before a capital
// that follows a small letter or a digit, and before the last capital of a
// run of capitals that a small letter follows.
func splitCamelCase(name string) string {
	var out []byte
	copied := 0
	for i := 1; i < len(name); i++ {
		c, prev := name[i], name[i-1]
		if isUpper(c) && (isLower(prev) || isDigit(prev) || (isUpper(prev) && i+1 < len(name) && isLower(name[i+1]))) {
			out = append(append(out, name[copied:i]...), '_')
			copied = i
		}
	}
	if out == nil {
		return name
	}
	return string(append(out, name[copied:]...))
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }
func isLower(c byte) bool { return c >= 'a' && c <= 'z' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isQuote(c byte) bool { return c == '"' || c == '\'' }
func isBlank(c byte) bool { return c == ' ' || c == '\t' }
func isWordByte(c byte) bool {
	return isLower(c) || isUpper(c) || isDigit(c) || c == '_'
}

// isNameByte reports whether c can be part of a name before "=" or ":".
func isNameByte(c byte) bool {
	return isWordByte(c) || c == '-' || c == '.' || c == '~' || c == '%'
}

// isValueEnd reports whether c ends a value that is not in quotes.
func isValueEnd(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '&', '\'', '"', '>', '#', ',', '}':
		return true
	}
	return false
}

func skipBlanks(s string, i int) int {
	for i < len(s) && isBlank(s[i]) {
		i++
	}
	return i
}

// bareEnd is the end of the value that starts at i and is not in quotes.
func bareEnd(s string, i int) int {
	for i < len(s) && !isValueEnd(s[i]) {
		i++
	}
	return i
}

// scrubPairs replaces the value of every name=value and name: value in s
// whose name is that of a credential. It goes through s once, from name to
// name: after a name that is no credential it goes on right behind that
// name, so "error: token=abc" is seen as well.
func scrubPairs(s string) string {
	var out strings.Builder
	written := 0
	for i := 0; i < len(s); {
		if !isNameByte(s[i]) {
			i++
			continue
		}
		start := i
		for i < len(s) && isNameByte(s[i]) {
			i++
		}
		// The quote that closes a name in quotes, as in JSON, also when
		// the JSON is itself in a string: \"name\".
		sep := i
		for sep < len(s) && s[sep] == '\\' {
			sep++
		}
		quotedName := sep < len(s) && isQuote(s[sep])
		if quotedName {
			sep++
		} else {
			sep = i
		}
		sep = skipBlanks(s, sep)
		if sep >= len(s) || (s[sep] != '=' && s[sep] != ':') {
			continue
		}
		colon := s[sep] == ':'
		if colon && start > 0 && (s[start-1] == '/' || s[start-1] == '\\') {
			// The last part of a path: "open /run/secrets/token: no such file".
			continue
		}
		name := s[start:i]
		if !isSensitiveWord(name) {
			continue
		}
		value := skipBlanks(s, sep+1)
		lineEnd := -1
		if colon && len(name) >= len("authorization") && strings.EqualFold(name[len(name)-len("authorization"):], "authorization") {
			// A header line: everything after the scheme is the credential.
			lineEnd = headerLineEnd(s, value, start, quotedName)
		}
		from, to := secretSpan(s, value, lineEnd)
		if from < to {
			out.WriteString(s[written:from])
			out.WriteString(filtered)
			written = to
		}
		if to > i {
			i = to
		}
	}
	if written == 0 {
		return s
	}
	out.WriteString(s[written:])
	return out.String()
}

// headerLineEnd is where the value of the header line that starts at value
// ends: at the end of the line, or at the quote that closes a quote opened
// right before the name of the header.
func headerLineEnd(s string, value, nameStart int, quotedName bool) int {
	end := len(s)
	if nl := strings.IndexByte(s[value:], '\n'); nl >= 0 {
		end = value + nl
	}
	if !quotedName && nameStart > 0 && isQuote(s[nameStart-1]) {
		if q := strings.IndexByte(s[value:end], s[nameStart-1]); q >= 0 {
			end = value + q
		}
	}
	for end > value && (isBlank(s[end-1]) || s[end-1] == '\r') {
		end--
	}
	return end
}

// secretSpan is the part of s to replace for the credential whose value
// starts at value: the text inside quotes, else the text up to the next
// blank or separator. After the name of a scheme ("Bearer abc") it is the
// word that follows. lineEnd, when it is not negative, is the end of a
// header line: then the span runs up to it.
func secretSpan(s string, value, lineEnd int) (from, to int) {
	escapes := value
	for escapes < len(s) && s[escapes] == '\\' {
		escapes++
	}
	if escapes < len(s) && isQuote(s[escapes]) && lineEnd < 0 {
		from = escapes + 1
		if end := closingQuote(s, from, s[escapes], escapes > value); end >= 0 {
			return from, end
		}
		return from, bareEnd(s, from)
	}
	from, to = value, bareEnd(s, value)
	if next := skipBlanks(s, to); next > to && isSchemeName(s[from:to]) && (lineEnd > next || (lineEnd < 0 && bareEnd(s, next) > next)) {
		from, to = next, bareEnd(s, next)
	}
	if lineEnd >= 0 {
		to = lineEnd
	}
	return from, to
}

// closingQuote is the index of the quote that closes a value in quotes
// starting at from, or -1. In a value whose opening quote was written with
// a backslash, the closing one is too, and the backslashes before it are no
// part of the value. Otherwise a quote after a backslash is part of the
// value.
func closingQuote(s string, from int, quote byte, escaped bool) int {
	if escaped {
		end := strings.IndexByte(s[from:], quote)
		if end < 0 {
			return -1
		}
		end += from
		for end > from && s[end-1] == '\\' {
			end--
		}
		return end
	}
	for i := from; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case quote:
			return i
		}
	}
	return -1
}

// isSchemeName reports whether word is an Authorization scheme that a
// credential follows.
func isSchemeName(word string) bool {
	for _, scheme := range []string{"bearer", "basic", "token", "digest"} {
		if strings.EqualFold(word, scheme) {
			return true
		}
	}
	return false
}

// scrubSchemes replaces the token after the words "Bearer" and "Basic", in
// any case, where they stand alone in the text.
func scrubSchemes(s string) string {
	var out strings.Builder
	written := 0
	for i := 0; i < len(s); i++ {
		if s[i]|0x20 != 'b' || (i > 0 && isWordByte(s[i-1])) {
			continue
		}
		word := 0
		for _, scheme := range []string{"bearer", "basic"} {
			if len(s)-i >= len(scheme) && strings.EqualFold(s[i:i+len(scheme)], scheme) {
				word = len(scheme)
			}
		}
		if word == 0 {
			continue
		}
		from := skipBlanks(s, i+word)
		if from == i+word {
			continue
		}
		to := from
		for to < len(s) && !isValueEnd(s[to]) && s[to] != ';' && s[to] != ']' && s[to] != ')' {
			to++
		}
		if strings.HasPrefix(s[from:], filtered) {
			to = from
		}
		if from < to {
			out.WriteString(s[written:from])
			out.WriteString(filtered)
			written = to
			i = to - 1
		}
	}
	if written == 0 {
		return s
	}
	out.WriteString(s[written:])
	return out.String()
}
