package notification

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeSMTP speaks just enough SMTP, without TLS, to check what is sent.
type fakeSMTP struct {
	mu   sync.Mutex
	data string
	rcpt string // reply to RCPT TO
	auth string // reply to AUTH; when set, the server offers AUTH PLAIN
}

func (f *fakeSMTP) start(t *testing.T) (string, int) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	n, _ := strconv.Atoi(port)
	return host, n
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	say("220 fake")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		switch cmd := strings.ToUpper(line); {
		case strings.HasPrefix(cmd, "EHLO") && f.auth != "":
			say("250-fake")
			say("250 AUTH PLAIN")
		case strings.HasPrefix(cmd, "AUTH"):
			say(f.auth)
		case strings.HasPrefix(cmd, "RCPT"):
			say(f.rcpt)
		case strings.HasPrefix(cmd, "DATA"):
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.data = b.String()
			f.mu.Unlock()
			say("250 ok")
		case strings.HasPrefix(cmd, "QUIT"):
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func send(t *testing.T, rcptReply string, plaintext bool) (*fakeSMTP, error) {
	t.Helper()
	f := &fakeSMTP{rcpt: rcptReply}
	host, port := f.start(t)
	m := NewSMTP(SMTPOptions{Host: host, Port: port, From: "venue@example.test"})
	m.allowPlaintext = plaintext
	return f, m.Send(context.Background(), Message{To: "dewi@example.test", Subject: "Hello", HTML: "<p>rich</p>", Text: "plain"})
}

func TestSMTPSendsBothBodiesWithTheVenueName(t *testing.T) {
	f, err := send(t, "250 ok", true)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, want := range []string{`"Lobby Padel" <venue@example.test>`, "Subject: Hello", "dewi@example.test", "plain", "<p>rich</p>"} {
		if !strings.Contains(f.data, want) {
			t.Errorf("message lacks %q:\n%s", want, f.data)
		}
	}
}

func TestSMTPClassifiesRejectedRecipients(t *testing.T) {
	_, err := send(t, "550 5.1.1 no such user", true)
	if !errors.Is(err, ErrPermanent) {
		t.Errorf("550 must be permanent: %v", err)
	}
	_, err = send(t, "451 4.3.0 try later", true)
	if err == nil || errors.Is(err, ErrPermanent) {
		t.Errorf("451 must be retried: %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "dewi@") {
		t.Errorf("errors must not carry the address: %v", err)
	}
}

func TestSMTPRefusesAServerWithoutTLS(t *testing.T) {
	f, err := send(t, "250 ok", false)
	if err == nil || f.data != "" {
		t.Errorf("mail must never go out in plain text: %v", err)
	}
}

// The error must say which step failed, without echoing the server's words,
// which can name the account.
func TestSMTPSaysWhenTheLoginIsRejected(t *testing.T) {
	f := &fakeSMTP{rcpt: "250 ok", auth: "535 5.7.8 bad credentials for venue@example.test"}
	host, port := f.start(t)
	m := NewSMTP(SMTPOptions{Host: host, Port: port, From: "venue@example.test", Username: "venue@example.test", Password: "wrong"})
	m.allowPlaintext = true
	err := m.Send(context.Background(), Message{To: "dewi@example.test", Subject: "s", Text: "t", HTML: "h"})
	if err == nil || !strings.Contains(err.Error(), "SMTP 535") || strings.Contains(err.Error(), "venue@") || errors.Is(err, ErrPermanent) {
		t.Errorf("err = %v", err)
	}
}
