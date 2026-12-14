package inventory

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/kloudview/kloudview/apps/agent/internal/metrics"
)

// Listener is a socket waiting for traffic: a TCP socket in LISTEN, or a UDP
// socket bound with no peer. The server matches port rules against these.
type Listener struct {
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
}

// Mount is a mounted filesystem the server matches mount rules against. What
// was mounted is left out: a curlftpfs or sshfs source can carry a password.
type Mount struct {
	Path string `json:"path"`
	Type string `json:"fstype"`
}

// watchListLimit caps the listener and mount lists. A host past it is a
// runaway, and an inventory over the server's 1 MiB limit is refused whole,
// which would leave every rule judging the last one that fit.
const watchListLimit = 1024

// socketTables are the kernel's socket lists and the state that makes a row
// a listener in each: 0A is TCP_LISTEN, and 07 is a UDP socket that has not
// connected to a peer.
var socketTables = []struct{ file, protocol, state string }{
	{"tcp", "tcp", "0A"},
	{"tcp6", "tcp", "0A"},
	{"udp", "udp", "07"},
	{"udp6", "udp", "07"},
}

// listeners reads the listening sockets of this network namespace from
// /proc/net, once per protocol, address and port: SO_REUSEPORT lets several
// sockets share one. Nil when no table could be read, which the server takes
// as unknown rather than every port closed. The second result says the list
// stopped at watchListLimit.
func listeners(procRoot string) ([]Listener, bool) {
	seen := map[Listener]bool{}
	read := false
	for _, table := range socketTables {
		file, err := os.Open(filepath.Join(procRoot, "net", table.file))
		if err != nil {
			continue
		}
		read = true
		scanner := bufio.NewScanner(file)
		scanner.Scan() // the header
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 4 || fields[3] != table.state {
				continue
			}
			address, port, ok := socketAddress(fields[1])
			if ok {
				seen[Listener{Protocol: table.protocol, Address: address.String(), Port: port}] = true
			}
		}
		file.Close()
		if scanner.Err() != nil {
			return nil, false
		}
	}
	if !read {
		return nil, false
	}
	out := make([]Listener, 0, len(seen))
	for listener := range seen {
		out = append(out, listener)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		return a.Address < b.Address
	})
	return capped(out)
}

func capped[T any](list []T) ([]T, bool) {
	if len(list) > watchListLimit {
		return list[:watchListLimit], true
	}
	return list, false
}

// socketAddress decodes a local_address field such as 0100007F:1F90. The
// kernel prints the address as 32-bit words in host byte order and the port
// as a number, so 0100007F is 127.0.0.1 on a little-endian machine.
func socketAddress(field string) (netip.Addr, int, bool) {
	hexAddress, hexPort, found := strings.Cut(field, ":")
	raw, err := hex.DecodeString(hexAddress)
	port, portErr := strconv.ParseUint(hexPort, 16, 16)
	if !found || err != nil || portErr != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.Addr{}, 0, false
	}
	bytes := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		binary.NativeEndian.PutUint32(bytes[i:], binary.BigEndian.Uint32(raw[i:]))
	}
	address, _ := netip.AddrFromSlice(bytes)
	return address.Unmap(), int(port), true
}

// pseudoFilesystems are kernel interfaces mounted as filesystems. They are
// on every host, hold no data, and a container host has hundreds of them.
var pseudoFilesystems = map[string]bool{
	"proc": true, "sysfs": true, "cgroup": true, "cgroup2": true, "devpts": true,
	"mqueue": true, "debugfs": true, "tracefs": true, "securityfs": true,
	"pstore": true, "bpf": true, "configfs": true, "fusectl": true,
	"hugetlbfs": true, "binfmt_misc": true, "nsfs": true, "efivarfs": true,
	"rpc_pipefs": true, "autofs": true, "overlay": true, "squashfs": true,
}

// hiddenPaths are what the agent's systemd unit lays an empty mount over in
// its own mount namespace: ProtectHome=true hides /home, /root and /run/user,
// and PrivateTmp=true /tmp and /var/tmp. A filesystem that drops there still
// reads as mounted from inside the unit.
var hiddenPaths = []string{"/home", "/root", "/run/user", "/tmp", "/var/tmp"}

// ephemeralTmpfs are where tmpfs is mounted per service, per login and per
// pod: systemd credentials, /run/user/<uid>, and Kubernetes secret volumes.
// None is a filesystem anyone watches, and a node can have thousands.
var ephemeralTmpfs = []string{"/run/", "/var/lib/kubelet/"}

// mounts lists the filesystems mounted on the host, one per path,
// sorted. A path mounted over twice is the last mount, the one a path there
// reaches. They are read from init's mountinfo, the host's mount namespace.
// Where that cannot be read, as with hidepid, the agent's own namespace is
// read instead, and the paths the unit hides are left out and returned as
// hidden so the server takes them as unknown. Nil when no mountinfo could be
// read whole.
func mounts(procRoot string) (list []Mount, truncated bool, hidden []string) {
	entries, err := metrics.ReadMountTable(filepath.Join(procRoot, "1", "mountinfo"))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		hidden = hiddenPaths
		entries, err = metrics.ReadMountTable(filepath.Join(procRoot, "self", "mountinfo"))
	}
	if err != nil {
		return nil, false, nil
	}
	byPath := map[string]Mount{}
	for _, entry := range entries {
		if pseudoFilesystems[entry.Type] || underAny(entry.Point, hidden) {
			continue
		}
		if entry.Type == "tmpfs" && slices.ContainsFunc(ephemeralTmpfs, func(prefix string) bool { return strings.HasPrefix(entry.Point, prefix) }) {
			continue
		}
		byPath[entry.Point] = Mount{Path: entry.Point, Type: entry.Type}
	}
	out := make([]Mount, 0, len(byPath))
	for _, mount := range byPath {
		out = append(out, mount)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	list, truncated = capped(out)
	return list, truncated, hidden
}

// underAny says whether a path is one of these directories or below one.
func underAny(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") })
}
