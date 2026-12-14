package metrics

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type statfsFunc func(path string, stat *syscall.Statfs_t) error

// localFilesystems are the filesystem types that hold data on a disk of this
// host. tmpfs, overlay, cgroup and the other kernel mounts are left out: they
// either fill with the memory reading or are not storage at all.
var localFilesystems = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true,
	"zfs": true, "vfat": true, "f2fs": true,
}

var networkFilesystems = map[string]bool{"nfs": true, "nfs4": true}

// metricNameMax is the longest reading name the server accepts.
const metricNameMax = 48

// filesystem is one device worth a usage reading, with every mount of it the
// agent can call statfs through, best first.
type filesystem struct {
	nfs    bool
	places []place
}

type place struct {
	point string // where the host mounts it, which names the reading
	path  string // what the agent calls statfs on to reach it
}

// mountPoint is where the host mounts a filesystem worth a usage reading.
type mountPoint struct {
	point string
	nfs   bool
}

// The prefixes of a mount's readings: space and inodes used on a local
// filesystem, space used on an NFS one.
const (
	spacePrefix = "fs_"
	inodePrefix = "inode_"
	nfsPrefix   = "nfs_"
)

// readings are the names this mount's usage is sent under when the agent
// reads the filesystem there.
func (m mountPoint) readings() []string {
	if m.nfs {
		return []string{mountReadingName(nfsPrefix, m.point)}
	}
	return []string{mountReadingName(spacePrefix, m.point), mountReadingName(inodePrefix, m.point)}
}

// MountEntry is one line of mountinfo: the mount's ID and the ID of the mount
// it sits on, where it is mounted, the device it is on and its type.
type MountEntry struct {
	ID     string
	Parent string
	Point  string
	Device string
	Type   string
}

// HostMountTable reads the mounts of the host's namespace, init's, from
// procRoot/1/mountinfo. The agent's own namespace differs from it: its
// systemd unit lays empty mounts over /home, /root, /run/user, /tmp and
// /var/tmp. Where init's table cannot be read, as with hidepid, the agent's
// own is returned instead, with host false.
func HostMountTable(procRoot string) (entries []MountEntry, host bool, err error) {
	entries, err = ReadMountTable(filepath.Join(procRoot, "1", "mountinfo"))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		entries, err = ReadMountTable(filepath.Join(procRoot, "self", "mountinfo"))
		return entries, false, err
	}
	return entries, true, err
}

// ReadMountTable reads every line of a mountinfo file, in mount order. An
// overlay mount with many layers prints a line far past bufio's 64 KiB
// default, so lines up to 1 MiB are read. A longer one stops the scan with an
// error, and the entries before it are returned beside that error.
func ReadMountTable(path string) ([]MountEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	entries := []MountEntry{}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		before, after, found := strings.Cut(scanner.Text(), " - ")
		fields, tail := strings.Fields(before), strings.Fields(after)
		if !found || len(fields) < 5 || len(tail) < 1 {
			continue
		}
		entries = append(entries, MountEntry{ID: fields[0], Parent: fields[1], Point: unescapeMountPoint(fields[4]), Device: fields[2], Type: tail[0]})
	}
	return entries, scanner.Err()
}

// readMounts lists the host's filesystems worth a usage reading, once per
// device, sorted by the mount point of the first place. A bind mount, a second
// btrfs subvolume, or NFS mounts of two exports of one server filesystem share
// a device and would only repeat its numbers, so each device is read once,
// through the first of its places that answers. A mount point mounted over
// twice is the last mount, the one a path there reaches.
//
// The places where the agent's own namespace reaches the mount come first, in
// mount order, then the paths through init's root, procRoot/1/root, which
// take CAP_SYS_PTRACE. A mount reachable neither way, such as an NFS /home
// under the unit's ProtectHome=true, is no place: a statfs on its path in the
// agent's namespace would measure the empty mount laid over it.
//
// unreached are the mount points the agent's own namespace does not reach,
// in mount order, and host says the table was init's, so a path through
// init's root was tried for each.
func readMounts(procRoot string) (filesystems []filesystem, unreached []mountPoint, host bool) {
	entries, host, _ := HostMountTable(procRoot)
	own := entries
	if host {
		own, _ = ReadMountTable(filepath.Join(procRoot, "self", "mountinfo"))
	}
	reached := reachedDevices(own)
	byPoint := map[string]MountEntry{}
	var order []string
	for _, entry := range entries {
		if !localFilesystems[entry.Type] && !networkFilesystems[entry.Type] {
			continue
		}
		if _, seen := byPoint[entry.Point]; !seen {
			order = append(order, entry.Point)
		}
		byPoint[entry.Point] = entry
	}
	byDevice := map[string]*filesystem{}
	var devices []string
	var throughInit []MountEntry
	for _, point := range order {
		entry := byPoint[point]
		if byDevice[entry.Device] == nil {
			byDevice[entry.Device] = &filesystem{nfs: networkFilesystems[entry.Type]}
			devices = append(devices, entry.Device)
		}
		if reached[point] == entry.Device {
			byDevice[entry.Device].places = append(byDevice[entry.Device].places, place{point, point})
			continue
		}
		unreached = append(unreached, mountPoint{point, networkFilesystems[entry.Type]})
		if host {
			throughInit = append(throughInit, entry)
		}
	}
	for _, entry := range throughInit {
		item := byDevice[entry.Device]
		item.places = append(item.places, place{entry.Point, filepath.Join(procRoot, "1", "root") + entry.Point})
	}
	filesystems = []filesystem{}
	for _, device := range devices {
		if item := byDevice[device]; len(item.places) > 0 {
			filesystems = append(filesystems, *item)
		}
	}
	sort.Slice(filesystems, func(i, j int) bool { return filesystems[i].places[0].point < filesystems[j].places[0].point })
	return filesystems, unreached, host
}

