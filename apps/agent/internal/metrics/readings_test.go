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
	writeFile(t, filepath.Join(root, "self/mountinfo"), mountinfo)
	var points []string
	filesystems, _, _ := readMounts(root)
	for _, item := range filesystems {
		points = append(points, fmt.Sprintf("%s nfs=%v", item.places[0].point, item.nfs))
	}
	want := []string{"/ nfs=false", "/boot nfs=false", "/boot/efi nfs=false", "/data disk nfs=false",
		"/mnt/old nfs=false", "/mnt/primary nfs=true", longMount + " nfs=false"}
	if strings.Join(points, "|") != strings.Join(want, "|") {
		t.Fatalf("mounts =\n%s\nwant\n%s", strings.Join(points, "\n"), strings.Join(want, "\n"))
	}
}

func TestMountReadingsAreNamedForTheirPathAndFitTheServer(t *testing.T) {
	mounts := []filesystem{{places: []place{{"/", "/"}}}, {places: []place{{"/var/lib/mysql", "/var/lib/mysql"}}}, {places: []place{{longMount, longMount}}}}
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

// The host's namespace, init's: an NFS /home with a local disk below it, a
// data disk, and /mnt/late mounted after the agent started and never
// propagated to it.
const hostMountinfo = `25 1 252:1 / / rw - ext4 /dev/vda1 rw
40 25 0:60 / /home rw - nfs4 10.0.0.5:/home rw
42 40 8:32 / /home/big rw - xfs /dev/sdc rw
41 25 8:16 / /data rw - xfs /dev/sdb rw
43 25 8:48 / /mnt/late rw - ext4 /dev/sdd rw
`

// The agent's namespace under ProtectHome=true: the same mounts, with an
// empty tmpfs laid over /home that hides it and everything below it.
const agentMountinfo = `125 101 252:1 / / ro - ext4 /dev/vda1 rw
140 125 0:60 / /home ro - nfs4 10.0.0.5:/home rw
142 140 8:32 / /home/big ro - xfs /dev/sdc rw
141 125 8:16 / /data ro - xfs /dev/sdb rw
150 140 0:25 / /home ro - tmpfs tmpfs ro
`

// overlayStatfs answers the agent's own paths as the overlay would: / and
// /data with their real usage, and /home and below with the near-empty tmpfs
// laid over them. Paths under init's root answer from host, or are refused
// as they are to an agent without CAP_SYS_PTRACE when host is nil.
func overlayStatfs(initRoot string, host map[string][2]uint64) statfsFunc {
	own := fakeStatfs(map[string][2]uint64{"/": {500, 50}, "/data": {300, 30}, "/home": {1, 1}, "/home/big": {1, 1}})
	return func(path string, stat *syscall.Statfs_t) error {
		point, underInit := strings.CutPrefix(path, initRoot)
		if !underInit {
			return own(path, stat)
		}
		if host == nil {
			return syscall.EACCES
		}
		return fakeStatfs(host)(point, stat)
	}
}

func collectMounts(t *testing.T, root string, statfs statfsFunc) map[string]float64 {
	t.Helper()
	values := newCollector(root, statfs, time.Second).Collect().Values
	for name, value := range values {
		if value == 0.1 || (strings.HasPrefix(name, "inode_") && value == 1) {
			t.Errorf("%s = %v comes from the tmpfs over /home", name, value)
		}
	}
	return values
}

// With the right to read init's root, the mounts the agent's namespace hides
// or never got are read there, and each reading is the host's filesystem.
func TestMountsTheAgentCannotReachAreReadThroughInitsRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "proc/1/mountinfo"), hostMountinfo)
	writeFile(t, filepath.Join(root, "proc/self/mountinfo"), agentMountinfo)
	initRoot := filepath.Join(root, "proc/1/root")
	values := collectMounts(t, root, overlayStatfs(initRoot, map[string][2]uint64{
		"/home": {900, 0}, "/home/big": {700, 70}, "/mnt/late": {200, 20},
	}))
	for name, want := range map[string]float64{
		"fs_root": 50, "fs_data": 30, "nfs_home": 90, "fs_home_big": 70, "inode_home_big": 70,
		"fs_mnt_late": 20, "nfs_stalled": 0,
	} {
		if got, found := values[name]; !found || got != want {
			t.Errorf("%s = %v (found %v), want %v", name, got, found, want)
		}
	}
}

