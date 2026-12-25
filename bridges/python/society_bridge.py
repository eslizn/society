"""Zero-dependency Python 3.12 Remote Bridge SDK for Society v2.

Implements ConnectRPC JSON unary calls (RegisterNode, Heartbeat, ReportResult,
PushEvents) and 5-byte enveloped ConnectRPC ServerStream (WatchCommands) using
only the Python standard library.
"""

from __future__ import annotations

import http.client
import json
import struct
import threading
import time
from typing import Any, Callable, Iterator
from urllib.parse import urlparse


def _read_exact(resp: http.client.HTTPResponse, n: int) -> bytes:
    """Read exactly n bytes from a streaming HTTPResponse, or b'' on clean EOF."""
    chunks: list[bytes] = []
    remaining = n
    while remaining > 0:
        part = resp.read(remaining)
        if not part:
            if not chunks:
                return b""
            raise EOFError(f"unexpected EOF after {n - remaining}/{n} bytes")
        chunks.append(part)
        remaining -= len(part)
    return b"".join(chunks)


def encode_envelope(payload: dict[str, Any], flags: int = 0) -> bytes:
    """Encode a JSON dict into a 5-byte ConnectRPC envelope frame."""
    raw = json.dumps(payload, separators=(",", ":")).encode("utf-8")
    return struct.pack(">BI", flags, len(raw)) + raw


def make_provider_descriptor(
    provider_id: str,
    display_name: str,
    node_id: str,
    static_caps: list[str],
    *,
    platform: str = "",
    description: str = "",
    version: str = "1.0.0",
) -> dict[str, Any]:
    """Build a proto3 camelCase ProviderInfo payload for RegisterNode."""
    if not platform and "." in provider_id:
        platform = provider_id.split(".", 1)[0]
    caps = list(static_caps)
    if "runtime.remote_bridge" not in caps:
        caps.insert(0, "runtime.remote_bridge")
    return {
        "providerId": provider_id,
        "platform": platform,
        "displayName": display_name,
        "description": description or f"Remote bridge provider {provider_id}",
        "version": version,
        "remote": True,
        "nodeId": node_id,
        "capabilities": {
            "staticCaps": caps,
        },
    }


CommandHandler = Callable[[dict[str, Any]], Any]


