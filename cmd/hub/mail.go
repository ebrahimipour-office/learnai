package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
	"learninghub/internal/i18n"
	"learninghub/internal/mailer"
	"learninghub/internal/store"
)

const smtpPasswordEnv = "LEARNINGHUB_SMTP_PASSWORD"

// postman writes the account emails in each user's language (T24.3, FR-34..42).
type postman struct {
	cfg  config.Config
	acc  *accounts.Store
	smtp mailer.Mailer
}

// newPostman returns nil when no SMTP server is configured.
func newPostman(cfg config.Config, acc *accounts.Store) (*postman, error) {
	c := cfg.Server.SMTP
	if c.Host == "" {
		return nil, nil
	}
	if err := checkOutsideBase(cfg, "server.smtp.password_file", c.PasswordFile); err != nil {
		return nil, err
	}
	pw := os.Getenv(smtpPasswordEnv)
	if pw == "" && c.PasswordFile != "" {
		b, err := os.ReadFile(c.PasswordFile)
		if err != nil {
			return nil, err
		}
		pw = strings.TrimSpace(string(b))
	}
	if c.User != "" && pw == "" {
		return nil, fmt.Errorf("server.smtp.user is set but there is no password (%s or server.smtp.password_file)", smtpPasswordEnv)
	}
	return &postman{cfg: cfg, acc: acc, smtp: mailer.Mailer{Host: c.Host, Port: c.Port, User: c.User, Password: pw, Sender: c.Sender}}, nil
}

// inviteLink is built from the configured origin, never from a request (FR-41).
func inviteLink(cfg config.Config, token string) string {
	return cfg.Server.PublicOrigin + "/invite/" + token
}

// mail is SecurityManager.Mail: it sends in the background, and a failure is only logged.
// shortcut: no retry queue, add one if operators see lost notices in the log.
func (p *postman) mail(userID int64, to, kind, token string) {
	go func() {
		if to == "" {
			var err error
			if to, err = p.acc.Email(userID); errors.Is(err, accounts.ErrNoUser) {
				return // disabled or deleted meanwhile
			} else if err != nil {
				slog.Error("Looking up a mail address failed", "user", userID, "error", err)
				return
			}
		}
		if err := p.send(userID, to, kind, token); err != nil {
			// The server's answer may repeat the address, which never goes to the log.
			slog.Error("Sending an email failed", "user", userID, "kind", kind, "error", strings.ReplaceAll(err.Error(), to, "<address>"))
		}
	}()
}

// send writes and delivers one email; its single link is where the user acts on it.
func (p *postman) send(userID int64, to, kind, token string) error {
	link := p.cfg.Server.PublicOrigin
	switch {
	case token != "":
		link = inviteLink(p.cfg, token)
	case kind == "password":
		link += "/login"
	case strings.HasPrefix(kind, "key_"):
		link += "/settings/ai"
	}
	lang := p.lang(userID)
	return p.smtp.Send(to, i18n.T(lang, "mail."+kind+".subject"), i18n.T(lang, "mail."+kind+".body", link))
}

// lang is the interface language the user picked, else the server's.
func (p *postman) lang(userID int64) string {
	cfg := p.cfg
	cfg.BaseDir = filepath.Join(cfg.BaseDir, "users", strconv.FormatInt(userID, 10))
	if db, err := store.OpenReadOnly(dbFile(cfg)); err == nil { // fails for a user who never signed in
		defer db.Close()
		var l string
		if db.Reader().QueryRow(`SELECT value FROM meta WHERE key = 'ui_language'`).Scan(&l) == nil && i18n.Valid(l) {
			return l
		}
	}
	return p.cfg.UILanguage
}

// runMail is `hub mail test <address>`: one message through the configured server, with the error if it fails.
func runMail(args []string) {
	die := func(err error) {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if len(args) < 2 || args[0] != "test" || strings.HasPrefix(args[1], "-") {
		die(errors.New("usage: hub mail test <address> [--config config.toml]"))
	}
	to := args[1]
	fs := flag.NewFlagSet("mail", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml")
	_ = fs.Parse(args[2:])
	cfg, err := loadConfig(*configPath)
	if err != nil {
		die(err)
	}
	if cfg.Mode != "server" {
		die(errors.New("email exists only in server mode (mode = \"server\" in config.toml)"))
	}
	p, err := newPostman(cfg, nil)
	if err != nil {
		die(err)
	}
	if p == nil {
		die(errors.New("server.smtp.host is not set in config.toml"))
	}
	if err := p.smtp.Send(to, "Learning Hub test", "Email from "+cfg.Server.PublicOrigin+" works.\n"); err != nil {
		die(err)
	}
	fmt.Println("Test message accepted by " + cfg.Server.SMTP.Host + " for " + to)
}
