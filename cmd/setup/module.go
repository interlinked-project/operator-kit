package main

// Modules: applications of any publisher that a computer can host beside
// calls. A catalogue (a content contract) says what a module is and pins its
// image. The owner signs which catalogue and which version is accepted, and
// only then is the program downloaded. It runs as a user of its own, which
// cannot read this computer's keys.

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
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stellar/go/xdr"
)

const (
	// modules listen on this computer only, from this port up
	modulePort = 9010
	// each module runs as a user of its own, from this number up
	moduleUser = 20000
	maxModules = 8
)

var (
	moduleName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	// names that are addresses of this computer already
	reserved = []string{"calls", "relay", "start", "turn", "host-info",
		"host-setting", "host-ask", "hosting-info", "hosting-setting",
		"hosting-ask", "matchstick-data"}
)

// accept is what the owner signed about one module.
type accept struct {
	Catalogue string `json:"catalogue"`
	// Version is the image's fingerprint, "sha256:...".
	Version string `json:"version"`
}

func moduleNamed(name string) bool {
	return moduleName.MatchString(name) && !slices.Contains(reserved, name)
}

// moduleEntry is a module's document in a catalogue.
type moduleEntry struct {
	V     int    `json:"v"`
	Key   string `json:"key"`
	Runs  string `json:"runs"`
	Image string `json:"image"`
}

// runnable gives the image to download for what was signed, or says why the
// catalogue's document may not be run.
func runnable(doc []byte, name, version string) (string, error) {
	var e moduleEntry
	if json.Unmarshal(doc, &e) != nil || e.V != 1 || e.Key != name {
		return "", errors.New("the catalogue has no such module")
	}
	_, digest, _ := strings.Cut(e.Image, "@")
	switch {
	case e.Runs != "server":
		return "", errors.New("this computer runs only server modules")
	case !imageRef.MatchString(e.Image):
		return "", errors.New("the catalogue names no image by its " +
			"fingerprint")
	case digest != version:
		return "", errors.New("the catalogue offers another version than " +
			"the one signed")
	}
	return e.Image, nil
}

// module reads a module's document from a catalogue.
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

// modules is where the programs and their data are kept, and which number
// each module was given.
type modules struct{ dir string }

// program is the downloaded program of one version.
func (m modules) program(name, version string) string {
	_, hex, _ := strings.Cut(version, ":")
	return filepath.Join(m.dir, "programs", name+"-"+hex[:min(len(hex), 16)])
}

func (m modules) has(name, version string) bool {
	_, err := os.Stat(m.program(name, version))
	return err == nil
}

// number is the module's own, the same for as long as this computer lives.
func (m modules) number(name string) (int, error) {
	file := filepath.Join(m.dir, "numbers.json")
	numbers := map[string]int{}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &numbers); err != nil {
			return 0, err
		}
	}
	if n, ok := numbers[name]; ok {
		return n, nil
	}
	n := len(numbers)
	numbers[name] = n
	b, _ := json.Marshal(numbers)
	return n, write(file, string(b))
}

// part is the program to run: as its own user, reachable only from this
// computer, with its own folder for its data.
func (m modules) part(name, version string) (part, error) {
	n, err := m.number(name)
	if err != nil {
		return part{}, err
	}
	data := filepath.Join(m.dir, "data", name)
	if err := os.MkdirAll(data, 0o700); err != nil {
		return part{}, err
	}
	// the rest of this computer's folder is for its own programs only
	top := filepath.Dir(m.dir)
	beside, err := os.ReadDir(top)
	if err != nil {
		return part{}, err
	}
	for _, e := range beside {
		info, err := e.Info()
		if err != nil || e.Name() == filepath.Base(m.dir) {
			continue
		}
		at := filepath.Join(top, e.Name())
		if err := os.Chmod(at, info.Mode().Perm()&0o700); err != nil {
			return part{}, err
		}
	}
	// the folders above must be passable for the module's user
	for _, dir := range []string{m.dir, filepath.Dir(data),
		filepath.Join(m.dir, "programs")} {
		if err := os.Chmod(dir, 0o755); err != nil {
			return part{}, err
		}
	}
	return part{name: name, user: moduleUser + n, dir: data,
		args: []string{m.program(name, version), "serve", "-addr",
			"127.0.0.1:" + strconv.Itoa(modulePort+n),
			"-data", filepath.ToSlash(data)}}, nil
}

// moduleDoors lets the members of each clan hosted for into a module, at
// /name/C.../.
func (s relayServer) moduleDoors(name, at, clans string, l ledger, g *gate,
) http.Handler {
	to := httputil.NewSingleHostReverseProxy(
		&url.URL{Scheme: "http", Host: at})
	path := "/" + name + "/"
	doors := map[string]http.Handler{}
	for _, c := range strings.Split(clans, ",") {
		d := newDoor(c, s.url()+path+c+"/", l, g)
		d.inner = to
		d.page = bytes.ReplaceAll(doorPage,
			[]byte("Starting a call here"), []byte("This application"))
		d.page = bytes.ReplaceAll(d.page,
			[]byte("link to calls"), []byte("link to the application"))
		doors[c] = http.StripPrefix(path+c, d.handler())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, slash := strings.Cut(strings.TrimPrefix(r.URL.Path, path), "/")
		switch d, ok := doors[c]; {
		case !ok:
			http.NotFound(w, r)
		case !slash:
			http.Redirect(w, r, path+c+"/", http.StatusFound)
		default:
			d.ServeHTTP(w, r)
		}
	})
}

// sayModules tells where the modules are, while they are hosted here.
func (s relayServer) sayModules() {
	for name, at := range s.live.opened() {
		for _, a := range at {
			log.Printf("%s is at %s — make a gated link for that clan to it.",
				name, a)
		}
	}
}

// runs are the modules to run now, and the version of each.
func (l *live) runs() map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]string{}
	for name, a := range l.modules {
		if l.running(name) {
			out[name] = a.Version
		}
	}
	return out
}

// running is whether a module runs, for a caller that holds the lock.
func (l *live) running(name string) bool {
	a, ok := l.modules[name]
	return ok && l.hosted != "" && l.has(name, a.Version)
}

// accepted is what the owner signed, whether or not it runs.
func (l *live) accepted() map[string]accept {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]accept{}
	maps.Copy(out, l.modules)
	return out
}

// opened are the addresses each module has now.
func (l *live) opened() map[string][]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string][]string{}
	for name := range l.modules {
		if !l.running(name) {
			continue
		}
		for _, c := range strings.Split(l.hosted, ",") {
			out[name] = append(out[name], l.name+"/"+name+"/"+c+"/")
		}
	}
	return out
}

// obtain downloads what the owner signed and this computer does not have. A
// version it has is not asked about again: a module taken out of a catalogue
// keeps running where it was accepted.
func (l *live) obtain(ctx context.Context, asked map[string]accept) error {
	for name, a := range asked {
		if l.has(name, a.Version) {
			continue
		}
		if l.entry == nil || l.fetch == nil {
			return errors.New("this computer cannot host applications")
		}
		doc, err := l.entry(ctx, a.Catalogue, name)
		if err != nil {
			log.Printf("the catalogue cannot be read: %v", err)
			return errors.New("the catalogue cannot be read")
		}
		image, err := runnable(doc, name, a.Version)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		log.Printf("Downloading %s from %s.", name, image)
		wait, done := context.WithTimeout(ctx, 5*time.Minute)
		err = l.fetch(wait, name, a.Version, image)
		done()
		if err != nil {
			log.Printf("%s was not downloaded: %v", name, err)
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}
