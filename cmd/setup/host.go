package main

// Hosting, the layer above the relay: where its owner switches it on, this
// computer runs the calls service at its own address, and members of the
// clans it hosts for start calls there. The links, the page and the relay are
// all on this computer.

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed start.html
var startPage []byte

//go:embed start.js
var startScript []byte

const (
	callsAt   = "127.0.0.1:9003"
	startAt   = "127.0.0.1:9002"
	startPath = "/start/"
	hostInfo  = "/host-info"
)

// hasCalls says whether the calls program is here, as it is in the image.
func hasCalls() bool {
	_, err := exec.LookPath("calls")
	return err == nil
}

// callsProgram is the calls service, making its links for this address.
func (s relayServer) callsProgram(turnSecret, issue string) part {
	port := ":" + strconv.Itoa(turnPort)
	turn := "turn:" + s.name + port + "?transport="
	return part{name: "calls", args: []string{"calls", "serve",
		"-addr", callsAt,
		"-data", filepath.ToSlash(s.at("calls")), "-public", s.url(),
		"-stun", "stun:" + s.name + port,
		"-turn", turn + "udp," + turn + "tcp",
		"-clan", s.clanInfo(s.hosted)},
		env: []string{"CALLS_TURN_SECRET=" + turnSecret,
			"CALLS_ISSUE_SECRET=" + issue}}
}

// modules is beside the relay's folder, which module users cannot enter.
func (s relayServer) modules() modules {
	return modules{filepath.Join(filepath.Dir(s.data), "modules")}
}

// follows lets the owner change who is served, starting from what the last
// run kept.
func (s *relayServer) follows() error {
	me, err := newComputer(s.data, "")
	if err != nil {
		return err
	}
	ledger := rpc{
		url:    or("KIT_RPC", "https://soroban-testnet.stellar.org"),
		source: me.payer.Address()}
	owner := s.owner
	register := or("KIT_REGISTER", registerID)
	s.live = newLive(owner, s.url(), s.clans, s.at("serving.json"),
		func(ctx context.Context, row string) ([]byte, error) {
			return ledger.offer(ctx, register, owner, row)
		})
	s.live.entry = ledger.module
	m, web := s.modules(), &http.Client{}
	s.live.has = m.has
	s.live.fetch = func(ctx context.Context,
		name, version, image string,
	) error {
		return fetchProgram(ctx, web, image, m.program(name, version))
	}
	s.live.voted = func(ctx context.Context, clan, row string) (bool, error) {
		return ledger.hosted(ctx, clan, owner, row)
	}
	_, s.clans = s.live.now()
	_, s.hosted = s.live.hosts()
	return nil
}

// clanInfo is where the clans served are read from.
func (s relayServer) clanInfo(clans string) string {
	var out []string
	for _, c := range strings.Split(clans, ",") {
		out = append(out, s.list+"/api/v1/clan/"+c+"/info")
	}
	return strings.Join(out, ",")
}

// makeCall asks the calls service for the two links of a new call, which
// will use the relays of the clan named.
func makeCall(service, secret, clan string) http.Handler {
	client := &http.Client{Timeout: 10 * time.Second}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ask struct {
			Minutes int `json:"minutes"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).
			Decode(&ask) != nil || ask.Minutes < 1 || ask.Minutes > 1440 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		b, _ := json.Marshal(map[string]any{"minutes": ask.Minutes,
			"clan": clan})
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
			service+"/api/issue", bytes.NewReader(b))
		if err != nil {
			http.Error(w, "no call", http.StatusInternalServerError)
			return
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		res, err := client.Do(req)
		if err != nil || res.StatusCode != http.StatusOK {
			if err == nil {
				res.Body.Close()
			}
			log.Printf("calls: no links: %v", err)
			http.Error(w, "calls are not running", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		io.Copy(w, io.LimitReader(res.Body, 1<<14))
	})
}

// starts is the start pages: one address for each clan served, so that it
// is known which clan a call is for. The address with no clan in it is the
// first clan's.
func (s relayServer) starts(issue string, l ledger, g *gate) http.Handler {
	clans := strings.Split(s.clans, ",")
	first := s.startDoor(clans[0], startPath, issue, l, g).handler()
	doors := map[string]http.Handler{}
	for _, c := range clans {
		at := "/" + c
		doors[c] = http.StripPrefix(at,
			s.startDoor(c, startPath+c+"/", issue, l, g).handler())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, slash := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		switch d, ok := doors[c]; {
		case !ok:
			first.ServeHTTP(w, r)
		case !slash:
			http.Redirect(w, r, startPath+c+"/", http.StatusFound)
		default:
			d.ServeHTTP(w, r)
		}
	})
}

// startDoor lets members of one clan start a call, at this path.
func (s relayServer) startDoor(clan, path, issue string, l ledger,
	g *gate,
) *door {
	d := newDoor(clan, s.url()+path, l, g)
	calls := makeCall("http://"+callsAt, issue, clan)
	d.inner = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/make":
			calls.ServeHTTP(w, r)
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(startPage)
		case r.URL.Path == "/start.js":
			w.Header().Set("Content-Type",
				"text/javascript; charset=utf-8")
			w.Write(startScript)
		default:
			http.NotFound(w, r)
		}
	})
	return d
}

// host gives the two programs' side of hosting calls: the service to run, and
// the start page served from here.
func (s relayServer) host(ctx context.Context, turnSecret string) (
	part, error,
) {
	issue := hex.EncodeToString(random(32))
	me, err := newComputer(s.data, "")
	if err != nil {
		return part{}, err
	}
	ledger := rpc{
		url:    or("KIT_RPC", "https://soroban-testnet.stellar.org"),
		source: me.payer.Address()}
	gate := kitGate()
	s.live.serve(func(clans string) http.Handler {
		with := s
		with.clans = clans
		return with.starts(issue, ledger, gate)
	})
	s.live.serveModule(func(name, clans string) http.Handler {
		n, err := s.modules().number(name)
		if err != nil {
			log.Printf("%s cannot be opened: %v", name, err)
			return http.NotFoundHandler()
		}
		at := "127.0.0.1:" + strconv.Itoa(modulePort+n)
		return s.moduleDoors(name, at, clans, ledger, gate)
	})
	l, err := net.Listen("tcp", startAt)
	// a restart may ask before the last run has let the port go
	for i := 0; err != nil && i < 10; i++ {
		time.Sleep(200 * time.Millisecond)
		l, err = net.Listen("tcp", startAt)
	}
	if err != nil {
		return part{}, err
	}
	srv := &http.Server{Handler: s.live,
		ReadHeaderTimeout: 5 * time.Second}
	context.AfterFunc(ctx, func() { srv.Close() })
	go srv.Serve(l)
	s.sayStarts()
	s.sayModules()
	return s.callsProgram(turnSecret, issue), nil
}

// sayStarts tells where calls are started, while they are hosted here.
func (s relayServer) sayStarts() {
	on, clans := s.live.hosts()
	if !on {
		log.Print("Relaying only: the owner has not switched on hosting calls.")
		return
	}
	for _, c := range strings.Split(clans, ",") {
		log.Printf("Members of %s start calls at %s%s%s/ — make a gated "+
			"link for the clan to that address.", c, s.url(), startPath, c)
	}
}
