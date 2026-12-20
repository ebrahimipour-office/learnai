package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
)

func accountsFile(cfg config.Config) string { return filepath.Join(cfg.BaseDir, "accounts.db") }

// runUser is the operator CLI of the server edition (T23.2, FR-6): hub user add|disable|enable|reset-password|list|delete.
func runUser(args []string) {
	fs := flag.NewFlagSet("user", flag.ExitOnError)
	configPath := fs.String("config", "", "Path to config.toml")
	yes := fs.Bool("yes", false, "delete without asking")
	// The subcommand comes first, flags may follow it: hub user add a@x.org --config c.toml
	sub, rest := "", args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, rest = args[0], args[1:]
	}
	var email string
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		email, rest = rest[0], rest[1:]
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
	if sub != "list" && email == "" {
		die(fmt.Errorf("usage: hub user add|disable|enable|reset-password|delete <email> | hub user list"))
	}
	st, err := accounts.Open(accountsFile(cfg))
	if err != nil {
		die(err)
	}
	defer st.Close()
	link := func(t string) {
		fmt.Printf("One-time link (valid %d days): %s/invite/%s\n", int(accounts.InviteTTL.Hours()/24), cfg.Server.PublicOrigin, t)
	}
	switch sub {
	case "add":
		t, err := st.AddUser(email)
		if err != nil {
			die(err)
		}
		link(t)
	case "reset-password":
		t, err := st.ResetPassword(email)
		if err != nil {
			die(err)
		}
		link(t)
	case "disable", "enable":
		if err := st.SetDisabled(email, sub == "disable"); err != nil {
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
			state := "active"
			switch {
			case u.Disabled:
				state = "disabled"
			case !u.HasPassword:
				state = "invited"
			}
			fmt.Printf("%d\t%s\t%s\t%s\n", u.ID, u.Email, state, u.Created.Format("2006-01-02"))
		}
	default:
		die(fmt.Errorf("usage: hub user add|disable|enable|reset-password|list|delete"))
	}
}
