package main

// The members-only proof, as inl.one makes it: a copy of the check in
// app/modules/clanpass, asking the ledger's RPC without a client library.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/stellar/go/strkey"
	"github.com/stellar/go/xdr"
)

// proofLife is how long a proof may be used.
const proofLife = 10 * time.Minute

type proof struct {
	Clan        string `json:"clan"`
	Account     string `json:"account"`
	Destination string `json:"destination"`
	Expires     int64  `json:"expires"`
	// Entry is the signed approval, an authorization entry in base64
	Entry string `json:"entry"`
}

// ledger is what the door asks of the network. Nothing is ever sent.
type ledger interface {
	// allows runs `prove` with its approval and fails if the ledger would.
	allows(ctx context.Context, call xdr.InvokeContractArgs,
		approval xdr.SorobanAuthorizationEntry) error
	// member says whether the account is in the clan now.
	member(ctx context.Context, clan, account string) (bool, error)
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

// call is the clan's `prove` call that the proof approves: its fingerprint
// ties it to one clan, account, destination and end.
func (p proof) call() (xdr.InvokeContractArgs, error) {
	var call xdr.InvokeContractArgs
	clan, err := contractAddress(p.Clan)
	if err != nil {
		return call, errors.New("not a clan's address")
	}
	account, err := contractAddress(p.Account)
	if err != nil {
		return call, errors.New("not an account's address")
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "inl-clan-link|1|%s|%s|%d|%s",
		p.Clan, p.Account, p.Expires, p.Destination))
	what := xdr.ScBytes(sum[:])
	return xdr.InvokeContractArgs{
		ContractAddress: clan,
		FunctionName:    "prove",
		Args: []xdr.ScVal{
			{Type: xdr.ScValTypeScvAddress, Address: &account},
			{Type: xdr.ScValTypeScvBytes, Bytes: &what},
		},
	}, nil
}

// check lets through a proof that is for this clan and this address, has not
// ended, and that the ledger accepts.
func (p proof) check(ctx context.Context, l ledger, clan, destination string,
	now time.Time,
) error {
	switch {
	case p.Clan != clan:
		return errors.New("a proof for another clan")
	case p.Destination != destination:
		return errors.New("a proof for another address")
	case p.Expires <= now.Unix():
		return errors.New("the proof has ended")
	case p.Expires > now.Add(proofLife+time.Minute).Unix():
		return errors.New("the proof lasts too long")
	}
	call, err := p.call()
	if err != nil {
		return err
	}
	var entry xdr.SorobanAuthorizationEntry
	if err = xdr.SafeUnmarshalBase64(p.Entry, &entry); err != nil {
		return errors.New("unreadable approval")
	}
	if err = approves(entry, call); err != nil {
		return err
	}
	return l.allows(ctx, call, entry)
}

// approves says whether the entry is the account's signed approval of
// exactly this call. Without this an approval of another call, or none at
// all, could pass a ledger that did not ask for it.
func approves(entry xdr.SorobanAuthorizationEntry,
	call xdr.InvokeContractArgs,
) error {
	c := entry.Credentials.Address
	if entry.Credentials.Type !=
		xdr.SorobanCredentialsTypeSorobanCredentialsAddress || c == nil ||
		c.Signature.Type == xdr.ScValTypeScvVoid {
		return errors.New("not a signed approval of an account")
	}
	who, err := c.Address.String()
	account, _ := call.Args[0].GetAddress()
	want, _ := account.String()
	if err != nil || who != want {
		return errors.New("the approval is of another account")
	}
	asked, ok := entry.RootInvocation.Function.GetContractFn()
	if !ok || len(entry.RootInvocation.SubInvocations) != 0 {
		return errors.New("not an approval of one call")
	}
	a, errA := asked.MarshalBinary()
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
