package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

type fakeLedger struct {
	refuse, gone bool
}

func (f *fakeLedger) founders(context.Context, string) ([]string, error) {
	return []string{doorFounder}, nil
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
	doorFounder = strkey.MustEncode(strkey.VersionByteContract, random(32))

	gatePublic, gatePrivate, _ = mldsa65.GenerateKey(nil)
)

const testGate = "https://inl.one/_/gate"

func testDoor(l ledger) *door {
	return newDoor(doorClan, testURL, l, &gate{name: testGate,
		known: map[string]*mldsa65.PublicKey{"k": gatePublic}})
}

// signed makes the token the gate would.
func signed(c claims) string {
	enc := base64.RawURLEncoding.EncodeToString
	body, _ := json.Marshal(c)
	text := enc([]byte(`{"alg":"ML-DSA-65","kid":"k"}`)) + "." + enc(body)
	sig := make([]byte, mldsa65.SignatureSize)
	if err := mldsa65.SignTo(gatePrivate, []byte(text), nil, true,
		sig); err != nil {
		panic(err)
	}
	return text + "." + enc(sig)
}

const testURL = "https://call.inl.one/relay/k-1/start/"

// passFor makes a pass as inl.one does, with an approval whose signature the
// fake ledger does not read.
func passFor(t *testing.T, to, maker string) string {
	p := proof{Contract: maker, Code: "abc", Account: doorAccount,
		Audience: testGate, Expires: time.Now().Add(5 * time.Minute).Unix()}
	call, _, err := p.asked()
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
	return signed(claims{Issuer: testGate, Subject: doorAccount, Audience: to,
		Expires: p.Expires, Proof: p})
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

func TestOnlyMembersGetIn(t *testing.T) {
	l := &fakeLedger{}
	d := testDoor(l)
	d.inner = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	if w := ask(d, "GET", "/start.js", "", nil); w.Code != 403 {
		t.Fatal("a stranger got in:", w.Code)
	}
	if w := ask(d, "GET", "/", "", nil); !strings.Contains(w.Body.String(),
		"Members only") {
		t.Fatal("no door page")
	}
	other := passFor(t, "https://elsewhere.example/", doorFounder)
	if w := ask(d, "POST", "/enter", other, nil); w.Code != 403 {
		t.Fatal("a pass for another address was taken")
	}
	stranger := passFor(t, testURL, doorClan)
	if w := ask(d, "POST", "/enter", stranger, nil); w.Code != 403 {
		t.Fatal("a link of no founder was taken")
	}
	forgedPass := passFor(t, testURL, doorFounder)
	forgedPass = forgedPass[:len(forgedPass)-8] + "AAAAAAAA"
	if w := ask(d, "POST", "/enter", forgedPass, nil); w.Code != 403 {
		t.Fatal("a pass the gate did not sign was taken")
	}
	l.gone = true
	if w := ask(d, "POST", "/enter", passFor(t, testURL, doorFounder),
		nil); w.Code != 403 {
		t.Fatal("not a member, and let in")
	}
	l.gone = false
	good := passFor(t, testURL, doorFounder)
	w := ask(d, "POST", "/enter", good, nil)
	if w.Code != 204 {
		t.Fatal("a member was refused:", w.Code)
	}
	c := w.Result().Cookies()[0]
	if c.Path != "/relay/k-1/start/" || !c.HttpOnly || !c.Secure {
		t.Fatal("cookie:", c.Path, c.HttpOnly, c.Secure)
	}
	if w := ask(d, "POST", "/enter", good, nil); w.Code != 403 {
		t.Fatal("a pass was taken twice")
	}
	for _, path := range []string{"/", "/start.js"} {
		if w := ask(d, "GET", path, "", c); w.Code != 200 {
			t.Fatal(path, w.Code)
		}
	}
	forged := *c
	forged.Value = strings.Replace(c.Value, doorAccount, doorClan, 1)
	if w := ask(d, "GET", "/start.js", "", &forged); w.Code != 403 {
		t.Fatal("a made-up visit was taken")
	}
	l.gone = true
	d.now = func() time.Time { return time.Now().Add(recheck + time.Second) }
	if w := ask(d, "GET", "/start.js", "", c); w.Code != 403 {
		t.Fatal("a removed member stayed in")
	}
}

func TestTheLedgerCanRefuse(t *testing.T) {
	d := testDoor(&fakeLedger{refuse: true})
	if w := ask(d, "POST", "/enter", passFor(t, testURL, doorFounder), nil); w.Code != 403 {
		t.Fatal("let in though the ledger refused")
	}
}
