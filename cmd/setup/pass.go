package main

// The pass of a gated link with a clan rule, as inl.one makes it: a copy of
// the check in app/modules/gatepass, asking the ledger's RPC without a client
// library.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

// proofLife is the longest a visitor's approval may be used.
const proofLife = 10 * time.Minute

// claims are what a pass says: a JWT signed by the gate with ML-DSA-65.
type claims struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	Expires  int64  `json:"exp"`
	Proof    proof  `json:"proof"`
}

// proof is the visitor's own approval, which the ledger is asked about, so
// that the gate alone cannot let anybody in.
type proof struct {
	// Contract is the link maker's account, and Code the link
	Contract string `json:"contract"`
	Code     string `json:"code"`
	Account  string `json:"account"`
	// Audience is the gate the visitor approved
	Audience string `json:"destination"`
	Expires  int64  `json:"expires"`
	// Entry is the signed approval, an authorization entry in base64
	Entry string `json:"entry"`
}

// gate is inl.one: its name in a pass and the public keys it signs with.
type gate struct {
	name, keys string

	mu    sync.Mutex
	known map[string]*mldsa65.PublicKey
	asked time.Time
}

// key is the gate's public key of that id, read again at most once a minute.
func (g *gate) key(ctx context.Context, id string) (*mldsa65.PublicKey,
	error,
) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if k := g.known[id]; k != nil {
		return k, nil
	}
	unknown := errors.New("the gate has no such key")
	if time.Since(g.asked) < time.Minute {
		return nil, unknown
	}
	g.asked = time.Now()
	ctx, end := context.WithTimeout(ctx, 20*time.Second)
	defer end()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.keys, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("can't reach the gate")
	}
	defer res.Body.Close()
	var set struct {
		Keys []struct {
			Type      string `json:"kty"`
			Algorithm string `json:"alg"`
			Public    string `json:"pub"`
			KeyID     string `json:"kid"`
		} `json:"keys"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&set)
	if err != nil || res.StatusCode != http.StatusOK {
		return nil, errors.New("unreadable keys of the gate")
	}
	g.known = map[string]*mldsa65.PublicKey{}
	for _, k := range set.Keys {
		if k.Type != "AKP" || k.Algorithm != "ML-DSA-65" {
			continue
		}
		raw, err := base64.RawURLEncoding.DecodeString(k.Public)
		var public mldsa65.PublicKey
		if err == nil && public.UnmarshalBinary(raw) == nil {
			g.known[k.KeyID] = &public
		}
	}
	if k := g.known[id]; k != nil {
		return k, nil
	}
	return nil, unknown
}

// open checks the gate's signature of a pass and reads it.
func (g *gate) open(ctx context.Context, token string) (claims, error) {
	var c claims
	bad := errors.New("not a pass")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c, bad
	}
	var raw [3][]byte
	for i := range parts {
		var err error
		if raw[i], err = base64.RawURLEncoding.DecodeString(
			parts[i]); err != nil {
			return c, bad
		}
	}
	var head struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	if json.Unmarshal(raw[0], &head) != nil || head.Algorithm != "ML-DSA-65" {
		return c, bad
	}
	key, err := g.key(ctx, head.KeyID)
	if err != nil {
		return c, err
	}
	if len(raw[2]) != mldsa65.SignatureSize || !mldsa65.Verify(key,
		[]byte(parts[0]+"."+parts[1]), nil, raw[2]) {
		return c, errors.New("the gate's signature does not match")
	}
	return c, json.Unmarshal(raw[1], &c)
}

// ledger is what the door asks of the network. Nothing is ever sent.
type ledger interface {
	// allows runs the approved call and fails if the ledger would.
	allows(ctx context.Context, call xdr.InvokeContractArgs,
		approval xdr.SorobanAuthorizationEntry) error
	// member says whether the account is in the clan now.
	member(ctx context.Context, clan, account string) (bool, error)
	// founders are the accounts that started the clan.
	founders(ctx context.Context, clan string) ([]string, error)
}

func contractAddress(text string) (xdr.ScAddress, error) {
	raw, err := strkey.Decode(strkey.VersionByteContract, text)
	if err != nil {
		return xdr.ScAddress{}, err
	}
	var id xdr.ContractId
	copy(id[:], raw)
	return xdr.ScAddress{
		Type:       xdr.ScAddressTypeScAddressTypeContract,
		ContractId: &id,
	}, nil
}

// asked is what the visitor approves: the link, the gate and the end, on the
// link maker's account contract. The visitor is added as the first argument
// of the call that is run.
func (p proof) asked() (asked, run xdr.InvokeContractArgs, err error) {
	contract, err := contractAddress(p.Contract)
	if err != nil {
		return asked, run, errors.New("not an account's address")
	}
	account, err := contractAddress(p.Account)
	if err != nil {
		return asked, run, errors.New("not an account's address")
	}
	code, audience := xdr.ScString(p.Code), xdr.ScString(p.Audience)
	end := xdr.Uint64(p.Expires)
	asked = xdr.InvokeContractArgs{
		ContractAddress: contract,
		FunctionName:    "check_gated_member",
		Args: []xdr.ScVal{
			{Type: xdr.ScValTypeScvString, Str: &code},
			{Type: xdr.ScValTypeScvString, Str: &audience},
			{Type: xdr.ScValTypeScvU64, U64: &end},
		},
	}
	run = asked
	run.Args = append([]xdr.ScVal{
		{Type: xdr.ScValTypeScvAddress, Address: &account}}, asked.Args...)
	return asked, run, nil
}

// check lets through a pass of this gate, for this address, that has not
// ended, of a link a founder of the clan made, with an approval the ledger
// accepts. Whether the visitor is a member is for the caller to ask.
func (c claims) check(ctx context.Context, l ledger, gate, clan,
	destination string, now time.Time,
) error {
	p := c.Proof
	switch {
	case c.Issuer != gate || p.Audience != gate:
		return errors.New("a pass of another gate")
	case c.Audience != destination:
		return errors.New("a pass for another address")
	case c.Subject != p.Account:
		return errors.New("a pass for another visitor")
	case c.Expires <= now.Unix() || p.Expires <= now.Unix():
		return errors.New("the pass has ended")
	case p.Expires > now.Add(proofLife+time.Minute).Unix():
		return errors.New("the approval lasts too long")
	}
	// only a founder's account is trusted to check the approval: any other
	// contract could say yes to everything
	founders, err := l.founders(ctx, clan)
	if err != nil {
		return err
	}
	if !slices.Contains(founders, p.Contract) {
		return errors.New("a link that no founder of the clan made")
	}
	asked, run, err := p.asked()
	if err != nil {
		return err
	}
	var entry xdr.SorobanAuthorizationEntry
	if err = xdr.SafeUnmarshalBase64(p.Entry, &entry); err != nil {
		return errors.New("unreadable approval")
	}
	if err = approves(entry, p.Account, asked); err != nil {
		return err
	}
	return l.allows(ctx, run, entry)
}

// approves says whether the entry is the account's signed approval of
// exactly this call. Without this an approval of another call, or none at
// all, could pass a ledger that did not ask for it.
func approves(entry xdr.SorobanAuthorizationEntry, account string,
	call xdr.InvokeContractArgs,
) error {
	c := entry.Credentials.Address
	if entry.Credentials.Type !=
		xdr.SorobanCredentialsTypeSorobanCredentialsAddress || c == nil ||
		c.Signature.Type == xdr.ScValTypeScvVoid {
		return errors.New("not a signed approval of an account")
	}
	who, err := c.Address.String()
	if err != nil || who != account {
		return errors.New("the approval is of another account")
	}
	got, ok := entry.RootInvocation.Function.GetContractFn()
	if !ok || len(entry.RootInvocation.SubInvocations) != 0 {
		return errors.New("not an approval of one call")
	}
	a, errA := got.MarshalBinary()
	b, errB := call.MarshalBinary()
	if errA != nil || errB != nil || !bytes.Equal(a, b) {
		return errors.New("the approval is of another call")
	}
	return nil
}

// rpc is the ledger through a public RPC server. source is any account that
// exists on that network; it signs and pays nothing.
type rpc struct{ url, source string }

// simulate runs one call and returns its answer.
func (r rpc) simulate(ctx context.Context, call xdr.InvokeContractArgs,
	approvals []xdr.SorobanAuthorizationEntry,
) (xdr.ScVal, error) {
	var none xdr.ScVal
	source, err := xdr.AddressToMuxedAccount(r.source)
	if err != nil {
		return none, err
	}
	tx := xdr.TransactionEnvelope{
		Type: xdr.EnvelopeTypeEnvelopeTypeTx,
		V1: &xdr.TransactionV1Envelope{Tx: xdr.Transaction{
			SourceAccount: source, Fee: 100, SeqNum: 1,
			Cond: xdr.Preconditions{Type: xdr.PreconditionTypePrecondNone},
			Operations: []xdr.Operation{{Body: xdr.OperationBody{
				Type: xdr.OperationTypeInvokeHostFunction,
				InvokeHostFunctionOp: &xdr.InvokeHostFunctionOp{
					HostFunction: xdr.HostFunction{
						Type:           xdr.HostFunctionTypeHostFunctionTypeInvokeContract,
						InvokeContract: &call,
					},
					Auth: approvals,
				},
			}}},
		}},
	}
	text, err := xdr.MarshalBase64(tx)
	if err != nil {
		return none, err
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "simulateTransaction",
		"params": map[string]string{"transaction": text}})
	if err != nil {
		return none, err
	}
	ctx, end := context.WithTimeout(ctx, 20*time.Second)
	defer end()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url,
		bytes.NewReader(body))
	if err != nil {
		return none, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return none, errors.New("can't reach the network")
	}
	defer res.Body.Close()
	var got struct {
		Result *struct {
			Error   string `json:"error"`
			Results []struct {
				XDR string `json:"xdr"`
			} `json:"results"`
		} `json:"result"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&got)
	if err != nil || res.StatusCode != http.StatusOK || got.Result == nil {
		return none, errors.New("the network gave no answer")
	}
	if got.Result.Error != "" || len(got.Result.Results) != 1 {
		return none, errors.New("the ledger refuses the call")
	}
	var v xdr.ScVal
	err = xdr.SafeUnmarshalBase64(got.Result.Results[0].XDR, &v)
	return v, err
}

