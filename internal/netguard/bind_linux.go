//go:build linux

package netguard

import "syscall"

// bindToDevice ties a socket to one network device (SO_BINDTODEVICE).
func bindToDevice(device string) func(string, string, syscall.RawConn) error {
	return func(_, _ string, conn syscall.RawConn) error {
		var bindErr error
		if err := conn.Control(func(fd uintptr) {
			bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, device)
		}); err != nil {
			return err
		}
		return bindErr
	}
}
