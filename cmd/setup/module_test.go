package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const (
	have = "sha256:" +
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	doc = `{"v":1,"key":"matchstick","runs":"server",` +
		`"image":"registry.example/someone/matchstick@` + have + `"}`
)

func TestAnyPublishersSignedImageMayRun(t *testing.T) {
	if _, err := runnable([]byte(doc), "matchstick", have); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string][2]string{
		"not a server":   {strings.Replace(doc, "server", "page", 1), have},
		"no fingerprint": {strings.Replace(doc, "@sha256:", ":v", 1), have},
		"not what was signed": {doc,
			"sha256:" + strings.Repeat("b", 64)},
		"nothing": {"", have},
	} {
		if _, err := runnable([]byte(c[0]), "matchstick", c[1]); err == nil {
			t.Errorf("%s was taken", what)
		}
	}
}

func TestAModuleIsSignedWithItsCatalogueAndVersion(t *testing.T) {
	ask := func(serves, modules string) error {
		_, _, _, err := hostingOf([]byte(`{"v":1,"serves":["` + serves +
			`"],"clans":["` + testClan + `"],"modules":` + modules + `}`))
		return err
	}
	one := `{"catalogue":"` + testClan + `","version":"` + have + `"}`
	if err := ask("chess", `{"chess":`+one+`}`); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string][2]string{
		"no version":     {"chess", `{}`},
		"no catalogue":   {"chess", `{"chess":{"version":"` + have + `"}}`},
		"a taken name":   {"relay", `{"relay":` + one + `}`},
		"a path as name": {"../x", `{"../x":` + one + `}`},
	} {
		if ask(c[0], c[1]) == nil {
			t.Errorf("%s was taken", what)
		}
	}
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// publisher is a registry with one image for this processor, which asks for
// the pass anyone is given.
func publisher(t *testing.T, program string) (*httptest.Server, string,
	map[string][]byte,
) {
	var layer bytes.Buffer
	z := gzip.NewWriter(&layer)
	files := tar.NewWriter(z)
	files.WriteHeader(&tar.Header{Name: "app", Mode: 0o755,
		Size: int64(len(program)), Typeflag: tar.TypeReg})
	files.Write([]byte(program))
	files.Close()
	z.Close()
	held := map[string][]byte{}
	put := func(v any) string {
		b, ok := v.([]byte)
		if !ok {
			b, _ = json.Marshal(v)
		}
		held[digestOf(b)] = b
		return digestOf(b)
	}
	one := put(map[string]any{
		"config": map[string]any{"digest": put(map[string]any{
			"config": map[string]any{"Entrypoint": []string{"/app"}}})},
		"layers": []any{map[string]any{"digest": put(layer.Bytes()),
			"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip"}},
	})
	index := put(map[string]any{"manifests": []any{map[string]any{
		"digest": one,
		"platform": map[string]any{"os": "linux",
			"architecture": runtime.GOARCH},
	}}})
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		if r.URL.Path == "/token" {
			w.Write([]byte(`{"token":"anyone"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer anyone" {
			w.Header().Set("WWW-Authenticate",
				`Bearer realm="`+srv.URL+`/token",service="x"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, ok := held[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	ref := strings.TrimPrefix(srv.URL, "https://") + "/someone/app@" + index
	return srv, ref, held
}

func TestAProgramIsTakenFromItsPublishersImage(t *testing.T) {
	srv, ref, held := publisher(t, "the program")
	file := filepath.Join(t.TempDir(), "programs", "app")
	ctx := context.Background()
	if err := fetchProgram(ctx, srv.Client(), ref, file); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "the program" {
		t.Fatalf("%q", b)
	}
	// a registry that gives anything else than what was named is refused
	for name := range held {
		held[name] = append(held[name], ' ')
	}
	os.Remove(file)
	if fetchProgram(ctx, srv.Client(), ref, file) == nil {
		t.Fatal("a changed image was taken")
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("something was left")
	}
}

// Nothing is downloaded before the owner's signature is seen, and a version
// that is here is not downloaded again.
func TestOnlyWhatIsMissingIsDownloaded(t *testing.T) {
	got, kept := 0, false
	l := newLive(testClan, "https://c.example", testClan,
		filepath.Join(t.TempDir(), "serving.json"), nil)
	l.entry = func(context.Context, string, string) ([]byte, error) {
		return []byte(doc), nil
	}
	l.fetch = func(context.Context, string, string, string) error {
		got, kept = got+1, true
		return nil
	}
	l.has = func(string, string) bool { return kept }
	asked := map[string]accept{"matchstick": {testClan, have}}
	for range 2 {
		if err := l.obtain(context.Background(), asked); err != nil {
			t.Fatal(err)
		}
	}
	if got != 1 {
		t.Fatal(got)
	}
}

// Each module is behind a door of its own for each clan, while its accepted
// version is here.
func TestAModuleIsBehindTheClansDoor(t *testing.T) {
	here := true
	l := newLive(testClan, "https://c.example", testClan,
		filepath.Join(t.TempDir(), "serving.json"), nil)
	l.has = func(string, string) bool { return here }
	l.hosted = testClan
	l.modules = map[string]accept{"chess": {testClan, have}}
	s := relayServer{name: "c.example", port: 443}
	l.serveModule(func(name, clans string) http.Handler {
		return s.moduleDoors(name, "127.0.0.1:9010", clans, nil, nil)
	})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	at := "/chess/" + testClan
	if w := get(at); w.Code != http.StatusFound {
		t.Fatal(w.Code)
	}
	if w := get(at + "/"); w.Code != 200 ||
		!strings.Contains(w.Body.String(), "This application") {
		t.Fatal(w.Code, w.Body)
	}
	if w := get(at + "/play"); w.Code != http.StatusForbidden {
		t.Fatal("a stranger reached it", w.Code)
	}
	o := l.opened()["chess"]
	if len(o) != 1 || o[0] != "https://c.example"+at+"/" {
		t.Fatal(o)
	}
	here = false
	if w := get(at + "/"); w.Code != http.StatusNotFound {
		t.Fatal("a missing program still answers", w.Code)
	}
}

func TestAModuleRunsAsItsOwnUserWithItsOwnFolder(t *testing.T) {
	top := t.TempDir()
	m := modules{filepath.Join(top, "modules")}
	os.MkdirAll(filepath.Join(m.dir, "programs"), 0o755)
	a, err := m.part("chess", have)
	b, err2 := m.part("notes", have)
	again, err3 := m.part("chess", have)
	if err != nil || err2 != nil || err3 != nil {
		t.Fatal(err, err2, err3)
	}
	if a.user < moduleUser || a.user == b.user || a.user != again.user ||
		a.dir == b.dir || a.args[3] == b.args[3] {
		t.Fatal(a, b, again)
	}
}

// What the computer keeps for its owner refuses a caller that is a module.
func TestAModuleCannotReachTheSettings(t *testing.T) {
	was := sockets
	defer func() { sockets = was }()
	file := filepath.Join(t.TempDir(), "tcp")
	sockets = []string{file}
	var said bool
	srv := httptest.NewServer(http.HandlerFunc(func(
		_ http.ResponseWriter, r *http.Request,
	) {
		_, client, _ := strings.Cut(r.RemoteAddr, ":")
		at := r.Context().Value(http.LocalAddrContextKey)
		server := at.(interface{ String() string }).String()
		line := func(uid string) string {
			return "0: 0100007F:" + hexPort(client) + " 0100007F:" +
				hexPort(server[strings.LastIndex(server, ":")+1:]) +
				" 01 0:0 00:0 0 " + uid + "\n"
		}
		os.WriteFile(file, []byte(line("10001")), 0o600)
		kit := fromModule(r)
		os.WriteFile(file, []byte(line("20000")), 0o600)
		said = !kit && fromModule(r)
	}))
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !said {
		t.Fatal("not told apart")
	}
}

func hexPort(text string) string {
	n, _ := strconv.Atoi(text)
	return fmt.Sprintf("%04X", n)
}