class BridgeClient:
    """ConnectRPC JSON client for society.v1.BridgeService."""

    def __init__(
        self,
        base_url: str,
        node_id: str,
        *,
        name: str = "",
        version: str = "1.0.0",
        providers: list[dict[str, Any]] | None = None,
        api_key: str = "",
        labels: dict[str, str] | None = None,
    ) -> None:
        parsed = urlparse(base_url.rstrip("/"))
        if parsed.scheme not in ("http", "https") or not parsed.hostname:
            raise ValueError(f"invalid base_url: {base_url!r}")
        self.base_url = base_url.rstrip("/")
        self.scheme = parsed.scheme
        self.host = parsed.hostname
        self.port = parsed.port or (443 if parsed.scheme == "https" else 80)
        self.base_path = parsed.path.rstrip("/")
        self.node_id = node_id
        self.name = name or node_id
        self.version = version
        self.providers = providers or []
        self.api_key = api_key
        self.labels = labels or {}

    def _connect(self, timeout: float) -> http.client.HTTPConnection:
        if self.scheme == "https":
            return http.client.HTTPSConnection(self.host, self.port, timeout=timeout)
        return http.client.HTTPConnection(self.host, self.port, timeout=timeout)

    def _headers(self, content_type: str) -> dict[str, str]:
        hdrs = {
            "Content-Type": content_type,
            "Connect-Protocol-Version": "1",
        }
        if self.api_key:
            hdrs["Authorization"] = f"Bearer {self.api_key}"
        return hdrs

    def call_unary(
        self,
        service: str,
        method: str,
        payload: dict[str, Any],
        *,
        timeout: float = 30.0,
    ) -> dict[str, Any]:
        """Invoke any ConnectRPC unary JSON endpoint."""
        path = f"{self.base_path}/{service}/{method}"
        body = json.dumps(payload).encode("utf-8")
        conn = self._connect(timeout)
        try:
            conn.request("POST", path, body=body, headers=self._headers("application/json"))
            resp = conn.getresponse()
            raw = resp.read()
            if resp.status < 200 or resp.status >= 300:
                raise RuntimeError(
                    f"ConnectRPC {service}/{method} failed HTTP {resp.status}: "
                    f"{raw.decode('utf-8', errors='replace')}"
                )
            if not raw:
                return {}
            return json.loads(raw.decode("utf-8"))
        finally:
            conn.close()

    def register_node(self, *, timeout: float = 15.0) -> dict[str, Any]:
        return self.call_unary(
            "society.v1.BridgeService",
            "RegisterNode",
            {
                "nodeId": self.node_id,
                "name": self.name,
                "version": self.version,
                "providers": self.providers,
                "labels": self.labels,
            },
            timeout=timeout,
        )

    def heartbeat(
        self,
        *,
        status: str = "BRIDGE_NODE_STATUS_ONLINE",
        active_account_ids: list[str] | None = None,
        account_statuses: dict[str, str] | None = None,
        timeout: float = 15.0,
    ) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "nodeId": self.node_id,
            "status": status,
            "activeAccountIds": active_account_ids or [],
            "accountStatuses": account_statuses or {},
        }
        return self.call_unary("society.v1.BridgeService", "Heartbeat", payload, timeout=timeout)

    def report_result(
        self,
        command_id: str,
        *,
        ok: bool = True,
        payload: Any = None,
        payload_json: str | None = None,
        error_code: str = "",
        error_message: str = "",
        retryable: bool = False,
        timeout: float = 15.0,
    ) -> dict[str, Any]:
        if payload_json is None:
            payload_json = "{}" if payload is None else json.dumps(payload)
        return self.call_unary(
            "society.v1.BridgeService",
            "ReportResult",
            {
                "nodeId": self.node_id,
                "commandId": command_id,
                "ok": ok,
                "errorCode": error_code,
                "errorMessage": error_message,
                "retryable": retryable,
                "payloadJson": payload_json,
            },
            timeout=timeout,
        )

    def push_events(self, events: list[dict[str, Any]], *, timeout: float = 15.0) -> dict[str, Any]:
        return self.call_unary(
            "society.v1.BridgeService",
            "PushEvents",
            {
                "nodeId": self.node_id,
                "events": events,
            },
            timeout=timeout,
        )

    def watch_commands(
        self,
        *,
        max_inflight: int = 8,
        heartbeat_interval_ms: int = 15000,
        timeout: float = 120.0,
        stop_event: threading.Event | None = None,
    ) -> Iterator[dict[str, Any]]:
        """Open ConnectRPC ServerStream WatchCommands and yield decoded frames."""
        path = f"{self.base_path}/society.v1.BridgeService/WatchCommands"
        req_frame = encode_envelope(
            {
                "nodeId": self.node_id,
                "maxInflight": max_inflight,
                "heartbeatIntervalMs": heartbeat_interval_ms,
            }
        )
        conn = self._connect(timeout)
        try:
            headers = self._headers("application/connect+json")
            headers["Accept"] = "application/connect+json"
            conn.request("POST", path, body=req_frame, headers=headers)
            resp = conn.getresponse()
            if resp.status < 200 or resp.status >= 300:
                err_body = resp.read().decode("utf-8", errors="replace")
                raise RuntimeError(f"WatchCommands failed HTTP {resp.status}: {err_body}")

            while True:
                if stop_event is not None and stop_event.is_set():
                    return
                hdr = _read_exact(resp, 5)
                if not hdr:
                    return
                flags, length = struct.unpack(">BI", hdr)
                data = _read_exact(resp, length) if length > 0 else b""
                if flags & 0x02:
                    # End-of-stream envelope frame.
                    if data:
                        end_obj = json.loads(data.decode("utf-8"))
                        if "error" in end_obj and end_obj["error"]:
                            raise RuntimeError(f"WatchCommands stream error: {end_obj['error']}")
                    return
                if flags & 0x01:
                    raise RuntimeError("compressed ConnectRPC envelopes are not supported by stdlib client")
                if not data:
                    continue
                yield json.loads(data.decode("utf-8"))
        finally:
            conn.close()

    def run_worker(
        self,
        handlers: dict[str, CommandHandler],
        *,
        stop_event: threading.Event | None = None,
        ready_event: threading.Event | None = None,
        reconnect_delay: float = 1.0,
        heartbeat_interval: float = 10.0,
        heartbeat_interval_ms: int = 15000,
        active_account_ids_fn: Callable[[], list[str]] | None = None,
    ) -> None:
        """Register node, emit heartbeats, and dispatch WatchCommands until stopped."""
        if stop_event is None:
            stop_event = threading.Event()

        def _hb_loop() -> None:
            while not stop_event.wait(heartbeat_interval):
                try:
                    ids = active_account_ids_fn() if active_account_ids_fn else []
                    resp = self.heartbeat(active_account_ids=ids)
                    if resp.get("reRegisterRequired"):
                        self.register_node()
                except Exception:
                    pass

        hb_thread = threading.Thread(target=_hb_loop, daemon=True)
        registered = False
        while not stop_event.is_set():
            try:
                if not registered:
                    self.register_node()
                    registered = True
                    if not hb_thread.is_alive():
                        hb_thread.start()
                for frame in self.watch_commands(
                    heartbeat_interval_ms=heartbeat_interval_ms,
                    stop_event=stop_event,
                ):
                    if stop_event.is_set():
                        return
                    if "control" in frame and ready_event is not None and not ready_event.is_set():
                        ready_event.set()
                    cmd = frame.get("command")
                    if not cmd:
                        continue
                    self._dispatch_command(cmd, handlers)
            except Exception:
                if stop_event.is_set():
                    return
                registered = False
                stop_event.wait(reconnect_delay)

    def _dispatch_command(self, cmd: dict[str, Any], handlers: dict[str, CommandHandler]) -> None:
        cmd_id = cmd.get("commandId", "")
        method = cmd.get("method", "")
        handler = handlers.get(method)
        if handler is None:
            self.report_result(
                cmd_id,
                ok=False,
                error_code="unsupported_capability",
                error_message=f"python bridge handler not implemented for method {method!r}",
                retryable=False,
            )
            return
        try:
            result = handler(cmd)
            self.report_result(cmd_id, ok=True, payload=result)
        except Exception as exc:
            self.report_result(
                cmd_id,
                ok=False,
                error_code="upstream_temporary",
                error_message=str(exc),
                retryable=False,
            )
