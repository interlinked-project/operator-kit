package main

// A hosted application shares this computer's network, so what this computer
// keeps for its owner must refuse a caller that is an application.

import (
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// sockets are where Linux lists who holds each connection.
var sockets = []string{"/proc/net/tcp", "/proc/net/tcp6"}

// fromModule says whether a request was sent from this computer by an
// application's user.
func fromModule(r *http.Request) bool {
	at, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	_, server, err1 := net.SplitHostPort(at.String())
	_, client, err2 := net.SplitHostPort(r.RemoteAddr)
	if err1 != nil || err2 != nil {
		return false
	}
	port := func(text string) string {
		n, _ := strconv.Atoi(text)
		h := strings.ToUpper(strconv.FormatInt(int64(n), 16))
		return ":" + strings.Repeat("0", max(0, 4-len(h))) + h
	}
	from, to := port(client), port(server)
	for _, file := range sockets {
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 8 || !strings.HasSuffix(f[1], from) ||
				!strings.HasSuffix(f[2], to) {
				continue
			}
			if uid, err := strconv.Atoi(f[7]); err == nil && uid >= moduleUser {
				return true
			}
		}
	}
	return false
}
