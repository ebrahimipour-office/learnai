package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
	"learninghub/internal/fsx"
	"learninghub/internal/store"
)

// check is one line of `hub doctor` in server mode; Err "" = passed.
type check struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Err  string `json:"error"`
}

// serverChecks tests what runServe needs in server mode beyond a writable base_dir, changing nothing (CR-132).
// Keep it in step with runServe: a passing doctor means that serve starts, a busy port aside.
func serverChecks(cfg config.Config) []check {
	var out []check
	add := func(name string, err error) {
		c := check{Name: name, OK: err == nil}
		if err != nil {
			c.Err = err.Error()
		}
		out = append(out, c)
	}
	// Folders the server made earlier; one made by root would stop the service user.
	add("app folder", probeAppDirs(cfg.BaseDir))

	err := checkOutsideBase(cfg, "server.master_key_file", cfg.Server.MasterKeyFile)
	if err == nil {
		_, err = accounts.LoadMasterKey(os.Getenv(masterKeyEnv), cfg.Server.MasterKeyFile)
	}
	add("master key", err)
	add("accounts.db", checkDBFile(accountsFile(cfg), accounts.SchemaVersion()))
	add("guest database", checkDBFile(filepath.Join(cfg.BaseDir, ".app", "guest", "app.db"), store.SchemaVersion()))
	_, err = newPostman(cfg, nil)
	add("email settings", err)
	return out
}

func probeAppDirs(base string) error {
	root, err := fsx.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, d := range []string{".app", ".app/guest"} {
		if _, err := os.Stat(filepath.Join(base, d)); errors.Is(err, fs.ErrNotExist) {
			continue // serve makes it
		}
		if err := probeWrite(root, d+"/"); err != nil {
			return err
		}
	}
	return nil
}

// checkDBFile reports a database that serve could not open; a missing one is fine, serve creates it.
func checkDBFile(path string, known int) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) // no O_CREATE; serve needs to write
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	f.Close()
	v, err := store.FileVersion(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if v > known {
		return fmt.Errorf("%s has schema v%d, newer than this hub (v%d); use a newer hub", path, v, known)
	}
	return nil
}
