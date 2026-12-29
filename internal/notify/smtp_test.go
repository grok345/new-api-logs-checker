package notify

import (
	"bufio"
	"net"
	"strings"
	"testing"
)

// fakeSMTP accepts one plain-text session and returns the DATA payload.
func fakeSMTP(t *testing.T) (addr string, got chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got = make(chan string, 1)
	go func() {
		defer ln.Close()
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		w := func(s string) { c.Write([]byte(s + "\r\n")) }
		w("220 fake ESMTP")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					w("250 queued")
					got <- data.String()
					continue
				}
				data.WriteString(line)
				continue
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				w("250-fake")
				w("250 8BITMIME")
			case strings.HasPrefix(cmd, "MAIL FROM"), strings.HasPrefix(cmd, "RCPT TO"):
				w("250 ok")
			case cmd == "DATA":
				inData = true
				w("354 go ahead")
			case cmd == "QUIT":
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	return ln.Addr().String(), got
}

func TestSendEmailPlain(t *testing.T) {
	addr, got := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	p := 0
	for _, c := range port {
		p = p*10 + int(c-'0')
	}
	err := SendEmail(SMTPConfig{Host: host, Port: p, Security: "none", From: "bot@example.com", FromName: "巡检"},
		Email{To: []string{"ops@example.com"}, Subject: "日报", HTML: "<p>hello</p>"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	msg := <-got
	if !strings.Contains(msg, "To: ops@example.com") || !strings.Contains(msg, "Content-Type: text/html") {
		t.Fatalf("unexpected message:\n%s", msg)
	}
}

func TestSendEmailValidation(t *testing.T) {
	if err := SendEmail(SMTPConfig{}, Email{To: []string{"a@b.c"}}, 1); err == nil {
		t.Fatal("expected error for missing SMTP config")
	}
	if err := SendEmail(SMTPConfig{Host: "h", Port: 1, From: "x@y.z"}, Email{To: []string{"not an address"}}, 1); err == nil {
		t.Fatal("expected error for bad recipient")
	}
}
