# Society Playwright RPA Worker

Standalone lightweight Playwright worker implementing the **Remote Executor Protocol** for Tier-2 platforms without official posting APIs:

- **Xiaohongshu (小红书)**: `xiaohongshu`
- **Douyin (抖音)**: `douyin`
- **WeChat Channels (微信视频号)**: `wechat_channels`

## Quick Start

1. Register an Executor Node inside the web console under **Executor nodes** (`/executors`) and copy the generated `exec_...` bearer token.
2. Install dependencies and Chromium:
   ```bash
   cd workers/playwright-rpa
   npm install
   npx playwright install chromium
   ```
3. Launch the worker:
   ```bash
   EXECUTOR_SERVER_URL=http://127.0.0.1:8090 \
   EXECUTOR_TOKEN=exec_your_token \
   EXECUTOR_PLATFORMS=xiaohongshu,douyin,wechat_channels \
   npm start
   ```

Or with Docker:

```bash
docker build -t society-rpa-worker .
docker run --rm --env-file .env society-rpa-worker
```

## Protocol Endpoints

All requests authenticate with `Authorization: Bearer <EXECUTOR_TOKEN>`:

- `POST /api/executors/heartbeat` — Reports online/degraded state, browser version, active jobs, and retrieves pending QR login handshakes.
- `POST /api/executors/tasks/claim` — Atomically leases one pending `DeliveryTask` with decrypted session cookies and short-lived HMAC signed media URLs (`/api/media/signed/{asset}`).
- `POST /api/executors/tasks/{id}/report` — Reports `done`, `draft_saved`, `rate_limited`, `retry_later`, `auth_expired`, `risk_challenge`, or `failed` plus refreshed `storageState` cookies.
- `POST /api/executors/events` — Pushes scraped comments, DMs, followers, and engagement metrics into the control plane (`InboundEvent`, `comment_dm_responder`, `MetricSnapshot`).
- `POST /api/executors/auth/{session}/update` — Streams QR PNG screenshots and saves authorized Playwright `storageState` cookies back into encrypted DB storage.

## Tests

```bash
node --test test/*.test.mjs
```
