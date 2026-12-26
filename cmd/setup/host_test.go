package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOnlyAMemberStartsACallHere(t *testing.T) {
	asked := ""
	service := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			asked = r.Header.Get("Authorization")
			io.WriteString(w, `{"host":"h","guest":"g"}`)
		}))
	defer service.Close()
	call := func(h http.Handler, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/make",
			strings.NewReader(body)))
		return w
	}
	got := call(makeCall(service.URL, "s", doorClan), `{"minutes":60}`)
	if got.Code != 200 || asked != "Bearer s" ||
		!strings.Contains(got.Body.String(), `"guest":"g"`) {
		t.Fatal(got.Code, asked, got.Body)
	}
	if call(makeCall(service.URL, "s", ""), `{"minutes":0}`).Code != 400 {
		t.Fatal("any length was taken")
	}
	r := relayServer{data: t.TempDir(), name: "r.example.org", port: 9443,
		clans: doorClan, list: "https://clan.example.org"}
	d := r.startDoor(doorClan, startPath, "s", nil, nil)
	if call(d.handler(), `{"minutes":60}`).Code != http.StatusForbidden {
		t.Fatal("a stranger made a call")
	}
	w := httptest.NewRecorder()
	d.handler().ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), "Starting a call here is") {
		t.Fatal(w.Body)
	}
	other := "C" + strings.Repeat("B", 55)
	r.clans = doorClan + "," + other
	pages := r.starts("s", nil, nil)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		pages.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	for _, path := range []string{"/", "/" + other + "/"} {
		if got := get(path); got.Code != 200 ||
			!strings.Contains(got.Body.String(), "Starting a call here is") {
			t.Fatal(path, got.Code, got.Body)
		}
	}
	got2 := get("/" + other)
	if got2.Header().Get("Location") != "/start/"+other+"/" {
		t.Fatal(got2.Code, got2.Header())
	}
	if get("/"+other+"/start.js").Code != http.StatusForbidden {
		t.Fatal("a stranger got a member's page")
	}
	p := r.callsProgram("t", "s")
	if !strings.Contains(strings.Join(p.args, " "),
		"-public https://r.example.org:9443") {
		t.Fatal(p.args)
	}
}