// Without that right, what the agent's namespace hides has no reading at all:
// unknown, rather than the tmpfs laid over it.
func TestMountsHiddenFromTheAgentHaveNoReading(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "proc/1/mountinfo"), hostMountinfo)
	writeFile(t, filepath.Join(root, "proc/self/mountinfo"), agentMountinfo)
	values := collectMounts(t, root, overlayStatfs(filepath.Join(root, "proc/1/root"), nil))
	if values["fs_root"] != 50 || values["fs_data"] != 30 {
		t.Fatalf("values = %v, want fs_root 50 and fs_data 30", values)
	}
	for _, name := range []string{"nfs_home", "fs_home_big", "inode_home_big", "fs_mnt_late"} {
		if value, found := values[name]; found {
			t.Errorf("%s = %v, want no reading", name, value)
		}
	}
}

// Where init's mount table cannot be read, the agent's own is all there is,
// and the mounts the tmpfs covers in it have no reading.
func TestMountsCoveredInTheAgentsOwnTableHaveNoReading(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "proc/self/mountinfo"), agentMountinfo)
	values := collectMounts(t, root, overlayStatfs(filepath.Join(root, "proc/1/root"), map[string][2]uint64{
		"/home": {900, 0}, "/home/big": {700, 70},
	}))
	if values["fs_root"] != 50 || values["fs_data"] != 30 {
		t.Fatalf("values = %v, want fs_root 50 and fs_data 30", values)
	}
	for _, name := range []string{"nfs_home", "fs_home_big", "inode_home_big"} {
		if value, found := values[name]; found {
			t.Errorf("%s = %v, want no reading", name, value)
		}
	}
}

// Two exports of one NFS server filesystem share one device: /home, which the
// unit hides and which comes first in mount order, and /export, which the
// agent reaches. /export is read where the agent reaches it, with or without
// the right to read init's root.
func TestAnNFSDeviceHiddenAtOneMountIsReadWhereTheAgentReachesIt(t *testing.T) {
	host := "25 1 252:1 / / rw - ext4 /dev/vda1 rw\n" +
		"40 25 0:60 /export/home /home rw - nfs4 10.0.0.5:/export/home rw\n" +
		"44 25 0:60 /export /export rw - nfs4 10.0.0.5:/export rw\n"
	agent := "125 101 252:1 / / ro - ext4 /dev/vda1 rw\n" +
		"140 125 0:60 /export/home /home ro - nfs4 10.0.0.5:/export/home rw\n" +
		"144 125 0:60 /export /export ro - nfs4 10.0.0.5:/export rw\n" +
		"150 140 0:25 / /home ro - tmpfs tmpfs ro\n"
	for _, initReadable := range []bool{false, true} {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "proc/1/mountinfo"), host)
		writeFile(t, filepath.Join(root, "proc/self/mountinfo"), agent)
		initRoot := filepath.Join(root, "proc/1/root")
		own := fakeStatfs(map[string][2]uint64{"/": {500, 50}, "/home": {1, 1}, "/export": {600, 0}})
		throughInit := fakeStatfs(map[string][2]uint64{"/": {500, 50}, "/home": {600, 0}, "/export": {600, 0}})
		statfs := func(path string, stat *syscall.Statfs_t) error {
			point, underInit := strings.CutPrefix(path, initRoot)
			switch {
			case !underInit:
				return own(path, stat)
			case !initReadable:
				return syscall.EACCES
			}
			return throughInit(point, stat)
		}
		values := newCollector(root, statfs, time.Second).Collect().Values
		if values["nfs_export"] != 60 || values["nfs_stalled"] != 0 {
			t.Errorf("init readable %v: values = %v, want nfs_export 60", initReadable, values)
		}
		if value, found := values["nfs_home"]; found {
			t.Errorf("init readable %v: nfs_home = %v, want the device read once, as /export", initReadable, value)
		}
		// /home is listed as unreadable only when init's root is refused:
		// a rule on nfs_home can then never see a reading. /export is read
		// and never listed.
		want := "[]"
		if !initReadable {
			want = "[{/home [nfs_home]}]"
		}
		if got := fmt.Sprint(unreadableMounts(filepath.Join(root, "proc"), statfs)); got != want {
			t.Errorf("init readable %v: unreadable = %s, want %s", initReadable, got, want)
		}
	}
}

