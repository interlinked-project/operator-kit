package main

// Who the relay serves, and whether it also hosts calls for them, set by
// its owner without a restart. Relaying is what a relay does; hosting is off
// until the owner switches it on. The owner signs
// the fingerprint of a short document into the public register; the relay
// takes a document only when its fingerprint is the one there, so it needs no
// password.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stellar/go/xdr"
)

const (
	hostSetting = "/host-setting"
	hostAsk     = "/host-ask"
	// the most clans kept waiting for the owner's answer
	maxAsking = 32
	// the register of hosts and apps on the test network
	registerID = "CD7E2C4ZMVHK6U3ERJTTR73XBL3FHA3SH5QOOA2VBV75FRNXYWBVPM3E"
	// the most clans, as many as the calls program reads
	maxServed = 8
	// how often the ledger is asked about a document that was sent
	askEvery = 3 * time.Second
)

// setting is the part of the owner's document the relay acts on.
type setting struct {
	V      int      `json:"v"`
	Serves []string `json:"serves"`
	Mode   string   `json:"mode"`
	Clans  []string `json:"clans"`
}

// hostsCalls says whether a document switches hosting on.
func hostsCalls(doc []byte) bool {
	var s setting
	return json.Unmarshal(doc, &s) == nil && slices.Contains(s.Serves, "calls")
}

// served is the clans a document asks for, out of those the start command
// named: the first of which is the owner's own.
func served(doc []byte, started string) (mode, clans string, err error) {
	var s setting
	if json.Unmarshal(doc, &s) != nil || s.V != 1 {
		return "", "", errors.New("not a setting of this kind")
	}
	first, _, _ := strings.Cut(started, ",")
	switch s.Mode {
	case "own":
		return s.Mode, first, nil
	case "chosen":
	default:
		return "", "", errors.New("the mode is own or chosen")
	}
	var out []string
	for _, c := range s.Clans {
		if !clanAddress.MatchString(c) {
			return "", "", errors.New("not a clan's address")
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(out) == 0 || len(out) > maxServed {
		return "", "", errors.New("name one to eight clans")
	}
	// the start address with no clan in it stays the owner's own clan's
	if i := slices.Index(out, first); i > 0 {
		out = append([]string{first}, slices.Delete(out, i, i+1)...)
	}
	return s.Mode, strings.Join(out, ","), nil
}

// live is what the relay serves now, and the way its owner changes it.
type live struct {
	owner, name, started, file string
	// offer reads the fingerprint the owner last signed
	offer func(context.Context) ([]byte, error)
	// changed hears that the clans served are others now
	changed chan struct{}
	// voted says whether the clan voted to use this relay
	voted func(ctx context.Context, clan string) (bool, error)

	mu          sync.Mutex
	mode, clans string
	hosting     bool
	pages       http.Handler
	build       func(clans string) http.Handler
	asked       time.Time
	// asking are the clans that voted for this relay and wait; heard is
	// when the ledger was last read for one
	asking []string
	heard  time.Time
}

// newLive starts from the document kept by an earlier run, if there is one.
func newLive(owner, name, started, file string,
	offer func(context.Context) ([]byte, error),
) *live {
	l := &live{owner: owner, name: name, started: started, file: file,
		offer: offer, changed: make(chan struct{}, 1),
		mode: "chosen", clans: started}
	if !strings.Contains(started, ",") {
		l.mode = "own"
	}
	if doc, err := os.ReadFile(file); err == nil {
		if mode, clans, err := served(doc, started); err == nil {
			l.mode, l.clans = mode, clans
			l.hosting = hostsCalls(doc)
		}
	}
	if b, err := os.ReadFile(l.askingFile()); err == nil {
		json.Unmarshal(b, &l.asking)
	}
	return l
}

// askingFile keeps the clans waiting; losing it only means they ask again.
func (l *live) askingFile() string { return l.file + ".asking" }

// waiting are the clans that asked and are not served.
func (l *live) waiting() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []string{}
	for _, c := range l.asking {
		if !strings.Contains(l.clans, c) {
			out = append(out, c)
		}
	}
	return out
}

// ask notes a clan that voted for this relay, as the ledger shows it.
func (l *live) ask(ctx context.Context, clan string) (int, error) {
	if !clanAddress.MatchString(clan) {
		return http.StatusBadRequest, errors.New("not a clan's address")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.Contains(l.clans, clan) || slices.Contains(l.asking, clan) {
		return http.StatusNoContent, nil
	}
	if time.Since(l.heard) < askEvery {
		return http.StatusTooManyRequests, errors.New("try again shortly")
	}
	l.heard = time.Now()
	ok, err := l.voted(ctx, clan)
	if err != nil {
		log.Printf("the clan cannot be read: %v", err)
		return http.StatusBadGateway, errors.New("the clan cannot be read")
	}
	if !ok {
		return http.StatusForbidden, errors.New("that clan has not voted " +
			"to use this relay")
	}
	// the oldest gives way, so that strangers cannot shut the list
	l.asking = append(l.asking, clan)
	if len(l.asking) > maxAsking {
		l.asking = l.asking[1:]
	}
	b, _ := json.Marshal(l.asking)
	if err := write(l.askingFile(), string(b)); err != nil {
		log.Printf("cannot keep the clans waiting: %v", err)
	}
	log.Printf("The clan %s asks to use this relay.", clan)
	return http.StatusNoContent, nil
}

func (l *live) now() (mode, clans string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mode, l.clans
}

// hosts says whether the owner switched hosting on.
func (l *live) hosts() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hosting
}

// serve gives the start pages for the clans served, made by build.
func (l *live) serve(build func(clans string) http.Handler) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.build, l.pages = build, build(l.clans)
}

