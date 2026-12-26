package main

import (
	"testing"

	"github.com/stellar/go/xdr"
)

func TestTheVoteNamesThisOwnerAndRelay(t *testing.T) {
	owner := doorClan
	who, _ := contractAddress(owner)
	sym := func(s string) xdr.ScVal {
		v := xdr.ScSymbol(s)
		return xdr.ScVal{Type: xdr.ScValTypeScvSymbol, Sym: &v}
	}
	name := xdr.ScString("r.example.org")
	m := &xdr.ScMap{
		{Key: sym("app"), Val: xdr.ScVal{Type: xdr.ScValTypeScvString,
			Str: &name}},
		{Key: sym("host"), Val: xdr.ScVal{Type: xdr.ScValTypeScvAddress,
			Address: &who}},
	}
	vec := &xdr.ScVec{{Type: xdr.ScValTypeScvMap, Map: &m}}
	list := xdr.ScVal{Type: xdr.ScValTypeScvVec, Vec: &vec}
	if ok, err := records(list, owner, "r.example.org"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := records(list, owner, "other.example.org"); ok {
		t.Fatal("another relay's vote was taken")
	}
}
