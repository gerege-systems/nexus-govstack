package main

import (
	"bufio"
	"fmt"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
)

// relay is a mail relay for tests. An address that begins with "gone" is
// refused for good, and while busy is set everything is told to wait.
type relay struct {
	mu   sync.Mutex
	busy bool
	got  []delivered
}

type delivered struct {
	to   []string
	text string
}

func (r *relay) setBusy(busy bool) { r.mu.Lock(); r.busy = busy; r.mu.Unlock() }

func (r *relay) mail() []delivered {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]delivered{}, r.got...)
}

func (d delivered) parse(t *testing.T) *mail.Message {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(d.text))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// startRelay returns the relay and its SMTP_URL.
func startRelay(t *testing.T) (*relay, string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	r := &relay{}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go r.serve(conn)
		}
	}()
	return r, "smtp://" + l.Addr().String() + "?tls=off"
}

func (r *relay) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	in := bufio.NewReader(conn)
	say := func(line string) { _, _ = fmt.Fprint(conn, line+"\r\n") }
	say("220 relay")
	var d delivered
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		r.mu.Lock()
		busy := r.busy
		r.mu.Unlock()
		switch verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0]); {
		case verb == "EHLO" || verb == "HELO":
			say("250 relay")
		case verb == "MAIL" && busy:
			say("451 try later")
		case verb == "MAIL":
			d = delivered{}
			say("250 ok")
		case verb == "RCPT":
			address := line[strings.Index(line, "<")+1 : strings.Index(line, ">")]
			if strings.HasPrefix(address, "gone") {
				say("550 no such mailbox " + address)
				continue
			}
			d.to = append(d.to, address)
			say("250 ok")
		case verb == "DATA":
			say("354 go on")
			for {
				text, err := in.ReadString('\n')
				if err != nil {
					return
				}
				if text == ".\r\n" {
					break
				}
				d.text += strings.TrimPrefix(text, ".")
			}
			r.mu.Lock()
			r.got = append(r.got, d)
			r.mu.Unlock()
			say("250 queued")
		case verb == "QUIT":
			say("221 bye")
			return
		default:
			say("500 what")
		}
	}
}