// take applies a document the owner signed.
func (l *live) take(ctx context.Context, doc []byte) (int, error) {
	mode, clans, err := served(doc, l.started)
	if err != nil {
		return http.StatusBadRequest, err
	}
	// one at a time, and the ledger is not asked for every stranger
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.asked) < askEvery {
		return http.StatusTooManyRequests, errors.New("try again shortly")
	}
	l.asked = time.Now()
	signed, err := l.offer(ctx)
	if err != nil {
		log.Printf("the register cannot be read: %v", err)
		return http.StatusBadGateway, errors.New("the register cannot be read")
	}
	if sum := sha256.Sum256(doc); string(sum[:]) != string(signed) {
		return http.StatusForbidden, errors.New("this is not the setting " +
			"the owner signed")
	}
	if err := write(l.file, string(doc)); err != nil {
		return http.StatusInternalServerError, errors.New("cannot keep it")
	}
	l.mode = mode
	if hosting := hostsCalls(doc); clans != l.clans || hosting != l.hosting {
		l.clans, l.hosting = clans, hosting
		if l.build != nil {
			l.pages = l.build(clans)
		}
		select {
		case l.changed <- struct{}{}:
		default: // already due
		}
	}
	return http.StatusNoContent, nil
}

func (l *live) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case hostInfo, hostSetting, hostAsk:
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "no-store")
	default:
		l.mu.Lock()
		pages, hosting := l.pages, l.hosting
		l.mu.Unlock()
		if !hosting {
			http.Error(w, "relay", http.StatusNotFound)
			return
		}
		pages.ServeHTTP(w, r)
		return
	}
	switch {
	case r.URL.Path == hostInfo && r.Method == http.MethodGet:
		mode, clans := l.now()
		w.Header().Set("Content-Type", "application/json")
		info := map[string]any{"owner": l.owner, "mode": mode,
			"clans":  strings.Split(clans, ","),
			"asking": l.waiting(), "hosting": l.hosts()}
		if info["hosting"] == true {
			info["calls"] = l.name + startPath
		}
		json.NewEncoder(w).Encode(info)
	case r.URL.Path == hostAsk && r.Method == http.MethodPost:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 100))
		if err != nil {
			http.Error(w, "too long", http.StatusRequestEntityTooLarge)
			return
		}
		code, err := l.ask(r.Context(), strings.TrimSpace(string(body)))
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		w.WriteHeader(code)
	case r.URL.Path == hostSetting && r.Method == http.MethodPost:
		// a plain text body, so a page elsewhere needs no preflight
		doc, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
		if err != nil {
			http.Error(w, "too long", http.StatusRequestEntityTooLarge)
			return
		}
		code, err := l.take(r.Context(), doc)
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		w.WriteHeader(code)
	default:
		http.Error(w, "not allowed", http.StatusMethodNotAllowed)
	}
}

