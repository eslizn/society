# Telegram Console

A multi-account, multi-target Telegram automation platform built on Laravel for Go.
Each web user manages their own **Bot** accounts (Bot API + Webhook) and **Personal**
accounts (pure-Go `gotd/td` MTProto), discovers and opts into **Private chats, Groups,
and Channels** as targets, and configures capability-aware dynamic plugins (`file_reply`,
`message_relay`, `chat_guard`) rendered straight from live server-computed schemas.

Design and acceptance criteria live in
[`specs/multi-account-plugins/`](specs/multi-account-plugins/) (and original MVP spec in
[`specs/telegram-bot-mvp/`](specs/telegram-bot-mvp/)).

## How it works

- One container image runs four processes under `supervisord`:
  1. `web` — Inertia + React + Filament-style console & Bot webhooks (`/api/hooks/telegram/{public_id}`).
  2. `telegram-worker` (`telegram:work`) — Bot API delivery worker with chat-type-aware pacing (1s private, 3s group/channel).
  3. `telegram-mtproto` (`telegram:mtproto`) — Single-instance locked MTProto supervisor for Personal accounts, dialog sync, live update ingestion, Personal direct writes (2s/chat, 15/min cap), and bounded single-concurrency streaming media bridging (`reupload_media`).
  4. `scheduler` (`schedule:work`) — Per-minute recurring announcements (`telegram:schedules:dispatch`) and hourly pruning (`telegram:prune`).
- SQLite (WAL mode) on the persistent volume stores accounts (Bot tokens, webhook secrets, and MTProto sessions encrypted with `APP_KEY`), targets, allowlists, plugin bindings, schedules, anti-loop fingerprints, and the durable delivery queue — no Redis required.
- Personal accounts default to **Read-only Safe Mode** (`write_enabled = false`), enabling safe **Personal read + Bot write** relaying without risking personal-account anti-spam blocks.

## Local development

```shell
cp .env.example .env
go run . key:generate      # writes APP_KEY into .env
go run . migrate
go run . db:seed           # optional: creates test@example.com / password
npm ci && npm run build
go run .                   # web server
go run . telegram:work     # Bot delivery worker, in another terminal
go run . telegram:mtproto  # optional: Personal MTProto supervisor
```

Optional environment variables:

- `TELEGRAM_API_ID` & `TELEGRAM_API_HASH` (from https://my.telegram.org/apps): required to enable Personal account QR / phone login and `telegram:mtproto`. Leave empty for Bot-only deployments.
- `MEDIA_BRIDGE_MAX_MB` (default `20`, hard cap `50`, set `0` to disable): maximum file size for cross-account `reupload_media` relay streaming. Streamed to an immediately-deleted temp file and never stored persistently; `has_protected_content` sources are always rejected.

Useful operator commands:

- `go run . user:create <email> <password> [name]` — provision a web user (no public signup).
- `go run . telegram:webhooks:sync` — re-register enabled Bot webhooks on older `allowed_updates` versions.

## Deploying to Fly.io

Single-machine deployment: SQLite lives on a `data` volume at `/data/database.sqlite`.
Volumes attach to one Machine, so keep `--ha=false` (1 Machine).

**Sizing note for Personal MTProto accounts**: a 512 MB Fly Machine comfortably runs up
to **~5 active Personal accounts** with `MEDIA_BRIDGE_MAX_MB=20`. Scale to 1 GB RAM if
running more concurrent MTProto sessions or raising `MEDIA_BRIDGE_MAX_MB` up to 50 MB.

```shell
# In fly.toml, set app = '<your-app>' and APP_URL to match.
fly apps create <your-app>
fly volumes create data --region sin --size 1 --app <your-app>
fly secrets set APP_KEY="$(go run . key:generate --show)" --app <your-app>
# Optional: enable Personal MTProto login
fly secrets set TELEGRAM_API_ID="<id>" TELEGRAM_API_HASH="<hash>" MEDIA_BRIDGE_MAX_MB="20" --app <your-app>
fly deploy --app <your-app> --ha=false
fly ssh console --app <your-app> -C "/app/app user:create you@example.com '<password>'"
```

Migrations run automatically at container start. Keep `APP_KEY` safe and unchanged:
Bot tokens, webhook secrets, and Personal MTProto sessions in SQLite are encrypted with it.

### Backups and restore

Fly volume snapshots are not a substitute for backups. Take consistent
off-volume SQLite backups with the bundled `sqlite3` CLI:

```shell
# 1. Produce a consistent backup inside the Machine.
fly ssh console --app <your-app> -C "sqlite3 /data/database.sqlite \".backup '/tmp/database-backup.sqlite'\""
# 2. Copy it out (base64 keeps the transfer binary-safe).
fly ssh console --app <your-app> -C "base64 /tmp/database-backup.sqlite" > database-backup.b64
base64 -d database-backup.b64 > database-backup.sqlite
```

To restore, stop the app (`fly machine stop <id> --app <your-app>`), upload, then restart:

```shell
base64 database-backup.sqlite | fly ssh console --app <your-app> -C "base64 -d > /data/database.sqlite.restore"
fly ssh console --app <your-app> -C "mv /data/database.sqlite.restore /data/database.sqlite"
fly machine start <id> --app <your-app>
```

Restoring requires the same `APP_KEY` that was active when the backup was taken.
