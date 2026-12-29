package main

// The two settings of a relay's owner, changed without a restart. One says
// which clans the relay serves. The other is of hosting, a layer above: what
// runs for whom. Neither touches the other. The owner signs the fingerprint
// of a short document into the public register; the relay takes a document
// only when its fingerprint is the one there, so it needs no password.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stellar/go/xdr"
)

const (
	hostSetting = "/host-setting"
	// what is hosted here, and for whom
	hostingInfo    = "/hosting-info"
	hostingSetting = "/hosting-setting"
	hostingAsk     = "/hosting-ask"
	// added to the relay's name, the register row of its hosting
	hostingRow = "/hosting"
	hostAsk    = "/host-ask"
	// the most clans kept waiting for the owner's answer
	maxAsking = 32
	// the register of hosts and apps on the test network
	registerID = "CD7E2C4ZMVHK6U3ERJTTR73XBL3FHA3SH5QOOA2VBV75FRNXYWBVPM3E"
	// the most clans, as many as the calls program reads
	maxServed = 8
	// how often the ledger is asked about a document that was sent
	askEvery = 3 * time.Second
)

// setting is the part of the owner's documents the relay acts on.
type setting struct {
	V      int      `json:"v"`
	Serves []string `json:"serves"`
	Mode   string   `json:"mode"`
	Clans  []string `json:"clans"`
	// Modules is what is accepted of each module named in Serves.
	Modules map[string]accept `json:"modules,omitempty"`
}

// named checks a list of clans and drops the repeated ones.
func named(clans []string) ([]string, error) {
	var out []string
	for _, c := range clans {
		if !clanAddress.MatchString(c) {
			return nil, errors.New("not a clan's address")
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(out) > maxServed {
		return nil, errors.New("name one to eight clans")
	}
	return out, nil
}

// hostingOf is what a hosting document asks for: whether calls are hosted,
// which modules at which version, and for which clans.
func hostingOf(doc []byte) (
	on bool, clans string, modules map[string]accept, err error,
) {
	var s setting
	if json.Unmarshal(doc, &s) != nil || s.V != 1 {
		return false, "", nil, errors.New("not a setting of this kind")
	}
	out, err := named(s.Clans)
	if err != nil {
		return false, "", nil, err
	}
	on = slices.Contains(s.Serves, "calls")
	modules = map[string]accept{}
	for _, name := range s.Serves {
		switch {
		case name == "calls":
		case !moduleNamed(name) || s.Modules[name].Version == "" ||
			!cmsContract.MatchString(s.Modules[name].Catalogue):
			return false, "", nil, errors.New("this computer cannot " +
				"host that")
		default:
			modules[name] = s.Modules[name]
		}
	}
	if len(modules) > maxModules {
		return false, "", nil, errors.New("too many applications")
	}
	if (on || len(modules) > 0) && len(out) == 0 {
		return false, "", nil, errors.New("name one to eight clans")
	}
	return on, strings.Join(out, ","), modules, nil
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
	out, err := named(s.Clans)
	if err != nil {
		return "", "", err
	}
	if len(out) == 0 {
		return "", "", errors.New("name one to eight clans")
	}
	// the owner's own clan stays first
	if i := slices.Index(out, first); i > 0 {
		out = append([]string{first}, slices.Delete(out, i, i+1)...)
	}
	return s.Mode, strings.Join(out, ","), nil
}

// live is what the relay serves and hosts now, and the way its owner changes
// each.
type live struct {
	owner, name, started, file string
	// offer reads the fingerprint the owner last signed under a name
	offer func(ctx context.Context, row string) ([]byte, error)
	// changed hears that the relay serves other clans now, rehosted that
	// what is hosted is another
	changed, rehosted chan struct{}
	// voted says whether the clan voted for what this row offers
	voted func(ctx context.Context, clan, row string) (bool, error)

	mu          sync.Mutex
	mode, clans string
	hosting     bool
	hosted      string
	pages       http.Handler
	build       func(clans string) http.Handler
	asked       time.Time
	// what is accepted of each module, their doors, how a module's document
	// is read from a catalogue and how its program is downloaded and found
	modules     map[string]accept
	doors       map[string]http.Handler
	buildModule func(name, clans string) http.Handler
	entry       func(ctx context.Context, catalogue, name string) (
		[]byte, error,
	)
	fetch func(ctx context.Context, name, version, image string) error
	has   func(name, version string) bool
	// the clans that voted and wait, to be relayed or to be hosted; heard
	// is when the ledger was last read for one
	asking, wanting []string
	heard           time.Time
}

// hostingFile keeps what the owner set for hosting.
func (l *live) hostingFile() string {
	return filepath.Join(filepath.Dir(l.file), "hosting.json")
}

// newLive starts from the documents kept by an earlier run, if any. name is
// the relay's address.
func newLive(owner, name, started, file string,
	offer func(context.Context, string) ([]byte, error),
) *live {
	l := &live{owner: owner, name: name, started: started, file: file,
		offer: offer, changed: make(chan struct{}, 1),
		rehosted: make(chan struct{}, 1),
		mode:     "chosen", clans: started,
		has: func(string, string) bool { return false }}
	if !strings.Contains(started, ",") {
		l.mode = "own"
	}
	doc, err := os.ReadFile(file)
	if err == nil {
		if mode, clans, err := served(doc, started); err == nil {
			l.mode, l.clans = mode, clans
		}
	}
	kept, herr := os.ReadFile(l.hostingFile())
	switch {
	case herr == nil:
		if on, clans, modules, err := hostingOf(kept); err == nil {
			l.hosting, l.hosted, l.modules = on, clans, modules
		}
	case err == nil:
		l.carry(doc)
	}
	for file, into := range map[string]*[]string{
		l.file: &l.asking, l.hostingFile(): &l.wanting,
	} {
		if b, err := os.ReadFile(askingFile(file)); err == nil {
			json.Unmarshal(b, into)
		}
	}
	return l
}

// carry takes over the hosting an earlier kit kept inside the relay's own
// setting, once.
func (l *live) carry(doc []byte) {
	var s setting
	if json.Unmarshal(doc, &s) != nil || !slices.Contains(s.Serves, "calls") {
		return
	}
	l.hosting, l.hosted = true, l.clans
	b, _ := json.Marshal(setting{V: 1, Serves: []string{"calls"},
		Clans: strings.Split(l.clans, ",")})
	if err := write(l.hostingFile(), string(b)); err != nil {
		log.Printf("cannot keep the hosting setting: %v", err)
	}
}

// askingFile keeps the clans waiting beside a setting; losing it only means
// they ask again.
func askingFile(setting string) string { return setting + ".asking" }

// left are those who asked and are not yet taken.
func left(asking []string, taken string) []string {
	out := []string{}
	for _, c := range asking {
		if !strings.Contains(taken, c) {
			out = append(out, c)
		}
	}
	return out
}

// waiting are the clans that asked to be relayed and are not.
func (l *live) waiting() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return left(l.asking, l.clans)
}

// wanted are the clans that asked to be hosted and are not.
func (l *live) wanted() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return left(l.wanting, l.hosted)
}

