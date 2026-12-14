package textclean

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// Postgres refuses two things any reported string can carry: a NUL, which
// neither text nor jsonb stores, and invalid UTF-8. One such string written
// with the state fails the whole save, and the next, until the process ends.
// Everything persisted passes through JSON or Text on its way out, so
// no field and no handler has to remember to.

var (
	escapedNUL  = []byte("\\u0000")
	replacement = []byte("\\ufffd")
)

// JSON rewrites, in place, every NUL escape in a marshalled document to
// U+FFFD's, which has the same length. encoding/json writes a NUL in a string
// as that escape and already replaces invalid UTF-8, so the UTF-8 check is for
// output it did not produce itself, such as a Marshaler's.
func JSON(data []byte) []byte {
	for from := 0; ; {
		at := bytes.Index(data[from:], escapedNUL)
		if at < 0 {
			break
		}
		at += from
		// A backslash that is itself escaped ("\\u0000" is the text \u0000)
		// starts no escape: it does only when the run of backslashes ending at
		// it is odd.
		run := 0
		for i := at; i >= 0 && data[i] == '\\'; i-- {
			run++
		}
		if run%2 == 1 {
			copy(data[at:], replacement)
		}
		from = at + len(escapedNUL)
	}
	if !utf8.Valid(data) {
		data = bytes.ToValidUTF8(data, []byte(string(utf8.RuneError)))
	}
	return data
}

// Text is JSON for a value written to a text column. It replaces
// exactly what the same string becomes inside a payload, one U+FFFD per NUL
// and per invalid byte as encoding/json writes them, so a resource's id
// column still matches the id in its payload.
func Text(value string) string {
	if strings.IndexByte(value, 0) < 0 && utf8.ValidString(value) {
		return value
	}
	var cleaned strings.Builder
	cleaned.Grow(len(value) + 2)
	for i := 0; i < len(value); {
		r, size := utf8.DecodeRuneInString(value[i:])
		if r == 0 || r == utf8.RuneError && size == 1 {
			cleaned.WriteRune(utf8.RuneError)
		} else {
			cleaned.WriteString(value[i : i+size])
		}
		i += size
	}
	return cleaned.String()
}
