package main

// The door: the game this computer serves to the clan's members, and to
// nobody else.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"slices"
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
	// visit is how long a member stays in before proving it again.
	visit = 8 * time.Hour
	// recheck is how long a membership read from the ledger is believed.
	recheck = 5 * time.Minute
	cookie  = "clan_game"
)

type door struct {
	// clan is whose members come in, and url the game's public address,
	// which a pass must be made for
	clan, url string
	// also lets in the members of these clans
	also []string
	// inner is what members get; nil is the game, and page what others do
	inner  http.Handler
	page   []byte
	ledger ledger
	gate   *gate
	secret []byte
	now    func() time.Time

	mu   sync.Mutex
	used map[string]time.Time // proofs taken, until they end
	seen map[string]time.Time // accounts last read as members
}

func newDoor(clan, url string, l ledger, g *gate) *door {
	return &door{clan: clan, url: url, ledger: l, gate: g,
		secret: random(32),
		now:    time.Now, used: map[string]time.Time{},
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
	ok, err := d.member(r.Context(), p[0])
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

// member says whether the ledger has the account in one of the clans.
func (d *door) member(ctx context.Context, account string) (bool, error) {
	var failed error
	for _, clan := range append([]string{d.clan}, d.also...) {
		ok, err := d.ledger.member(ctx, clan, account)
		if ok {
			return true, nil
		}
		if err != nil {
			failed = err
		}
	}
	return false, failed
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

// ours says whether the clan is one of those let in.
func (d *door) ours(clan string) bool {
	return clan == d.clan || slices.Contains(d.also, clan)
}

// proven lets in the account of a members-only link's proof.
func (d *door) proven(ctx context.Context, text string) (string, error) {
	p, err := readProof(text)
	if err != nil {
		return "", err
	}
	if !d.ours(p.Clan) {
		return "", errors.New("a proof for another clan")
	}
	if err = p.check(ctx, d.ledger, d.url, d.now()); err != nil {
		return "", err
	}
	if !d.take(p.Entry) {
		return "", errors.New("the approval was used already")
	}
	return p.Account, nil
}

func (d *door) enter(w http.ResponseWriter, r *http.Request) {
	token, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	var account string
	switch {
	case err != nil:
	case bytes.Count(token, []byte(".")) == 2:
		account, err = d.passed(r.Context(), string(token))
	default:
		account, err = d.proven(r.Context(), string(token))
	}
	if err != nil {
		log.Printf("door: refused: %v", err)
		http.Error(w, "refused", http.StatusForbidden)
		return
	}
	d.let(w, account)
}

// passed lets in the account of a pass the gate signed.
func (d *door) passed(ctx context.Context, token string) (string, error) {
	var c claims
	var err error
	c, err = d.gate.open(ctx, token)
	// the pass is for one clan: the one of ours it names
	clan := d.clan
	if err == nil {
		for _, one := range append([]string{d.clan}, d.also...) {
			clan = one
			if err = c.check(ctx, d.ledger, d.gate.name, one,
				d.url, d.now()); err == nil {
				break
			}
		}
	}
	p := c.Proof
	if err == nil {
		var member bool
		member, err = d.ledger.member(ctx, clan, p.Account)
		if err == nil && !member {
			err = errors.New("not a member")
		}
	}
	if err == nil && !d.take(p.Entry) {
		err = errors.New("the approval was used already")
	}
	return p.Account, err
}

// let gives the account its visit.
func (d *door) let(w http.ResponseWriter, account string) {
	end := d.now().Add(visit)
	what := account + "." + strconv.FormatInt(end.Unix(), 10)
	d.mu.Lock()
	d.seen[account] = d.now()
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
	mux := http.NewServeMux()
	mux.HandleFunc("POST /enter", d.enter)
	mux.HandleFunc("POST /make", func(
		w http.ResponseWriter, r *http.Request,
	) {
		if d.inner == nil || !d.inside(r) {
			http.Error(w, "members only", http.StatusForbidden)
			return
		}
		d.inner.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /door.js", func(
		w http.ResponseWriter, _ *http.Request,
	) {
		send(w, "text/javascript", doorScript)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case d.inside(r) && d.inner != nil:
			d.inner.ServeHTTP(w, r)
		case d.inside(r):
			files.ServeHTTP(w, r)
		case r.URL.Path == "/":
			page := d.page
			if page == nil {
				page = doorPage
			}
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
