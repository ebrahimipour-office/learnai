package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"learninghub/internal/accounts"
	"learninghub/internal/ai"
	"learninghub/internal/ai/anthropicapi"
	"learninghub/internal/config"
	"learninghub/internal/httpserver"
	"learninghub/internal/jobs"
)

const masterKeyEnv = "LEARNINGHUB_MASTER_KEY"

// openAccounts opens accounts.db and loads the master key. Without one the store still opens (the
// CLI needs that to add users) and every key operation fails with ErrNoMasterKey; serve requires it.
func openAccounts(cfg config.Config, requireKey bool) (*accounts.Store, error) {
	st, err := accounts.Open(accountsFile(cfg))
	if err != nil {
		return nil, err
	}
	k, err := accounts.LoadMasterKey(os.Getenv(masterKeyEnv), cfg.Server.MasterKeyFile)
	if err == nil {
		err = st.SetMasterKey(k)
	}
	if err != nil && (requireKey || err != accounts.ErrNoMasterKey) {
		st.Close()
		return nil, err
	}
	return st, nil
}

// checkOutsideBase refuses a secret file inside the data folder: backups would carry it (PRD 5.7). "" is fine.
func checkOutsideBase(cfg config.Config, key, f string) error {
	if f == "" {
		return nil
	}
	base, err1 := filepath.Abs(cfg.BaseDir)
	abs, err2 := filepath.Abs(f)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("%s %q: bad path", key, f)
	}
	if rel, err := filepath.Rel(base, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return fmt.Errorf("%s must be outside base_dir (%s)", key, cfg.BaseDir)
	}
	return nil
}

// keyring is one user's AI key: the encrypted row in accounts.db and the key the tenant's adapter holds.
// Replacing or deleting it takes effect on the next request (T23.4).
type keyring struct {
	acc    *accounts.Store
	uid    int64
	api    *anthropicapi.Adapter
	runner *jobs.Runner
	mail   func(userID int64, to, kind, token string) // nil = no SMTP

	mu  sync.Mutex // held over a change of the saved key and the adapter's key, and over marking it invalid
	cur string     // the key in use; a late 401 for an earlier one is ignored (CR-144)
}

// newKeyring loads the saved key into api and wires the 401/403 handling.
func newKeyring(sm *httpserver.SecurityManager, uid int64, api *anthropicapi.Adapter, runner *jobs.Runner) *keyring {
	acc := sm.Accounts
	k := &keyring{acc: acc, uid: uid, api: api, runner: runner, mail: sm.Mail}
	key, err := acc.Key(uid)
	if err != nil && err != accounts.ErrNoKey {
		slog.Error("Loading the user's API key failed", "user", uid, "error", err)
	}
	k.cur = key
	api.SetKey(key) // "" when none: the host's environment key must never serve a user
	api.OnAuthRejected(func(refused string) {
		first, err := k.reject(refused)
		if err != nil {
			slog.Error("Marking the API key invalid failed", "user", uid, "error", err)
		} else if first {
			k.notify("key_invalid")
		}
	})
	return k
}

// reject marks the saved key invalid if it is the refused one; first is false when nothing changed.
func (k *keyring) reject(refused string) (first bool, err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if refused != k.cur {
		return false, nil
	}
	return k.acc.MarkKeyInvalid(k.uid)
}

// change runs save and switches the adapter to key, with no 401 handled in between.
func (k *keyring) change(key string, save func() error) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := save(); err != nil {
		return err
	}
	k.cur = key
	k.api.SetKey(key)
	return nil
}

func (k *keyring) notify(kind string) {
	if k.mail != nil {
		k.mail(k.uid, "", kind, "")
	}
}

func (k *keyring) Info() (accounts.APIKey, bool) {
	info, ok, err := k.acc.KeyInfo(k.uid)
	if err != nil {
		slog.Error("Reading API key info failed", "user", k.uid, "error", err)
		return info, false
	}
	return info, ok
}

// missing is the queue gate: no key or a rejected one leaves jobs queued (FR-12).
func (k *keyring) missing(context.Context) bool {
	info, ok := k.Info()
	return !ok || info.Invalid
}

func (k *keyring) Save(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return ai.ErrAuthRequired
	}
	probe := anthropicapi.New(anthropicapi.Config{})
	probe.SetKey(key) // never the host's ANTHROPIC_API_KEY (CR-96)
	if _, err := probe.Probe(ctx); err != nil {
		return err
	}
	_, replaced := k.Info()
	if err := k.change(key, func() error { return k.acc.SaveKey(k.uid, key) }); err != nil {
		return err
	}
	if replaced {
		k.notify("key_replaced")
	}
	return nil
}

func (k *keyring) Delete(ctx context.Context) error {
	if err := k.change("", func() error { return k.acc.DeleteKey(k.uid) }); err != nil {
		return err
	}
	n, err := k.runner.CancelAllQueued(ctx, "key_removed", "The API key was deleted.")
	if n > 0 {
		slog.Info("Canceled queued jobs after key deletion", "user", k.uid, "count", n)
	}
	return err
}
