package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/stellar/go/keypair"
	"github.com/stellar/go/strkey"
)

// `setup serve` runs every part of a clan computer in one container, and a
// page on that computer to set it up and change it.

// Settings is what the page changes.
type Settings struct {
	Clan string `json:"clan"`
	// Reach is how members get here: "relay", "own" or "local".
	Reach string `json:"reach"`
	// Domain is this computer's own public name, with Reach "own".
	Domain string `json:"domain"`
	// Relay is the line of the clan's own relay, with Reach "relay"; empty:
	// the usual one.
	Relay string `json:"relay"`
	// RunRelay makes this computer a clan's relay, at RelayName and
	// RelayPort.
	RunRelay  bool   `json:"run_relay"`
	RelayName string `json:"relay_name"`
	RelayPort int    `json:"relay_port"`
	// RelayClans are the clans whose computers the relay lets in; empty:
	// this computer's clan.
	RelayClans string `json:"relay_clans"`
	// RelayOwner is the account that may change the clans served.
	RelayOwner string `json:"relay_owner,omitempty"`
	// Past is the operator to copy the clan's history from; empty: none.
	Past string `json:"past"`
	// From is the first ledger to read, for a new copy.
	From int64 `json:"from"`
	// CMS is a contract of the distributed CMS to serve, read only; empty:
	// this computer does not run the CMS.
	CMS string `json:"cms"`
	// Game serves the game to the clan's members, at this computer's
	// address with /game/ after it.
	Game bool `json:"game"`
}

var cmsContract = regexp.MustCompile(`^C[A-Z2-7]{55}$`)

// The relay used when no other is named.
const (
	relayAddr = "80.240.23.92"
	relayHost = "call.inl.one"
	relayTLS  = "relay.inl.one"
)

func (s Settings) check() error {
	if s.RunRelay {
		r, err := relayKit("", s)
		if err != nil {
			return err
		}
		if s.Reach == "own" && r.port == 443 {
			return errors.New("the relay and this computer's own name " +
				"both want port 443: give the relay another")
		}
		// a server may be a relay and nothing else
		if s.Clan == "" && !s.Game {
			return nil
		}
	}
	if s.Game && s.Reach == "local" {
		return errors.New("the game needs an address members can reach")
	}
	if err := checkClans(s.Clan); err != nil ||
		strings.Contains(s.Clan, ",") {
		return errors.New("that is not a clan's address")
	}
	if s.Reach == "relay" {
		if _, err := relayOf(s.Relay); err != nil {
			return err
		}
	}
	switch s.Reach {
	case "relay", "local":
	case "own":
		if !hostName.MatchString(s.Domain) {
			return errors.New("that is not a public name")
		}
	default:
		return errors.New("choose how members reach this computer")
	}
	if s.CMS != "" && !cmsContract.MatchString(s.CMS) {
		return errors.New("a CMS is a contract address starting with C")
	}
	if s.Past != "" {
		u, err := url.Parse(s.Past)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("the address to copy from starts with https")
		}
	}
	return nil
}

// computer is what this computer is and runs.
type computer struct {
	data, page string
	payer      *keypair.Full
	storeSeed  string
	relayName  string

	// line is the relay line of the relay this computer runs; guarded by mu.
	line string

	// found is the line of the relay the clan's list names; guarded by
	// findMu.
	findMu sync.Mutex
	found  string

	// game is the door of the game, nil when it does not run; guarded by mu.
	game *door

	// turn lets one restart happen at a time; mu guards set and state.
	turn  sync.Mutex
	mu    sync.Mutex
	set   Settings
	state map[string]string
	stop  func()
}

