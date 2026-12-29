package actuator

import (
	"errors"
	"net"
	"syscall"
)

// peerUID is who opened this connection, as the kernel reports it. It is the
// whole of the actuator's authentication: a Unix socket's peer credential is
// set by the kernel at connect time and cannot be chosen, forged or replayed
// by whoever is on the other end, which is exactly what a token in a request
// body could be.
//
// There is no token, no shared secret and nothing in the request that says who
// is asking. A caller that is not the agent's account is not answered.
func peerUID(conn net.Conn) (uint32, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("the connection is not a unix socket, so it carries no peer credential")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var creds *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		creds, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	if creds == nil {
		return 0, errors.New("the connection has no peer credential")
	}
	return creds.Uid, nil
}
