package main

// The call relay (TURN) a relay also runs: browsers send a call's sound and
// picture only to this kind. A calls service asks /turn-login for a login
// that runs out, so no password is copied anywhere.

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // the relay's login scheme is HMAC-SHA1
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	turnPort  = 3478
	turnPaths = "/turn-login"
	turnAsk   = "127.0.0.1:9001"
	// a login outlasts the longest a calls service keeps and uses it
	turnLasts = 6 * time.Hour
)

// turnConfig is coturn's settings. public is the address callers reach,
// own is the server's address as this program sees it.
func turnConfig(secret, realm, public, own, data string) string {
	lines := []string{"use-auth-secret", "static-auth-secret=" + secret,
		"realm=" + realm, "listening-port=" + strconv.Itoa(turnPort),
		"min-port=49160", "max-port=49199", "external-ip=" + public,
		"fingerprint", "no-cli", "no-tls", "no-dtls", "no-multicast-peers",
		"log-file=stdout", "simple-log", "pidfile=/tmp/turnserver.pid",
		"userdb=" + data,
		// anyone may ask for a login, so what one can use is bounded
		"user-quota=12", "total-quota=40", "max-bps=250000",
		"bps-capacity=10000000",
	}
	// a public relay must not reach private networks
	for _, r := range []string{"0.0.0.0-0.255.255.255",
		"10.0.0.0-10.255.255.255", "100.64.0.0-100.127.255.255",
		"127.0.0.0-127.255.255.255", "169.254.0.0-169.254.255.255",
		"172.16.0.0-172.31.255.255", "192.168.0.0-192.168.255.255"} {
		lines = append(lines, "denied-peer-ip="+r)
	}
	// except itself: two callers may both be on this relay
	if own != "" {
		lines = append(lines, "allowed-peer-ip="+own)
	}
	return strings.Join(lines, "\n") + "\n"
}

// turnLogin is a user name and password that work until they run out.
func turnLogin(secret string, now time.Time) (user, password string) {
	user = strconv.FormatInt(now.Add(turnLasts).Unix(), 10) + ":call"
	m := hmac.New(sha1.New, []byte(secret))
	m.Write([]byte(user))
	return user, base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// turnURLs are where callers reach the call relay of this name.
func turnURLs(name string) []string {
	at := "turn:" + name + ":" + strconv.Itoa(turnPort)
	return []string{at + "?transport=udp", at + "?transport=tcp"}
}

// turnLogins answers with what an app needs to use the call relay, so an app
// finds it at the computer's address and nothing is listed by hand.
func turnLogins(secret, name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password := turnLogin(secret, time.Now())
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"username": user,
			"password": password, "urls": turnURLs(name)})
	})
}

// ownIP is this program's address on its network.
func ownIP() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil &&
			!n.IP.IsLoopback() {
			return n.IP.String()
		}
	}
	return ""
}

// publicIP is the address the relay's name points to.
func publicIP(ctx context.Context, name string) (string, error) {
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", name)
	if err != nil || len(ips) == 0 {
		return "", fmt.Errorf("the name %s has no address: %w", name, err)
	}
	return ips[0].String(), nil
}

// calls writes the call relay's settings, gives its logins until ctx ends,
// and says which program to run.
func (s relayServer) calls(ctx context.Context) (part, error) {
	b, err := os.ReadFile(s.at("turn-secret"))
	if errors.Is(err, os.ErrNotExist) {
		b = []byte(hex.EncodeToString(random(32)))
		err = write(s.at("turn-secret"), string(b))
	}
	if err != nil {
		return part{}, err
	}
	public, err := publicIP(ctx, s.name)
	if err != nil {
		return part{}, err
	}
	conf := s.at("turnserver.conf")
	if err := write(conf, turnConfig(string(b), s.name, public, ownIP(),
		filepath.ToSlash(s.at("turndb")))); err != nil {
		return part{}, err
	}
	l, err := net.Listen("tcp", turnAsk)
	// a restart may ask before the last run has let the port go
	for i := 0; err != nil && i < 10; i++ {
		time.Sleep(200 * time.Millisecond)
		l, err = net.Listen("tcp", turnAsk)
	}
	if err != nil {
		return part{}, err
	}
	srv := &http.Server{Handler: turnLogins(string(b), s.name),
		ReadHeaderTimeout: 5 * time.Second}
	context.AfterFunc(ctx, func() { srv.Close() })
	go srv.Serve(l)
	return part{name: "call relay",
		args: []string{"turnserver", "-c", conf}}, nil
}
