package main

// The relay proves its name itself, with no DNS provider's key: the zone
// _acme-challenge.<name> is delegated to the relay (one NS record), and it
// answers the certificate authority's question on port 53.

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// challengeHook is what the certificate program runs to set and remove the
// record: it keeps the value in the file the DNS answers come from.
func challengeHook(args []string, file string) error {
	if file == "" || len(args) != 3 {
		return errors.New("present|cleanup fqdn value")
	}
	if args[0] == "cleanup" {
		return os.Remove(file)
	}
	return write(file, args[2])
}

type selfDNS struct{ name, file string }

// answer replies to one query about the delegated zone.
func (d selfDNS) answer(query []byte) ([]byte, error) {
	var p dnsmessage.Parser
	head, err := p.Start(query)
	if err != nil {
		return nil, err
	}
	q, err := p.Question()
	if err != nil || head.Response {
		return nil, errors.New("not a question")
	}
	zone := "_acme-challenge." + d.name + "."
	ours := strings.EqualFold(q.Name.String(), zone)
	out := dnsmessage.Header{ID: head.ID, Response: true,
		Authoritative: ours, RecursionDesired: head.RecursionDesired}
	if !ours {
		out.RCode = dnsmessage.RCodeRefused
	}
	b := dnsmessage.NewBuilder(nil, out)
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	// the name goes back exactly as asked: its letters' case is checked
	if err := b.Question(q); err != nil {
		return nil, err
	}
	if !ours {
		return b.Finish()
	}
	host, err := dnsmessage.NewName(d.name + ".")
	if err != nil {
		return nil, err
	}
	rr := dnsmessage.ResourceHeader{Name: q.Name,
		Class: dnsmessage.ClassINET, TTL: 1}
	soa := dnsmessage.SOAResource{NS: host, MBox: host, Serial: 1,
		Refresh: 60, Retry: 60, Expire: 60, MinTTL: 1}
	value, _ := os.ReadFile(d.file)
	if err := b.StartAnswers(); err != nil {
		return nil, err
	}
	none := false
	switch {
	case q.Type == dnsmessage.TypeTXT && len(value) > 0:
		err = b.TXTResource(rr, dnsmessage.TXTResource{
			TXT: []string{string(value)}})
	case q.Type == dnsmessage.TypeNS:
		err = b.NSResource(rr, dnsmessage.NSResource{NS: host})
	case q.Type == dnsmessage.TypeSOA:
		err = b.SOAResource(rr, soa)
	default:
		none = true
	}
	if err != nil {
		return nil, err
	}
	if none {
		if err := b.StartAuthorities(); err != nil {
			return nil, err
		}
		if err := b.SOAResource(rr, soa); err != nil {
			return nil, err
		}
	}
	return b.Finish()
}

// listen answers on addr, over UDP and TCP, until ctx ends.
func (d selfDNS) listen(ctx context.Context, addr string) (string, error) {
	udp, err := net.ListenPacket("udp", addr)
	// a restart may ask before the last run has let the port go
	for i := 0; err != nil && i < 10; i++ {
		time.Sleep(200 * time.Millisecond)
		udp, err = net.ListenPacket("udp", addr)
	}
	if err != nil {
		return "", err
	}
	at := udp.LocalAddr().String()
	tcp, err := net.Listen("tcp", at)
	if err != nil {
		udp.Close()
		return "", err
	}
	context.AfterFunc(ctx, func() { udp.Close(); tcp.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := udp.ReadFrom(buf)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if out, bad := d.answer(buf[:n]); err == nil && bad == nil {
				udp.WriteTo(out, from)
			}
		}
	}()
	go func() {
		for {
			conn, err := tcp.Accept()
			if err != nil {
				return
			}
			go d.serveTCP(conn)
		}
	}()
	return at, nil
}

// serveTCP answers one question; each message has its length before it.
func (d selfDNS) serveTCP(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	var size [2]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return
	}
	query := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(conn, query); err != nil {
		return
	}
	if out, err := d.answer(query); err == nil {
		conn.Write(binary.BigEndian.AppendUint16(nil, uint16(len(out))))
		conn.Write(out)
	}
}
