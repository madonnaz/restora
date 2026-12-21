package main

import (
	"golang.org/x/sys/unix"
	"unsafe"
)

// Install an inherited, process-wide filter before starting any sandbox child.
// PostgreSQL and psql communicate only over Unix sockets.
func offline() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	const load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	const eq = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	const ret = unix.BPF_RET | unix.BPF_K
	f := []unix.SockFilter{
		{Code: load, K: 0},
		{Code: eq, K: unix.SYS_SOCKET, Jf: 2},
		{Code: load, K: 16},
		{Code: eq, K: unix.AF_UNIX, Jf: 1},
		{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
	}
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	tid, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog)))
	if e != 0 {
		return e
	}
	if tid != 0 {
		return unix.EPERM
	}
	return nil
}
