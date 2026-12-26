package main

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheOwnerChangesWhoIsServed(t *testing.T) {
	mine := doorClan
	other := "C" + strings.Repeat("B", 55)
	doc := []byte(`{"v":1,"mode":"chosen","clans":["` + other + `","` +
		mine + `"]}`)
	signed := sha256.Sum256(doc)
	file := filepath.Join(t.TempDir(), "serving.json")
	offer := func(context.Context) ([]byte, error) { return signed[:], nil }
	l := newLive("Cowner", "https://r.example.org", mine, file, offer)
	l.serve(func(clans string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(clans))
		})
	})
	send := func(body string) int {
		l.asked = time.Time{}
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequest("POST", hostSetting,
			strings.NewReader(body)))
		return w.Code
	}
	get := func(path string) string {
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	if code := send(`{"v":1,"mode":"own"}`); code != http.StatusForbidden {
		t.Fatal("a setting the owner did not sign:", code)
	}
	if send(`{"v":1,"mode":"all"}`) != 400 || send(`x`) != 400 {
		t.Fatal("a bad setting was read")
	}
	if code := send(string(doc)); code != http.StatusNoContent {
		t.Fatal(code)
	}
	want := mine + "," + other
	if get("/") != want || len(l.changed) != 1 {
		t.Fatal(get("/"))
	}
	if got := get(hostInfo); !strings.Contains(got, `"mode":"chosen"`) ||
		!strings.Contains(got, other) {
		t.Fatal(got)
	}
	// a restart keeps it
	again := newLive("Cowner", "https://r.example.org", mine, file, offer)
	if _, clans := again.now(); clans != want {
		t.Fatal(clans)
	}
	r := relayServer{clans: want, list: "https://c.example.org"}
	p := r.withClans(part{"calls", []string{"calls", "-clan", "old"}, nil})
	g := r.withClans(part{"relay gate", nil, []string{"CLANS=old"}})
	if !strings.Contains(p.args[2], other) || g.env[0] != "CLANS="+want {
		t.Fatal(p.args, g.env)
	}
}

func TestOnlyAClanThatVotedAsksToJoin(t *testing.T) {
	voted := "C" + strings.Repeat("B", 55)
	other := "C" + strings.Repeat("D", 55)
	file := filepath.Join(t.TempDir(), "serving.json")
	l := newLive("Cowner", "https://r.example.org", doorClan, file, nil)
	l.voted = func(_ context.Context, c string) (bool, error) {
		return c == voted, nil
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
	again := newLive("Cowner", "https://r.example.org", doorClan, file, nil)
	if got := again.waiting(); len(got) != 1 || got[0] != voted {
		t.Fatal(got)
	}
}