func newComputer(data, page string) (*computer, error) {
	c := &computer{data: data, page: page, state: map[string]string{}}
	keys := filepath.Join(data, "keys.json")
	var k struct {
		Payer, Store string
	}
	b, err := os.ReadFile(keys)
	if errors.Is(err, os.ErrNotExist) {
		p, err := keypair.Random()
		if err != nil {
			return nil, err
		}
		k.Payer = p.Seed()
		k.Store = hex.EncodeToString(random(32))
		b, _ = json.Marshal(k)
		if err := write(keys, string(b)); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &k); err != nil {
		return nil, fmt.Errorf("the keys file is damaged: %w", err)
	}
	if c.payer, err = keypair.ParseFull(k.Payer); err != nil {
		return nil, err
	}
	c.storeSeed, c.relayName = k.Store, relayName(c.payer.Address())
	b, err = os.ReadFile(filepath.Join(data, "settings.json"))
	if err == nil {
		err = json.Unmarshal(b, &c.set)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return c, nil
}

// write puts a file in place whole, readable only by the program.
func write(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", []byte(text), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// public is the address members reach this computer at, if it has one.
func (c *computer) public(s Settings) string {
	switch s.Reach {
	case "relay":
		r, err := relayOf(c.relayLine(s))
		if err != nil {
			return ""
		}
		return r.url(c.relayName)
	case "own":
		return "https://" + s.Domain
	}
	return ""
}

// relayName is the one name, and so path, the relay gives this key.
func relayName(address string) string {
	key := strkey.MustDecode(strkey.VersionByteAccountID, address)
	sum := sha256.Sum256(key)
	return "k-" + hex.EncodeToString(sum[:12])
}

// relayEnv proves to the relay that this computer holds its key; the relay
// lets it in when the clan's list has that key.
func (c *computer) relayEnv(clan string, r relay) ([]string, error) {
	sig, err := c.payer.Sign(
		[]byte("interlinked-relay\n" + r.Host + "\n" + c.relayName))
	if err != nil {
		return nil, err
	}
	return []string{"RELAY_NAME=" + c.relayName,
		fmt.Sprintf("RELAY_SECRET=%x", sig), "RELAY_CLAN=" + clan,
		"RELAY_KEY=" + c.payer.Address(), "RELAY_HOST=" + r.Host,
		"RELAY_ADDR=" + r.Addr, "RELAY_TLS_NAME=" + r.TLS}, nil
}

type part struct {
	name string
	args []string
	env  []string
}

// parts writes what the programs read and says which to run.
// kitGate is the service that signs members' passes.
func kitGate() *gate {
	return &gate{name: or("KIT_GATE", "https://inl.one/_/gate"),
		keys: or("KIT_GATE_KEYS",
			"https://inl.one/_/.well-known/jwks.json")}
}

func (c *computer) parts(s Settings) ([]part, error) {
	seed, err := hex.DecodeString(c.storeSeed)
	if err != nil || len(seed) != 32 {
		return nil, errors.New("the storage key is damaged")
	}
	var raw [32]byte
	copy(raw[:], seed)
	store, err := keypair.FromRawSeed(raw)
	if err != nil {
		return nil, err
	}
	pub, err := strkey.Decode(strkey.VersionByteAccountID, store.Address())
	if err != nil {
		return nil, err
	}
	at := func(name string) string { return filepath.Join(c.data, name) }
	files := map[string]string{
		"payer.env": "SESSION_OPERATOR_SECRET=" + c.payer.Seed() + "\n",
		"access.json": fmt.Sprintf(`{"writers":["%x"],`+
			`"copies":["http://127.0.0.1:8470"],"files":[]}`, pub),
	}
	public := c.public(s)
	parts := []part{
		{"storage", []string{"storage", "serve"}, []string{
			"STORE_SEED=" + c.storeSeed, "ADDR=127.0.0.1:8470",
			"DATA=" + at("store"), "ACCESS=" + at("access.json"),
			"SELF_URL=http://127.0.0.1:8470"}},
		{"clan", []string{"operator", "-addr=127.0.0.1:8490",
			"-clan=" + s.Clan, fmt.Sprintf("-from=%d", s.From),
			"-history=" + s.Past, "-store=http://127.0.0.1:8470",
			"-dir=" + at("operator"), "-env=" + at("payer.env"),
			"-payer=operator", "-page=http://127.0.0.1:8741",
			"-public=" + public, "-cms=" + cmsAddr(s)},
			[]string{"CLAN_VERSION=" + imageName("CLAN_IMAGE")}},
		{"page", []string{"node", filepath.Join(c.page, "server",
			"serve.js")}, []string{"PORT=8741", "NO_DEMO=1",
			"OPERATOR=http://127.0.0.1:8490"}},
	}
	if s.CMS != "" {
		parts = append(parts, part{"cms", []string{"cms", "serve"}, []string{
			"CMS_CONTRACT=" + s.CMS, "ADDR=127.0.0.1:8480",
			"STORE_URLS=http://127.0.0.1:8470"}})
	}
	var game *door
	if s.Game {
		game = newDoor(s.Clan, public+"/game/", rpc{
			url:    or("KIT_RPC", "https://soroban-testnet.stellar.org"),
			source: c.payer.Address()},
			kitGate())
	}
	c.mu.Lock()
	c.game = game
	c.mu.Unlock()
	switch s.Reach {
	case "relay":
		far, err := relayOf(c.relayLine(s))
		if err != nil {
			return nil, err
		}
		toml := strings.ReplaceAll(frpcFile, `"home-web"`, `"127.0.0.1"`)
		toml = strings.ReplaceAll(toml, "localPort = 80", "localPort = 8780")
		toml = strings.ReplaceAll(toml, "/etc/frp/ca.crt",
			filepath.ToSlash(at("relay-ca.crt")))
		files["frpc.toml"] = toml
		toml = strings.Replace(toml, "serverPort = 7000",
			fmt.Sprintf("serverPort = %d", far.Control), 1)
		files["relay-ca.crt"] = far.CA
		web := strings.Replace(caddyFile, "\tauto_https off\n",
			"\tauto_https off\n\tadmin off\n", 1)
		web = strings.Replace(web, ":80 {", ":8780 {", 1)
		web = strings.Replace(web, "\thandle_path ", "\thandle_path "+
			"/relay/{$RELAY_NAME}/game/* {\n\t\treverse_proxy "+gameAt+
			"\n\t}\n\thandle_path ", 1)
		files["Caddyfile"] = strings.ReplaceAll(web, "operator:8490",
			"127.0.0.1:8490")
		env, err := c.relayEnv(s.Clan, far)
		if err != nil {
			return nil, err
		}
		toml = strings.Replace(toml, "loginFailExit", `metadatas.clan = `+
			`"{{ .Envs.RELAY_CLAN }}"
metadatas.key = "{{ .Envs.RELAY_KEY }}"
loginFailExit`, 1)
		files["frpc.toml"] = toml
		parts = append(parts,
			part{"relay", []string{"frpc", "-c", at("frpc.toml")}, env},
			part{"https", []string{"caddy", "run", "--adapter",
				"caddyfile", "--config", at("Caddyfile")}, env})
	case "own":
		files["Caddyfile"] = "{\n\tadmin off\n}\n\n" + s.Domain +
			" {\n\thandle_path /game/* {\n\t\treverse_proxy " + gameAt +
			"\n\t}\n\thandle {\n\t\treverse_proxy 127.0.0.1:8741" +
			"\n\t}\n}\n"
		parts = append(parts, part{"https", []string{"caddy", "run",
			"--adapter", "caddyfile", "--config", at("Caddyfile")},
			[]string{"XDG_DATA_HOME=" + at("caddy")}})
	}
	for name, text := range files {
		if err := write(at(name), text); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

// cmsAddr is where the clan program asks whether the CMS runs: nothing when
// this computer does not run it.
func cmsAddr(s Settings) string {
	if s.CMS == "" {
		return ""
	}
	return "http://127.0.0.1:8480"
}

// gameAt is where the door listens, for this computer's proxy only.
const gameAt = "127.0.0.1:8760"

// games answers for whatever door is open now.
func (c *computer) games(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	game := c.game
	c.mu.Unlock()
	if game == nil {
		http.NotFound(w, r)
		return
	}
	game.handler().ServeHTTP(w, r)
}

// restart stops what runs and starts what the settings ask for.
func (c *computer) restart(parent context.Context) error {
	c.turn.Lock()
	defer c.turn.Unlock()
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
	c.mu.Lock()
	set := c.set
	c.state = map[string]string{}
	c.mu.Unlock()
	c.look(parent)
	ctx, cancel := context.WithCancel(parent)
	var parts []part
	var err error
	if set.Clan != "" {
		if parts, err = c.parts(set); err != nil {
			cancel()
			return err
		}
	}
	line := ""
	if set.RunRelay {
		r, err := relayKit(c.data, set)
		if err != nil {
			cancel()
			return err
		}
		more, got, err := r.parts(ctx)
		if err != nil {
			cancel()
			return err
		}
		parts, line = append(parts, more...), got
		go r.renew(ctx)
	}
	c.mu.Lock()
	c.line = line
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range parts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.keep(ctx, p)
		}()
	}
	c.stop = func() {
		cancel()
		wg.Wait()
	}
	return nil
}

func (c *computer) say(ctx context.Context, name, state string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() == nil {
		c.state[name] = state
	}
}

// relayLine is the relay to use: the one written, else the one found.
func (c *computer) relayLine(s Settings) string {
	if s.Relay != "" {
		return s.Relay
	}
	c.findMu.Lock()
	defer c.findMu.Unlock()
	return c.found
}

// look asks the clan's list for a relay and says whether that changed. The
// answer is kept on disk, for a start when the list cannot be read.
func (c *computer) look(ctx context.Context) bool {
	c.mu.Lock()
	s := c.set
	c.mu.Unlock()
	if s.Reach != "relay" || s.Relay != "" || s.Clan == "" {
		return false
	}
	file := filepath.Join(c.data, "found-relay-"+s.Clan)
	c.findMu.Lock()
	had := c.found
	c.findMu.Unlock()
	if had == "" {
		b, _ := os.ReadFile(file)
		had = string(b)
	}
	line := findRelay(ctx, or("KIT_LIST", "https://clan.inl.one"), s.Clan, had)
	c.findMu.Lock()
	defer c.findMu.Unlock()
	changed := line != c.found
	c.found = line
	if err := write(file, line); err != nil {
		log.Print(err)
	}
	return changed
}

// follow restarts the computer when the clan's relay changes.
func (c *computer) follow(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
		if c.look(ctx) {
			if err := c.restart(ctx); err != nil {
				log.Print("not restarted: ", err)
			}
		}
	}
}

// keep runs one program, and again when it ends.
func (c *computer) keep(ctx context.Context, p part) {
	wait := time.Second
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, p.args[0], p.args[1:]...)
		cmd.Env = append(os.Environ(), p.env...)
		said := &last{}
		cmd.Stdout = io.MultiWriter(os.Stdout, said)
		cmd.Stderr = io.MultiWriter(os.Stderr, said)
		cmd.WaitDelay = 5 * time.Second
		began := time.Now()
		err := cmd.Start()
		if err == nil {
			c.say(ctx, p.name, "running")
			err = cmd.Wait()
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("%s ended: %v", p.name, err)
		c.say(ctx, p.name, "stopped, starting again: "+said.line())
		if time.Since(began) > time.Minute {
			wait = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, 30*time.Second)
	}
}

