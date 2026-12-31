# Server edition: deployment guide

For the operator of a shared LearningHub (`mode = "server"`). Linux, one binary, Caddy in front for TLS.
No server yet? [server-local.md](server-local.md) runs the same edition on your own computer.

## 1. Config

`/etc/learninghub/config.toml` (other keys: see `config.example.toml`):

```toml
mode     = "server"
base_dir = "/var/lib/learninghub"
listen   = "127.0.0.1:8787"          # always loopback; Caddy faces the internet

[server]
public_origin       = "https://learn.example.com"  # what browsers see; Host/Origin are checked against it
max_concurrent_jobs = 4                             # AI jobs at once across all users
disk_quota_mb       = 500                           # soft per-user limit (0 = none); new roadmaps and jobs are refused above it
master_key_file     = "/etc/learninghub/master.key" # must be OUTSIDE base_dir
```

Master key (encrypts every user's stored API key, AES-256-GCM): 32 random bytes, base64.

```sh
install -m 600 -o learninghub /dev/null /etc/learninghub/master.key
openssl rand -base64 32 > /etc/learninghub/master.key
```

`LEARNINGHUB_MASTER_KEY` overrides the file. Never put the key in the repo, `config.toml` or `base_dir`;
the server refuses to start if the file is inside `base_dir`.

### Email (optional)

With a mail server, users reset their own passwords, invites are emailed and users are told when their password or key
changes. Without it `hub user` prints the links and "Forgot your password?" points to you.

```toml
[server.smtp]
host          = "smtp.example.com"
port          = 587                                 # 465 = TLS from the start; others must offer STARTTLS
user          = "hub@example.com"                   # empty = no authentication
sender        = "Learning Hub <hub@example.com>"
password_file = "/etc/learninghub/smtp.password"    # mode 600, OUTSIDE base_dir; LEARNINGHUB_SMTP_PASSWORD wins
```

`hub mail test you@example.com --config /etc/learninghub/config.toml` sends a test message. Restart the server after a
change. Mail is never sent without TLS. So that messages do not land in spam, the sender's domain needs an SPF record that
allows this mail server and DKIM signing on it. A delivery that fails is logged (without the address) and not retried.

### Check it

```sh
sudo -u learninghub hub doctor --config /etc/learninghub/config.toml
```

`[OK] ready` means that `hub serve` will start with this config (a busy port aside): `base_dir` is writable, the master key
is readable and outside it, `accounts.db` is not from a newer hub, and the email settings load. Nothing is sent or changed.
Run it as the service user, as above, or it does not see that user's file permissions. If you keep the secrets in
`LEARNINGHUB_MASTER_KEY` or `LEARNINGHUB_SMTP_PASSWORD`, set them for this command too. `--live` is for local mode only.

## 2. systemd

```ini
[Unit]
Description=LearningHub
After=network.target

[Service]
User=learninghub
ExecStart=/usr/local/bin/hub serve --config /etc/learninghub/config.toml
Restart=on-failure
NoNewPrivileges=true
UMask=0077
ProtectSystem=strict
ReadWritePaths=/var/lib/learninghub

[Install]
WantedBy=multi-user.target
```

## 3. Caddy

```
learn.example.com {
	request_body {
		max_size 210MB # Settings → Import a local backup (200 MB ZIP + overhead)
	}
	reverse_proxy 127.0.0.1:8787 {
		transport http {
			read_timeout  5m # allow slow backup uploads and unpacking
			write_timeout 5m
		}
	}
}
```

Caddy adds `X-Forwarded-*`; the app trusts them only from the loopback peer and sends HSTS.
If you use nginx instead, set `client_max_body_size 210m;`, `proxy_read_timeout 300s;` and `proxy_send_timeout 300s;`.

## 4. Users

```sh
hub user add alice@example.com --config /etc/learninghub/config.toml   # emails, or prints, a one-time invite link (7 days)
hub user list | disable | enable | reset-password | delete <email>
hub user admin alice@example.com [--remove]   # may use /admin and read all users' work (below); --remove takes it away at once
hub user quota alice@example.com 2000   # this user's storage limit in MB; 0 = disk_quota_mb again
```

A new quota takes effect at once. The app never deletes learner files, so a user at the limit needs you to raise it.

An admin manages users in the browser at `/admin`: invite, resend an invite, send a reset link (1 hour; the old password
works until it is used), disable, enable. The list shows account data and numbers (storage, at most a minute old; key
state; job and token counts). Without SMTP the admin sees each link once and must pass it on. Granting the flag, quotas and
deleting accounts stay in the CLI, and CLI commands are not audited.

**An admin can read every user's work.** Each email in the list opens that user's courses, and from there every topic:
lessons and the last answers to the questions inside them, exercises, answers and their earlier versions, scores and feedback, projects, questions and personal notes.

- It is read-only: looking changes nothing for the user, starts no job and uses no API key. Disabled users can be opened too.
- Admins never see API keys (not even the last digits), passwords, sessions, raw AI logs or server paths.
- Users are told in the privacy notice that admins can read their work. They are not told when an admin did.
- **Give the flag to as few people as possible**, and take it back when it is no longer needed. There is no admin who sees
  only some users, and whoever gets into an admin's account can read everyone's work.

`/admin/audit` keeps two lists for a year: what admins did, and whose work they opened (user, course and topic; one row per
page and hour). Both hold IDs, not titles or addresses, so a deleted account leaves none there. If a visit cannot be
recorded, the page is not shown.

**Shared courses.** An admin can publish a course of their own account: *Topics → topic list → Share with the group*. The
preview shows what is copied (the whole outline text, the current lessons, and the current exercises with empty answer
files) and what is not. Read the lessons first: they may have been written with the admin's profile, and nobody else checks
them. Every signed-in user can then add the course at `/library`, without a key or tokens; the copy counts toward their
storage. Removing a course from the list leaves the copies that users added. Both actions are in `/admin/audit`, without the
course name.

Users can also close their own account (Account page), which works like `delete`. If a user's language is not known yet,
emails use `ui_language`.

Sign-up is by invite only. `delete` removes the account; the running server closes that user's jobs and
database and then deletes `users/<id>/` within a minute.

## 5. Health

`GET /healthz` is public and returns only `{"db":"ok","disk":"ok"}` (HTTP 503 and `"fail"` when accounts.db does
not answer or less than 100 MB is free in `base_dir`). Point your uptime monitor at it.

## 6. Logs

JSON on stderr (`journalctl -u learninghub`). Job and runner lines carry `user` (numeric ID) and `job`; email
addresses and API keys are never logged.

## 7. Backups

The server writes these by itself, keeping `backup_keep` (default 7) of each:

| What | Where |
| --- | --- |
| accounts (users, sessions, encrypted keys) | `<base_dir>/.app/backup/accounts-YYYY-MM-DD.db` |
| each user's database | `<base_dir>/users/<id>/.app/backup/app-YYYY-MM-DD.db` |

Shared courses (`<base_dir>/shared/`) are not in these: only your host backup of `base_dir` has them. They stay when the
admin who published them closes their account.

Every user's database is covered, inactive and disabled users too: the server checks hourly and makes at most one
backup a day (UTC), skipping a database that has not changed since its last one. Copy the whole `base_dir` with your normal host backup for user files. A user can also download a
full ZIP of their own folder (Settings → full backup); it holds no logs, no config and no key.

The master key is **not** in any of these. Back it up separately; without it stored API keys cannot be read
(users would enter them again).

### Restore one user

```sh
systemctl stop learninghub
cd /var/lib/learninghub/users/<id>
rm -f app.db app.db-wal app.db-shm
cp .app/backup/app-YYYY-MM-DD.db app.db
chown learninghub: app.db
systemctl start learninghub
```

Restore accounts the same way with `accounts-YYYY-MM-DD.db` → `<base_dir>/accounts.db` (remove its `-wal`/`-shm`).

The server deletes `users/<id>/` only for accounts it has recorded as deleted. Folders of users who are missing from a
restored `accounts.db` are kept, and the log names them at each start. To reconnect one:

```sh
hub user add alice@example.com --config /etc/learninghub/config.toml   # send the new link to the user
hub user list --config /etc/learninghub/config.toml                    # shows the new id
systemctl stop learninghub
cd /var/lib/learninghub/users
ls <new-id>                                                            # must not exist, or hold nothing the user needs
mv <old-id> <new-id>
systemctl start learninghub
```

### Upgrade and roll back

Stop the service, replace the `hub` binary, start it. `accounts.db` is migrated at the first start (or `hub user`
command) of the new version; the old file is saved first as `<base_dir>/.app/backup/pre-migrate-accounts-v<old>.db`,
which is never pruned: delete it once the new version works, because it still holds accounts that are closed later. A hub refuses to open an `accounts.db` with a newer schema than its own: to go back to an older
version, stop the service, put that file back as `<base_dir>/accounts.db` (remove its `-wal`/`-shm`, `chown` it as above)
and start the old binary. Account changes made since the upgrade are lost.

`hub backup`, `hub migrate` and `hub rebuild` are for local mode and refuse to run here; each user's database is migrated
when the server starts.

### Rotate the master key

The server must be stopped: a running hub keeps the old key in memory, and `rotate-master-key` refuses while anything answers on `listen`.

```sh
openssl rand -base64 32 > /root/new.key
systemctl stop learninghub
hub user rotate-master-key /root/new.key --config /etc/learninghub/config.toml   # old key still configured
install -m 600 -o learninghub /root/new.key /etc/learninghub/master.key
systemctl start learninghub
```

## 8. Capacity

The target is 200 registered users with 20 of them working at once on 4 CPUs and 8 GB. `TestLoad` checks it with a
stand-in for the Anthropic API. Run it on your own host too, from the repo, while the computer is quiet (about two minutes):

```sh
LEARNINGHUB_LOAD=1 go test ./cmd/hub -run '^TestLoad$' -v -count=1
```

Measured on 2026-12-25 on a Windows laptop limited to 4 CPUs, without Caddy. A Linux host has not been measured yet.

| What | Result |
| --- | --- |
| Start with 200 user folders | 0.8 s, 75 MB |
| 20 users, a click a second each, 20 lesson jobs and the first backups at the same time | pages: median 0.03 s, 95% within 0.21 s; no request failed; 0.4 GB; under 1 CPU |
| 20 sign-ins at the same moment | within 1.0 s; 1.1 GB |
| First page of 20 users who come back at the same moment | within 1.05 s |
| `/admin`, first view in a minute | 2.3 s (4 s when all 200 users had about 480 files each), then 0.7 s |
| Daily backup of 180 users | 24 s in the background; pages 95% within 0.51 s |

- **AI jobs are the first limit users notice.** `max_concurrent_jobs` (4) is shared by everybody, so with 20 lessons of two
  minutes each the last one is done after about ten minutes. The jobs mostly wait for the provider, so a higher number costs little CPU.
- **Disk:** plan users × `disk_quota_mb`, plus up to `backup_keep` copies of each database, which count towards the user's storage.

## 9. When something is wrong

Start with `/admin` (server status, key state, jobs) and `journalctl -u learninghub`; log lines carry the user's ID.

| Sign | Likely cause | What to do |
| --- | --- | --- |
| The service does not start | config, master key, mail settings, or an `accounts.db` from a newer hub | `hub doctor` (section 1) names it |
| `/healthz` says `"disk":"fail"` | less than 100 MB free | free or add disk space; quotas do not reserve any |
| `/healthz` says `"db":"fail"` | `accounts.db` does not answer | check the disk and the log, then restart; if it is damaged, restore it (section 7) |
| One user gets "Service unavailable" | their database does not open: `Opening user data failed` in the log | restore that user (section 7); the others are not affected |
| A user's jobs do not start | no valid key, their own daily token budget, or all server slots busy | the job's page says which; for the last one raise `max_concurrent_jobs` and restart |
| A user cannot create anything | storage is full | `hub user quota` (section 4) |
| A user cannot sign in | too many wrong passwords (15 minutes), or a disabled account | wait or send a reset link; `/admin` shows disabled users |
| `Sending an email failed` in the log | the mail server | `hub mail test`; then send the link again, failed mail is not retried |
| An admin's account or computer is lost or stolen | | `hub user admin <email> --remove`, then `hub user reset-password <email>`, which ends all sessions; read `/admin/audit` with another admin |
| The master key may have leaked | | rotate it (section 7) and ask users to replace their API keys at their provider |

**Removing a person's data:** they close their account themselves, or you run `hub user delete`. Their files are gone within a
minute or so, but copies stay in the daily `accounts` backups for `backup_keep` days, in `pre-migrate-accounts-*.db` and in your
own host backups until you delete those.
