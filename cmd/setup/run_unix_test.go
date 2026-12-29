//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Runs only where this program may change user, as in the image.
func TestAModuleCannotReadTheKeys(t *testing.T) {
	private()
	top, err := os.MkdirTemp("", "kit")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(top, 0o755); err != nil {
		t.Fatal(err)
	}
	// a key and a folder that an earlier run left readable by all
	store := filepath.Join(top, "store")
	os.MkdirAll(store, 0o700)
	os.Chmod(store, 0o755)
	for _, f := range []string{filepath.Join(top, "keys.json"),
		filepath.Join(store, "history")} {
		os.WriteFile(f, []byte("secret"), 0o600)
		os.Chmod(f, 0o644)
	}
	m := modules{filepath.Join(top, "modules")}
	os.MkdirAll(filepath.Join(m.dir, "programs"), 0o700)
	p, err := m.part("probe", have)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIT_SECRET", "in-the-settings")
	script := "id -u; cat " + top + "/keys.json; cat " + store + "/history; " +
		"env; echo mine > " + p.dir + "/own && cat " + p.dir + "/own"
	cmd := exec.Command("sh", "-c", script)
	walled(cmd, p)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		if os.Getenv("KIT_MUST_WALL") != "" {
			t.Fatal("cannot change user: ", err)
		}
		t.Skip("this computer cannot change user: ", err)
	}
	said := string(out)
	if !strings.HasPrefix(said, "20000\n") || !strings.Contains(said, "mine") {
		t.Fatal(said)
	}
	if strings.Contains(said, "secret") ||
		strings.Contains(said, "in-the-settings") {
		t.Fatal("the module read what is the kit's:\n", said)
	}
}