// ask notes a clan that voted for this relay, as the ledger shows it.
func (l *live) ask(ctx context.Context, clan string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.note(ctx, clan, l.host(), &l.asking, l.clans, l.file)
}

// askHosting notes a clan that voted to be hosted here.
func (l *live) askHosting(ctx context.Context, clan string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.note(ctx, clan, l.host()+hostingRow, &l.wanting, l.hosted,
		l.hostingFile())
}

// note adds a clan to a waiting list. The caller holds the lock.
func (l *live) note(ctx context.Context, clan, row string,
	list *[]string, taken, file string,
) (int, error) {
	if !clanAddress.MatchString(clan) {
		return http.StatusBadRequest, errors.New("not a clan's address")
	}
	if strings.Contains(taken, clan) || slices.Contains(*list, clan) {
		return http.StatusNoContent, nil
	}
	if time.Since(l.heard) < askEvery {
		return http.StatusTooManyRequests, errors.New("try again shortly")
	}
	l.heard = time.Now()
	ok, err := l.voted(ctx, clan, row)
	if err != nil {
		log.Printf("the clan cannot be read: %v", err)
		return http.StatusBadGateway, errors.New("the clan cannot be read")
	}
	if !ok {
		return http.StatusForbidden, errors.New("that clan has not voted " +
			"for this")
	}
	// the oldest gives way, so that strangers cannot shut the list
	*list = append(*list, clan)
	if len(*list) > maxAsking {
		*list = (*list)[1:]
	}
	b, _ := json.Marshal(*list)
	if err := write(askingFile(file), string(b)); err != nil {
		log.Printf("cannot keep the clans waiting: %v", err)
	}
	log.Printf("The clan %s asks (%s).", clan, row)
	return http.StatusNoContent, nil
}

