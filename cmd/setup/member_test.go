package main

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

func TestAProofIsOnlyForThisDoor(t *testing.T) {
	d := relayServer{name: "r.example.org", port: 443, clans: doorClan}.
		startDoor("s", nil, nil)
	try := func(p memberProof) string {
		b, _ := json.Marshal(p)
		_, err := d.proven(t.Context(),
			base64.RawURLEncoding.EncodeToString(b))
		if err == nil {
			t.Fatal("let in")
		}
		return err.Error()
	}
	soon := time.Now().Add(time.Minute).Unix()
	if got := try(memberProof{Clan: testClan + "X"}); got !=
		"a proof for another clan" {
		t.Fatal(got)
	}
	if got := try(memberProof{Clan: doorClan, Expires: soon,
		Destination: "https://elsewhere/start/"}); got !=
		"a proof for another address" {
		t.Fatal(got)
	}
	if got := try(memberProof{Clan: doorClan, Expires: 1,
		Destination: "https://r.example.org/start/"}); got !=
		"the proof has ended" {
		t.Fatal(got)
	}
}
