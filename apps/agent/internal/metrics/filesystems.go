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

type mount struct {
	point  string // where the host mounts it, which names the reading
	path   string // what the agent calls statfs on to reach it
	device string
	nfs    bool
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

// readMounts lists the host's mounts worth a usage reading, once per
// filesystem, sorted by mount point. A bind mount, or a second btrfs
// subvolume, shares its device with the mount it came from and would only
// repeat its numbers, so the first in mount order is kept. A mount point
// mounted over twice is the last mount, the one a path there reaches.
//
// Each is read where the agent's own namespace reaches that same mount, and
// otherwise through init's root, procRoot/1/root, which takes CAP_SYS_PTRACE.
// A mount reachable neither way, such as an NFS /home under the unit's
// ProtectHome=true, gets no path and so no reading: a statfs on its path in
// the agent's namespace would measure the empty mount laid over it.
func readMounts(procRoot string) []mount {
	entries, host, _ := HostMountTable(procRoot)
	own := entries
	if host {
		own, _ = ReadMountTable(filepath.Join(procRoot, "self", "mountinfo"))
	}
	reached := reachedDevices(own)
	byPoint := map[string]mount{}
	var order []string
	for _, entry := range entries {
		if !localFilesystems[entry.Type] && !networkFilesystems[entry.Type] {
			continue
		}
		if _, seen := byPoint[entry.Point]; !seen {
			order = append(order, entry.Point)
		}
		item := mount{point: entry.Point, device: entry.Device, nfs: networkFilesystems[entry.Type]}
		switch {
		case reached[entry.Point] == entry.Device:
			item.path = entry.Point
		case host:
			item.path = filepath.Join(procRoot, "1", "root") + entry.Point
		}
		byPoint[entry.Point] = item
	}
	devices := map[string]bool{}
	mounts := []mount{}
	for _, point := range order {
		item := byPoint[point]
		if devices[item.device] {
			continue
		}
		devices[item.device] = true
		if item.path != "" {
			mounts = append(mounts, item)
		}
	}
	sort.Slice(mounts, func(i, j int) bool { return mounts[i].point < mounts[j].point })
	return mounts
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
func filesystemUsage(mounts []mount, statfs statfsFunc, probe *nfsProbe, timeout time.Duration) filesystemReadings {
	var out filesystemReadings
	var nfs []mount
	fsMax, inodeMax, local, inodes := 0.0, 0.0, false, false
	for _, item := range mounts {
		if item.nfs {
			nfs = append(nfs, item)
			continue
		}
		var stat syscall.Statfs_t
		if statfs(item.path, &stat) != nil {
			continue
		}
		if used, ok := spaceUsed(stat); ok {
			out.mounts = append(out.mounts, reading{mountReadingName("fs_", item.point), used})
			fsMax, local = max(fsMax, used), true
		}
		if used, ok := inodesUsed(stat); ok {
			out.mounts = append(out.mounts, reading{mountReadingName("inode_", item.point), used})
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
		calls[i] = probe.start(item.path, statfs)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	stalled := 0
	for i, item := range nfs {
		result, answered := waitStatfs(ctx, calls[i])
		if !answered {
			stalled++
			continue
		}
		if result.err != nil {
			continue
		}
		if used, ok := spaceUsed(result.stat); ok {
			out.mounts = append(out.mounts, reading{mountReadingName("nfs_", item.point), used})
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
	stat syscall.Statfs_t
	err  error
}

// nfsProbe remembers which mount points have a statfs still out.
type nfsProbe struct {
	mu      sync.Mutex
	pending map[string]bool
}

func newNFSProbe() *nfsProbe { return &nfsProbe{pending: map[string]bool{}} }

// start runs statfs on point in the background, or returns nil when the
// previous call there has not returned.
func (p *nfsProbe) start(point string, statfs statfsFunc) <-chan statfsResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending[point] {
		return nil
	}
	p.pending[point] = true
	done := make(chan statfsResult, 1)
	go func() {
		var result statfsResult
		result.err = statfs(point, &result.stat)
		p.mu.Lock()
		delete(p.pending, point)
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