func (l *live) now() (mode, clans string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mode, l.clans
}

// hosts says whether calls are hosted here, and for which clans.
func (l *live) hosts() (bool, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hosting, l.hosted
}

// serve gives the start pages for the clans hosted for, made by build.
func (l *live) serve(build func(clans string) http.Handler) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.build = build
	l.pages = nil
	if l.hosted != "" {
		l.pages = build(l.hosted)
	}
}

// serveModule gives the doors of the modules, made by build.
func (l *live) serveModule(build func(name, clans string) http.Handler) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buildModule = build
	l.open()
}

// open makes the doors of what is accepted. The caller holds the lock.
func (l *live) open() {
	l.doors = map[string]http.Handler{}
	if l.buildModule == nil || l.hosted == "" {
		return
	}
	for name := range l.modules {
		l.doors[name] = l.buildModule(name, l.hosted)
	}
}

// signed checks a document against what the owner put in the register under
// this row. The caller holds the lock.
func (l *live) signed(ctx context.Context, doc []byte, row string) (
	int, error,
) {
	// one at a time, and the ledger is not asked for every stranger
	if time.Since(l.asked) < askEvery {
		return http.StatusTooManyRequests, errors.New("try again shortly")
	}
	l.asked = time.Now()
	signed, err := l.offer(ctx, row)
	if err != nil {
		log.Printf("the register cannot be read: %v", err)
		return http.StatusBadGateway, errors.New("the register cannot be read")
	}
	if sum := sha256.Sum256(doc); string(sum[:]) != string(signed) {
		return http.StatusForbidden, errors.New("this is not the setting " +
			"the owner signed")
	}
	return http.StatusNoContent, nil
}

// keep puts a signed document by. The caller holds the lock.
func keep(doc []byte, file string) (int, error) {
	if err := write(file, string(doc)); err != nil {
		return http.StatusInternalServerError, errors.New("cannot keep it")
	}
	return http.StatusNoContent, nil
}

// tell says once that something changed.
func tell(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default: // already due
	}
}

// take applies a document about the clans the relay serves.
func (l *live) take(ctx context.Context, doc []byte) (int, error) {
	mode, clans, err := served(doc, l.started)
	if err != nil {
		return http.StatusBadRequest, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	code, err := l.signed(ctx, doc, l.host())
	if err == nil {
		code, err = keep(doc, l.file)
	}
	if err != nil {
		return code, err
	}
	l.mode = mode
	if clans != l.clans {
		l.clans = clans
		tell(l.changed)
	}
	return code, nil
}

// takeHosting applies a document about what is hosted.
func (l *live) takeHosting(ctx context.Context, doc []byte) (int, error) {
	on, clans, modules, err := hostingOf(doc)
	if err != nil {
		return http.StatusBadRequest, err
	}
	row := l.host() + hostingRow
	l.mu.Lock()
	code, err := l.signed(ctx, doc, row)
	l.mu.Unlock()
	if err != nil {
		return code, err
	}
	// a download takes long: the relay is not held up meanwhile
	if err := l.obtain(ctx, modules); err != nil {
		return http.StatusConflict, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if code, err = keep(doc, l.hostingFile()); err != nil {
		return code, err
	}
	if on != l.hosting || clans != l.hosted ||
		!maps.Equal(modules, l.modules) {
		l.hosting, l.hosted, l.modules = on, clans, modules
		l.pages = nil
		if l.build != nil && clans != "" {
			l.pages = l.build(clans)
		}
		l.open()
		tell(l.rehosted)
	}
	return code, nil
}

// host is the relay's name without the scheme and the port.
func (l *live) host() string {
	u, err := url.Parse(l.name)
	if err != nil {
		return l.name
	}
	return u.Hostname()
}

func (l *live) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case hostInfo, hostSetting, hostAsk,
		hostingInfo, hostingSetting, hostingAsk:
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "no-store")
	default:
		l.mu.Lock()
		pages, hosting := l.pages, l.hosting
		name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if door, ok := l.doors[name]; ok {
			pages, hosting = door, l.running(name)
		}
		l.mu.Unlock()
		if !hosting || pages == nil {
			http.Error(w, "relay", http.StatusNotFound)
			return
		}
		pages.ServeHTTP(w, r)
		return
	}
	get, post := r.Method == http.MethodGet, r.Method == http.MethodPost
	switch {
	case r.URL.Path == hostInfo && get:
		mode, clans := l.now()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"owner": l.owner, "mode": mode,
			"clans": strings.Split(clans, ","), "asking": l.waiting()})
	case r.URL.Path == hostingInfo && get:
		on, clans := l.hosts()
		info := map[string]any{"owner": l.owner, "hosting": on,
			"asking": l.wanted(),
			"clans": strings.FieldsFunc(clans,
				func(c rune) bool { return c == ',' })}
		if on {
			info["calls"] = l.name + startPath
		}
		// what this computer is able to run, and where it runs now
		if l.fetch != nil {
			info["runs"] = []string{"server"}
			info["processor"] = runtime.GOARCH
		}
		info["modules"] = l.accepted()
		if at := l.opened(); len(at) > 0 {
			info["open"] = at
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(info)
	case (r.URL.Path == hostAsk || r.URL.Path == hostingAsk) && post:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 100))
		if err != nil {
			http.Error(w, "too long", http.StatusRequestEntityTooLarge)
			return
		}
		ask := l.ask
		if r.URL.Path == hostingAsk {
			ask = l.askHosting
		}
		code, err := ask(r.Context(), strings.TrimSpace(string(body)))
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		w.WriteHeader(code)
	case (r.URL.Path == hostSetting || r.URL.Path == hostingSetting) && post:
		// a plain text body, so a page elsewhere needs no preflight
		doc, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
		if err != nil {
			http.Error(w, "too long", http.StatusRequestEntityTooLarge)
			return
		}
		take := l.take
		if r.URL.Path == hostingSetting {
			take = l.takeHosting
		}
		code, err := take(r.Context(), doc)
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		w.WriteHeader(code)
	default:
		http.Error(w, "not allowed", http.StatusMethodNotAllowed)
	}
}

