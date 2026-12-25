# Society v2 Python Remote Bridge SDK

Zero-dependency Python 3.12+ client for `society.v1.BridgeService` using only the Python standard library (`http.client`, `json`, `struct`, `threading`).

## Files

- `society_bridge.py`: `BridgeClient` implementing ConnectRPC JSON unary calls (`RegisterNode`, `Heartbeat`, `ReportResult`, `PushEvents`) and 5-byte enveloped ServerStream (`WatchCommands`).
- `rpa_worker.py`: Reference RPA worker registering `wechat.personal`, `wechat.channels`, `xhs.rpa`, and `tiktok.rpa`.
- `test_bridge_e2e.py`: Live end-to-end verification test against a running `society serve` binary.

## Run Reference Worker

```bash
python3 bridges/python/rpa_worker.py --hub http://127.0.0.1:8080 --node-id py-rpa-1
```

## Run E2E Test

```bash
go build -o /tmp/society-bin ./cmd/society
python3 bridges/python/test_bridge_e2e.py /tmp/society-bin
```
