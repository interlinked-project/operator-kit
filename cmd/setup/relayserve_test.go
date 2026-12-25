package main

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"strings"
	"testing"
)

func TestTheRelaysLineAndCertificate(t *testing.T) {
	s := relayServer{data: t.TempDir(), name: "relay.example.org",
		address: "relay.example.org", port: 10443, control: 7000}
	line, err := s.prepare()
	if err != nil {
		t.Fatal(err)
	}
	r, err := relayOf(line)
	if err != nil || r.url("k-1") !=
		"https://relay.example.org:10443/relay/k-1" {
		t.Fatal(r, err)
	}
	pair, err := tls.LoadX509KeyPair(s.at("relay.crt"), s.at("relay.key"))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(r.CA))
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots,
		DNSName: r.TLS}); err != nil {
		t.Fatal(err)
	}
	// a restart keeps the certificate, so the line stays good
	again, err := s.prepare()
	if err != nil || again != line {
		t.Fatal("the line changed:", err)
	}
	web, err := os.ReadFile(s.at("Caddyfile"))
	if err != nil || !strings.Contains(string(web),
		"https://relay.example.org:10443 {") {
		t.Fatal(string(web), err)
	}
	s.name = "no spaces allowed"
	if _, err := s.prepare(); err == nil {
		t.Fatal("a bad name was taken")
	}
}

// Once published empty, by a script of the editor: the page must be there.
func TestTheSettingsPageIsWhole(t *testing.T) {
	b, err := os.ReadFile("settings.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"{{token}}", `id="form"`, `id="relay"`,
		`id="run_relay"`, `id="relay_name"`, `id="lineat"`, "</script>"} {
		if !strings.Contains(string(b), want) {
			t.Error("the settings page lacks", want)
		}
	}
}

func TestTheRelaySettings(t *testing.T) {
	ok := Settings{RunRelay: true, RelayName: "relay.example.org",
		RelayClans: testClan}
	// ports free: no key, and no clan of its own needed
	if err := ok.check(); err != nil {
		t.Fatal(err)
	}
	r, err := relayKit(t.TempDir(), ok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.prepare(); err != nil {
		t.Fatal(err)
	}
	web, _ := os.ReadFile(r.at("Caddyfile"))
	if strings.Contains(string(web), "auto_https") ||
		strings.Contains(string(web), "tls ") {
		t.Fatal("the web server must get the certificate itself")
	}
	// its own clan when none is written, and never anyone's
	own := ok
	own.Clan, own.RelayClans = testClan, ""
	if r, err := relayKit("", own); err != nil || r.clans != testClan {
		t.Fatal(r.clans, err)
	}
	open := ok
	open.RelayClans = ""
	if open.check() == nil {
		t.Fatal("a relay for any clan was taken")
	}
	// ports busy: another port needs the key
	busy := ok
	busy.RelayPort = 10443
	if busy.check() == nil {
		t.Fatal("another port was taken without a key")
	}
	busy.DNSKey = "CLOUDFLARE_DNS_API_TOKEN=x"
	if err := busy.check(); err != nil {
		t.Fatal(err)
	}
	busy.DNSKey = "nonsense"
	if busy.check() == nil {
		t.Fatal("a key that is not NAME=value was taken")
	}
}

func TestTheDNSKeyIsNotSentBack(t *testing.T) {
	c, err := newComputer(t.TempDir(), "/app")
	if err != nil {
		t.Fatal(err)
	}
	c.set = Settings{RunRelay: true, DNSKey: "A=secret"}
	if v := c.view(); v.DNSKey != "" || !v.HasKey {
		t.Fatal("the key went to the page")
	}
}