func (r rpc) allows(ctx context.Context, call xdr.InvokeContractArgs,
	approval xdr.SorobanAuthorizationEntry,
) error {
	_, err := r.simulate(ctx, call,
		[]xdr.SorobanAuthorizationEntry{approval})
	return err
}

func (r rpc) member(ctx context.Context, clan, account string) (bool, error) {
	at, err := contractAddress(clan)
	if err != nil {
		return false, err
	}
	who, err := contractAddress(account)
	if err != nil {
		return false, err
	}
	v, err := r.simulate(ctx, xdr.InvokeContractArgs{
		ContractAddress: at, FunctionName: "member",
		Args: []xdr.ScVal{{Type: xdr.ScValTypeScvAddress, Address: &who}},
	}, nil)
	if err != nil {
		return false, err
	}
	return v.Type != xdr.ScValTypeScvVoid, nil
}

// founders reads the clan's list of who started it; the clan has no call for
// it, so the stored entry is read.
func (r rpc) founders(ctx context.Context, clan string) ([]string, error) {
	at, err := contractAddress(clan)
	if err != nil {
		return nil, err
	}
	name := xdr.ScSymbol("Founders")
	vec := &xdr.ScVec{{Type: xdr.ScValTypeScvSymbol, Sym: &name}}
	key, err := xdr.MarshalBase64(xdr.LedgerKey{
		Type: xdr.LedgerEntryTypeContractData,
		ContractData: &xdr.LedgerKeyContractData{
			Contract:   at,
			Key:        xdr.ScVal{Type: xdr.ScValTypeScvVec, Vec: &vec},
			Durability: xdr.ContractDataDurabilityPersistent,
		},
	})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "getLedgerEntries",
		"params": map[string][]string{"keys": {key}}})
	if err != nil {
		return nil, err
	}
	ctx, end := context.WithTimeout(ctx, 20*time.Second)
	defer end()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url,
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("can't reach the network")
	}
	defer res.Body.Close()
	var got struct {
		Result struct {
			Entries []struct {
				XDR string `json:"xdr"`
			} `json:"entries"`
		} `json:"result"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&got)
	if err != nil || len(got.Result.Entries) != 1 {
		return nil, errors.New("the clan's founders cannot be read")
	}
	var data xdr.LedgerEntryData
	err = xdr.SafeUnmarshalBase64(got.Result.Entries[0].XDR, &data)
	if err != nil || data.ContractData == nil {
		return nil, errors.New("the clan's founders cannot be read")
	}
	list, ok := data.ContractData.Val.GetVec()
	if !ok || list == nil {
		return nil, errors.New("the clan's founders cannot be read")
	}
	var founders []string
	for _, v := range *list {
		a, ok := v.GetAddress()
		if !ok || a.ContractId == nil {
			continue
		}
		founders = append(founders, strkey.MustEncode(
			strkey.VersionByteContract, a.ContractId[:]))
	}
	return founders, nil
}
