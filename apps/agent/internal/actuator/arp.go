package actuator

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// Asking the network whether an address is already taken, and telling it when
// one moves.
//
// Both are ARP, and both are done here rather than by running arping, because
// arping is not installed on a default RHEL or Ubuntu server and this product
// does not install packages on a customer's host. A raw packet socket bound to
// one interface is a few dozen lines and needs only CAP_NET_RAW, which the
// actuator's unit grants and nothing else on the host does.
//
// The probe is RFC 5227's: an ARP request whose sender protocol address is
// 0.0.0.0 and whose target protocol address is the address in question. A host
// that holds it answers. A sender of 0.0.0.0 is what keeps the probe itself
// from teaching the neighbours a mapping that is not yet true.
//
// The announcement is RFC 5227's too: an ARP request whose sender and target
// protocol address are both the address, broadcast, so every neighbour's cache
// learns the new hardware address at once instead of waiting out its old entry.
// Three of them, which is what the RFC asks for and what keeps one lost frame
// from leaving a switch pointing at a host that no longer answers.

const (
	ethARP        = 0x0806
	arpHardware   = 1 // ethernet
	arpProtocolIP = 0x0800
	arpRequest    = 1
	arpReply      = 2
	arpFrameLen   = 14 + 28
)

var broadcastMAC = [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

// arpProber is the two questions the vip actions ask of the network. An
// interface so a test can answer them without a packet socket.
type arpProber interface {
	// probe reports whether some other host answers for address on iface, and
	// the hardware address that answered.
	probe(iface string, address netip.Addr, wait time.Duration) (answered bool, mac string, err error)
	// announce tells the neighbours that address is on this host's iface.
	announce(iface string, address netip.Addr) error
}

// linkARP is the real one.
type linkARP struct{}

func (linkARP) probe(iface string, address netip.Addr, wait time.Duration) (bool, string, error) {
	link, err := net.InterfaceByName(iface)
	if err != nil {
		return false, "", fmt.Errorf("the interface %s could not be read: %w", iface, err)
	}
	if len(link.HardwareAddr) != 6 {
		return false, "", fmt.Errorf("the interface %s has no ethernet address, so this build cannot probe on it", iface)
	}
	fd, err := openARPSocket(link.Index)
	if err != nil {
		return false, "", err
	}
	defer syscall.Close(fd)

	frame := arpFrame(link.HardwareAddr, broadcastMAC, arpRequest, netip.IPv4Unspecified(), address, broadcastMAC)
	if err := sendFrame(fd, link.Index, broadcastMAC, frame); err != nil {
		return false, "", err
	}
	deadline := time.Now().Add(wait)
	buffer := make([]byte, 256)
	for time.Now().Before(deadline) {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		if err := setReceiveTimeout(fd, remaining); err != nil {
			return false, "", err
		}
		n, _, err := syscall.Recvfrom(fd, buffer, 0)
		if err != nil {
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK || err == syscall.EINTR {
				continue
			}
			return false, "", fmt.Errorf("the probe could not be read back on %s: %w", iface, err)
		}
		sender, mac, ok := parseARPReply(buffer[:n])
		if !ok || sender != address {
			continue
		}
		// This host's own answer is not somebody else's: a kernel that already
		// holds the address replies to a probe for it.
		if bytes.Equal(mac[:], link.HardwareAddr) {
			continue
		}
		return true, net.HardwareAddr(mac[:]).String(), nil
	}
	return false, "", nil
}

func (linkARP) announce(iface string, address netip.Addr) error {
	link, err := net.InterfaceByName(iface)
	if err != nil {
		return fmt.Errorf("the interface %s could not be read: %w", iface, err)
	}
	if len(link.HardwareAddr) != 6 {
		return fmt.Errorf("the interface %s has no ethernet address, so the move cannot be announced on it", iface)
	}
	fd, err := openARPSocket(link.Index)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	frame := arpFrame(link.HardwareAddr, broadcastMAC, arpRequest, address, address, broadcastMAC)
	for range 3 {
		if err := sendFrame(fd, link.Index, broadcastMAC, frame); err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

func openARPSocket(index int) (int, error) {
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(ethARP)))
	if err != nil {
		return 0, fmt.Errorf("a packet socket could not be opened (the actuator unit grants CAP_NET_RAW): %w", err)
	}
	address := &syscall.SockaddrLinklayer{Protocol: htons(ethARP), Ifindex: index}
	if err := syscall.Bind(fd, address); err != nil {
		syscall.Close(fd)
		return 0, fmt.Errorf("the packet socket could not be bound to the interface: %w", err)
	}
	return fd, nil
}

func sendFrame(fd, index int, destination [6]byte, frame []byte) error {
	address := &syscall.SockaddrLinklayer{
		Protocol: htons(ethARP), Ifindex: index,
		Halen: 6, Addr: [8]byte{destination[0], destination[1], destination[2], destination[3], destination[4], destination[5]},
	}
	if err := syscall.Sendto(fd, frame, 0, address); err != nil {
		return fmt.Errorf("the frame could not be sent: %w", err)
	}
	return nil
}

func setReceiveTimeout(fd int, wait time.Duration) error {
	timeout := syscall.NsecToTimeval(int64(wait))
	return syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &timeout)
}

// arpFrame builds one ethernet frame carrying one ARP message.
func arpFrame(senderMAC net.HardwareAddr, destinationMAC [6]byte, operation uint16, senderIP, targetIP netip.Addr, targetMAC [6]byte) []byte {
	frame := make([]byte, arpFrameLen)
	copy(frame[0:6], destinationMAC[:])
	copy(frame[6:12], senderMAC)
	binary.BigEndian.PutUint16(frame[12:14], ethARP)

	binary.BigEndian.PutUint16(frame[14:16], arpHardware)
	binary.BigEndian.PutUint16(frame[16:18], arpProtocolIP)
	frame[18] = 6
	frame[19] = 4
	binary.BigEndian.PutUint16(frame[20:22], operation)
	copy(frame[22:28], senderMAC)
	sender := senderIP.As4()
	copy(frame[28:32], sender[:])
	copy(frame[32:38], targetMAC[:])
	target := targetIP.As4()
	copy(frame[38:42], target[:])
	return frame
}

// parseARPReply reads a frame and answers with who claimed what, when it is an
// ARP reply at all.
func parseARPReply(frame []byte) (netip.Addr, [6]byte, bool) {
	var mac [6]byte
	if len(frame) < arpFrameLen {
		return netip.Addr{}, mac, false
	}
	if binary.BigEndian.Uint16(frame[12:14]) != ethARP {
		return netip.Addr{}, mac, false
	}
	if binary.BigEndian.Uint16(frame[14:16]) != arpHardware || binary.BigEndian.Uint16(frame[16:18]) != arpProtocolIP {
		return netip.Addr{}, mac, false
	}
	if frame[18] != 6 || frame[19] != 4 {
		return netip.Addr{}, mac, false
	}
	if binary.BigEndian.Uint16(frame[20:22]) != arpReply {
		return netip.Addr{}, mac, false
	}
	copy(mac[:], frame[22:28])
	return netip.AddrFrom4([4]byte(frame[28:32])), mac, true
}

func htons(value uint16) uint16 { return value<<8 | value>>8 }
