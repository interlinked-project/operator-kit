//go:build !unix

package main

import "os/exec"

// walled refuses to run another publisher's program where it cannot be kept
// from this computer's keys.
func walled(cmd *exec.Cmd, p part) {
	if p.user != 0 {
		cmd.Err = exec.ErrNotFound
	}
}

// private does nothing where files have no such rights.
func private() {}
