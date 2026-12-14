package probe

import (
	"fmt"
	"strings"
	"testing"
)

const goodConfig = `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":["net.ipv4.ip_forward","vm.swappiness"]}}`

func keys(n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(`"vm.k%d"`, i)
	}
	return strings.Join(out, ",")
}

// Anything the agent does not know, too much of anything, or a key it
// would never read refuses the whole document.
func TestDecodeConfigRefusesTheWholeDocument(t *testing.T) {
	for name, raw := range map[string]string{
		"an unknown field":        `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":[]},"exec":"id"}`,
		"an unknown nested field": `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":[],"paths":["/etc"]}}`,
		"over 24 KiB":             `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":["vm.swappiness"]}}` + strings.Repeat(" ", MaxConfigBytes),
		"trailing data":           goodConfig + `{}`,
		"a newer schema":          `{"schema":2,"version":"5d1f0c9a7be2e410","sysctl":{"keys":[]}}`,
		"no version":              `{"schema":1,"sysctl":{"keys":[]}}`,
		"129 keys":                `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":[` + keys(129) + `]}}`,
		"a kernel.random key":     `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":["vm.swappiness","kernel.random.boot_id"]}}`,
		"a key naming a secret":   `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":["net.ipv4.tcp_fastopen_secret"]}}`,
		"a key ending in _key":    `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":["net.ipv4.tcp_fastopen_key"]}}`,
		"a path instead of a key": `{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":["../../etc/shadow"]}}`,
		"not a document":          `"vm.swappiness"`,
	} {
		t.Run(name, func(t *testing.T) {
			if config, err := DecodeConfig([]byte(raw)); err == nil {
				t.Fatalf("accepted %+v", config)
			}
		})
	}
	if config, err := DecodeConfig([]byte(`{"schema":1,"version":"5d1f0c9a7be2e410","sysctl":{"keys":[` + keys(128) + `]}}`)); err != nil || len(config.Sysctl.Keys) != 128 {
		t.Fatalf("128 keys: %v", err)
	}
}

// A refused document leaves the last good config running and says why;
// the same refusal again is no news, and a good one clears it.
func TestApplyKeepsTheLastGoodConfig(t *testing.T) {
	applied := &Applied{}
	if !applied.Apply([]byte(goodConfig)) || strings.Join(applied.Config.Sysctl.Keys, ",") != "net.ipv4.ip_forward,vm.swappiness" {
		t.Fatalf("applied = %+v", applied)
	}
	if applied.Apply([]byte(goodConfig)) {
		t.Fatal("the same version again counted as a change")
	}
	bad := []byte(`{"schema":1,"version":"0000000000000000","sysctl":{"keys":["kernel.random.uuid"]}}`)
	if !applied.Apply(bad) || applied.Error == "" || applied.Config.Version != "5d1f0c9a7be2e410" {
		t.Fatalf("after a refusal = %+v, want the old config and an error", applied)
	}
	if strings.Contains(applied.Error, "kernel.random") {
		t.Fatalf("error %q names the key", applied.Error)
	}
	if applied.Apply(bad) {
		t.Fatal("the same refusal again counted as a change")
	}
	report := applied.Report()
	if report.ConfigSchema != Schema || report.ConfigVersion != "5d1f0c9a7be2e410" || report.ConfigError != applied.Error {
		t.Fatalf("report = %+v", report)
	}
	if !applied.Apply([]byte(goodConfig)) || applied.Error != "" {
		t.Fatalf("a good document did not clear the refusal: %+v", applied)
	}
}
