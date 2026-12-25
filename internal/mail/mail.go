// Package mail sends short text messages through one SMTP account.
package mail

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"mime"
	"net"
	netmail "net/mail"
	"net/smtp"
	"strings"
	"time"
)

// Sender is an SMTP account. Port 465 speaks TLS from the start; any other port
// must offer STARTTLS, or nothing is sent.
type Sender struct {
	Host, Port, User, Password string
	From                       string // Name <address>

	tls *tls.Config // for tests
}

// Check reports settings that can never work.
func (s Sender) Check() error {
	if s.Host == "" || s.Port == "" || s.User == "" || s.Password == "" {
		return fmt.Errorf("SMTP_HOST, SMTP_PORT, SMTP_USER and SMTP_PASSWORD must all be set")
	}
	if _, err := netmail.ParseAddress(s.From); err != nil {
		return fmt.Errorf("EMAIL_FROM must be an address: %w", err)
	}
	return nil
}

// Send returns once the mail server has taken the message, or ctx ends.
func (s Sender) Send(ctx context.Context, to, subject, text string) error {
	from, err := netmail.ParseAddress(s.From)
	if err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	if strings.ContainsAny(to+subject, "\r\n") {
		return fmt.Errorf("send mail: line break in a header")
	}
	config := &tls.Config{ServerName: s.Host}
	if s.tls != nil {
		config = s.tls
	}
	var conn net.Conn
	if s.Port == "465" {
		conn, err = (&tls.Dialer{Config: config}).DialContext(ctx, "tcp", net.JoinHostPort(s.Host, s.Port))
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.Host, s.Port))
	}
	if err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// net/smtp knows no context, so closing the connection is what stops it.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	if s.Port != "465" {
		if err := c.StartTLS(config); err != nil {
			return fmt.Errorf("send mail: %w", err)
		}
	}
	if err := c.Auth(smtp.PlainAuth("", s.User, s.Password, s.Host)); err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	_, domain, _ := strings.Cut(from.Address, "@")
	message := fmt.Sprintf("From: %s\r\nTo: <%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nMIME-Version: 1.0\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\nAuto-Submitted: auto-generated\r\n\r\n%s\r\n",
		from, to, mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), rand.Text(), domain, strings.ReplaceAll(text, "\n", "\r\n"))
	if _, err := w.Write([]byte(message)); err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("send mail: %w", err)
	}
	_ = c.Quit() // the message is accepted already
	return nil
}
