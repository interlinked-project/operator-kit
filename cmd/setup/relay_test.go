package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
)

func lineOf(r relay) string {
	b, _ := json.Marshal(r)
	return linePrefix + base64.RawURLEncoding.EncodeToString(b)
}

func TestARelayLine(t *testing.T) {
	usual, err := relayOf("")
	if err != nil || usual.url("k-1") != "https://call.inl.one/relay/k-1" {
		t.Fatal(usual.url("k-1"), err)
	}
	own := relay{Addr: "192.0.2.7", Control: 7000, Host: "relay.example.org",
		Port: 10443, TLS: "relay.example.org", CA: relayCA}
	got, err := relayOf(lineOf(own))
	if err != nil || got != own {
		t.Fatal(got, err)
	}
	if got.url("k-1") != "https://relay.example.org:10443/relay/k-1" {
		t.Fatal(got.url("k-1"))
	}
	bad := own
	bad.Host = "x\"\nserverAddr = \"evil"
	if _, err := relayOf(lineOf(bad)); err == nil {
		t.Fatal("a name with settings in it was taken")
	}
	for _, line := range []string{"nonsense", linePrefix + "!!"} {
		if _, err := relayOf(line); err == nil {
			t.Fatal("taken:", line)
		}
	}
	// a line the relay's own setup made, when one is given
	if line := os.Getenv("LINE"); line != "" {
		r, err := relayOf(line)
		t.Log(r.Addr, r.Control, r.Host, r.Port, r.TLS, err)
		if err != nil {
			t.Fatal(err)
		}
	}
}
