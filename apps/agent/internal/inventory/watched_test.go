package inventory

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeProcFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The tables are as a little-endian kernel prints them, as on x86 and arm64.
func TestListenersAreReadFromTheKernelSocketTables(t *testing.T) {
	if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
		t.Skip("the fixture is a little-endian kernel's")
	}
	root := t.TempDir()
	header := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	writeProcFile(t, root, "net/tcp", header+
		"   0: 00000000:0CEA 00000000:0000 0A 00000000:00000000 00:00000000 00000000   112        0 2001 1\n"+ // 0.0.0.0:3306
		"   1: 0100007F:D6D8 00000000:0000 0A 00000000:00000000 00:00000000 00000000   112        0 2002 1\n"+ // 127.0.0.1:55000
		"   2: 0100007F:D6D8 00000000:0000 0A 00000000:00000000 00:00000000 00000000   112        0 2003 1\n"+ // the same, SO_REUSEPORT
		"   3: 0500000A:0CEA 0900000A:B3A2 01 00000000:00000000 00:00000000 00000000   112        0 2004 1\n") // a client connection
	writeProcFile(t, root, "net/tcp6", header+
		"   0: 00000000000000000000000000000000:01BB 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3001 1\n"+ // [::]:443
		"   1: 0000000000000000FFFF00000500000A:0050 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3002 1\n") // [::ffff:10.0.0.5]:80
	writeProcFile(t, root, "net/udp", header+
		"   0: 3500007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000   101        0 4001 2 0\n"+ // 127.0.0.53:53
		"   1: 0500000A:A1B2 0800000A:0035 01 00000000:00000000 00:00000000 00000000     0        0 4002 2 0\n") // a connected client
	// udp6 is missing, as on a host with IPv6 off.

	got := listeners(root)
	want := []Listener{
		{Protocol: "tcp", Address: "10.0.0.5", Port: 80},
		{Protocol: "tcp", Address: "::", Port: 443},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 3306},
		{Protocol: "tcp", Address: "127.0.0.1", Port: 55000},
		{Protocol: "udp", Address: "127.0.0.53", Port: 53},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("listeners =\n%v\nwant\n%v", got, want)
	}
}

// No table at all is unknown, not a host with every port closed; a host with
// tables and no listener is the latter.
func TestListenersAreUnknownWithoutTables(t *testing.T) {
	if got := listeners(t.TempDir()); got != nil {
		t.Fatalf("no /proc/net: %v, want nil", got)
	}
	root := t.TempDir()
	writeProcFile(t, root, "net/tcp", "  sl  local_address rem_address   st\n")
	if got := listeners(root); got == nil || len(got) != 0 {
		t.Fatalf("an empty table: %#v, want an empty list", got)
	}
}

func TestMountsListRealFilesystemsOncePerPath(t *testing.T) {
	root := t.TempDir()
	writeProcFile(t, root, "self/mountinfo", ""+
		"22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n"+
		"23 22 0:21 / /proc rw,nosuid shared:5 - proc proc rw\n"+
		"24 22 0:26 / /sys/fs/cgroup rw shared:9 - cgroup2 cgroup2 rw\n"+
		"25 22 0:24 / /run rw,nosuid shared:6 - tmpfs tmpfs rw\n"+
		"26 22 8:17 / /var/lib/mysql rw,noatime shared:30 - xfs /dev/sdb1 rw\n"+
		"27 22 0:50 / /mnt/secondary rw shared:40 - nfs4 10.0.0.9:/export/secondary rw\n"+
		"28 22 8:33 / /mnt/my\\040disk rw shared:41 - ext4 /dev/sdc1 rw\n"+
		"29 22 0:60 / /var/lib/docker/overlay2/abc/merged rw - overlay overlay rw\n"+
		"30 26 8:49 / /var/lib/mysql rw shared:42 - ext4 /dev/sdd1 rw\n")

	got := mounts(root)
	want := []Mount{
		{Path: "/", Type: "ext4", Source: "/dev/sda1"},
		{Path: "/mnt/my disk", Type: "ext4", Source: "/dev/sdc1"},
		{Path: "/mnt/secondary", Type: "nfs4", Source: "10.0.0.9:/export/secondary"},
		{Path: "/run", Type: "tmpfs", Source: "tmpfs"},
		{Path: "/var/lib/mysql", Type: "ext4", Source: "/dev/sdd1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mounts =\n%v\nwant\n%v", got, want)
	}
	if got := mounts(t.TempDir()); got != nil {
		t.Fatalf("no mountinfo: %v, want nil", got)
	}
}
