package main

import (
	"context"
	"net"
	"path/filepath"
	"testing"
)

func TestTheRelayAnswersItsOwnChallenge(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d := selfDNS{name: "relay.example.org",
		file: filepath.Join(t.TempDir(), "challenge")}
	if err := challengeHook([]string{"present",
		"_acme-challenge.relay.example.org.", "proof"}, d.file); err != nil {
		t.Fatal(err)
	}
	at, err := d.listen(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range []string{"udp", "tcp"} {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context,
			_, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, at)
		}}
		// the case of the name does not matter
		got, err := r.LookupTXT(ctx, "_ACME-challenge.Relay.example.org.")
		if err != nil || len(got) != 1 || got[0] != "proof" {
			t.Fatal(network, got, err)
		}
		if _, err := r.LookupTXT(ctx, "other.example.org."); err == nil {
			t.Fatal("answered for a name that is not the relay's")
		}
	}
	if err := challengeHook([]string{"cleanup", "x", "proof"},
		d.file); err != nil {
		t.Fatal(err)
	}
}
