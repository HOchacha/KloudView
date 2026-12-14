package inventory

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Only the keys asked for are read, each once and in order; a key the
// kernel lacks is absent, a value past the cap is too long, and a key that
// is not allowed is neither read nor sent.
func TestSysctlsReadOnlyTheAskedKeysUnderProcSys(t *testing.T) {
	root := t.TempDir()
	writeProcFile(t, root, "sys/vm/swappiness", "60\n")
	writeProcFile(t, root, "sys/net/ipv4/tcp_rmem", "4096\t131072\t6291456\n")
	writeProcFile(t, root, "sys/net/ipv4/conf/eth0/rp_filter", "1\n")
	writeProcFile(t, root, "sys/kernel/random/boot_id", "boot\n")
	writeProcFile(t, root, "sys/net/ipv4/tcp_fastopen_secret", "secret\n")
	writeProcFile(t, root, "sys/net/ipv4/tcp_fastopen_key", "00000000-00000000-00000000-00000000\n")
	writeProcFile(t, root, "sys/vm/overcommit_memory", "0\n")
	writeProcFile(t, root, "sys/kernel/long", strings.Repeat("9", sysctlValueLimit+1))
	writeProcFile(t, root, "etc/shadow", "root:x\n")

	got := sysctls(root, []string{
		"vm.swappiness", "net.ipv4.tcp_rmem", "vm.swappiness", "net.ipv4.conf.eth0.rp_filter",
		"net.bridge.bridge-nf-call-iptables", "kernel.long",
		"kernel.random.boot_id", "net.ipv4.tcp_fastopen_secret", "net.ipv4.tcp_fastopen_key", "net.ipv4.conf.*.rp_filter", "..etc.shadow", "vm/overcommit_memory",
	})
	want := []Sysctl{
		{Key: "kernel.long", Error: "too long"},
		{Key: "net.bridge.bridge-nf-call-iptables", Error: "absent"},
		{Key: "net.ipv4.conf.eth0.rp_filter", Value: "1"},
		{Key: "net.ipv4.tcp_rmem", Value: "4096\t131072\t6291456"},
		{Key: "vm.swappiness", Value: "60"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sysctls = %+v, want %+v", got, want)
	}
}

func TestSysctlsStopAtTheKeyLimit(t *testing.T) {
	root := t.TempDir()
	keys := []string{}
	for i := range sysctlKeyLimit + 5 {
		key := "vm.k" + strconv.Itoa(i)
		keys = append(keys, key)
	}
	if got := sysctls(root, keys); len(got) != sysctlKeyLimit {
		t.Fatalf("read %d keys, want %d", len(got), sysctlKeyLimit)
	}
}

func TestASysctlTheAgentMayNotReadIsUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a 0200 file")
	}
	root := t.TempDir()
	writeProcFile(t, root, "sys/vm/drop_caches", "")
	os.Chmod(filepath.Join(root, "sys/vm/drop_caches"), 0o200)
	if got := sysctls(root, []string{"vm.drop_caches"}); !reflect.DeepEqual(got, []Sysctl{{Key: "vm.drop_caches", Error: "unreadable"}}) {
		t.Fatalf("sysctls = %+v", got)
	}
}
