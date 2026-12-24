package main

// The door: the game this computer serves to the clan's members, and to
// nobody else.

import (
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed game
var gameFiles embed.FS

//go:embed door.html
var doorPage []byte

//go:embed door.js
var doorScript []byte

const (
	// signAt is where a member proves who they are.
	signAt = "https://account.inl.one/_/clan/sign#"
	// visit is how long a member stays in before proving it again.
	visit = 8 * time.Hour
	// recheck is how long a membership read from the ledger is believed.
	recheck = 5 * time.Minute
	cookie  = "clan_game"
)

type door struct {
	// clan is whose members come in, and url the game's public address,
	// which a proof must be made for
	clan, url string
	ledger    ledger
	secret    []byte
	now       func() time.Time

	mu   sync.Mutex
	used map[string]time.Time // proofs taken, until they end
	seen map[string]time.Time // accounts last read as members
}

func newDoor(clan, url string, l ledger) *door {
	return &door{clan: clan, url: url, ledger: l, secret: random(32),
		now: time.Now, used: map[string]time.Time{},
		seen: map[string]time.Time{}}
}

// seal signs "account.end" so that a visit cannot be made up.
func (d *door) seal(what string) string {
	m := hmac.New(sha256.New, d.secret)
	m.Write([]byte(what))
	return hex.EncodeToString(m.Sum(nil))
}

// inside says whether the request is a member's: a visit that has not ended,
// of an account the ledger still has in the clan.
func (d *door) inside(r *http.Request) bool {
	c, err := r.Cookie(cookie)
	if err != nil {
		return false
	}
	p := strings.Split(c.Value, ".")
	if len(p) != 3 || !hmac.Equal([]byte(d.seal(p[0]+"."+p[1])),
		[]byte(p[2])) {
		return false
	}
	end, err := strconv.ParseInt(p[1], 10, 64)
	if err != nil || d.now().Unix() >= end {
		return false
	}
	d.mu.Lock()
	at := d.seen[p[0]]
	d.mu.Unlock()
	if d.now().Sub(at) < recheck {
		return true
	}
	ok, err := d.ledger.member(r.Context(), d.clan, p[0])
	if err != nil {
		log.Printf("game: cannot check a member: %v", err)
		return false
	}
	if ok {
		d.mu.Lock()
		d.seen[p[0]] = d.now()
		d.mu.Unlock()
	}
	return ok
}

// take notes a proof as used, and says whether it was new.
func (d *door) take(entry string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, end := range d.used {
		if d.now().After(end) {
			delete(d.used, k)
		}
	}
	if _, ok := d.used[entry]; ok {
		return false
	}
	d.used[entry] = d.now().Add(proofLife + time.Minute)
	return true
}

func (d *door) enter(w http.ResponseWriter, r *http.Request) {
	var p proof
	err := json.NewDecoder(
		http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&p)
	if err == nil {
		err = p.check(r.Context(), d.ledger, d.clan, d.url, d.now())
	}
	if err != nil || !d.take(p.Entry) {
		log.Printf("game: refused: %v", err)
		http.Error(w, "refused", http.StatusForbidden)
		return
	}
	end := d.now().Add(visit)
	what := p.Account + "." + strconv.FormatInt(end.Unix(), 10)
	d.mu.Lock()
	d.seen[p.Account] = d.now()
	d.mu.Unlock()
	path := "/"
	if _, after, ok := strings.Cut(d.url, "://"); ok {
		if i := strings.Index(after, "/"); i >= 0 {
			path = after[i:]
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookie,
		Value: what + "." + d.seal(what), Path: path, Expires: end,
		HttpOnly: true, Secure: strings.HasPrefix(d.url, "https://"),
		SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

// handler serves the door at its root; the proxy takes the address's own
// path off first.
func (d *door) handler() http.Handler {
	game, err := fs.Sub(gameFiles, "game")
	if err != nil {
		panic(err) // the folder is built in
	}
	files := http.FileServerFS(game)
	send := func(w http.ResponseWriter, kind string, body []byte) {
		w.Header().Set("Content-Type", kind+"; charset=utf-8")
		w.Write(body)
	}
	to, _ := json.Marshal(map[string]string{
		"clan": d.clan, "to": d.url, "name": "the clan's game"})
	page := []byte(strings.Replace(string(doorPage), "{{sign}}",
		signAt+base64.RawURLEncoding.EncodeToString(to), 1))
	mux := http.NewServeMux()
	mux.HandleFunc("POST /enter", d.enter)
	mux.HandleFunc("GET /door.js", func(
		w http.ResponseWriter, _ *http.Request,
	) {
		send(w, "text/javascript", doorScript)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case d.inside(r):
			files.ServeHTTP(w, r)
		case r.URL.Path == "/":
			send(w, "text/html", page)
		default:
			http.Error(w, "members only", http.StatusForbidden)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}
