package main

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"learninghub/internal/accounts"
	"learninghub/internal/store"
)

// treeOf lists every path under dir.
func treeOf(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	if err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		out = append(out, p)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// CR-132: in server mode `hub doctor` checks what `hub serve` needs, not the host's AI key, and leaves no file.
func TestDoctorServerMode(t *testing.T) {
	if os.Getenv("HUB_TEST_DOCTOR_SERVER") == "1" {
		os.Args = append([]string{"hub", "doctor", "--config", os.Getenv("HUB_TEST_CONFIG")}, strings.Fields(os.Getenv("HUB_TEST_ARGS"))...)
		main()
		os.Exit(0)
	}
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	write := func(t *testing.T, path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	newer := func(t *testing.T, path string, known int) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", known+1)); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, base string) (toml string) // extra keys of [server]
		env   string
		args  string
		want  string // "" = ready
	}{
		{name: "no database yet", env: key},
		{name: "key file and existing accounts.db", setup: func(t *testing.T, base string) string {
			st, err := accounts.Open(filepath.Join(base, "accounts.db"))
			if err != nil {
				t.Fatal(err)
			}
			st.Close()
			f := filepath.Join(filepath.Dir(base), "master.key")
			write(t, f, key+"\n")
			return "master_key_file = '" + f + "'\n"
		}},
		{name: "no key", want: "no master key"},
		{name: "bad key", env: "short", want: "32 bytes in base64"},
		{name: "key inside base_dir", env: key, setup: func(t *testing.T, base string) string {
			f := filepath.Join(base, "master.key")
			write(t, f, key)
			return "master_key_file = '" + f + "'\n"
		}, want: "must be outside base_dir"},
		{name: "newer accounts.db", env: key, setup: func(t *testing.T, base string) string {
			newer(t, filepath.Join(base, "accounts.db"), accounts.SchemaVersion())
			return ""
		}, want: "[FAIL] accounts.db: "},
		{name: "newer guest database", env: key, setup: func(t *testing.T, base string) string {
			p := filepath.Join(base, ".app", "guest", "app.db")
			write(t, p, "")
			newer(t, p, store.SchemaVersion())
			return ""
		}, want: "[FAIL] guest database: "},
		{name: "not a database", env: key, setup: func(t *testing.T, base string) string {
			write(t, filepath.Join(base, "accounts.db"), strings.Repeat("no database ", 100))
			return ""
		}, want: "[FAIL] accounts.db: "},
		{name: "smtp user without password", env: key, setup: func(t *testing.T, base string) string {
			return "[server.smtp]\nhost = 'smtp.example.com'\nuser = 'u'\nsender = 'hub@example.com'\n"
		}, want: "[FAIL] email settings: "},
		{name: "live", env: key, args: "--live", want: "--live works only in local mode"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			base := filepath.Join(dir, "data")
			if err := os.MkdirAll(base, 0o700); err != nil {
				t.Fatal(err)
			}
			extra := ""
			if c.setup != nil {
				extra = c.setup(t, base)
			}
			cfg := filepath.Join(dir, "config.toml")
			write(t, cfg, "mode = 'server'\nbase_dir = '"+base+"'\n[server]\npublic_origin = 'https://hub.example.org'\n"+extra)
			before := treeOf(t, dir)
			run := func(args string) (string, error) {
				cmd := exec.Command(os.Args[0], "-test.run=^TestDoctorServerMode$")
				cmd.Env = append(os.Environ(), "HUB_TEST_DOCTOR_SERVER=1", "HUB_TEST_CONFIG="+cfg, "HUB_TEST_ARGS="+args,
					masterKeyEnv+"="+c.env, smtpPasswordEnv+"=", "ANTHROPIC_API_KEY=")
				out, err := cmd.Output()
				if ee, ok := err.(*exec.ExitError); ok {
					out = append(out, ee.Stderr...)
				}
				return string(out), err
			}
			out, err := run(c.args)
			if c.want == "" && (err != nil || !strings.Contains(out, "[OK] ready")) {
				t.Errorf("want ready, got %v\n%s", err, out)
			}
			if c.want != "" && (err == nil || !strings.Contains(out, c.want) || strings.Contains(out, "[OK] ready")) {
				t.Errorf("want a failure with %q, got %v\n%s", c.want, err, out)
			}
			if c.args == "" {
				out, _ = run("--json")
				var res struct {
					OK       bool   `json:"ok"`
					Mode     string `json:"mode"`
					Writable bool   `json:"base_dir_writable"`
					Checks   []check
				}
				if err := json.NewDecoder(strings.NewReader(out)).Decode(&res); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				bad := slices.IndexFunc(res.Checks, func(c check) bool { return !c.OK && c.Err != "" })
				if res.OK != (c.want == "") || res.OK != (bad < 0) || res.Mode != "server" || !res.Writable || len(res.Checks) == 0 {
					t.Errorf("json: %s", out)
				}
			}
			if after := treeOf(t, dir); !slices.Equal(before, after) {
				t.Errorf("doctor changed the files\nbefore: %q\nafter: %q", before, after)
			}
		})
	}
}