// last keeps the end of what a program said, to show why it stopped.
type last struct {
	mu   sync.Mutex
	text []byte
}

func (l *last) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = append(l.text, b...)
	l.text = l.text[max(0, len(l.text)-2000):]
	return len(b), nil
}

// line is the line that says it failed, or else the last one.
func (l *last) line() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(l.text)), "\n")
	line := lines[len(lines)-1]
	for _, x := range lines {
		if strings.Contains(x, "failed") {
			line = x
		}
	}
	return line[:min(len(line), 300)]
}

// or is the environment's value, or else def; tests use it.
func or(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func serve() error {
	data, page := "/data", "/app"
	listen := "0.0.0.0:8750"
	if v := os.Getenv("KIT_DATA"); v != "" {
		data = v
	}
	if v := os.Getenv("KIT_PAGE"); v != "" {
		page = v
	}
	if v := os.Getenv("KIT_LISTEN"); v != "" {
		listen = v
	}
	c, err := newComputer(data, page)
	if err != nil {
		return err
	}
	ctx, end := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer end()
	go c.coins("https://friendbot.stellar.org")
	go func() {
		g := &http.Server{Addr: gameAt, Handler: http.HandlerFunc(c.games),
			ReadHeaderTimeout: 10 * time.Second}
		log.Print("game: ", g.ListenAndServe())
	}()
	if err := c.restart(ctx); err != nil {
		log.Print("not started: ", err)
	}
	go c.follow(ctx)
	s := &http.Server{Addr: listen, Handler: c.handler(ctx),
		ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		s.Close()
	}()
	log.Print("set this computer up at http://127.0.0.1:8750")
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// coins asks for test coins until the computer's key has some.
func (c *computer) coins(friendbot string) {
	mark := filepath.Join(c.data, "funded")
	if _, err := os.Stat(mark); err == nil {
		return
	}
	for range 5 {
		if err := fund(friendbot, c.payer.Address()); err == nil {
			_ = write(mark, "yes\n")
			return
		}
		// an account that has coins already is refused too
		time.Sleep(time.Minute)
	}
}

// read is what an HTTP body may hold.
const read = 1 << 16

func decode(w http.ResponseWriter, r *http.Request, into any) error {
	return json.NewDecoder(io.LimitReader(
		http.MaxBytesReader(w, r.Body, read), read)).Decode(into)
}
