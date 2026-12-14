package textclean

import (
	"encoding/json"
	"testing"
)

func TestJSONReplacesOnlyRealNULEscapes(t *testing.T) {
	for _, value := range []string{
		"a\x00b",
		`a\u0000b`,     // the text \u0000: its backslash is escaped
		"a\\\x00b",     // a backslash, then a NUL
		`a\\\u0000b`,   // the text \\\u0000
		"\x00\x00\x00", // adjacent escapes
		"plain",
	} {
		data, err := json.Marshal(map[string]string{value: value})
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]string
		if err := json.Unmarshal(JSON(data), &decoded); err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		want := Text(value)
		if got, ok := decoded[want]; !ok || got != want {
			t.Fatalf("%q decoded to %q, want key and value %q", value, decoded, want)
		}
	}
}

// Text must give what a string becomes inside a cleaned payload, or a row's
// id column stops matching the id in its payload.
func TestTextMatchesTheCleanedPayload(t *testing.T) {
	for _, value := range []string{"a\x00b\xffc", "\xff\xfe", "oké", "\xe2\x82", "x\x00"} {
		data, _ := json.Marshal(value)
		var decoded string
		if err := json.Unmarshal(JSON(data), &decoded); err != nil {
			t.Fatal(err)
		}
		if got := Text(value); got != decoded {
			t.Fatalf("Text(%q) = %q, payload holds %q", value, got, decoded)
		}
	}
}

func TestJSONRepairsInvalidUTF8ItDidNotWrite(t *testing.T) {
	if got := string(JSON([]byte("{\"a\":\"\xff\"}"))); got != "{\"a\":\"�\"}" {
		t.Fatalf("got %q", got)
	}
}
