package main

// The relay: the one name members reach a clan's computers through, run by a
// computer of the kit that has a name pointing to it. With ports 80 and 443
// free the web server gets the certificate by itself; where something else
// holds them, the relay takes another port and the DNS provider's key.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type relayServer struct {
	data, name, address, list string
	// clans are the only ones let in, comma separated
	clans         string
	port, control int
	// dns is the DNS provider and keys its variables, NAME=value; with no
	// keys the web server gets the certificate itself, on ports 80 and 443
	dns  string
	keys []string
}

var (
	clanAddress = regexp.MustCompile(`^C[A-Z2-7]{55}$`)
	dnsProvider = regexp.MustCompile(`^[a-z0-9]+$`)
	dnsVariable = regexp.MustCompile(`^[A-Z][A-Z0-9_]*=\S+$`)
)

// relayKit is the relay the settings ask for.
func relayKit(data string, s Settings) (relayServer, error) {
	r := relayServer{data: filepath.Join(data, "relay"), name: s.RelayName,
		address: s.RelayName, port: s.RelayPort, control: 7000,
		list: "https://clan.inl.one", dns: s.DNSProvider}
	if r.port == 0 {
		r.port = 443
	}
	if r.dns == "" {
		r.dns = "cloudflare"
	}
	clans := strings.FieldsFunc(s.RelayClans, func(c rune) bool {
		return c == ',' || c == ' ' || c == '\n' || c == '\r'
	})
	if len(clans) == 0 && s.Clan != "" {
		clans = []string{s.Clan}
	}
	for _, c := range clans {
		if !clanAddress.MatchString(c) {
			return r, errors.New("a clan address starts with C and has " +
				"56 characters")
		}
	}
	r.clans = strings.Join(clans, ",")
	for _, line := range strings.Fields(s.DNSKey) {
		if !dnsVariable.MatchString(line) {
			return r, errors.New("the DNS key is written NAME=value, " +
				"one on a line")
		}
		r.keys = append(r.keys, line)
	}
	switch {
	case r.clans == "":
		return r, errors.New("name the clans the relay serves")
	case !hostName.MatchString(r.name):
		return r, errors.New("give the name that points to this server")
	case r.port < 1 || r.port > 65535 || r.port == 80 || r.port == 7000:
		return r, errors.New("choose another port for the relay")
	case !dnsProvider.MatchString(r.dns):
		return r, errors.New("that is not a DNS provider's name")
	case r.port != 443 && len(r.keys) == 0:
		return r, errors.New("on a port other than 443 the certificate " +
			"needs your DNS provider's key")
	}
	return r, nil
}

func (s relayServer) at(name string) string {
	return filepath.Join(s.data, name)
}

