package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const aClan = "CDQAL6MGEPS74TOLZPXEGOOETBKOLAAKF7MFMUOKXHRUKMKQNR3QOLCB"

func TestSetup(t *testing.T) {
	o := options{out: t.TempDir(), clans: aClan, home: true,
		relayHost: "relay.example", relayCA: "ca"}
	var said strings.Builder
	if err := run(o, 500_000, &said); err != nil {
		t.Fatal(err)
	}
	secret, _ := os.ReadFile(filepath.Join(o.out, "keys", "relay.env"))
	for _, line := range strings.Split(string(secret), "\n") {
		if v, ok := strings.CutPrefix(line, "RELAY_SECRET="); ok &&
			strings.Contains(said.String(), v) {
			t.Fatal("the secret was printed")
		}
	}
	env, _ := os.ReadFile(filepath.Join(o.out, ".env"))
	if !strings.Contains(string(env), "CLAN_FROM=400000\n") {
		t.Fatalf("got %s", env)
	}
	if err := run(o, 500_000, io.Discard); err == nil {
		t.Fatal("replaced the keys")
	}
	o.out, o.clans = t.TempDir(), "nonsense"
	if err := run(o, 1, io.Discard); err == nil {
		t.Fatal("took a wrong clan")
	}
}
