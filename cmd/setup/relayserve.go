package main

// The relay: the one name members reach a clan's computers through, run by a
// computer of the kit that has a name pointing to it. It gets the
// certificate for that name itself (see selfdns.go).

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
	"strconv"
	"strings"
	"time"
)

type relayServer struct {
	data, name, address, list string
	// clans are the only ones let in, comma separated; hosted are those
	// calls are hosted for
	clans, hosted string
	port, control int
	// owner is who may change the clans served; live is nil without one
	owner string
	live  *live
}

var (
	clanAddress = regexp.MustCompile(`^C[A-Z2-7]{55}$`)
)

// relayKit is the relay the settings ask for.
// relayPort is where members reach a relay unless another port is chosen.
const relayPort = 443

func relayKit(data string, s Settings) (relayServer, error) {
	r := relayServer{data: filepath.Join(data, "relay"), name: s.RelayName,
		address: s.RelayName, port: s.RelayPort, control: 7000,
		list: "https://clan.inl.one", owner: s.RelayOwner}
	if r.port == 0 {
		r.port = relayPort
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
	if r.owner != "" && !clanAddress.MatchString(r.owner) {
		return r, errors.New("the owner's account starts with C and has " +
			"56 characters")
	}
	switch {
	case r.clans == "":
		return r, errors.New("name the clans the relay serves")
	case !hostName.MatchString(r.name):
		return r, errors.New("give the name that points to this server")
	case r.port < 1 || r.port > 65535 || r.port == 53 || r.port == 7000 ||
		r.port == turnPort:
		return r, errors.New("choose another port for the relay")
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

// url is the relay's address, as the clan's list has it.
func (s relayServer) url() string {
	u := "https://" + s.name
	if s.port != 443 {
		u += ":" + strconv.Itoa(s.port)
	}
	return u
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
	admin unix/%s
	auto_https off
}

https://%s:%d {
	tls %s.crt %s.key
	# what a computer of the clan needs to use this relay
	handle %s {
		header Access-Control-Allow-Origin *
		respond "%s" 200
	}
	# a login for the call relay, for a calls service that lists it
	handle %s {
		reverse_proxy %s
	}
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
%s}
`, filepath.ToSlash(s.at("caddy-admin.sock")), s.name, s.port,
		public, public, relayPath, line,
		turnPaths, turnAsk, s.rest())
	for name, text := range map[string]string{
		"frps.toml": frps, "Caddyfile": web, "members.json": "{}",
	} {
		if err := write(s.at(name), text); err != nil {
			return "", err
		}
	}
	return line, nil
}

// rest is what the relay answers at any other address: what its owner has
// it say and host, and nothing when it has no owner.
func (s relayServer) rest() string {
	if s.live == nil {
		return "\thandle {\n\t\trespond \"relay\" 404\n\t}\n"
	}
	info := fmt.Sprintf(`	handle %s {
		reverse_proxy %s
	}
	handle %s {
		reverse_proxy %s
	}
	handle %s {
		reverse_proxy %s
	}
	handle %s {
		reverse_proxy %s
	}
	handle %s {
		reverse_proxy %s
	}
	handle %s {
		reverse_proxy %s
	}
`, hostInfo, startAt, hostSetting, startAt, hostAsk, startAt,
		hostingInfo, startAt, hostingSetting, startAt, hostingAsk, startAt)
	return fmt.Sprintf(`	# what this computer hosts, for the clan's page to show
%s	redir /start %s
	# applications, at /name/C.../
	@module path_regexp ^/[a-z][a-z0-9-]*/C[A-Z2-7]+(/|$)
	handle @module {
		reverse_proxy %s
	}
	handle_path /start/* {
		reverse_proxy %s
	}
	handle {
		reverse_proxy %s {
			flush_interval -1
		}
	}
`, info, startPath, startAt, startAt, callsAt)
}

// lego is the certificate program; it sets the proof through this program.
func (s relayServer) lego(ctx context.Context, do ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"--accept-tos", "--email", "admin@" + s.name,
		"--domains", s.name, "--dns", "exec", "--dns.propagation-wait", "5s",
		"--path", s.at("lego")}
	if server := os.Getenv("LEGO_SERVER"); server != "" {
		args = append(args, "--server", server)
	}
	cmd := exec.CommandContext(ctx, "lego", append(args, do...)...)
	cmd.Env = append(os.Environ(), "EXEC_PATH="+self,
		"KIT_CHALLENGE="+s.at("challenge"))
	said := &last{}
	cmd.Stdout, cmd.Stderr = said, said
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("no certificate for %s: %s", s.name, said.line())
	}
	return nil
}

// parts writes the relay's files, answers for its name, gets its
// certificate if it has none, and
// says which programs to run; line is what a computer takes.
func (s relayServer) parts(ctx context.Context) (
	list []part, line string, err error,
) {
	if line, err = s.prepare(); err != nil {
		return nil, "", err
	}
	d := selfDNS{name: s.name, file: s.at("challenge")}
	if _, err = d.listen(ctx, or("KIT_DNS", ":53")); err != nil {
		return nil, "", fmt.Errorf("port 53 is needed for the "+
			"certificate: %w", err)
	}
	if _, err = os.Stat(s.at("lego/certificates/" + s.name +
		".crt")); err != nil {
		wait, done := context.WithTimeout(ctx, 3*time.Minute)
		defer done()
		if err = s.lego(wait, "run"); err != nil {
			return nil, "", err
		}
	}
	turn, err := s.calls(ctx)
	if err != nil {
		return nil, "", err
	}
	more := []part{turn}
	// only a relay with an owner has a switch for hosting
	if s.live != nil {
		secret, err := os.ReadFile(s.at("turn-secret"))
		if err != nil {
			return nil, "", err
		}
		calls, err := s.host(ctx, string(secret))
		if err != nil {
			return nil, "", err
		}
		more = append(more, calls)
	}
	return append(more, []part{
		{name: "relay gate", args: []string{"gate"}, env: []string{
			"ADDR=127.0.0.1:9000",
			"MEMBERS=" + s.at("members.json"), "RELAY_HOST=" + s.name,
			"LIST_URL=" + s.list, "CLANS=" + s.clans}},
		{name: "relay", args: []string{"frps", "-c", s.at("frps.toml")}},
		{name: "relay https", args: []string{"caddy", "run",
			"--adapter", "caddyfile",
			"--config", s.at("Caddyfile")},
			env: []string{"XDG_DATA_HOME=" + s.at("caddy")}},
	}...), line, nil
}

// renew keeps the certificate from running out.
func (s relayServer) renew(ctx context.Context) {
	for {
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
