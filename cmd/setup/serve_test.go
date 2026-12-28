package main

import (
	"context"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSettingsPageIsForThisComputerOnly(t *testing.T) {
	c, err := newComputer(t.TempDir(), "/app")
	if err != nil {
		t.Fatal(err)
	}
	h := c.handler(context.Background())
	for _, k := range []struct {
		method, path, host, origin string
		want                       int
	}{
		{"GET", "/", "127.0.0.1:8750", "", 200},
		{"GET", "/state", "evil.example", "", 403},
		{"GET", "/state", "127.0.0.1:8750", "https://evil.example", 403},
		{"POST", "/settings", "localhost:8750", "", 403}, // no token
	} {
		r := httptest.NewRequest(k.method, k.path, strings.NewReader("{}"))
		r.Host = k.host
		if k.origin != "" {
			r.Header.Set("Origin", k.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != k.want {
			t.Errorf("%v: got %d", k, w.Code)
		}
		if strings.Contains(w.Body.String(), c.payer.Seed()) {
			t.Error("the page shows a secret")
		}
	}
}

func TestKeysStayAndPartsFollowTheSettings(t *testing.T) {
	dir := t.TempDir()
	c, err := newComputer(dir, "/app")
	if err != nil {
		t.Fatal(err)
	}
	again, err := newComputer(dir, "/app")
	if err != nil || again.payer.Address() != c.payer.Address() {
		t.Fatal("the keys changed: ", err)
	}
	for reach, n := range map[string]int{"local": 3, "own": 4, "relay": 5} {
		s := Settings{Clan: testClan, Reach: reach, Domain: "a.example"}
		if err := s.check(); err != nil {
			t.Fatal(err)
		}
		p, err := c.parts(s)
		if err != nil || len(p) != n {
			t.Errorf("%s: %d parts, %v", reach, len(p), err)
		}
	}
	b, _ := os.ReadFile(dir + "/Caddyfile")
	if strings.Contains(string(b), "operator:8490") {
		t.Error("the relay's web server points at another container")
	}
}

func TestTheCMSRunsOnlyWhenAContractIsSet(t *testing.T) {
	c, err := newComputer(t.TempDir(), "/app")
	if err != nil {
		t.Fatal(err)
	}
	cms := "CAKLMVDBND5M7IEUTWBU5AVYDS5JS6WGGNE2KETJQGAET5HKZ5PSEU4I"
	s := Settings{Clan: testClan, Reach: "local"}
	off, err := c.parts(s)
	if err != nil {
		t.Fatal(err)
	}
	s.CMS = cms
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	on, err := c.parts(s)
	if err != nil || len(on) != len(off)+1 {
		t.Fatalf("%d parts without, %d with: %v", len(off), len(on), err)
	}
	has := func(p []part, arg string) bool {
		for _, x := range p {
			for _, a := range x.args {
				if a == arg {
					return true
				}
			}
		}
		return false
	}
	if has(off, "-cms=http://127.0.0.1:8480") ||
		!has(on, "-cms=http://127.0.0.1:8480") {
		t.Error("the clan program is told about the CMS wrongly")
	}
	for _, bad := range []string{"nonsense", "G" + cms[1:], cms + "x"} {
		if (Settings{Clan: testClan, Reach: "local", CMS: bad}).check() == nil {
			t.Errorf("took %q", bad)
		}
	}
}

func TestImageVersionsMatchTheList(t *testing.T) {
	b, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"CLAN_IMAGE", "PAGE_IMAGE", "CMS_IMAGE",
		"RELAY_IMAGE",
		"CALLS_IMAGE", "MATCHSTICK_IMAGE"} {
		if !strings.Contains(string(b), "ARG "+k+"="+imageName(k)) {
			t.Errorf("%s differs from versions.env", k)
		}
	}
}

// The relay checks the same name and message (web-relay, cmd/gate).
func TestTheRelayNameAndProofComeFromTheKey(t *testing.T) {
	c, err := newComputer(t.TempDir(), "/app")
	if err != nil {
		t.Fatal(err)
	}
	far, err := relayOf("")
	if err != nil {
		t.Fatal(err)
	}
	env, err := c.relayEnv(testClan, far)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := hex.DecodeString(strings.TrimPrefix(env[1], "RELAY_SECRET="))
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("interlinked-relay\ncall.inl.one\n" + c.relayName)
	if err := c.payer.Verify(msg, sig); err != nil ||
		len(c.relayName) != 26 {
		t.Error(c.relayName, err)
	}
}
