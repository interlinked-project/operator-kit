package main

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTheCallRelayGivesLoginsThatRunOut(t *testing.T) {
	w := httptest.NewRecorder()
	turnLogins("s", "relay.example.org").ServeHTTP(w, httptest.NewRequest("GET", turnPaths, nil))
	var got struct {
		Username, Password string
		URLs               []string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	until, _, _ := strings.Cut(got.Username, ":")
	at, err := strconv.ParseInt(until, 10, 64)
	if err != nil || time.Until(time.Unix(at, 0)) > turnLasts {
		t.Fatal(got, err)
	}
	m := hmac.New(sha1.New, []byte("s"))
	m.Write([]byte(got.Username))
	if len(got.URLs) != 2 || got.URLs[0] !=
		"turn:relay.example.org:3478?transport=udp" {
		t.Fatal(got.URLs)
	}
	if got.Password != base64.StdEncoding.EncodeToString(m.Sum(nil)) {
		t.Fatal("the relay would refuse this password")
	}
}

func TestTheCallRelayKeepsOutOfPrivateNetworks(t *testing.T) {
	c := turnConfig("s", "relay.example.org", "192.0.2.7", "172.17.0.2", "/d")
	for _, want := range []string{"use-auth-secret\n",
		"external-ip=192.0.2.7\n", "denied-peer-ip=10.0.0.0-10.255.255.255\n",
		"allowed-peer-ip=172.17.0.2\n", "total-quota=40\n"} {
		if !strings.Contains(c, want) {
			t.Error("missing", want)
		}
	}
}
