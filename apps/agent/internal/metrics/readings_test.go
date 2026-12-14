package metrics

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeStatfs answers every path with the same 1000-block filesystem, used and
// inode counts taken from the table, and an error for anything not in it.
func fakeStatfs(table map[string][2]uint64) statfsFunc {
	return func(path string, stat *syscall.Statfs_t) error {
		usage, found := table[path]
		if !found {
			return syscall.ENOENT
		}
		*stat = syscall.Statfs_t{Blocks: 1000, Bfree: 1000 - usage[0], Bavail: 1000 - usage[0], Files: 100, Ffree: 100 - usage[1]}
		return nil
	}
}

const longMount = "/var/lib/cloudstack/primary/storage/pools/a-very-long-pool-name"

// What this host's mount table looks like, plus a bind mount, a mount over a
// mount, a path with a space, an NFS share and a path too long for a name.
var mountinfo = strings.Join([]string{
	`22 1 0:21 / /proc rw,nosuid - proc proc rw`,
	`25 1 252:1 / / rw,relatime shared:1 - ext4 /dev/vda1 rw`,
	`26 25 0:25 / /run rw,nosuid - tmpfs tmpfs rw`,
	`27 25 0:26 / /var/lib/docker/overlay2/abc/merged rw - overlay overlay rw`,
	`28 25 259:0 / /boot rw - ext4 /dev/vda16 rw`,
	`29 28 253:15 / /boot/efi rw - vfat /dev/vda15 rw`,
	`30 25 252:1 /srv /srv/bind rw - ext4 /dev/vda1 rw`,
	`31 25 8:16 / /data\040disk rw - xfs /dev/sdb rw`,
	`32 25 8:32 / /mnt/old rw - xfs /dev/sdc rw`,
	`33 25 8:48 / /mnt/old rw - xfs /dev/sdd rw`,
	`34 25 0:50 / /mnt/primary rw - nfs4 10.0.0.5:/export rw`,
	`35 25 8:64 / ` + longMount + ` rw - ext4 /dev/sde rw`,
}, "\n")

func TestMountsAreRealFilesystemsOncePerDevice(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "mountinfo"), mountinfo)
	var points []string
	for _, item := range readMounts(filepath.Join(root, "mountinfo")) {
		points = append(points, fmt.Sprintf("%s nfs=%v", item.point, item.nfs))
	}
	want := []string{"/ nfs=false", "/boot nfs=false", "/boot/efi nfs=false", "/data disk nfs=false",
		"/mnt/old nfs=false", "/mnt/primary nfs=true", longMount + " nfs=false"}
	if strings.Join(points, "|") != strings.Join(want, "|") {
		t.Fatalf("mounts =\n%s\nwant\n%s", strings.Join(points, "\n"), strings.Join(want, "\n"))
	}
}

func TestMountReadingsAreNamedForTheirPathAndFitTheServer(t *testing.T) {
	mounts := []mount{{point: "/", device: "a"}, {point: "/var/lib/mysql", device: "b"}, {point: longMount, device: "c"}}
	statfs := fakeStatfs(map[string][2]uint64{"/": {850, 10}, "/var/lib/mysql": {400, 95}, longMount: {100, 1}})
	got := map[string]float64{}
	result := filesystemUsage(mounts, statfs, newNFSProbe(), time.Second)
	for _, item := range append(result.scalars, result.mounts...) {
		got[item.name] = item.value
	}
	for name, value := range map[string]float64{
		"fs_root": 85, "inode_root": 10, "fs_var_lib_mysql": 40, "inode_var_lib_mysql": 95,
		"fs_max": 85, "inode_max": 95,
	} {
		if got[name] != value {
			t.Errorf("%s = %v, want %v (all: %v)", name, got[name], value, got)
		}
	}
	long := mountReadingName("inode_", longMount)
	if !regexp.MustCompile(`^inode_var_lib_cloudstack_[a-z0-9_]*_[0-9a-f]{8}$`).MatchString(long) || len(long) != 48 {
		t.Fatalf("long name = %q (%d chars), want its start cut to 48 with a hash", long, len(long))
	}
	if other := mountReadingName("inode_", longMount+"2"); other == long {
		t.Fatalf("two long paths that share a start got the same name %q", long)
	}
	if got[long] != 1 {
		t.Fatalf("%s = %v, want 1", long, got[long])
	}
	if _, found := got["nfs_stalled"]; found {
		t.Fatalf("a host without NFS reported nfs_stalled")
	}
}

