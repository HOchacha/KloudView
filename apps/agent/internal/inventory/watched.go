package inventory

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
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

// Mount is a mounted filesystem the server matches mount rules against.
type Mount struct {
	Path   string `json:"path"`
	Type   string `json:"fstype"`
	Source string `json:"source,omitempty"`
}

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
// as unknown rather than every port closed.
func listeners(procRoot string) []Listener {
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
	}
	if !read {
		return nil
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
	return out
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

// mounts lists the filesystems mounted in this mount namespace, one per path,
// sorted. A path mounted over twice is the last mount, the one a path there
// reaches. Nil when mountinfo could not be read.
func mounts(procRoot string) []Mount {
	entries, err := metrics.ReadMountTable(filepath.Join(procRoot, "self", "mountinfo"))
	if err != nil {
		return nil
	}
	byPath := map[string]Mount{}
	for _, entry := range entries {
		if pseudoFilesystems[entry.Type] {
			continue
		}
		byPath[entry.Point] = Mount{Path: entry.Point, Type: entry.Type, Source: entry.Source}
	}
	out := make([]Mount, 0, len(byPath))
	for _, mount := range byPath {
		out = append(out, mount)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
