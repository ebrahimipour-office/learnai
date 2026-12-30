# Server edition on your own computer

How to use `mode = "server"` with no server and no domain: the hub and a small TLS proxy (Caddy) both run on this
computer and only this computer can open them. This is the supported way to use and accept the server edition until there
is a host; on a real host follow [server-deploy.md](server-deploy.md) instead. The commands are for Windows PowerShell; for
Linux, see [On Linux](#on-linux).

If only you use the app and you do not need accounts, [local mode](../README.md) is simpler.

## 1. Set up (once)

1. Get Caddy: `scoop install caddy`, `choco install caddy`, or the binary from <https://caddyserver.com/download>.
2. Build the hub from the `server` branch and make a folder for it. Use a new data folder, not the one of your local hub.

```powershell
New-Item -ItemType Directory -Force D:\hub-server\data
go build -o D:\hub-server\hub.exe ./cmd/hub     # in the repo, on branch server
cd D:\hub-server

# The master key encrypts the users' API keys. Keep a copy: without it every user must enter their key again.
$b = [byte[]]::new(32); [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
[Convert]::ToBase64String($b) | Set-Content -Encoding ascii master.key
```

3. Save this as `D:\hub-server\config.toml`. Port 8788 leaves 8787 to your local hub.

```toml
mode     = "server"
base_dir = "D:/hub-server/data"
listen   = "127.0.0.1:8788"

[server]
public_origin   = "https://hub.localhost:8443"
master_key_file = "D:/hub-server/master.key"     # outside base_dir
```

4. Save this as `D:\hub-server\Caddyfile`:

```
{
	auto_https disable_redirects
}
hub.localhost:8443 {
	bind 127.0.0.1
	request_body {
		max_size 210MB
	}
	reverse_proxy 127.0.0.1:8788
}
```

Browsers send `*.localhost` to this computer, so nothing is needed in the hosts file. Do not use plain `localhost` as the
origin: the hub sends HSTS, which could force HTTPS on your other `localhost` projects.

5. Check it and make your account (`admin` opens `/admin`):

```powershell
.\hub.exe doctor --config config.toml          # must end with [OK] ready
.\hub.exe user add you@example.com --config config.toml     # prints a one-time link, valid 7 days
.\hub.exe user admin you@example.com --config config.toml
```

### On Linux

These commands replace steps 1 to 5. Run them in the repo, on branch `server`. `certutil` (first line, Debian and Ubuntu)
must be there before Caddy first runs: Chrome keeps its own list of certificates, and Caddy needs `certutil` to add to it.

```sh
sudo apt install libnss3-tools
mkdir -p ~/hub-server/data
go build -o ~/hub-server/hub ./cmd/hub
GOBIN=~/hub-server go install github.com/caddyserver/caddy/v2/cmd/caddy@latest
cd ~/hub-server

# Keep a copy of the master key: without it every user must enter their API key again.
[ -e master.key ] || (umask 077; openssl rand -base64 32 > master.key)

cat > config.toml <<EOF
mode     = "server"
base_dir = "$HOME/hub-server/data"
listen   = "127.0.0.1:8788"

[server]
public_origin   = "https://hub.localhost:8443"
master_key_file = "$HOME/hub-server/master.key"
EOF

cat > Caddyfile <<'EOF'
{
	auto_https disable_redirects
}
hub.localhost:8443 {
	bind 127.0.0.1
	request_body {
		max_size 210MB
	}
	reverse_proxy 127.0.0.1:8788
}
EOF

./hub doctor --config config.toml                       # must end with [OK] ready
./hub user add you@example.com --config config.toml     # prints a one-time link, valid 7 days
./hub user admin you@example.com --config config.toml
```

Then, in two terminals, both in `~/hub-server`: `./hub serve --config config.toml` and `./caddy run`. The first time, Caddy
asks for your `sudo` password to install its certificate authority. Restart the browser after that. If it still warns (the
Firefox snap on Ubuntu does, because its profile is in another folder), import
`~/.local/share/caddy/pki/authorities/local/root.crt` in the browser's settings, under certificate authorities. The rest of
section 2 is the same.

## 2. Run

In two terminals, both in `D:\hub-server`:

```powershell
.\hub.exe serve --config config.toml
```

```powershell
caddy run
```

The first time, Caddy asks to install its own certificate authority on this computer so that the browser trusts the
address; `caddy untrust` removes it. Then open the invite link, choose a password, and save your Anthropic API key at
`/settings/ai`. After that the app is at <https://hub.localhost:8443>. Stop both with Ctrl+C.

## 3. What differs from a real server

- Only this computer can open it. For other people you need a host.
- Without `[server.smtp]` no email is sent: `hub user` and `/admin` show the links.
- Learner code is not run, as on any server until the sandbox exists (T24.6).
- To keep your work, back up `data`, `master.key` and `config.toml` with the hub stopped. To move one account to a real
  server later, download *Settings → Full backup* and import it there into an empty account.

## 4. Local acceptance (T23.8)

Passed on 2026-12-25 on Windows with Caddy and a stand-in for the Anthropic API, at desktop width and 390 px:

- [x] Invite → password → privacy notice → key → import a roadmap → lesson → exercises → answer in the editor → evaluate → report (AC-5)
- [x] A second save keeps the first answer in `history/`, and the report grades the newer one (AC-6)
- [x] A second user gets 404 on the first user's topic, file and report addresses (AC-1)
- [x] Stop the hub during a job and start it again: the job is `interrupted` and can be retried (AC-9)
- [x] The key is not found by searching `data` (AC-3)
- [x] *Settings*: storage, token budget, queue position (T24.1)
- [x] *Account*: sessions, change password, close account (T24.3, without email)
- [x] `/admin` and `/admin/audit`, with links shown once (T24.4)
- [x] Import a full backup from the local app into an empty account (T24.7)

The admin's view of learners' work (T25.4) passed on 2026-12-25 in the same setup, in Persian and English, at desktop width
and 390 px:

- [x] From `/admin` by links to every answer and its feedback; answers, feedback, scores and lessons equal the learner's own pages (AC-24)
- [x] 404 on every one of these addresses for a normal user and for a former admin, and for IDs of another user (AC-25)
- [x] After opening every page of a disabled user with a queued job: database and files unchanged, job still queued, nothing sent to the provider (AC-26)
- [x] No key, last digits, session or link hash, raw log or server path on any page (AC-27)
- [x] One audit row per page and hour; with the audit table gone, a 500 page without content (AC-28)
- [x] HTML and script in lessons, answers, notes and questions show as text (AC-29)
- [x] Speed, for a user with 1,000 topics, 6,000 answers and 100 attempts on one topic: course page 0.6 – 0.85 s (median; one
  request took 1.05 s), user page 0.05 s (0.75 s when the storage number is measured again), topic page below 0.1 s

Shared courses (T26.5) passed on 2026-12-30 on Linux, in Chrome through Caddy, in Persian and English, at 1200 and 390 px:

- [x] An admin previews, shares and removes a course; a user without a key adds it and opens its lesson
- [x] Adding the same course again asks first; no page is wider than the screen

The Linux steps were run on 2026-12-29 on Ubuntu 24.04, up to the login page in Chrome through Caddy. Installing the
certificate authority was not part of that run.

Still to do, with a real Anthropic key:

- [ ] Accept Caddy's certificate in your own browser and open the app without a warning
- [ ] One topic from lesson to report: are the lesson, the exercises and the score good enough to invite others?
