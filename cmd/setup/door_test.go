package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

type fakeLedger struct {
	refuse, gone bool
}

func (f *fakeLedger) allows(context.Context, xdr.InvokeContractArgs,
	xdr.SorobanAuthorizationEntry,
) error {
	if f.refuse {
		return errors.New("refused")
	}
	return nil
}

func (f *fakeLedger) member(context.Context, string, string) (bool, error) {
	return !f.gone, nil
}

var (
	doorClan    = strkey.MustEncode(strkey.VersionByteContract, random(32))
	doorAccount = strkey.MustEncode(strkey.VersionByteContract, random(32))
)

const testURL = "https://call.inl.one/relay/k-1/game/"

// proofFor makes a proof as inl.one does, with a signature the fake ledger
// does not read.
func proofFor(t *testing.T, to string) string {
	p := proof{Clan: doorClan, Account: doorAccount, Destination: to,
		Expires: time.Now().Add(5 * time.Minute).Unix()}
	call, err := p.call()
	if err != nil {
		t.Fatal(err)
	}
	who, _ := contractAddress(doorAccount)
	sig := xdr.Uint32(1)
	p.Entry, err = xdr.MarshalBase64(xdr.SorobanAuthorizationEntry{
		Credentials: xdr.SorobanCredentials{
			Type: xdr.SorobanCredentialsTypeSorobanCredentialsAddress,
			Address: &xdr.SorobanAddressCredentials{Address: who,
				Signature: xdr.ScVal{Type: xdr.ScValTypeScvU32, U32: &sig}},
		},
		RootInvocation: xdr.SorobanAuthorizedInvocation{
			Function: xdr.SorobanAuthorizedFunction{
				Type:       xdr.SorobanAuthorizedFunctionTypeSorobanAuthorizedFunctionTypeContractFn,
				ContractFn: &call,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	b := `{"clan":"` + p.Clan + `","account":"` + p.Account +
		`","destination":"` + p.Destination + `","expires":` +
		strconv.FormatInt(p.Expires, 10) + `,"entry":"` +
		p.Entry + `"}`
	return b
}

func ask(d *door, method, path, body string,
	c *http.Cookie,
) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	d.handler().ServeHTTP(w, r)
	return w
}

func TestOnlyMembersGetTheGame(t *testing.T) {
	l := &fakeLedger{}
	d := newDoor(doorClan, testURL, l)
	if w := ask(d, "GET", "/game.js", "", nil); w.Code != 403 {
		t.Fatal("a stranger got the game:", w.Code)
	}
	if w := ask(d, "GET", "/", "", nil); !strings.Contains(w.Body.String(),
		"Members only") {
		t.Fatal("no door page")
	}
	other := proofFor(t, "https://elsewhere.example/")
	if w := ask(d, "POST", "/enter", other, nil); w.Code != 403 {
		t.Fatal("a proof for another address was taken")
	}
	good := proofFor(t, testURL)
	w := ask(d, "POST", "/enter", good, nil)
	if w.Code != 204 {
		t.Fatal("a member was refused:", w.Code)
	}
	c := w.Result().Cookies()[0]
	if c.Path != "/relay/k-1/game/" || !c.HttpOnly || !c.Secure {
		t.Fatal("cookie:", c.Path, c.HttpOnly, c.Secure)
	}
	if w := ask(d, "POST", "/enter", good, nil); w.Code != 403 {
		t.Fatal("a proof was taken twice")
	}
	for _, path := range []string{"/", "/game.js", "/levels/level-1.json"} {
		if w := ask(d, "GET", path, "", c); w.Code != 200 {
			t.Fatal(path, w.Code)
		}
	}
	forged := *c
	forged.Value = strings.Replace(c.Value, doorAccount, doorClan, 1)
	if w := ask(d, "GET", "/game.js", "", &forged); w.Code != 403 {
		t.Fatal("a made-up visit was taken")
	}
	l.gone = true
	d.now = func() time.Time { return time.Now().Add(recheck + time.Second) }
	if w := ask(d, "GET", "/game.js", "", c); w.Code != 403 {
		t.Fatal("a removed member stayed in")
	}
}

func TestTheLedgerCanRefuse(t *testing.T) {
	d := newDoor(doorClan, testURL, &fakeLedger{refuse: true})
	if w := ask(d, "POST", "/enter", proofFor(t, testURL), nil); w.Code != 403 {
		t.Fatal("let in though the ledger refused")
	}
}
