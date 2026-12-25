package main

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

//go:embed settings.html
var settingsPage string

// names are the only ones the page answers to, so no other website can
// reach it through a name of its own that leads here.
var names = []string{"127.0.0.1:8750", "localhost:8750"}

// shown is what the page is told. No secret is in it.
type shown struct {
	Settings
	Computer string            `json:"computer"`
	Public   string            `json:"public"`
	Add      string            `json:"add"`
	Play     string            `json:"play"`
	Parts    map[string]string `json:"parts"`
	// Line is what computers paste to use the relay run here
	Line   string `json:"line"`
	HasKey bool   `json:"has_key"`
}

func (c *computer) view() shown {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := shown{Settings: c.set, Computer: c.payer.Address(),
		Public: c.public(c.set), Parts: map[string]string{}}
	for k, s := range c.state {
		v.Parts[k] = s
	}
	// the key is never sent back to the page
	v.Line, v.HasKey, v.DNSKey = c.line, c.set.DNSKey != "", ""
	if v.Clan == "" {
		if !v.RunRelay {
			v.Past = "https://clan.inl.one"
		}
		v.Reach = "relay"
		v.Public = ""
		return v
	}
	if v.Game && v.Public != "" {
		v.Play = v.Public + "/game/"
	}
	v.Add = "https://clan.inl.one/#add-computer?" + url.Values{
		"clan": {v.Clan}, "computer": {v.Computer}, "url": {v.Public},
	}.Encode()
	return v
}

func (c *computer) handler(ctx context.Context) http.Handler {
	token := hex.EncodeToString(random(16))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; "+
			"script-src 'unsafe-inline'; style-src 'unsafe-inline'; "+
			"connect-src 'self'; frame-ancestors 'none'")
		w.Write([]byte(strings.Replace(settingsPage, "{{token}}", token, 1)))
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(c.view())
	})
	mux.HandleFunc("POST /settings", func(
		w http.ResponseWriter, r *http.Request,
	) {
		if r.Header.Get("X-Token") != token {
			http.Error(w, "reload the page", http.StatusForbidden)
			return
		}
		var s Settings
		if err := decode(w, r, &s); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.Clan, s.Domain = strings.TrimSpace(s.Clan),
			strings.TrimSpace(s.Domain)
		s.Past = strings.TrimRight(strings.TrimSpace(s.Past), "/")
		s.CMS = strings.TrimSpace(s.CMS)
		s.Relay = strings.TrimSpace(s.Relay)
		s.RelayName = strings.TrimSpace(s.RelayName)
		s.DNSKey = strings.TrimSpace(s.DNSKey)
		s.RelayClans = strings.TrimSpace(s.RelayClans)
		if s.DNSKey == "" && s.RelayPort != 0 && s.RelayPort != 443 {
			c.mu.Lock()
			s.DNSKey = c.set.DNSKey // left empty: the one already given
			c.mu.Unlock()
		}
		if err := s.check(); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		if err := c.save(s); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		if err := c.restart(ctx); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if !slices.Contains(names, r.Host) ||
			(origin != "" && origin != "http://"+r.Host) {
			http.Error(w, "open http://127.0.0.1:8750 on this computer",
				http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// latest is replaced in tests.
var latest = func() (int64, error) {
	return latestLedger("https://soroban-testnet.stellar.org")
}

// save keeps the settings. The first ledger to read is set once per clan.
func (c *computer) save(s Settings) error {
	c.mu.Lock()
	old := c.set
	c.mu.Unlock()
	s.From = old.From
	if s.Clan != "" && (s.Clan != old.Clan || s.From == 0) {
		n, err := latest()
		if err != nil {
			return err
		}
		s.From = max(n-history, 1)
		if s.Past != "" {
			// an operator that cannot give the past must be said now,
			// or the clan program would never start
			if _, err := pastFrom(s.Past, s.Clan); err != nil {
				return err
			}
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := write(c.data+"/settings.json", string(b)); err != nil {
		return err
	}
	c.set = s
	return nil
}