// withClans is a program's part with the clans it is for: the relay's gate
// takes those the relay serves, calls those hosted for.
func (s relayServer) withClans(p part) part {
	switch p.name {
	case "calls":
		p.args = slices.Clone(p.args)
		if i := slices.Index(p.args, "-clan"); i >= 0 {
			p.args[i+1] = s.clanInfo(s.hosted)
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

// running is a program that can be stopped and started anew.
type running struct {
	stop context.CancelFunc
	done chan struct{}
}

// follow runs the programs, and starts anew the one whose setting the owner
// changed; calls runs only while it is hosted.
func (s relayServer) follow(ctx context.Context, parts []part,
	keep func(context.Context, part),
) {
	now := map[string]running{}
	stop := func(name string) {
		if r, ok := now[name]; ok {
			r.stop()
			<-r.done
			delete(now, name)
		}
	}
	start := func(p part) {
		run, cancel := context.WithCancel(ctx)
		r := running{cancel, make(chan struct{})}
		now[p.name] = r
		p = s.withClans(p)
		go func() {
			defer close(r.done)
			keep(run, p)
		}()
	}
	named := map[string]part{}
	for _, p := range parts {
		named[p.name] = p
	}
	var on bool
	for _, p := range parts {
		if p.name != "calls" {
			start(p)
		}
	}
	calls := func() {
		stop("calls")
		on, s.hosted = s.live.hosts()
		if p, ok := named["calls"]; ok && on {
			start(p)
		}
	}
	var ran []string
	module := func() {
		for _, name := range ran {
			stop(name)
		}
		ran = nil
		for name, version := range s.live.runs() {
			p, err := s.modules().part(name, version)
			if err != nil {
				log.Printf("%s was not started: %v", name, err)
				continue
			}
			ran = append(ran, name)
			start(p)
		}
	}
	calls()
	module()
	for {
		select {
		case <-ctx.Done():
			for name := range now {
				stop(name)
			}
			return
		case <-s.live.changed:
			stop("relay gate")
			_, s.clans = s.live.now()
			log.Printf("Relaying for %s now.", s.clans)
			if p, ok := named["relay gate"]; ok {
				start(p)
			}
		case <-s.live.rehosted:
			calls()
			module()
			s.sayStarts()
			s.sayModules()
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
