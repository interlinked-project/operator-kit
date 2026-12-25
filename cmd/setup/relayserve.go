package main

// The relay: the same image run as the one name members reach a clan's
// computers through. It needs a name pointing to the server and the DNS
// provider's key, for the certificate members' browsers see.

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
	"flag"
	"fmt"
	"log"
	"math/big"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

type relayServer struct {
	data, name, address, list string
	port, control             int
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
	public := filepath.ToSlash(s.at("lego/certificates/" + s.name))
	web := fmt.Sprintf(`{
	auto_https off
}

https://%s:%d {
	tls %s.crt %s.key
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
`, s.name, s.port, public, public)
	for name, text := range map[string]string{
		"frps.toml": frps, "Caddyfile": web, "members.json": "{}",
	} {
		if err := write(s.at(name), text); err != nil {
			return "", err
		}
	}
	return line, nil
}

// lego is the certificate program's command; the provider's key is read by
// it from the environment.
func (s relayServer) lego(do ...string) *exec.Cmd {
	args := []string{"--accept-tos", "--email",
		or("ACME_EMAIL", "admin@"+s.name), "--domains", s.name,
		"--dns", or("DNS_PROVIDER", "cloudflare"), "--path", s.at("lego")}
	if server := os.Getenv("LEGO_SERVER"); server != "" {
		args = append(args, "--server", server)
	}
	cmd := exec.Command("lego", append(args, do...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd
}

func relayServe(args []string) error {
	s := relayServer{data: or("KIT_DATA", "/data") + "/relay"}
	f := flag.NewFlagSet("relay", flag.ContinueOnError)
	f.StringVar(&s.name, "name", "", "the name pointing to this server")
	f.IntVar(&s.port, "port", 443, "where members reach the relay")
	f.IntVar(&s.control, "control", 7000, "where computers connect")
	f.StringVar(&s.address, "address", "",
		"the address computers connect to (the name when left out)")
	f.StringVar(&s.list, "list", "https://clan.inl.one",
		"whose clan lists say which computers to let in")
	if err := f.Parse(args); err != nil {
		return err
	}
	if s.address == "" {
		s.address = s.name
	}
	line, err := s.prepare()
	if err != nil {
		return err
	}
	cert := s.at("lego/certificates/" + s.name + ".crt")
	if _, err := os.Stat(cert); err != nil {
		if err := s.lego("run").Run(); err != nil {
			return fmt.Errorf("no certificate for %s (is the DNS "+
				"provider's key given?): %w", s.name, err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := &computer{state: map[string]string{}}
	for _, p := range []part{
		{"gate", []string{"gate"}, []string{"ADDR=127.0.0.1:9000",
			"MEMBERS=" + s.at("members.json"), "RELAY_HOST=" + s.name,
			"LIST_URL=" + s.list}},
		{"relay", []string{"frps", "-c", s.at("frps.toml")}, nil},
		{"https", []string{"caddy", "run", "--adapter", "caddyfile",
			"--config", s.at("Caddyfile")},
			[]string{"XDG_DATA_HOME=" + s.at("caddy")}},
	} {
		go c.keep(ctx, p)
	}
	log.Printf("Your relay line, to paste on a computer's settings page:"+
		"\n\n%s\n", line)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(12 * time.Hour):
		}
		if err := s.lego("renew", "--days", "30").Run(); err != nil {
			log.Printf("certificate renewal failed: %v", err)
			continue
		}
		// the files changed, not the settings: it has to be told to reload
		reload := exec.Command("caddy", "reload", "--force", "--adapter",
			"caddyfile", "--config", s.at("Caddyfile"))
		if out, err := reload.CombinedOutput(); err != nil {
			log.Printf("reload failed: %v %s", err, out)
		}
	}
}
