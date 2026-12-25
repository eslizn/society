# Society v2 TypeScript / Node.js Remote Bridge SDK

Zero-dependency Node.js 22+ ESM client for `society.v1.BridgeService` using only Node built-in modules (`node:http`, `node:https`, `node:child_process`, `node:net`, `node:assert`). Includes full `.d.ts` type declarations for TypeScript consumers.

## Files

- `society_bridge.mjs`: `BridgeClient` implementing ConnectRPC JSON unary calls (`RegisterNode`, `Heartbeat`, `ReportResult`, `PushEvents`) and 5-byte enveloped ServerStream (`WatchCommands`).
- `society_bridge.d.ts`: TypeScript type declarations.
- `rpa_worker.mjs`: Reference RPA worker registering `wechat.personal`, `wechat.channels`, `xhs.rpa`, and `tiktok.rpa`.
- `test_bridge_e2e.mjs`: Live end-to-end verification test against a running `society serve` binary.

## Run Reference Worker

```bash
node bridges/typescript/rpa_worker.mjs --hub http://127.0.0.1:8080 --node-id ts-rpa-1
```

## Run E2E Test

```bash
go build -o /tmp/society-bin ./cmd/society
node bridges/typescript/test_bridge_e2e.mjs /tmp/society-bin
```
