// Command setup writes what a computer needs to run a clan's infrastructure:
// its own new keys, the settings and a compose file. It runs from the image,
// in the folder to fill:
//
//	docker run --rm --user 0 -v "${PWD}:/out" IMAGE setup -clan C...
//	docker compose up -d
//
// It never replaces keys that are there. With -home the computer is reached
// through a relay; whoever runs the relay adds the line setup prints, which
// holds no secret.
package main

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/stellar/go/keypair"
	"github.com/stellar/go/strkey"
)

//go:embed ca.crt
var relayCA string

// versions is the one list of which version of each service is installed.
//
//go:embed versions.env
var versions string

// history is how many ledgers back a new computer reads: a little less than
// the test network keeps.
const history = 100_000

// hostName is a public DNS name, safe to put in a file.
var hostName = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)

type options struct {
	out, clans, friendbot          string
	home                           bool
	relayAddr, relayHost, relayTLS string
	relayCA, history, host, issuer string
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		if err := serve(); err != nil {
			log.Fatal(err)
		}
		return
	}
	// the certificate program runs this one to set its proof
	if len(os.Args) > 1 &&
		(os.Args[1] == "present" || os.Args[1] == "cleanup") {
		err := challengeHook(os.Args[1:], os.Getenv("KIT_CHALLENGE"))
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "relay" {
		if err := relayServe(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	var o options
	flag.StringVar(&o.out, "out", "/out", "the folder to fill")
	flag.StringVar(&o.clans, "clan", "",
		"the clan contracts to serve, comma separated")
	flag.BoolVar(&o.home, "home", false,
		"this computer has no public address: join a relay")
	flag.StringVar(&o.relayAddr, "relay-addr", "80.240.23.92",
		"the relay's address")
	flag.StringVar(&o.relayHost, "relay-host", "call.inl.one",
		"the relay's public name")
	flag.StringVar(&o.relayTLS, "relay-tls", "relay.inl.one",
		"the name in the relay's own certificate")
	ca := flag.String("relay-ca", "",
		"the certificate of another relay's own authority (a file)")
	flag.StringVar(&o.friendbot, "friendbot",
		"https://friendbot.stellar.org",
		"where a test key gets test coins; empty: fund it yourself")
	flag.StringVar(&o.history, "history", "https://clan.inl.one",
		"an operator that already serves the clan, to copy its past from; "+
			"empty: read only the last few days")
	flag.StringVar(&o.host, "kube", "",
		"write Kubernetes files for this public name, not Docker Compose")
	flag.StringVar(&o.issuer, "issuer", "letsencrypt",
		"with -kube: the cert-manager ClusterIssuer for https")
	url := flag.String("rpc", "https://soroban-testnet.stellar.org",
		"the network's RPC address")
	flag.Parse()
	o.relayCA = relayCA
	if *ca != "" {
		b, err := os.ReadFile(*ca)
		if err != nil {
			log.Fatal(err)
		}
		o.relayCA = string(b)
	}
	latest, err := latestLedger(*url)
	if err != nil {
		log.Fatal("the network does not answer: ", err)
	}
	if err := run(o, latest, os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// latestLedger asks the network for the number of its newest ledger.
func latestLedger(url string) (int64, error) {
	c := &http.Client{Timeout: 30 * time.Second}
	res, err := c.Post(url, "application/json", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"getLatestLedger"}`))
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	var out struct {
		Result struct {
			Sequence int64 `json:"sequence"`
		} `json:"result"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return 0, err
	}
	if out.Result.Sequence == 0 {
		return 0, errors.New("no ledger number in the answer")
	}
	return out.Result.Sequence, nil
}

func checkClans(list string) error {
	for _, c := range strings.Split(list, ",") {
		if _, err := strkey.Decode(strkey.VersionByteContract, c); err != nil {
			return fmt.Errorf("-clan: %q is not a clan's address", c)
		}
	}
	return nil
}

func run(o options, latest int64, say io.Writer) error {
	if err := checkClans(o.clans); err != nil {
		return err
	}
	if o.host != "" && (o.home || !hostName.MatchString(o.host)) {
		return errors.New("-kube takes a public name, and not -home")
	}
	payerFile := filepath.Join(o.out, "keys", "payer.env")
	if _, err := os.Stat(payerFile); !errors.Is(err, os.ErrNotExist) {
		return errors.New("this folder already holds keys; nothing changed")
	}
	payer, err := keypair.Random()
	if err != nil {
		return err
	}
	var seed [32]byte
	copy(seed[:], random(32))
	store, err := keypair.FromRawSeed(seed)
	if err != nil {
		return err
	}
	pub, err := strkey.Decode(strkey.VersionByteAccountID, store.Address())
	if err != nil {
		return err
	}
	files := map[string]string{
		"keys/payer.env": "SESSION_OPERATOR_SECRET=" + payer.Seed() + "\n",
		"keys/store.env": "STORE_SEED=" + hex.EncodeToString(seed[:]) + "\n",
		"config/access.json": fmt.Sprintf(
			`{"writers":["%x"],"copies":["http://store:8470"],"files":[]}`+
				"\n", pub),
	}
	env := fmt.Sprintf("CLANS=%s\nCLAN_FROM=%d\n%s",
		o.clans, max(latest-history, 1), versions)
	past, missing := pastFrom(o.history, o.clans)
	env += "HISTORY=" + past + "\n"
	compose, line, public := composeFile, "", ""
	if o.home {
		name := "op-" + hex.EncodeToString(random(4))
		secret := hex.EncodeToString(random(32))
		public = "https://" + o.relayHost + "/relay/" + name
		env += "CLAN_PUBLIC=" + public + "\n"
		compose += relayServices
		files["keys/relay.env"] = fmt.Sprintf("RELAY_NAME=%s\n"+
			"RELAY_SECRET=%s\nRELAY_HOST=%s\nRELAY_ADDR=%s\n"+
			"RELAY_TLS_NAME=%s\n",
			name, secret, o.relayHost, o.relayAddr, o.relayTLS)
		files["relay/frpc.toml"] = frpcFile
		files["relay/Caddyfile"] = caddyFile
		files["relay/ca.crt"] = o.relayCA
		line = fmt.Sprintf(`"%s": {"secret_sha256": "%x", `+
			`"paths": ["/relay/%s/"]}`, name,
			sha256.Sum256([]byte(secret)), name)
	}
	files[".env"] = env
	files["compose.yaml"] = compose + volumes
	if o.host != "" {
		delete(files, ".env")
		delete(files, "compose.yaml")
		access := strings.TrimSpace(files["config/access.json"])
		for name, text := range kube(o, payer.Seed(),
			hex.EncodeToString(seed[:]), access, past,
			max(latest-history, 1)) {
			files[name] = text
		}
	}
	for name, text := range files {
		p := filepath.Join(o.out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "keys/") ||
			name == "kube/1-keys.yaml" {
			mode = 0o600
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			return err
		}
		if err := own(o.out, p, name == "keys/payer.env"); err != nil {
			return err
		}
	}
	fmt.Fprintf(say, "Written. This computer pays fees with %s\n",
		payer.Address())
	if missing != nil {
		fmt.Fprintf(say, "\nWARNING: the clan's past will not be copied "+
			"(%v).\nOnly the last few days are read, so an older clan "+
			"shows\nmissing members and proposals.\n", missing)
	}
	if o.friendbot != "" {
		if err := fund(o.friendbot, payer.Address()); err != nil {
			fmt.Fprintf(say, "No test coins (%v). Send it some before "+
				"members can act.\n", err)
		}
	}
	if o.home {
		fmt.Fprintf(say, "\nSend this line to whoever runs the relay %s. "+
			"It holds no secret:\n\n  %s\n\nAfter they add it, members "+
			"reach this computer at %s\n", o.relayHost, line, public)
	}
	if o.host != "" {
		fmt.Fprintf(say, "\nPoint %s at your cluster's ingress, then:"+
			"\n\n  kubectl apply -f kube/\n\nkube/1-keys.yaml holds "+
			"this computer's keys: keep it private.\n", o.host)
		return nil
	}
	fmt.Fprintf(say, "\nNow start it, in the same folder:\n\n"+
		"  docker compose up -d\n\nThe clan page is at "+
		"http://127.0.0.1:8741 on this computer.\n")
	return nil
}

// pastFrom checks that the other operator can give every clan's history.
func pastFrom(operator, clans string) (string, error) {
	operator = strings.TrimRight(operator, "/")
	if operator == "" {
		return "", errors.New("no operator to copy from was named")
	}
	c := &http.Client{Timeout: 30 * time.Second}
	for _, id := range strings.Split(clans, ",") {
		res, err := c.Get(operator + "/api/v1/clan/" + id + "/copy/digest")
		if err != nil {
			return "", err
		}
		var d struct{ Upto string }
		err = json.NewDecoder(res.Body).Decode(&d)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || err != nil || d.Upto == "" {
			return "", fmt.Errorf("%s has no history of %s", operator, id)
		}
	}
	return operator, nil
}

func fund(friendbot, account string) error {
	c := &http.Client{Timeout: time.Minute}
	res, err := c.Get(friendbot + "/?addr=" + account)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return nil
}
