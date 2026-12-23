//go:build !linux

package netguard

import "syscall"

// bindToDevice binds nothing: only Linux has SO_BINDTODEVICE, and only Linux provisions.
func bindToDevice(string) func(string, string, syscall.RawConn) error { return nil }