// withClans is a program's part with the clans served changed.
func (s relayServer) withClans(p part) part {
	switch p.name {
	case "calls":
		p.args = slices.Clone(p.args)
		if i := slices.Index(p.args, "-clan"); i >= 0 {
			p.args[i+1] = s.clanInfo()
		}
	case "relay gate":
		p.env = slices.Clone(p.env)
		for i, v := range p.env {
			if strings.HasPrefix(v, "CLANS=") {
				p.env[i] = "CLANS=" + s.clans
			}
		}
	}
	return p
}

// follow runs the programs and starts anew those that name the clans when
// the owner changes them.
func (s relayServer) follow(ctx context.Context, parts []part,
	keep func(context.Context, part),
) {
	var stop context.CancelFunc
	var wg sync.WaitGroup
	start := func() {
		var run context.Context
		run, stop = context.WithCancel(ctx)
		for _, p := range parts {
			if p.name == "relay gate" || p.name == "calls" && s.live.hosts() {
				p := s.withClans(p)
				wg.Add(1)
				go func() {
					defer wg.Done()
					keep(run, p)
				}()
			}
		}
	}
	for _, p := range parts {
		if p.name != "calls" && p.name != "relay gate" {
			go keep(ctx, p)
		}
	}
	start()
	for {
		select {
		case <-ctx.Done():
			stop()
			return
		case <-s.live.changed:
			stop()
			wg.Wait()
			_, s.clans = s.live.now()
			log.Printf("Serving %s now; hosting calls: %v.", s.clans,
				s.live.hosts())
			s.sayStarts()
			start()
		}
	}
}

// hosted says whether the clan recorded, by a vote, that this owner runs
// this app for it.
func (r rpc) hosted(ctx context.Context, clan, owner, app string) (
	bool, error,
) {
	at, err := contractAddress(clan)
	if err != nil {
		return false, err
	}
	v, err := r.simulate(ctx, xdr.InvokeContractArgs{
		ContractAddress: at, FunctionName: "hosted",
	}, nil)
	if err != nil {
		return false, err
	}
	return records(v, owner, app)
}

// records looks for the agreement in the clan's list of them.
func records(v xdr.ScVal, owner, app string) (bool, error) {
	list, ok := v.GetVec()
	if !ok || list == nil {
		return false, errors.New("the clan gave no list")
	}
	who, err := contractAddress(owner)
	if err != nil {
		return false, err
	}
	want, err := xdr.MarshalBase64(who)
	if err != nil {
		return false, err
	}
	for _, one := range *list {
		m, ok := one.GetMap()
		if !ok || m == nil {
			continue
		}
		var host, name bool
		for _, e := range *m {
			switch key, _ := e.Key.GetSym(); key {
			case "host":
				if a, ok := e.Val.GetAddress(); ok {
					got, err := xdr.MarshalBase64(a)
					host = err == nil && got == want
				}
			case "app":
				s, ok := e.Val.GetStr()
				name = ok && string(s) == app
			}
		}
		if host && name {
			return true, nil
		}
	}
	return false, nil
}

// offer reads the fingerprint of the host's offer that the owner put in the
// register under this name.
func (r rpc) offer(ctx context.Context, register, owner, name string) (
	[]byte, error,
) {
	at, err := contractAddress(register)
	if err != nil {
		return nil, err
	}
	who, err := contractAddress(owner)
	if err != nil {
		return nil, err
	}
	kind, key := xdr.ScSymbol("host"), xdr.ScString(name)
	v, err := r.simulate(ctx, xdr.InvokeContractArgs{
		ContractAddress: at, FunctionName: "get",
		Args: []xdr.ScVal{
			{Type: xdr.ScValTypeScvAddress, Address: &who},
			{Type: xdr.ScValTypeScvSymbol, Sym: &kind},
			{Type: xdr.ScValTypeScvString, Str: &key},
		},
	}, nil)
	if err != nil {
		return nil, err
	}
	if m, ok := v.GetMap(); ok && m != nil {
		for _, e := range *m {
			if s, ok := e.Key.GetSym(); ok && s == "offer" {
				if b, ok := e.Val.GetBytes(); ok {
					return b, nil
				}
			}
		}
	}
	return nil, errors.New("the owner has put no offer under this name")
}
