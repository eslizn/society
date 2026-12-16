# Society

A self-hosted, multi-platform IM and social account hosting console built on Laravel for Go, Inertia + React + TypeScript, and SQLite.

Society unifies credential hosting, Read-only Safe Mode guardrails, capability-aware dynamic plugins, cross-platform content publishing, analytics snapshots, and remote Playwright RPA worker nodes in a single control plane.

## Supported Platforms

- **Tier 1 — Official APIs**:
  - **Telegram** (`telegram`): Bot API (`bot` via webhook) and Personal MTProto sessions (`personal` via `gotd/td` QR / phone login).
  - **WeChat Official Account** (`wechat_oa`): Service (`service_account`) and Subscription (`subscription`) accounts with webhook + Safe Mode AES verification, asset upload, and draft/broadcast publishing.
  - **X (Twitter)** (`x`): OAuth2 PKCE + developer token onboarding, post publishing, mention polling, and metrics sync.
  - **Instagram** (`instagram`): Meta OAuth2 + Graph token onboarding for Business/Creator accounts, single/carousel media publishing, comment/DM automation, and insights sync.
- **Tier 2 — Remote Playwright RPA (`workers/playwright-rpa/`)**:
  - **Xiaohongshu / 小红书** (`xiaohongshu`)
  - **Douyin / 抖音** (`douyin`)
  - **WeChat Channels / 微信视频号** (`wechat_channels`)
  - Executed by isolated external Playwright workers via the Bearer-authenticated Remote Executor Protocol (`/api/executors/*`).

## Key Features

- **Unified Account & Target Workspace**: Account-scoped overviews, discovered chats/targets/destinations, safe Read-only Guardrail mode (`write_enabled = false` by default for personal/RPA sessions), and EN / `zh-CN` bilingual UI (`auto` browser detection with English fallback).
- **Capability-Driven Plugin Matrix**: `file_reply`, `message_relay`, `chat_guard`, `cross_publisher`, `comment_dm_responder`, and `analytics_collector` compute live support levels (`full`, `partial`, `unsupported`) and dynamic schemas from connector + live node state.
- **Content Hub & Media Library**: Draft once in a multi-platform editor, upload reusable assets (`local` / S3 / R2), distribute simultaneously across API and RPA destinations, and retry failed publications via durable workflows.
- **Executor Nodes**: Register remote Playwright nodes with hashed one-time `exec_...` tokens, stream live QR login captures, reclaim expired task leases (`executors:reclaim`), and apply automatic risk cooldowns on captcha/auth challenges.
- **Analytics Dashboard**: Scheduled follower & engagement snapshots (`analytics:sync`) and deduplicated inbound engagement event streams.

Architecture specifications are archived under [`specs/`](specs/).

## Architecture Overview

- The main container runs four processes under [`deploy/supervisord.conf`](deploy/supervisord.conf):
  1. `web` — Inertia + React console, OAuth callbacks, webhook ingress (`/api/hooks/*`), and Remote Executor API (`/api/executors/*`).
  2. `telegram-worker` (`telegram:work`) — Outbound delivery worker with per-platform pacing and backoff.
  3. `telegram-mtproto` (`telegram:mtproto`) — Single-instance locked MTProto supervisor for Personal accounts, dialog sync, live update ingestion, conservative direct writes (2s/chat, 15/min cap), and bounded streaming media bridging (`reupload_media`).
  4. `scheduler` (`schedule:work`) — Runs `telegram:prune`, `telegram:schedules:dispatch`, `accounts:tokens:refresh`, `platforms:poll`, `analytics:sync`, and `executors:reclaim`.
- SQLite (WAL mode) on `/data/database.sqlite` stores encrypted credentials, targets, plugin bindings, media metadata, analytics, executor leases, and queued tasks (`APP_KEY` encrypts secrets at rest).
- For Tier-2 RPA execution, run the companion worker in [`workers/playwright-rpa/`](workers/playwright-rpa/) anywhere with Playwright + Chromium.

