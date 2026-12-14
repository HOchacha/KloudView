package domain

import (
	"regexp"
	"strings"
)

// SysctlTarget is a kernel parameter a rule expects a node to hold: Key as
// sysctl names it, vm.swappiness, and the value Expected as sysctl -n prints
// it, 10 or "4096 131072 6291456".
type SysctlTarget struct {
	Key      string `json:"key"`
	Expected string `json:"expected"`
}

// Label names the target in alerts and on the node.
func (t SysctlTarget) Label() string { return t.Key }

// sysctlKeyPattern is a dotted key of lowercase words: no wildcard, no
// slash, no empty segment, so a key names exactly one file under /proc/sys.
var sysctlKeyPattern = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)+$`)

// MaxSysctlKey bounds a key; the longest real ones, per-interface IPv6
// keys, are about 60 bytes.
const MaxSysctlKey = 128

// ValidSysctlKey says whether a key may be watched. kernel.random holds the
// boot ID and entropy state, and a key naming a secret or ending in _key,
// such as net.ipv4.tcp_fastopen_key, holds one: none is read, whatever a
// rule asks.
func ValidSysctlKey(key string) bool {
	return len(key) <= MaxSysctlKey && sysctlKeyPattern.MatchString(key) &&
		key != "kernel.random" && !strings.HasPrefix(key, "kernel.random.") && !strings.Contains(key, "secret") && !strings.HasSuffix(key, "_key")
}

// SysctlMatches says whether a value the kernel reported is the one a rule
// expects. Both are compared word by word, so the kernel's tabs and a
// trailing newline do not count, and integers by value, so 010 is 10.
func SysctlMatches(expected, actual string) bool {
	want, got := strings.Fields(expected), strings.Fields(actual)
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		if canonicalSysctlWord(want[i]) != canonicalSysctlWord(got[i]) {
			return false
		}
	}
	return true
}

// NormalizeSysctlValue is a value with its words separated by one space.
func NormalizeSysctlValue(value string) string { return strings.Join(strings.Fields(value), " ") }

var integerWord = regexp.MustCompile(`^([+-]?)0*([0-9]+)$`)

// canonicalSysctlWord writes an integer of any size one way: no plus sign,
// no leading zeros, and no minus on zero. Other words stay as they are.
func canonicalSysctlWord(word string) string {
	m := integerWord.FindStringSubmatch(word)
	if m == nil {
		return word
	}
	if m[1] == "-" && m[2] != "0" {
		return "-" + m[2]
	}
	return m[2]
}
