package main

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheOwnerChangesWhoIsServed(t *testing.T) {
	mine := doorClan
	other := "C" + strings.Repeat("B", 55)
	third := "C" + strings.Repeat("D", 55)
	file := filepath.Join(t.TempDir(), "serving.json")
	signed := map[string][32]byte{}
	offer := func(_ context.Context, row string) ([]byte, error) {
		sum := signed[row]
		return sum[:], nil
	}
	l := newLive("Cowner", "https://r.example.org", mine, file, offer)
	l.serve(func(clans string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(clans))
		})
	})
	send := func(path, body string) int {
		l.asked = time.Time{}
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequest("POST", path,
			strings.NewReader(body)))
		return w.Code
	}
	get := func(path string) string {
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	relay := `{"v":1,"serves":["relay"],"mode":"chosen","clans":["` +
		other + `"]}`
	calls := `{"v":1,"serves":["calls"],"clans":["` + third + `"]}`
	if send(hostSetting, relay) != 403 || send(hostingSetting, calls) != 403 {
		t.Fatal("a setting the owner did not sign was taken")
	}
	if send(hostSetting, `x`) != 400 || send(hostingSetting,
		`{"v":1,"serves":["calls"],"clans":[]}`) != 400 {
		t.Fatal("a bad setting was read")
	}
	// hosting is off until it is switched on
	if get("/") != "relay\n" || !strings.Contains(get(hostingInfo),
		`"hosting":false`) {
		t.Fatal(get("/"), get(hostingInfo))
	}
	signed["r.example.org"] = sha256.Sum256([]byte(relay))
	signed["r.example.org/hosting"] = sha256.Sum256([]byte(calls))
	if send(hostSetting, relay) != 204 || len(l.changed) != 1 ||
		len(l.rehosted) != 0 || get("/") != "relay\n" {
		t.Fatal("the relay's setting touched hosting")
	}
	<-l.changed
	if send(hostingSetting, calls) != 204 || len(l.rehosted) != 1 ||
		len(l.changed) != 0 || get("/") != third {
		t.Fatal("the hosting setting:", get("/"))
	}
	if got := get(hostInfo); strings.Contains(got, "calls") ||
		strings.Contains(got, third) || !strings.Contains(got, other) {
		t.Fatal("the relay speaks of hosting:", got)
	}
	if got := get(hostingInfo); !strings.Contains(got, `"calls"`) ||
		!strings.Contains(got, third) || strings.Contains(got, other) {
		t.Fatal(got)
	}
	// a restart keeps both
	again := newLive("Cowner", "https://r.example.org", mine, file, offer)
	_, clans := again.now()
	on, hosted := again.hosts()
	if clans != other || !on || hosted != third {
		t.Fatal(clans, hosted)
	}
	r := relayServer{clans: other, hosted: third, list: "https://c.example.org"}
	p := r.withClans(part{name: "calls",
		args: []string{"calls", "-clan", "old"}})
	g := r.withClans(part{name: "relay gate", env: []string{"CLANS=old"}})
	if !strings.Contains(p.args[2], third) || g.env[0] != "CLANS="+other {
		t.Fatal(p.args, g.env)
	}
}

// What an earlier kit kept in the relay's setting goes on being hosted.
func TestHostingKeptByAnEarlierKitIsCarried(t *testing.T) {
	file := filepath.Join(t.TempDir(), "serving.json")
	doc := `{"v":1,"serves":["calls"],"mode":"own","clans":["` + doorClan +
		`"]}`
	if err := write(file, doc); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		l := newLive("Cowner", "https://r.example.org", doorClan, file, nil)
		if on, clans := l.hosts(); !on || clans != doorClan {
			t.Fatal("hosting was lost", clans)
		}
		write(file, strings.Replace(doc, `"calls"`, `"relay"`, 1))
	}
}

func TestOnlyAClanThatVotedAsksToJoin(t *testing.T) {
	voted := "C" + strings.Repeat("B", 55)
	other := "C" + strings.Repeat("D", 55)
	file := filepath.Join(t.TempDir(), "serving.json")
	l := newLive("Cowner", "https://r.example.org", doorClan, file, nil)
	l.voted = func(_ context.Context, c, row string) (bool, error) {
		return c == voted && (row == "r.example.org" ||
			row == "r.example.org/hosting"), nil
	}
	ask := func(clan string) int {
		l.heard = time.Time{}
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequest("POST", hostAsk,
			strings.NewReader(clan)))
		return w.Code
	}
	if ask(other) != 403 || ask("x") != 400 || ask(voted) != 204 {
		t.Fatal(l.waiting())
	}
	if len(l.wanted()) != 0 {
		t.Fatal("asking the relay asked the host")
	}
	l.heard = time.Time{}
	w := httptest.NewRecorder()
	l.ServeHTTP(w, httptest.NewRequest("POST", hostingAsk,
		strings.NewReader(voted)))
	if w.Code != 204 || len(l.wanted()) != 1 {
		t.Fatal("asking to be hosted:", w.Code)
	}
	again := newLive("Cowner", "https://r.example.org", doorClan, file, nil)
	if len(again.wanted()) != 1 {
		t.Fatal("the wish to be hosted was lost")
	}
	if got := again.waiting(); len(got) != 1 || got[0] != voted {
		t.Fatal(got)
	}
}

func TestCallsRunOnlyWhileHosting(t *testing.T) {
	file := filepath.Join(t.TempDir(), "serving.json")
	l := newLive("Cowner", "https://r.example.org", doorClan, file, nil)
	s := relayServer{clans: doorClan, live: l, name: "r.example.org"}
	ran := make(chan string, 16)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go s.follow(ctx, []part{{name: "calls", args: []string{"calls"}},
		{name: "relay gate"}},
		func(ctx context.Context, p part) {
			ran <- p.name
			<-ctx.Done()
		})
	next := func() string {
		select {
		case n := <-ran:
			return n
		case <-time.After(time.Second):
			return ""
		}
	}
	if got := next() + next(); got != "relay gate" {
		t.Fatal("ran while only relaying:", got)
	}
	l.mu.Lock()
	l.hosting, l.hosted = true, doorClan
	l.mu.Unlock()
	l.rehosted <- struct{}{}
	if got := []string{next(), next()}; !slices.Contains(got, "calls") {
		t.Fatal("calls did not start:", got)
	}
}
