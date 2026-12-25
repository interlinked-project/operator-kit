package main

// Finding the clan's own relay: a relay is a computer on the clan's list
// whose address says what it is. So nothing is pasted by hand.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// relayPath is where a relay gives its line.
const relayPath = "/relay-info"

var finder = &http.Client{Timeout: 5 * time.Second}

func fetch(ctx context.Context, address string) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, false
	}
	res, err := finder.Do(req)
	if err != nil {
		return nil, false
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	return b, err == nil && res.StatusCode == http.StatusOK
}

// bare says the address is an https origin and nothing more: a relay has
// one, a computer behind a relay has a path.
func bare(address string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimRight(address, "/"))
	return u, err == nil && u.Scheme == "https" && u.Host != "" &&
		u.Path == "" && u.User == nil && u.RawQuery == ""
}

// lineAt is the relay line a listed address gives, when it is a relay. The
// line must name the address it came from, so it cannot send computers
// somewhere else.
func lineAt(ctx context.Context, address string) (string, bool) {
	u, ok := bare(address)
	if !ok {
		return "", false
	}
	b, ok := fetch(ctx, u.String()+relayPath)
	if !ok {
		return "", false
	}
	line := strings.TrimSpace(string(b))
	r, err := relayOf(line)
	port := u.Port()
	if port == "" {
		port = "443"
	}
	if line == "" || err != nil || !strings.EqualFold(r.Host, u.Hostname()) ||
		strconv.Itoa(r.Port) != port {
		return "", false
	}
	return line, true
}

// findRelay is the line of a relay on the clan's list, or nothing: then the
// usual relay is used. list is who is asked for the list. had is the line in
// use, kept while its relay answers, and also while nothing can be learnt.
func findRelay(ctx context.Context, list, clan, had string) string {
	b, ok := fetch(ctx, list+"/api/v1/clan/"+clan+"/info")
	var info struct {
		Operators []struct {
			URL string `json:"url"`
		} `json:"operators"`
	}
	if !ok || json.Unmarshal(b, &info) != nil {
		return had
	}
	first, listed := "", false
	old, _ := relayOf(had)
	for _, o := range info.Operators {
		u, isBare := bare(o.URL)
		if isBare && had != "" && strings.EqualFold(u.Hostname(), old.Host) {
			listed = true
		}
		line, ok := lineAt(ctx, o.URL)
		if ok && line == had {
			return had
		}
		if ok && first == "" {
			first = line
		}
	}
	// its relay is still on the list and only silent: wait for it
	if first == "" && listed {
		return had
	}
	return first
}

// addLink is the clan page's form for a vote that adds a computer.
func addLink(clan, computer, address string) string {
	return "https://clan.inl.one/#add-computer?" + url.Values{
		"clan": {clan}, "computer": {computer}, "url": {address},
	}.Encode()
}
