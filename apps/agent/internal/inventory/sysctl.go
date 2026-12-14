package inventory

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Sysctl is one kernel parameter the server asked for: its value as
// /proc/sys holds it, or why there is none. Error is absent for a key this
// kernel does not have, too long for a value past sysctlValueLimit, and
// unreadable for anything else, such as a root-only file.
type Sysctl struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
	Error string `json:"error,omitempty"`
}

// sysctlKeyLimit and sysctlValueLimit bound what one inventory carries: the
// server's sysctl rules name far fewer keys, and the values worth comparing
// are a few numbers.
const (
	sysctlKeyLimit   = 128
	sysctlValueLimit = 1024
)

// sysctlKey is a dotted key of lowercase words, as the server validates it:
// no wildcard, no slash and no empty segment, so it names exactly one file
// under /proc/sys and never climbs out.
var sysctlKey = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)+$`)

// SysctlKeyAllowed refuses what the server refuses: kernel.random holds the
// boot ID and entropy state, and a key naming a secret or ending in _key,
// such as net.ipv4.tcp_fastopen_key, holds one.
func SysctlKeyAllowed(key string) bool {
	return len(key) <= 128 && sysctlKey.MatchString(key) &&
		key != "kernel.random" && !strings.HasPrefix(key, "kernel.random.") && !strings.Contains(key, "secret") && !strings.HasSuffix(key, "_key")
}

// ReadSysctls reads the kernel parameters the server's rules name, and no
// others. See sysctls.
func ReadSysctls(keys []string) []Sysctl { return sysctls(procRoot, keys) }

// sysctls reads each allowed key from procRoot/sys, sorted and once each, up
// to sysctlKeyLimit of them. A key that is not allowed is left out, never
// read: the server takes a missing key as not collected.
func sysctls(procRoot string, keys []string) []Sysctl {
	allowed := slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return !SysctlKeyAllowed(key) })
	slices.Sort(allowed)
	allowed = slices.Compact(allowed)
	if len(allowed) > sysctlKeyLimit {
		allowed = allowed[:sysctlKeyLimit]
	}
	out := make([]Sysctl, 0, len(allowed))
	for _, key := range allowed {
		out = append(out, readSysctl(procRoot, key))
	}
	return out
}

func readSysctl(procRoot, key string) Sysctl {
	file, err := os.Open(filepath.Join(procRoot, "sys", strings.ReplaceAll(key, ".", "/")))
	if errors.Is(err, fs.ErrNotExist) {
		return Sysctl{Key: key, Error: "absent"}
	}
	if err != nil {
		return Sysctl{Key: key, Error: "unreadable"}
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, sysctlValueLimit+1))
	switch {
	case err != nil:
		return Sysctl{Key: key, Error: "unreadable"}
	case len(raw) > sysctlValueLimit:
		return Sysctl{Key: key, Error: "too long"}
	}
	return Sysctl{Key: key, Value: strings.ToValidUTF8(strings.TrimRight(string(raw), "\n"), "?")}
}