// certificate makes, once, the certificate computers know the relay by. The
// key of its authority is not kept, so nothing else can be signed with it.
func (s relayServer) certificate() (ca string, err error) {
	if b, err := os.ReadFile(s.at("ca.crt")); err == nil {
		return string(b), nil
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	now := time.Now()
	top := &x509.Certificate{SerialNumber: big.NewInt(1),
		Subject:   pkix.Name{CommonName: "relay CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2),
		Subject:  pkix.Name{CommonName: s.name},
		DNSNames: []string{s.name}, NotBefore: top.NotBefore,
		NotAfter: top.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	caDER, err := x509.CreateCertificate(rand.Reader, top, top,
		&caKey.PublicKey, caKey)
	if err != nil {
		return "", err
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, top,
		&key.PublicKey, caKey)
	if err != nil {
		return "", err
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	block := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	ca = block("CERTIFICATE", caDER)
	// the authority last: its presence says the others are whole
	for _, f := range [][2]string{
		{"relay.key", block("PRIVATE KEY", raw)},
		{"relay.crt", block("CERTIFICATE", leafDER)}, {"ca.crt", ca},
	} {
		if err := write(s.at(f[0]), f[1]); err != nil {
			return "", err
		}
	}
	return ca, nil
}

// prepare writes what the programs read and gives the relay line.
func (s relayServer) prepare() (string, error) {
	if !hostName.MatchString(s.name) {
		return "", errors.New("give the relay's name with -name")
	}
	ca, err := s.certificate()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(relay{Addr: s.address, Control: s.control,
		Host: s.name, Port: s.port, TLS: s.name, CA: ca})
	if err != nil {
		return "", err
	}
	line := linePrefix + base64.RawURLEncoding.EncodeToString(b)
	if _, err := relayOf(line); err != nil {
		return "", errors.New("check the address and the ports given")
	}
	frps := fmt.Sprintf(`bindPort = %d
vhostHTTPPort = 8080
proxyBindAddr = "127.0.0.1"
transport.tls.force = true
transport.tls.certFile = %q
transport.tls.keyFile = %q

[[httpPlugins]]
name = "gate"
addr = "127.0.0.1:9000"
path = "/handler"
ops = ["Login", "NewProxy"]
`, s.control, filepath.ToSlash(s.at("relay.crt")),
		filepath.ToSlash(s.at("relay.key")))
	// without the DNS key the web server manages the certificate itself
	// its own admin port: the computer may run another web server
	top, tls := "{\n\tadmin localhost:2020\n}\n\n", ""
	if len(s.keys) > 0 {
		public := filepath.ToSlash(s.at("lego/certificates/" + s.name))
		top = "{\n\tadmin localhost:2020\n\tauto_https off\n}\n\n"
		tls = fmt.Sprintf("\n\ttls %s.crt %s.key", public, public)
	}
	web := fmt.Sprintf(`%shttps://%s:%d {%s
	handle /relay/* {
		reverse_proxy 127.0.0.1:8080 {
			# a computer that is not connected must count as down
			@gone {
				status 404
				header !X-Relay-Home
			}
			handle_response @gone {
				respond "This computer is not connected to the relay." 503
			}
			# one computer's script must not take over the whole name
			header_down -Service-Worker-Allowed
			header_down -X-Relay-Home
		}
	}
	handle {
		respond "relay" 404
	}
}
`, top, s.name, s.port, tls)
	for name, text := range map[string]string{
		"frps.toml": frps, "Caddyfile": web, "members.json": "{}",
	} {
		if err := write(s.at(name), text); err != nil {
			return "", err
		}
	}
	return line, nil
}

// lego is the certificate program's command; the provider reads its key
// from the environment.
func (s relayServer) lego(ctx context.Context, do ...string) error {
	args := []string{"--accept-tos", "--email", "admin@" + s.name,
		"--domains", s.name, "--dns", s.dns, "--path", s.at("lego")}
	if server := os.Getenv("LEGO_SERVER"); server != "" {
		args = append(args, "--server", server)
	}
	cmd := exec.CommandContext(ctx, "lego", append(args, do...)...)
	cmd.Env = append(os.Environ(), s.keys...)
	said := &last{}
	cmd.Stdout, cmd.Stderr = said, said
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("no certificate for %s: %s", s.name, said.line())
	}
	return nil
}

// parts writes the relay's files, gets its certificate if it has to, and
// says which programs to run; line is what a computer takes.
func (s relayServer) parts(ctx context.Context) (
	list []part, line string, err error,
) {
	if line, err = s.prepare(); err != nil {
		return nil, "", err
	}
	if _, err = os.Stat(s.at("lego/certificates/" + s.name +
		".crt")); err != nil && len(s.keys) > 0 {
		wait, done := context.WithTimeout(ctx, 3*time.Minute)
		defer done()
		if err = s.lego(wait, "run"); err != nil {
			return nil, "", err
		}
	}
	return []part{
		{"relay gate", []string{"gate"}, []string{"ADDR=127.0.0.1:9000",
			"MEMBERS=" + s.at("members.json"), "RELAY_HOST=" + s.name,
			"LIST_URL=" + s.list, "CLANS=" + s.clans}},
		{"relay", []string{"frps", "-c", s.at("frps.toml")}, nil},
		{"relay https", []string{"caddy", "run", "--adapter", "caddyfile",
			"--config", s.at("Caddyfile")},
			[]string{"XDG_DATA_HOME=" + s.at("caddy")}},
	}, line, nil
}

// renew keeps a certificate got with the DNS key from running out.
func (s relayServer) renew(ctx context.Context) {
	for len(s.keys) > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(12 * time.Hour):
		}
		if err := s.lego(ctx, "renew", "--days", "30"); err != nil {
			log.Print(err)
			continue
		}
		// the files changed, not the settings: it has to be told to reload
		reload := exec.CommandContext(ctx, "caddy", "reload", "--force",
			"--adapter", "caddyfile", "--config", s.at("Caddyfile"))
		if out, err := reload.CombinedOutput(); err != nil {
			log.Printf("reload failed: %v %s", err, out)
		}
	}
}
