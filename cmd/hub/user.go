package main

import (
	"bufio"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
)

// serverRunning reports whether something answers on the configured listen address.
func serverRunning(listen string) bool {
	c, err := net.DialTimeout("tcp", listen, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func accountsFile(cfg config.Config) string { return filepath.Join(cfg.BaseDir, "accounts.db") }

// runUser is the operator CLI of the server edition (T23.2, FR-6): hub user add|disable|enable|reset-password|admin|quota|list|delete.
func runUser(args []string) {
	fs := flag.NewFlagSet("user", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml")
	yes := fs.Bool("yes", false, "delete without asking")
	remove := fs.Bool("remove", false, "admin: take the flag away")
	// The subcommand comes first, flags may follow it: hub user add a@x.org --config c.toml
	sub, rest := "", args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, rest = args[0], args[1:]
	}
	var email string
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		email, rest = rest[0], rest[1:]
	}
	var mb string // hub user quota <email> <MB>
	if sub == "quota" && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		mb, rest = rest[0], rest[1:]
	}
	_ = fs.Parse(rest)
	die := func(err error) {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	cfg, err := loadConfig(*configPath)
	if err != nil {
		die(err)
	}
	if cfg.Mode != "server" {
		die(fmt.Errorf("accounts exist only in server mode (mode = \"server\" in config.toml)"))
	}
	if sub != "list" && sub != "rotate-master-key" && email == "" {
		die(fmt.Errorf("usage: hub user add|disable|enable|reset-password|delete <email> | hub user admin <email> [--remove] | hub user quota <email> <MB> | hub user list"))
	}
	st, err := openAccounts(cfg, sub == "rotate-master-key")
	if err != nil {
		die(err)
	}
	defer st.Close()
	// link emails the link when SMTP is set up; without it, or when sending fails, the operator passes it on.
	link := func(kind, t string) {
		post, err := newPostman(cfg, st)
		if err == nil && post != nil {
			id, _ := st.InviteUser(t) // picks the user's language
			if err = post.send(id, email, kind, t); err == nil {
				fmt.Printf("Link sent to %s (valid %d days).\n", email, int(accounts.InviteTTL.Hours()/24))
				return
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "Warning: the email was not sent:", err)
		}
		fmt.Printf("One-time link (valid %d days): %s\n", int(accounts.InviteTTL.Hours()/24), inviteLink(cfg, t))
	}
	switch sub {
	case "add":
		t, err := st.AddUser(email, highestUserDir(cfg.BaseDir))
		if err != nil {
			die(err)
		}
		link("invite", t)
	case "reset-password":
		t, err := st.ResetPassword(email)
		if err != nil {
			die(err)
		}
		link("operator_reset", t)
	case "rotate-master-key":
		// The new key comes from the file named in `email` position: hub user rotate-master-key <new-key-file>
		if email == "" {
			die(fmt.Errorf("usage: hub user rotate-master-key <new-key-file> (current key from %s or server.master_key_file); afterwards point both at the new key", masterKeyEnv))
		}
		if serverRunning(cfg.Listen) { // it keeps the old key in memory and would seal new keys with it (CR-102)
			die(fmt.Errorf("hub is running on %s: stop the server first, then rotate the key", cfg.Listen))
		}
		raw, err := os.ReadFile(email)
		if err != nil {
			die(err)
		}
		next, err := accounts.ParseMasterKey(string(raw))
		if err != nil {
			die(err)
		}
		n, err := st.RotateMasterKey(next)
		if err != nil {
			die(err)
		}
		fmt.Printf("Re-encrypted %d key(s). Switch %s or server.master_key_file to the new key before starting hub.\n", n, masterKeyEnv)
	case "disable", "enable":
		if err := st.SetDisabled(email, sub == "disable"); err != nil {
			die(err)
		}
	case "admin":
		if err := st.SetAdmin(email, !*remove); err != nil {
			die(err)
		}
	case "quota":
		n, err := strconv.ParseInt(mb, 10, 64)
		if err != nil || n < 0 || n > 1<<30 {
			die(fmt.Errorf("usage: hub user quota <email> <MB> (0 = server.disk_quota_mb again)"))
		}
		if err := st.SetQuota(email, n); err != nil {
			die(err)
		}
	case "delete":
		if !*yes {
			fmt.Printf("Delete %s and all their sessions? Type the email to confirm: ", email)
			ans, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if !strings.EqualFold(strings.TrimSpace(ans), email) {
				die(fmt.Errorf("not confirmed"))
			}
		}
		if _, err := st.Delete(email); err != nil {
			die(err)
		}
		fmt.Println("Account deleted. The running server (or the next start) closes the user's jobs and database, then removes their folder.")
	case "list":
		us, err := st.List()
		if err != nil {
			die(err)
		}
		for _, u := range us {
			admin := ""
			if u.Admin {
				admin = "\tadmin"
			}
			fmt.Printf("%d\t%s\t%s\t%s%s\n", u.ID, u.Email, u.Status(), u.Created.Format("2006-01-02"), admin)
		}
	default:
		die(fmt.Errorf("usage: hub user add|disable|enable|reset-password|admin|quota|list|delete"))
	}
}
