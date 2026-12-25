package main

import "testing"

func TestTheOneRelayCommand(t *testing.T) {
	s, err := relayArgs([]string{"-name", "relay.example.org",
		"-port", "9443", "-clan", testClan})
	if err != nil {
		t.Fatal(err)
	}
	r, err := relayKit("", s)
	if err != nil || r.port != 9443 || r.clans != testClan {
		t.Fatal(r, err)
	}
	if _, err := relayArgs([]string{"-name", "relay.example.org"}); err == nil {
		t.Fatal("a relay for any clan was taken")
	}
}
