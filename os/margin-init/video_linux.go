//go:build linux

package main

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// alpineCmd is a program run inside Alpine (chroot), without the proxy: the player's
// programs only read from 127.0.0.1. With no Alpine root (tests), it runs as it is.
func alpineCtxCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"HOME=/root", "LANG=C.UTF-8", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	if alpineRoot != "" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: alpineRoot}
	}
	return cmd
}

// setPipeSize makes a pipe's buffer n bytes (F_SETPIPE_SZ, Linux 2.6.35 and later).
func setPipeSize(f *os.File, n int) {
	const fSetPipeSz = 1031
	// Through SyscallConn, not f.Fd(): Fd() turns the pipe to blocking mode, and then closing
	// it can't end a write blocked on a stuck aplay (the sound pump stayed stuck for good).
	rc, err := f.SyscallConn()
	if err != nil {
		return
	}
	rc.Control(func(fd uintptr) {
		syscall.Syscall(syscall.SYS_FCNTL, fd, fSetPipeSz, uintptr(n))
	})
}
