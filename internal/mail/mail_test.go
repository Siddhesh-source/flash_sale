package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// server is an SMTP server that takes one message, over TLS only.
func server(t *testing.T, startTLS bool) (Sender, chan string) {
	t.Helper()
	borrowed := httptest.NewTLSServer(nil) // for its certificate
	t.Cleanup(borrowed.Close)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		in := bufio.NewScanner(conn)
		say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		say("220 ready")
		var message strings.Builder
		for in.Scan() {
			switch line := in.Text(); {
			case strings.HasPrefix(line, "EHLO") && startTLS:
				if _, secure := conn.(*tls.Conn); secure {
					say("250-hello\r\n250 AUTH PLAIN")
				} else {
					say("250-hello\r\n250 STARTTLS")
				}
			case strings.HasPrefix(line, "EHLO"):
				say("250-hello\r\n250 AUTH PLAIN")
			case line == "STARTTLS" && startTLS:
				say("220 go on")
				conn = tls.Server(conn, &tls.Config{Certificates: borrowed.TLS.Certificates})
				in = bufio.NewScanner(conn)
			case line == "DATA":
				say("354 go on")
				for in.Scan() && in.Text() != "." {
					message.WriteString(in.Text() + "\n")
				}
				say("250 taken")
				got <- message.String()
			case strings.HasPrefix(line, "AUTH"):
				say("235 welcome")
			default:
				message.WriteString(line + "\n")
				say("250 fine")
			}
		}
	}()
	pool := x509.NewCertPool()
	pool.AddCert(borrowed.Certificate())
	host, port, err := net.SplitHostPort(l.Addr().String())
	require.NoError(t, err)
	return Sender{Host: host, Port: port, User: "user", Password: "password", From: "Trains <trains@example.com>",
		tls: &tls.Config{RootCAs: pool, ServerName: "example.com"}}, got
}

func TestSend(t *testing.T) {
	s, got := server(t, true)
	require.NoError(t, s.Check())
	require.NoError(t, s.Send(t.Context(), "asha@example.com", "Your code is 123456", "One line.\n\nAnother."))
	message := <-got
	for _, part := range []string{"MAIL FROM:<trains@example.com>", "RCPT TO:<asha@example.com>", "Subject: Your code is 123456\n", "\n\nOne line.\n\nAnother.\n"} {
		assert.Contains(t, message, part)
	}
}

func TestSendRefusesToTalkInTheClear(t *testing.T) {
	s, _ := server(t, false)
	assert.Error(t, s.Send(t.Context(), "asha@example.com", "Code", "123456"))
}

func TestSendRefusesExtraHeaders(t *testing.T) {
	s := Sender{Host: "127.0.0.1", Port: "1", From: "trains@example.com"}
	assert.ErrorContains(t, s.Send(t.Context(), "a@b.c\r\nBcc: d@e.f", "Code", ""), "line break")
	assert.ErrorContains(t, s.Send(t.Context(), "a@b.c", "Code\nBcc: d@e.f", ""), "line break")
}

func TestSendGivesUpInTime(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0") // takes the call and says nothing
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	start := time.Now()
	assert.Error(t, Sender{Host: "127.0.0.1", Port: port, From: "trains@example.com"}.Send(ctx, "a@b.c", "Code", ""))
	assert.Less(t, time.Since(start), 2*time.Second)
}
