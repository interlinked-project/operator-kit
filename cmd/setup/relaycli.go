package main

// The relay in one command, for a server: no settings page, no tunnel.

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// relayArgs reads the command's flags as the settings of a relay.
func relayArgs(args []string) (Settings, error) {
	s := Settings{RunRelay: true}
	f := flag.NewFlagSet("setup relay", flag.ContinueOnError)
	f.StringVar(&s.RelayName, "name", "", "the name pointing to this server")
	f.StringVar(&s.RelayClans, "clan", "",
		"the clans served, comma separated")
	f.StringVar(&s.RelayOwner, "owner", "",
		"the account that may change the clans served, without a restart")
	f.IntVar(&s.RelayPort, "port", relayPort, "where members reach the relay")
	if err := f.Parse(args); err != nil {
		return s, err
	}
	return s, s.check()
}

// longer is the wait after a failed try that waited this long.
func longer(wait time.Duration) time.Duration {
	return min(2*wait, time.Hour)
}

// relayServe runs the relay until it is stopped.
func relayServe(args []string) error {
	s, err := relayArgs(args)
	if err != nil {
		return err
	}
	r, err := relayKit(or("KIT_DATA", "/data"), s)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	if r.owner != "" && hasCalls() {
		if err = r.follows(); err != nil {
			return err
		}
	}
	// waiting here, not ending: a restart would ask for the certificate
	// again at once, and the authority soon refuses for an hour
	var parts []part
	var line string
	for wait := time.Minute; ; wait = longer(wait) {
		try, give := context.WithCancel(ctx)
		defer give()
		if parts, line, err = r.parts(try); err == nil {
			break
		}
		give()
		log.Printf("%v; trying again in %v", err, wait)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
	c := &computer{state: map[string]string{}}
	if r.live != nil {
		go r.follow(ctx, parts, c.keep)
	} else {
		for _, p := range parts {
			go c.keep(ctx, p)
		}
	}
	log.Printf("Your relay line, to paste on a computer's settings page:"+
		"\n\n%s\n", line)
	// one vote makes it known to the clan's computers
	me, err := newComputer(r.data, "")
	if err != nil {
		return err
	}
	for _, clan := range strings.Split(r.clans, ",") {
		log.Printf("To add this relay to the clan %s, open:\n%s\n", clan,
			addLink(clan, me.payer.Address(), r.url()))
	}
	r.renew(ctx)
	<-ctx.Done()
	return nil
}
