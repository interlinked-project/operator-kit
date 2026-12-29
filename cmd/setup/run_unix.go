//go:build unix

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// walled starts a program that is not the kit's as its own user: it reads
// none of this computer's keys and gets none of its settings. Where that
// cannot be done, the program does not start.
func walled(cmd *exec.Cmd, p part) {
	if p.user == 0 {
		return
	}
	id := uint32(p.user)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{
		Uid: id, Gid: id, Groups: []uint32{}}}
	cmd.Dir = p.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + p.dir}
	// its folder is its own; a failure shows when it cannot write
	_ = os.Chown(p.dir, p.user, p.user)
}

// private makes what this program and its own programs write readable by
// their user alone.
func private() { syscall.Umask(0o077) }