// UnreadableMount is a mount whose usage the agent cannot read: its own
// namespace hides it and init's root, the other way to it, is refused.
// Readings are the names its usage would be sent under, which never arrive.
type UnreadableMount struct {
	Path     string   `json:"path"`
	Readings []string `json:"readings"`
}

// UnreadableMounts lists the host's mounts the agent cannot read, sorted by
// path. A filesystem mounted at two places is still read through the other,
// under that place's name, so only this place's readings are missing.
func UnreadableMounts(procRoot string) []UnreadableMount {
	return unreadableMounts(procRoot, syscall.Statfs)
}

func unreadableMounts(procRoot string, statfs statfsFunc) []UnreadableMount {
	_, unreached, host := readMounts(procRoot)
	var stat syscall.Statfs_t
	if host && statfs(filepath.Join(procRoot, "1", "root")+"/", &stat) == nil {
		return []UnreadableMount{}
	}
	out := make([]UnreadableMount, 0, len(unreached))
	for _, mount := range unreached {
		out = append(out, UnreadableMount{Path: mount.point, Readings: mount.readings()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// reachedDevices maps each mount point in a mount table to the device a path
// there reaches in that table's namespace. A mount is out of reach when a
// mount has been laid over it, or over any mount it sits below.
func reachedDevices(entries []MountEntry) map[string]string {
	byID := map[string]MountEntry{}
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	covered := map[string]bool{}
	for _, entry := range entries {
		if parent, found := byID[entry.Parent]; found && parent.ID != entry.ID && parent.Point == entry.Point {
			covered[parent.ID] = true
		}
	}
	reached := map[string]string{}
	for _, entry := range entries {
		visible := true
		for at, steps := entry, 0; visible && steps <= len(entries); steps++ {
			visible = !covered[at.ID]
			parent, found := byID[at.Parent]
			if !found || parent.ID == at.ID {
				break
			}
			at = parent
		}
		if visible {
			reached[entry.Point] = entry.Device
		}
	}
	return reached
}

// unescapeMountPoint undoes the octal escapes mountinfo writes for a space,
// tab, newline or backslash in a path.
func unescapeMountPoint(field string) string {
	if !strings.Contains(field, `\`) {
		return field
	}
	var out strings.Builder
	for i := 0; i < len(field); i++ {
		if field[i] == '\\' && i+3 < len(field) {
			if value, err := strconv.ParseUint(field[i+1:i+4], 8, 8); err == nil {
				out.WriteByte(byte(value))
				i += 3
				continue
			}
		}
		out.WriteByte(field[i])
	}
	return out.String()
}

// mountReadingName is prefix plus the mount point as a reading name: / is
// root and /var/lib/mysql is var_lib_mysql. A name past the server's limit
// keeps its start and ends in a hash of the whole path, so two long paths
// that share a start stay apart.
func mountReadingName(prefix, point string) string {
	slug := "root"
	if point != "/" {
		slug = readingName(strings.Trim(point, "/"))
	}
	name := prefix + slug
	if len(name) <= metricNameMax {
		return name
	}
	hash := fnv.New32a()
	hash.Write([]byte(point))
	suffix := fmt.Sprintf("_%08x", hash.Sum32())
	return name[:metricNameMax-len(suffix)] + suffix
}

type filesystemReadings struct {
	scalars []reading // fs_max, inode_max, nfs_stalled
	mounts  []reading // fs_<mount> and inode_<mount> per local mount, then nfs_<mount>
}

// filesystemUsage is space and inodes used on each local mount, and space
// used on each NFS mount, in percent as df reports them: used over used plus
// what an unprivileged user can still write.
//
// A statfs on an NFS mount whose server is gone does not return. Those run
// side by side under one deadline, and a mount whose earlier call is still
// out is not asked again: it is counted in nfs_stalled until that call comes
// back, so a dead server costs one blocked goroutine per mount, not one per
// sample.
func filesystemUsage(filesystems []filesystem, statfs statfsFunc, probe *nfsProbe, timeout time.Duration) filesystemReadings {
	var out filesystemReadings
	var nfs []filesystem
	fsMax, inodeMax, local, inodes := 0.0, 0.0, false, false
	for _, item := range filesystems {
		if item.nfs {
			nfs = append(nfs, item)
			continue
		}
		result := statfsFirst(item.places, statfs)
		if result.err != nil {
			continue
		}
		if used, ok := spaceUsed(result.stat); ok {
			out.mounts = append(out.mounts, reading{mountReadingName(spacePrefix, result.point), used})
			fsMax, local = max(fsMax, used), true
		}
		if used, ok := inodesUsed(result.stat); ok {
			out.mounts = append(out.mounts, reading{mountReadingName(inodePrefix, result.point), used})
			inodeMax, inodes = max(inodeMax, used), true
		}
	}
	if local {
		out.scalars = append(out.scalars, reading{"fs_max", fsMax})
	}
	if inodes {
		out.scalars = append(out.scalars, reading{"inode_max", inodeMax})
	}
	if len(nfs) == 0 {
		return out
	}
	calls := make([]<-chan statfsResult, len(nfs))
	for i, item := range nfs {
		calls[i] = probe.start(item.places[0].path, func() statfsResult { return statfsFirst(item.places, statfs) })
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	stalled := 0
	for i := range nfs {
		result, answered := waitStatfs(ctx, calls[i])
		if !answered {
			stalled++
			continue
		}
		if result.err != nil {
			continue
		}
		if used, ok := spaceUsed(result.stat); ok {
			out.mounts = append(out.mounts, reading{mountReadingName(nfsPrefix, result.point), used})
		}
	}
	out.scalars = append(out.scalars, reading{"nfs_stalled", float64(stalled)})
	return out
}

func spaceUsed(stat syscall.Statfs_t) (float64, bool) {
	used := stat.Blocks - stat.Bfree
	if stat.Bfree > stat.Blocks || used+stat.Bavail == 0 {
		return 0, false
	}
	return float64(used) / float64(used+stat.Bavail) * 100, true
}

// inodesUsed has no answer on a filesystem that allocates inodes on demand,
// such as btrfs or vfat, which report a total of zero.
func inodesUsed(stat syscall.Statfs_t) (float64, bool) {
	if stat.Files == 0 || stat.Ffree > stat.Files {
		return 0, false
	}
	return float64(stat.Files-stat.Ffree) / float64(stat.Files) * 100, true
}

type statfsResult struct {
	point string // the mount point of the place that answered
	stat  syscall.Statfs_t
	err   error
}

// statfsFirst asks each place in turn and returns the first answer. A path
// through init's root is refused without CAP_SYS_PTRACE, and the next place
// may still answer.
func statfsFirst(places []place, statfs statfsFunc) statfsResult {
	var result statfsResult
	for _, at := range places {
		result = statfsResult{point: at.point}
		if result.err = statfs(at.path, &result.stat); result.err == nil {
			break
		}
	}
	return result
}

// nfsProbe remembers which filesystems have a statfs still out, by the path
// of their first place.
type nfsProbe struct {
	mu      sync.Mutex
	pending map[string]bool
}

func newNFSProbe() *nfsProbe { return &nfsProbe{pending: map[string]bool{}} }

// start runs read in the background, or returns nil when the previous call
// for key has not returned.
func (p *nfsProbe) start(key string, read func() statfsResult) <-chan statfsResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending[key] {
		return nil
	}
	p.pending[key] = true
	done := make(chan statfsResult, 1)
	go func() {
		result := read()
		p.mu.Lock()
		delete(p.pending, key)
		p.mu.Unlock()
		done <- result
	}()
	return done
}

// waitStatfs takes an answer already in before the deadline counts.
func waitStatfs(ctx context.Context, done <-chan statfsResult) (statfsResult, bool) {
	if done == nil {
		return statfsResult{}, false
	}
	select {
	case result := <-done:
		return result, true
	default:
	}
	select {
	case result := <-done:
		return result, true
	case <-ctx.Done():
		return statfsResult{}, false
	}
}
