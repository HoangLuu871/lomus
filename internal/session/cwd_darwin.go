package session

import (
	"bytes"
	"syscall"
	"unsafe"
)

// cwdOf asks the kernel as libproc's PROC_PIDVNODEPATHINFO does, without needing cgo.
func cwdOf(pid int) string {
	const (
		sysProcInfo   = 336
		callPidInfo   = 2
		vnodePathInfo = 9
		infoSize      = 2352
		pathStart     = 152
		pathMax       = 1024
	)
	var buf [infoSize]byte
	n, _, errno := syscall.Syscall6(sysProcInfo, callPidInfo, uintptr(pid), vnodePathInfo, 0, uintptr(unsafe.Pointer(&buf[0])), infoSize)
	if errno != 0 || n < infoSize {
		return ""
	}
	path := buf[pathStart : pathStart+pathMax]
	return string(path[:max(bytes.IndexByte(path, 0), 0)])
}