// A dead NFS server makes statfs hang. The sample still goes out on time,
// says how many mounts did not answer, and does not pile a new blocked call
// onto the mount every interval.
func TestAHungNFSMountDoesNotHoldUpCollect(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "proc/self/mountinfo"), mountinfo)
	release := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	local := fakeStatfs(map[string][2]uint64{"/": {500, 50}})
	statfs := func(path string, stat *syscall.Statfs_t) error {
		if path != "/mnt/primary" {
			return local(path, stat)
		}
		mu.Lock()
		calls++
		mu.Unlock()
		<-release
		*stat = syscall.Statfs_t{Blocks: 1000, Bfree: 300, Bavail: 300}
		return nil
	}
	collector := newCollector(root, statfs, 50*time.Millisecond)
	for range 3 {
		start := time.Now()
		values := collector.Collect().Values
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Collect took %v with a hung mount", elapsed)
		}
		if values["nfs_stalled"] != 1 || values["fs_root"] != 50 {
			t.Fatalf("values = %v, want nfs_stalled 1 and fs_root 50", values)
		}
		if _, found := values["nfs_mnt_primary"]; found {
			t.Fatalf("a mount that did not answer has a reading: %v", values)
		}
	}
	mu.Lock()
	if calls != 1 {
		t.Fatalf("statfs on the hung mount ran %d times, want once until it returns", calls)
	}
	mu.Unlock()

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		values := collector.Collect().Values
		if values["nfs_stalled"] == 0 && values["nfs_mnt_primary"] == 70 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the server came back, values = %v", values)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A fake /sys/block: a virtio disk, a loop device, a device-mapper volume and
