package probe

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"
)

// DatagramPinger echoes through an unprivileged ICMP datagram socket
// (SOCK_DGRAM, IPPROTO_ICMP). It needs no capability, only that the agent's
// group fall within net.ipv4.ping_group_range. The kernel sets the echo
// identifier and delivers this socket only its own replies.
type DatagramPinger struct{}

func (DatagramPinger) Echo(ctx context.Context, addr netip.Addr, seq uint16) (time.Duration, error) {
	if !addr.Is4() {
		return 0, errors.New("only IPv4 targets are probed")
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_ICMP)
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return 0, ErrNotPermitted
	}
	if err != nil {
		return 0, err
	}
	file := os.NewFile(uintptr(fd), "icmp")
	conn, err := net.FilePacketConn(file)
	file.Close()
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()

	request := []byte{8, 0, 0, 0, 0, 0, byte(seq >> 8), byte(seq)}
	target := &net.UDPAddr{IP: addr.AsSlice()}
	sent := time.Now()
	if _, err := conn.WriteTo(request, target); err != nil {
		return 0, err
	}
	reply := make([]byte, 1500)
	for {
		n, _, err := conn.ReadFrom(reply)
		if err != nil {
			return 0, err
		}
		if n >= 8 && reply[0] == 0 && binary.BigEndian.Uint16(reply[6:8]) == seq {
			return time.Since(sent), nil
		}
	}
}