## Local Development

```shell
cp .env.example .env
go run . key:generate      # writes APP_KEY into .env
go run . migrate
go run . db:seed           # optional: creates test@example.com / password
npm ci && npm run build
go run .                   # web server
go run . telegram:work     # delivery worker, in another terminal
go run . telegram:mtproto  # optional: Telegram Personal MTProto supervisor
go run . schedule:work     # optional: scheduler (tokens, polling, analytics, leases)
```

Optional environment variables:

- `TELEGRAM_API_ID` & `TELEGRAM_API_HASH` (from https://my.telegram.org/apps): required for Telegram Personal QR/phone login and `telegram:mtproto`.
- `MEDIA_BRIDGE_MAX_MB` (default `20`, hard cap `50`, set `0` to disable): maximum file size for cross-account `reupload_media` streaming.
- `X_CLIENT_ID` & `X_CLIENT_SECRET`: enables X OAuth2 PKCE login (otherwise Developer Access Token onboarding works out of the box).
- `META_APP_ID` & `META_APP_SECRET`: enables Meta OAuth2 login for Instagram Business/Creator accounts.
- `FILESYSTEM_DISK` (`local` default, or `s3` with `AWS_*`): configures reusable media library storage.

Useful operator commands:

- `go run . user:create <email> <password> [name]` — provision a web user (no public signup).
- `go run . telegram:webhooks:sync` — re-register enabled Telegram Bot webhooks.
- `go run . executors:reclaim` — mark stale RPA nodes offline and reclaim expired task leases.

## Deploying to Fly.io

Single-machine deployment: SQLite lives on a `data` volume at `/data/database.sqlite`.
Volumes attach to one Machine, so keep `--ha=false` (1 Machine).

**Sizing note for Personal MTProto accounts**: a 512 MB Fly Machine comfortably runs up
to **~5 active Personal accounts** with `MEDIA_BRIDGE_MAX_MB=20`. Scale to 1 GB RAM if
running more concurrent MTProto sessions or raising `MEDIA_BRIDGE_MAX_MB` up to 50 MB.

```shell
# In fly.toml, ensure `app` and `APP_URL` match your Fly app name (default: society).
fly apps create society
fly volumes create data --region sin --size 1 --app society
fly secrets set APP_KEY="$(go run . key:generate --show)" --app society
# Optional: enable Telegram Personal MTProto or OAuth2 connectors
fly secrets set TELEGRAM_API_ID="<id>" TELEGRAM_API_HASH="<hash>" MEDIA_BRIDGE_MAX_MB="20" --app society
fly deploy --app society --ha=false
fly ssh console --app society -C "/app/app user:create you@example.com '<password>'"
```

Migrations run automatically at container start. Keep `APP_KEY` safe and unchanged:
platform tokens, OAuth secrets, MTProto sessions, and RPA cookies in SQLite are encrypted with it.

### Backups and Restore

Fly volume snapshots are not a substitute for backups. Take consistent
off-volume SQLite backups with the bundled `sqlite3` CLI:

```shell
# 1. Produce a consistent backup inside the Machine.
fly ssh console --app society -C "sqlite3 /data/database.sqlite \".backup '/tmp/database-backup.sqlite'\""
# 2. Copy it out (base64 keeps the transfer binary-safe).
fly ssh console --app society -C "base64 /tmp/database-backup.sqlite" > database-backup.b64
base64 -d database-backup.b64 > database-backup.sqlite
```

To restore, stop the app (`fly machine stop <id> --app society`), upload, then restart:

```shell
base64 database-backup.sqlite | fly ssh console --app society -C "base64 -d > /data/database.sqlite.restore"
fly ssh console --app society -C "mv /data/database.sqlite.restore /data/database.sqlite"
fly machine start <id> --app society
```

Restoring requires the same `APP_KEY` that was active when the backup was taken.
