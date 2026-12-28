package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

const (
	have = "sha256:aaaa"
	doc  = `{"v":1,"key":"matchstick","runs":"server",` +
		`"image":"ghcr.io/interlinked-project/matchstick@sha256:aaaa"}`
)

func TestOnlyTheAcceptedImageOfOurPublisherRuns(t *testing.T) {
	if err := runnable([]byte(doc), moduleName, have, have); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string][3]string{
		"another publisher": {strings.Replace(doc, "interlinked-project",
			"someone", 1), have, have},
		"another program": {strings.Replace(doc, "/matchstick@",
			"/other@", 1), have, have},
		"not a server": {strings.Replace(doc, "server", "browser", 1),
			have, have},
		"not what was signed": {doc, "sha256:bbbb", have},
		"not what is here":    {doc, have, "sha256:bbbb"},
		"nothing":             {"", have, have},
	} {
		if runnable([]byte(c[0]), moduleName, c[1], c[2]) == nil {
			t.Errorf("%s was run", what)
		}
	}
}

func TestAModuleIsAskedForByNameAndVersion(t *testing.T) {
	ask := func(s string) error {
		_, _, _, err := hostingOf([]byte(s))
		return err
	}
	clan := `"clans":["` + testClan + `"]`
	if err := ask(`{"v":1,"serves":["matchstick"],` + clan +
		`,"modules":{"matchstick":"sha256:aaaa"}}`); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"v":1,"serves":["matchstick"],` + clan + `}`,
		`{"v":1,"serves":["chess"],` + clan + `}`,
		`{"v":1,"serves":["matchstick"],"clans":[],` +
			`"modules":{"matchstick":"sha256:aaaa"}}`,
	} {
		if ask(bad) == nil {
			t.Errorf("taken: %s", bad)
		}
	}
}

// The module is behind a door at its own address for each clan, only while
// the accepted version is the one here.
func TestAModuleIsBehindTheClansDoor(t *testing.T) {
	was := built
	defer func() { built = was }()
	built = func() string { return have }
	l := newLive(testClan, "https://c.example", testClan,
		filepath.Join(t.TempDir(), "serving.json"), nil)
	l.hosted, l.modules = testClan, map[string]string{moduleName: have}
	s := relayServer{name: "c.example", port: 443}
	l.serveModule(func(clans string) http.Handler {
		return s.moduleDoors(clans, nil, nil)
	})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(),
			http.MethodGet, path, nil))
		return w
	}
	at := modulePath + testClan
	if w := get(at); w.Code != http.StatusFound {
		t.Fatal(w.Code)
	}
	if w := get(at + "/"); w.Code != 200 ||
		!strings.Contains(w.Body.String(), "This game") {
		t.Fatal(w.Code, w.Body)
	}
	if w := get(at + "/play"); w.Code != http.StatusForbidden {
		t.Fatal("a stranger reached the game", w.Code)
	}
	if o := l.opened(); len(o) != 1 || o[0] != "https://c.example"+at+"/" {
		t.Fatal(o)
	}
	built = func() string { return "sha256:bbbb" }
	if w := get(at + "/"); w.Code != http.StatusNotFound {
		t.Fatal("another version still answers", w.Code)
	}
}

// A page must see what was accepted even while it does not run, or saving
// again would drop it.
func TestHostingInfoSaysWhatWasAccepted(t *testing.T) {
	l := newLive(testClan, "https://c.example", testClan,
		filepath.Join(t.TempDir(), "serving.json"), nil)
	l.modules = map[string]string{moduleName: have}
	w := httptest.NewRecorder()
	l.ServeHTTP(w, httptest.NewRequest(http.MethodGet, hostingInfo, nil))
	if !strings.Contains(w.Body.String(),
		`"modules":{"matchstick":"sha256:aaaa"}`) {
		t.Fatal(w.Body)
	}
}
