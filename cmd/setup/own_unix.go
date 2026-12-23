//go:build unix

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

// image is the user the clan program runs as in the image.
const image = 10001

// own gives a file written by root to whoever owns the folder, or, for the
// key the program reads, to the program's user.
func own(out, path string, program bool) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(out)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	uid, gid := int(st.Uid), int(st.Gid)
	if program {
		uid = image
	} else if err := os.Chown(filepath.Dir(path), uid, gid); err != nil {
		return err
	}
	return os.Chown(path, uid, gid)
}