// Where only the agent's own table can be read, every mount the unit's tmpfs
// covers is unreadable, under each name its usage would have been sent as.
func TestMountsCoveredInTheAgentsOwnTableAreListedUnreadable(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "proc/self/mountinfo"), agentMountinfo)
	statfs := overlayStatfs(filepath.Join(root, "proc/1/root"), map[string][2]uint64{"/": {500, 50}})
	got := fmt.Sprint(unreadableMounts(filepath.Join(root, "proc"), statfs))
	if want := "[{/home [nfs_home]} {/home/big [fs_home_big inode_home_big]}]"; got != want {
		t.Fatalf("unreadable = %s, want %s", got, want)
	}
}

// A place that refuses statfs does not lose the filesystem when another
// place of it answers.
func TestAFilesystemIsReadThroughTheNextPlaceWhenOneIsRefused(t *testing.T) {
	statfs := func(path string, stat *syscall.Statfs_t) error {
		if path == "/proc/1/root/srv/a" {
			return syscall.EACCES
		}
		return fakeStatfs(map[string][2]uint64{"/proc/1/root/srv/b": {400, 40}})(path, stat)
	}
	places := []place{{"/srv/a", "/proc/1/root/srv/a"}, {"/srv/b", "/proc/1/root/srv/b"}}
	result := filesystemUsage([]filesystem{{places: places}, {nfs: true, places: places}}, statfs, newNFSProbe(), time.Second)
	got := map[string]float64{}
	for _, item := range result.mounts {
		got[item.name] = item.value
	}
	if got["fs_srv_b"] != 40 || got["inode_srv_b"] != 40 || got["nfs_srv_b"] != 40 || len(got) != 3 {
		t.Fatalf("readings = %v, want fs_, inode_ and nfs_srv_b at 40", got)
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

// CRC errors point at a cable or switch port. Like errors and drops they are
// sent as a rate since the previous sample, never on the first sample, never
// after the counter went down, and not at all by a driver without the counter.
func TestLinkReadingsSendCRCErrorsAsARate(t *testing.T) {
	sysNet := t.TempDir()
	items := []Interface{{Name: "eno1", Kind: KindPhysical}, {Name: "eno2", Kind: KindPhysical}}
	crc := func(value int) {
		writeFile(t, filepath.Join(sysNet, "eno1", "statistics", "rx_crc_errors"), fmt.Sprintf("%d\n", value))
	}
	fakeNIC(t, sysNet, "eno1", "1", 0, 0)
	fakeNIC(t, sysNet, "eno2", "1", 0, 0) // no rx_crc_errors file
	crc(100)
	previous := map[string]nicCounters{}
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	readings := func(at time.Time) map[string]float64 {
		got := map[string]float64{}
		for _, item := range linkReadings(sysNet, items, previous, at).nics {
			got[item.name] = item.value
		}
		return got
	}
	if got, sent := readings(start)["nic_crc_eno1"]; sent {
		t.Fatalf("first sample sent nic_crc_eno1 = %v; there is no previous reading", got)
	}
	crc(130)
	got := readings(start.Add(10 * time.Second))
	if got["nic_crc_eno1"] != 3 {
		t.Fatalf("nic_crc_eno1 = %v, want 3 per second", got["nic_crc_eno1"])
	}
	if _, sent := got["nic_crc_eno2"]; sent || got["nic_errors_eno2"] != 0 {
		t.Fatalf("eno2 without a CRC counter sent %v", got)
	}
	crc(5)
	if value, sent := readings(start.Add(20 * time.Second))["nic_crc_eno1"]; sent {
		t.Fatalf("after a CRC counter reset nic_crc_eno1 = %v", value)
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

// Readings from outside the collector fill only the room the cap leaves,
// and never displace one the collector took.
func TestAddedReadingsRankBelowTheCollectorsOwn(t *testing.T) {
	sample := Sample{Values: map[string]float64{"cpu_iowait": 1}}
	for i := range maxReadings - 2 {
		sample.Values[fmt.Sprintf("fs_m%d", i)] = 1
	}
	sample.Add(map[string]float64{"ping_rtt_core1": 3, "ping_loss_core1": 0, "cpu_iowait": 99})
	if len(sample.Values) != maxReadings || sample.Values["cpu_iowait"] != 1 || sample.Values["ping_loss_core1"] != 0 {
		t.Fatalf("values = %d, cpu_iowait %v", len(sample.Values), sample.Values["cpu_iowait"])
	}
	if _, kept := sample.Values["ping_rtt_core1"]; kept {
		t.Fatal("a ping reading went past the cap")
	}
	var empty Sample
	empty.Add(map[string]float64{"ping_loss_gw": 100})
	if empty.Values["ping_loss_gw"] != 100 {
		t.Fatalf("values = %v", empty.Values)
	}
}
