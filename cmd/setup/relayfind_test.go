package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestTheRelayIsFoundInTheClansList(t *testing.T) {
	var line, other string
	relayAt := httptest.NewTLSServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == relayPath {
				io.WriteString(w, line)
			}
		}))
	defer relayAt.Close()
	u, _ := url.Parse(relayAt.URL)
	port, _ := strconv.Atoi(u.Port())
	own := relay{Addr: "192.0.2.7", Control: 7000, Host: u.Hostname(),
		Port: port, TLS: "relay.example.org", CA: relayCA}
	line = lineOf(own)
	away := own
	away.Host = "elsewhere.example.org"
	other = lineOf(away)
	list := httptest.NewTLSServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"operators":[`+
				`{"url":"https://call.inl.one/relay/k-1"},`+
				`{"url":""},{"url":"`+relayAt.URL+`"}]}`)
		}))
	defer list.Close()
	was := finder
	finder = relayAt.Client()
	defer func() { finder = was }()
	ctx := context.Background()
	if got := findRelay(ctx, list.URL, testClan, ""); got != line {
		t.Fatal("not found:", got)
	}
	// a silent relay still on the list is waited for, and so is a list
	// that cannot be read
	had := line
	line = ""
	if got := findRelay(ctx, list.URL, testClan, had); got != had {
		t.Fatal("let go of a listed relay:", got)
	}
	if got := findRelay(ctx, "https://127.0.0.1:1", testClan, had); got != had {
		t.Fatal("let go without a list:", got)
	}
	// a line naming somewhere else is not taken
	line = other
	if got := findRelay(ctx, list.URL, testClan, ""); got != "" {
		t.Fatal("sent elsewhere:", got)
	}
}
