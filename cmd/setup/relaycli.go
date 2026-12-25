package main

// The relay in one command, for a server: no settings page, no tunnel.

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
)

// relayArgs reads the command's flags as the settings of a relay.
func relayArgs(args []string) (Settings, error) {
	s := Settings{RunRelay: true}
	f := flag.NewFlagSet("setup relay", flag.ContinueOnError)
	f.StringVar(&s.RelayName, "name", "", "the name pointing to this server")
	f.StringVar(&s.RelayClans, "clan", "",
		"the clans served, comma separated")
	f.IntVar(&s.RelayPort, "port", 443, "where members reach the relay")
	f.StringVar(&s.DNSKey, "key", "",
		"the DNS provider's key, NAME=value; only for another port")
	f.StringVar(&s.DNSProvider, "dns", "cloudflare", "the DNS provider")
	if err := f.Parse(args); err != nil {
		return s, err
	}
	return s, s.check()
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
	parts, line, err := r.parts(ctx)
	if err != nil {
		return err
	}
	c := &computer{state: map[string]string{}}
	for _, p := range parts {
		go c.keep(ctx, p)
	}
	log.Printf("Your relay line, to paste on a computer's settings page:"+
		"\n\n%s\n", line)
	r.renew(ctx)
	<-ctx.Done()
	return nil
}
