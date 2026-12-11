# Telegram Bots

A multi-bot Telegram platform built on Laravel for Go. Each web user manages
their own bots, authorizes Telegram users per bot, and enables source-registered
modules per bot from the web panel. The first module (`file_reply`) echoes a
private-chat attachment back as a Telegram file using the bot-scoped `file_id`;
file contents never pass through this application, so attachments larger than
the Bot API download limit still work.

Design and acceptance criteria live in
[`specs/telegram-bot-mvp/`](specs/telegram-bot-mvp/).

## How it works

- One image runs the web server, a `telegram:work` delivery worker, and the
  scheduler (hourly inbox pruning) under supervisord.
- SQLite on the Fly volume stores accounts, bots (tokens encrypted with
  `APP_KEY`), allowlists, module config, and a durable inbox of minimized
  webhook events. The inbox doubles as the queue — no Redis required.
- Each bot gets `POST /api/hooks/telegram/{public_id}` with its own
  `secret_token`. Only allowlisted senders in private chats with an enabled
  module are stored; delivery rechecks authorization before sending.
- If Telegram explicitly rejects a file resend and the forwarded source is a
  verifiable public channel message, the worker replies with its `t.me` link.
  Unconfirmed sends are marked `delivery_unknown` and never resent
  automatically.

## Local development

```shell
cp .env.example .env
go run . key:generate   # writes APP_KEY into .env
go run . migrate
go run . db:seed        # optional: creates test@example.com / password
npm ci && npm run build
go run .                  # web server
go run . telegram:work    # delivery worker, in another terminal
```

Create web users with `go run . user:create <email> <password> [name]`.
There is no public registration; the operator provisions accounts.

## Deploying to Fly.io

Single-machine deployment: SQLite lives on a `data` volume at
`/data/database.sqlite`. Volumes attach to one Machine, so the app must stay
at one Machine; brief downtime during deploys is accepted for this release.

```shell
# In fly.toml, set app = '<your-app>' and APP_URL to match.
fly apps create <your-app>
fly volumes create data --region sin --size 1 --app <your-app>
fly secrets set APP_KEY="$(go run . key:generate --show)" --app <your-app>
fly deploy --app <your-app> --ha=false
fly ssh console --app <your-app> -C "/app/app user:create you@example.com '<password>'"
```

Migrations run automatically at container start. Keep the `APP_KEY` secret
safe and unchanged: bot tokens in the database are encrypted with it.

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

To restore, stop the app (`fly machine stop <id> --app <your-app>` or scale
to zero briefly), upload, then restart:

```shell
base64 database-backup.sqlite | fly ssh console --app <your-app> -C "base64 -d > /data/database.sqlite.restore"
fly ssh console --app <your-app> -C "mv /data/database.sqlite.restore /data/database.sqlite"
fly machine start <id> --app <your-app>
```

Restoring requires the same `APP_KEY` that was active when the backup was
taken, or stored bot tokens cannot be decrypted.

## First real-bot check

Before relying on production bots, verify the core path with a test bot:
authorize your Telegram user ID on a registered bot, enable the File reply
module, then forward it a document larger than 20 MB in a private chat. The
bot should reply with the same file, and the worker log should show no
`getFile` call.
