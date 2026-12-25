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
