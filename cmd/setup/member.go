package main

// The proof a members-only link brings: the member's own approval of
// membership, made for one address. A copy of app/modules/clanpass. No other
// service's signature is needed: the ledger checks it.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/stellar/go/xdr"
)

type memberProof struct {
	Clan        string `json:"clan"`
	Account     string `json:"account"`
	Destination string `json:"destination"`
	Expires     int64  `json:"expires"`
	Entry       string `json:"entry"`
}

// readProof reads what follows #member= in the address.
func readProof(text string) (memberProof, error) {
	var p memberProof
	text = strings.NewReplacer("+", "-", "/", "_").Replace(
		strings.TrimRight(strings.TrimSpace(text), "="))
	b, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || json.Unmarshal(b, &p) != nil {
		return p, errors.New("not a proof")
	}
	return p, nil
}

// call is the clan's prove call the proof approves; it fails for an account
// that is not a member.
func (p memberProof) call() (xdr.InvokeContractArgs, error) {
	var call xdr.InvokeContractArgs
	clan, err := contractAddress(p.Clan)
	if err != nil {
		return call, err
	}
	account, err := contractAddress(p.Account)
	if err != nil {
		return call, err
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "inl-clan-link|1|%s|%s|%d|%s",
		p.Clan, p.Account, p.Expires, p.Destination))
	what := xdr.ScBytes(sum[:])
	return xdr.InvokeContractArgs{ContractAddress: clan,
		FunctionName: "prove", Args: []xdr.ScVal{
			{Type: xdr.ScValTypeScvAddress, Address: &account},
			{Type: xdr.ScValTypeScvBytes, Bytes: &what},
		}}, nil
}

func (p memberProof) check(ctx context.Context, l ledger,
	destination string, now time.Time,
) error {
	switch {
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
	if err = approves(entry, p.Account, call); err != nil {
		return err
	}
	return l.allows(ctx, call, entry)
}
