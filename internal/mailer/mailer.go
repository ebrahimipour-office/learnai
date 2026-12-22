// Package mailer sends plain-text emails through the operator's SMTP server, over TLS only (FR-34).
package mailer

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

const timeout = 30 * time.Second // for a whole delivery

type Mailer struct {
	Host           string
	Port           int
	User, Password string // User "" = no authentication
	Sender         string
	TLS            *tls.Config // nil = system roots; tests set their own
}

// Send delivers one message. Port 465 is TLS from the start; any other port must offer STARTTLS.
// shortcut: PLAIN authentication only, add LOGIN when an operator's server offers nothing else.
func (m *Mailer) Send(to, subject, body string) error {
	from, err := mail.ParseAddress(m.Sender)
	if err != nil {
		return fmt.Errorf("sender: %w", err)
	}
	if strings.ContainsAny(to+subject, "\r\n") {
		return errors.New("line break in a mail header")
	}
	msg, err := message(from, to, subject, body)
	if err != nil {
		return err
	}

	tc := &tls.Config{}
	if m.TLS != nil {
		tc = m.TLS.Clone()
	}
	tc.ServerName = m.Host
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(m.Host, strconv.Itoa(m.Port)), timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	if m.Port == 465 {
		conn = tls.Client(conn, tc)
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		return err
	}
	if m.Port != 465 {
		if err := c.StartTLS(tc); err != nil { // also when the server does not offer it
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}
	if m.User != "" {
		if err := c.Auth(smtp.PlainAuth("", m.User, m.Password, m.Host)); err != nil {
			return fmt.Errorf("authentication: %w", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil { // the server's answer: accepted or not
		return err
	}
	_ = c.Quit()
	return nil
}

func message(from *mail.Address, to, subject, body string) ([]byte, error) {
	_, domain, _ := strings.Cut(from.Address, "@")
	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", from.String()}, {"To", (&mail.Address{Address: to}).String()},
		{"Subject", mime.BEncoding.Encode("utf-8", subject)},
		{"Date", time.Now().Format(time.RFC1123Z)}, {"Message-ID", "<" + rand.Text() + "@" + domain + ">"},
		{"Auto-Submitted", "auto-generated"}, {"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"}, {"Content-Transfer-Encoding", "quoted-printable"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	q := quotedprintable.NewWriter(&b)
	if _, err := q.Write([]byte(body)); err != nil {
		return nil, err
	}
	if err := q.Close(); err != nil { // flushes the last line
		return nil, err
	}
	return b.Bytes(), nil
}
