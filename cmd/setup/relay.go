package main

// The relay a computer connects to: the usual one, or one a clan runs,
// described by the line that relay's setup prints.

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"strconv"
	"strings"
)

// linePrefix starts every relay line.
const linePrefix = "inl-relay:"

type relay struct {
	// Addr and Control are where computers connect
	Addr    string `json:"addr"`
	Control int    `json:"control"`
	// Host and Port are where members reach it
	Host string `json:"host"`
	Port int    `json:"port"`
	// TLS is the name in the relay's own certificate, signed by CA
	TLS string `json:"tls"`
	CA  string `json:"ca"`
}

// relayOf reads a relay line; none means the usual relay.
func relayOf(line string) (relay, error) {
	if line == "" {
		return relay{Addr: or("KIT_RELAY_ADDR", relayAddr), Control: 7000,
			Host: relayHost, Port: 443, TLS: relayTLS,
			CA: or("KIT_RELAY_CA", relayCA)}, nil
	}
	var r relay
	bad := errors.New("that is not a relay line")
	text, ok := strings.CutPrefix(line, linePrefix)
	if !ok {
		return r, bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || json.Unmarshal(raw, &r) != nil {
		return r, bad
	}
	// every value goes into a settings file of another program
	port := func(p int) bool { return p > 0 && p < 65536 }
	if (net.ParseIP(r.Addr) == nil && !hostName.MatchString(r.Addr)) ||
		!hostName.MatchString(r.Host) || !hostName.MatchString(r.TLS) ||
		!port(r.Control) || !port(r.Port) {
		return r, bad
	}
	block, rest := pem.Decode([]byte(r.CA))
	if block == nil || strings.TrimSpace(string(rest)) != "" {
		return r, bad
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		return r, bad
	}
	return r, nil
}

// url is the address a computer of that name is reached at.
func (r relay) url(name string) string {
	host := r.Host
	if r.Port != 443 {
		host += ":" + strconv.Itoa(r.Port)
	}
	return "https://" + host + "/relay/" + name
}
