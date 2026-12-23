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

func TestKube(t *testing.T) {
	o := options{out: t.TempDir(), host: "clan.example.org",
		issuer: "letsencrypt", clans: testClan}
	if err := run(o, 500_000, io.Discard); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(o.out, "kube", "2-operator.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{testClan, "clan.example.org",
		"-from=400000", imageName("CLAN_IMAGE"), imageName("PAGE_IMAGE")} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in the file", want)
		}
	}
	if strings.Contains(string(b), "%!") {
		t.Error("a value is missing")
	}
	if _, err := os.Stat(filepath.Join(o.out, "compose.yaml")); err == nil {
		t.Error("a compose file was written too")
	}
}

const testClan = "CDQAL6MGEPS74TOLZPXEGOOETBKOLAAKF7MFMUOKXHRUKMKQNR3QOLCB"