// a CD drive. Partitions are not there, as in sysfs.
func fakeDisks(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, under := range map[string]string{
		"vda": "pci0000:00/0000:00:05.0/virtio2/block", "loop0": "virtual/block",
		"dm-0": "virtual/block", "sr0": "pci0000:00/0000:00:01.1/ata2/block",
	} {
		dir := filepath.Join(root, "sys/devices", under, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "sys/block"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir, filepath.Join(root, "sys/block", name)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func diskstats(ticks map[string]int) string {
	var lines []string
	for _, name := range []string{"loop0", "vda", "vda1", "sr0", "dm-0"} {
		// major minor name, ten counters, then io_ticks and weighted time.
		lines = append(lines, fmt.Sprintf("  253 0 %s 1 2 3 4 5 6 7 8 9 %d 11", name, ticks[name]))
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestDiskUtilisationIsBusyTimeOverElapsedTimeForPhysicalDisks(t *testing.T) {
	root := fakeDisks(t)
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(root, "proc/diskstats")
	writeFile(t, path, diskstats(map[string]int{"vda": 1000, "vda1": 1000, "loop0": 0, "sr0": 0, "dm-0": 0}))
	first := diskUtilisation(root, diskTicks{}, start)
	if len(first.scalars)+len(first.devices) != 0 {
		t.Fatalf("first reading = %+v, want nothing until there is a second", first)
	}
	writeFile(t, path, diskstats(map[string]int{"vda": 3500, "vda1": 3500, "loop0": 9000, "sr0": 9000, "dm-0": 9000}))
	second := diskUtilisation(root, first.next, start.Add(10*time.Second))
	want := []reading{{"disk_util_vda", 25}}
	if fmt.Sprint(second.devices) != fmt.Sprint(want) || fmt.Sprint(second.scalars) != fmt.Sprint([]reading{{"disk_util_max", 25}}) {
		t.Fatalf("second reading = %+v / %+v, want vda alone at 25%%", second.devices, second.scalars)
	}
	// A counter that went backwards is a reset, not negative time.
	writeFile(t, path, diskstats(map[string]int{"vda": 10}))
	if reset := diskUtilisation(root, second.next, start.Add(20*time.Second)); len(reset.devices)+len(reset.scalars) != 0 {
		t.Fatalf("after a reset = %+v, want nothing", reset)
	}
}

func fakeNIC(t *testing.T, sysNet, name, carrier string, errors, drops int) {
	t.Helper()
	dir := filepath.Join(sysNet, name)
	if carrier != "" {
		writeFile(t, filepath.Join(dir, "carrier"), carrier+"\n")
	}
	for file, value := range map[string]int{"rx_errors": errors, "tx_errors": 0, "rx_dropped": drops, "tx_dropped": 0} {
		writeFile(t, filepath.Join(dir, "statistics", file), fmt.Sprintf("%d\n", value))
	}
}

func TestLinkReadingsCountLostCarrierAndErrorRates(t *testing.T) {
	sysNet := t.TempDir()
	items := []Interface{
		{Name: "eno1", Kind: KindPhysical}, {Name: "eno2", Kind: KindPhysical},
		{Name: "eno3", Kind: KindPhysical}, {Name: "br0", Kind: KindBridge},
	}
	fakeNIC(t, sysNet, "eno1", "1", 10, 100)
	fakeNIC(t, sysNet, "eno2", "0", 0, 0)
	fakeNIC(t, sysNet, "eno3", "", 0, 0) // administratively down: no carrier file
	fakeNIC(t, sysNet, "br0", "0", 0, 0)
	previous := map[string]nicCounters{}
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	first := linkReadings(sysNet, items, previous, start)
	if fmt.Sprint(first.scalars) != fmt.Sprint([]reading{{"link_down", 1}}) {
		t.Fatalf("link_down = %v, want 1: eno2 lost its carrier, eno3 is down on purpose", first.scalars)
	}
	if fmt.Sprint(first.nics) != fmt.Sprint([]reading{{"link_eno1", 1}, {"link_eno2", 0}}) {
		t.Fatalf("first nics = %v", first.nics)
	}

	fakeNIC(t, sysNet, "eno1", "1", 30, 150)
	second := linkReadings(sysNet, items, previous, start.Add(10*time.Second))
	got := map[string]float64{}
	for _, item := range second.nics {
		got[item.name] = item.value
	}
	if got["nic_errors_eno1"] != 2 || got["nic_drops_eno1"] != 5 || got["nic_errors_eno2"] != 0 {
		t.Fatalf("rates = %v, want eno1 at 2 errors/s and 5 drops/s", got)
	}

	// A driver reload zeroes the counters; that is not a negative rate.
	fakeNIC(t, sysNet, "eno1", "1", 1, 1)
	third := linkReadings(sysNet, items, previous, start.Add(20*time.Second))
	for _, item := range third.nics {
		if strings.HasSuffix(item.name, "_eno1") && item.name != "link_eno1" {
			t.Fatalf("after a counter reset eno1 has %s = %v", item.name, item.value)
		}
	}
}

func TestClockSyncComesFromTheKernelStatus(t *testing.T) {
	// What this host's adjtimex returned with timesyncd synchronised.
	if got := timexReadings(0x2001, 488000); fmt.Sprint(got) != fmt.Sprint([]reading{{"ntp_synced", 1}, {"ntp_maxerror_ms", 488}}) {
		t.Fatalf("synced = %v", got)
	}
	if got := timexReadings(0x2041, 16000000); got[0].value != 0 || got[1].value != 16000 {
		t.Fatalf("unsynced = %v, want ntp_synced 0", got)
	}
}

func TestSwapIsUsedOverTotalAndAbsentWithoutSwap(t *testing.T) {
	if got := swapReading(parseMeminfo("SwapTotal: 2000 kB\nSwapFree: 1500 kB\n")); fmt.Sprint(got) != fmt.Sprint([]reading{{"swap", 25}}) {
		t.Fatalf("swap = %v, want 25", got)
	}
	if got := swapReading(parseMeminfo("SwapTotal: 0 kB\nSwapFree: 0 kB\n")); got != nil {
		t.Fatalf("no swap = %v, want no reading", got)
	}
}

func TestIOWaitIsItsShareOfCPUTime(t *testing.T) {
	previous := parseCPULine("cpu  100 0 100 700 100 0 0 0")
	current := parseCPULine("cpu  150 0 150 800 300 0 0 0")
	if got := iowaitReading(previous, current); fmt.Sprint(got) != fmt.Sprint([]reading{{"cpu_iowait", 50}}) {
		t.Fatalf("iowait = %v, want 50: 200 of 400 jiffies", got)
	}
	if got := iowaitReading(cpuTimes{}, current); got != nil {
		t.Fatalf("first reading = %v, want nothing", got)
	}
}

// The server refuses a whole sample past 64 readings, so the agent drops the
// least important ones itself, the same ones every time.
func TestReadingsPastTheServerLimitAreDroppedLowestPriorityFirst(t *testing.T) {
	tier := func(prefix string, count int) []reading {
		out := make([]reading, count)
		for i := range out {
			out[i] = reading{fmt.Sprintf("%s%02d", prefix, i), float64(i)}
		}
		return out
	}
	scalars, uplinks, mounts, links, disks := tier("scalar_", 9), tier("net_", 16), tier("fs_", 30), tier("link_", 10), tier("disk_util_", 5)
	values := keepReadings(scalars, uplinks, mounts, links, disks)
	if len(values) != maxReadings {
		t.Fatalf("kept %d of 70, want %d", len(values), maxReadings)
	}
	for _, kept := range append(append(append([]reading{}, scalars...), uplinks...), mounts...) {
		if _, found := values[kept.name]; !found {
			t.Errorf("%s was dropped before a lower tier", kept.name)
		}
	}
	for i, item := range links {
		if _, found := values[item.name]; found != (i < 9) {
			t.Errorf("%s kept = %v, want the first 9 links kept", item.name, found)
		}
	}
	for _, item := range disks {
		if _, found := values[item.name]; found {
			t.Errorf("%s kept, want every per-disk reading dropped", item.name)
		}
	}
	if again := keepReadings(scalars, uplinks, mounts, links, disks); fmt.Sprint(again) != fmt.Sprint(values) {
		t.Fatal("the same readings kept a different set")
	}
}
