package main

// Modules: applications a computer can host beside calls. A catalogue (a
// content contract) says what a module is and pins its image; the owner signs
// which version is accepted. This computer only runs what was copied into it
// from that very image, so the three must agree. Nothing is fetched to run.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/stellar/go/xdr"
)

const (
	// the one module this kit carries, and the variable that pins it
	moduleName  = "matchstick"
	moduleImage = "MATCHSTICK_IMAGE"
	moduleAt    = "127.0.0.1:9004"
	modulePath  = "/" + moduleName + "/"
	// only these publishers' programs are ever run
	publisher = "ghcr.io/interlinked-project/"
)

// built is the image the module in this computer was copied from, as
// "sha256:...", or "" when the computer has no such program.
var built = func() string {
	if _, err := exec.LookPath(moduleName); err != nil {
		return ""
	}
	_, digest, _ := strings.Cut(imageName(moduleImage), "@")
	return digest
}

// catalogueID is the contract modules are listed in, or "" for none yet.
func catalogueID() string {
	return or("KIT_CATALOGUE", imageName("CATALOGUE"))
}

// moduleEntry is a module's document in a catalogue.
type moduleEntry struct {
	V     int    `json:"v"`
	Key   string `json:"key"`
	Runs  string `json:"runs"`
	Image string `json:"image"`
}

// runnable says why a catalogue's document may not be run, if it may not.
func runnable(doc []byte, name, accepted, have string) error {
	var e moduleEntry
	if json.Unmarshal(doc, &e) != nil || e.V != 1 || e.Key != name {
		return errors.New("the catalogue has no such module")
	}
	repo, digest, _ := strings.Cut(e.Image, "@")
	switch {
	case e.Runs != "server":
		return errors.New("this computer runs only server modules")
	case repo != publisher+name:
		return errors.New("this computer does not run that publisher's " +
			"programs")
	case digest != accepted:
		return errors.New("the catalogue offers another version than the " +
			"one signed")
	case digest != have:
		return errors.New("this computer carries another version: update it")
	}
	return nil
}

// module reads a module's document from the catalogue.
func (r rpc) module(ctx context.Context, catalogue, name string) (
	[]byte, error,
) {
	at, err := contractAddress(catalogue)
	if err != nil {
		return nil, err
	}
	key := xdr.ScString("module/" + name)
	v, err := r.simulate(ctx, xdr.InvokeContractArgs{
		ContractAddress: at, FunctionName: "get_config",
		Args: []xdr.ScVal{{Type: xdr.ScValTypeScvString, Str: &key}},
	}, nil)
	if err != nil {
		return nil, err
	}
	return textEntry(v)
}

// textEntry is the value of a text config entry: ["Text", {value, ...}].
func textEntry(v xdr.ScVal) ([]byte, error) {
	list, ok := v.GetVec()
	if ok && list != nil && len(*list) == 2 {
		kind, _ := (*list)[0].GetSym()
		if m, ok := (*list)[1].GetMap(); ok && m != nil && kind == "Text" {
			for _, e := range *m {
				if k, _ := e.Key.GetSym(); k == "value" {
					if s, ok := e.Val.GetStr(); ok {
						return []byte(s), nil
					}
				}
			}
		}
	}
	return nil, errors.New("the catalogue's document is not text")
}

// moduleProgram is the module, reachable only from this computer.
func (s relayServer) moduleProgram() part {
	return part{moduleName, []string{moduleName, "serve", "-addr", moduleAt,
		"-data", filepath.ToSlash(s.at(moduleName))}, nil}
}

// moduleDoors lets the members of each clan hosted for into the module, at
// /matchstick/C.../.
func (s relayServer) moduleDoors(clans string, l ledger, g *gate,
) http.Handler {
	to := httputil.NewSingleHostReverseProxy(
		&url.URL{Scheme: "http", Host: moduleAt})
	doors := map[string]http.Handler{}
	for _, c := range strings.Split(clans, ",") {
		d := newDoor(c, s.url()+modulePath+c+"/", l, g)
		d.inner = to
		d.page = bytes.ReplaceAll(doorPage,
			[]byte("Starting a call here"), []byte("This game"))
		d.page = bytes.ReplaceAll(d.page,
			[]byte("link to calls"), []byte("link to the game"))
		doors[c] = http.StripPrefix(modulePath+c, d.handler())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, slash := strings.Cut(
			strings.TrimPrefix(r.URL.Path, modulePath), "/")
		switch d, ok := doors[c]; {
		case !ok:
			http.NotFound(w, r)
		case !slash:
			http.Redirect(w, r, modulePath+c+"/", http.StatusFound)
		default:
			d.ServeHTTP(w, r)
		}
	})
}

// sayModule tells where the module is, while it is hosted here.
func (s relayServer) sayModule() {
	for _, at := range s.live.opened() {
		log.Printf("%s is at %s — make a gated link for that clan to it.",
			moduleName, at)
	}
}

// runs is the version of the module to run now, or "".
func (l *live) runs() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.running()
}

// running is runs for a caller that holds the lock.
func (l *live) running() string {
	accepted := l.modules[moduleName]
	if accepted == "" || accepted != built() || l.hosted == "" {
		return ""
	}
	return accepted
}

// accepted are the versions the owner signed, whether or not they run.
func (l *live) accepted() map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]string{}
	maps.Copy(out, l.modules)
	return out
}

// opened are the addresses the module has now.
func (l *live) opened() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []string{}
	if l.running() == "" {
		return out
	}
	for _, c := range strings.Split(l.hosted, ",") {
		out = append(out, l.name+modulePath+c+"/")
	}
	return out
}

// mayAccept checks what an owner's document asks for against the catalogue.
// A version accepted before is not asked about again: a module taken out of a
// catalogue keeps running where it was accepted.
func (l *live) mayAccept(ctx context.Context, asked map[string]string,
) error {
	for name, digest := range asked {
		if l.modules[name] == digest {
			continue
		}
		if l.entry == nil {
			return errors.New("this computer reads no catalogue")
		}
		doc, err := l.entry(ctx, name)
		if err != nil {
			log.Printf("the catalogue cannot be read: %v", err)
			return errors.New("the catalogue cannot be read")
		}
		if err := runnable(doc, name, digest, built()); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}
