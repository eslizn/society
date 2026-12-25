"""Reference multi-platform RPA worker built on society_bridge.py.

Registers wechat.personal, wechat.channels, xhs.rpa, and tiktok.rpa onto a
Society v2 hub via ConnectRPC JSON and dispatches lifecycle, messaging, and
publishing commands. Replace the stub handlers with Playwright/ADB/desktop RPA
automation calls in production.
"""

from __future__ import annotations

import argparse
import json
import signal
import threading
import time
from typing import Any

from society_bridge import BridgeClient, CommandHandler, make_provider_descriptor


def default_providers(node_id: str) -> list[dict[str, Any]]:
    return [
        make_provider_descriptor(
            "wechat.personal",
            "WeChat Personal (RPA)",
            node_id,
            [
                "auth.qr",
                "messaging.send",
                "messaging.reply",
                "directory.targets",
                "directory.contacts",
                "room.read",
            ],
        ),
        make_provider_descriptor(
            "wechat.channels",
            "WeChat Channels (RPA)",
            node_id,
            ["auth.qr", "publish.video", "publish.draft", "analytics.content"],
        ),
        make_provider_descriptor(
            "xhs.rpa",
            "Xiaohongshu (RPA)",
            node_id,
            [
                "auth.qr",
                "messaging.send",
                "publish.text",
                "publish.gallery",
                "publish.video",
                "engage.comments_read",
                "engage.comments_reply",
            ],
        ),
        make_provider_descriptor(
            "tiktok.rpa",
            "TikTok (RPA)",
            node_id,
            ["auth.qr", "publish.video", "publish.draft", "analytics.account"],
        ),
    ]


def build_stub_handlers() -> dict[str, CommandHandler]:
    active_accounts: set[str] = set()
    seq = 0

    def _next_id(prefix: str) -> str:
        nonlocal seq
        seq += 1
        return f"{prefix}-{seq}"

    def _parse_payload(cmd: dict[str, Any]) -> dict[str, Any]:
        raw = cmd.get("payloadJson") or "{}"
        return json.loads(raw)

    def handle_start(cmd: dict[str, Any]) -> dict[str, Any]:
        acc_id = cmd.get("accountId", "")
        active_accounts.add(acc_id)
        return {"status": "online", "message": f"worker started {acc_id}"}

    def handle_stop(cmd: dict[str, Any]) -> dict[str, Any]:
        active_accounts.discard(cmd.get("accountId", ""))
        return {"status": "stopped"}

    def handle_health(cmd: dict[str, Any]) -> dict[str, Any]:
        acc_id = cmd.get("accountId", "")
        return {
            "status": "online" if acc_id in active_accounts else "stopped",
            "message": "python rpa worker ready",
        }

    def handle_send(cmd: dict[str, Any]) -> dict[str, Any]:
        req = _parse_payload(cmd)
        return {
            "message_id": _next_id("py-msg"),
            "account_id": cmd.get("accountId", ""),
            "target_id": req.get("target_id", ""),
            "kind": req.get("kind", "text"),
            "text": req.get("text", ""),
            "is_outgoing": True,
        }

    def handle_publish(cmd: dict[str, Any]) -> dict[str, Any]:
        req = _parse_payload(cmd)
        pid = cmd.get("providerId", "")
        platform = pid.split(".", 1)[0] if "." in pid else pid
        return {
            "publication_id": _next_id("py-pub"),
            "account_id": cmd.get("accountId", ""),
            "platform": platform,
            "kind": req.get("kind", "post"),
            "title": req.get("title", ""),
            "body": req.get("body", ""),
            "status": "published",
        }

    return {
        "account.start": handle_start,
        "account.stop": handle_stop,
        "account.health": handle_health,
        "messaging.send": handle_send,
        "publishing.publish": handle_publish,
    }


def main() -> None:
    parser = argparse.ArgumentParser(description="Society v2 Python RPA Bridge Worker")
    parser.add_argument("--hub", default="http://127.0.0.1:8080", help="Society Hub base URL")
    parser.add_argument("--node-id", default="py-rpa-worker-1", help="Unique bridge node ID")
    parser.add_argument("--api-key", default="", help="Optional API/Bridge bearer key")
    args = parser.parse_args()

    client = BridgeClient(
        args.hub,
        args.node_id,
        name="Python RPA Reference Worker",
        providers=default_providers(args.node_id),
        api_key=args.api_key,
    )
    stop_event = threading.Event()
    signal.signal(signal.SIGINT, lambda *_: stop_event.set())
    signal.signal(signal.SIGTERM, lambda *_: stop_event.set())

    print(f"[{time.strftime('%X')}] starting Python RPA worker {args.node_id} -> {args.hub}")
    client.run_worker(build_stub_handlers(), stop_event=stop_event)


if __name__ == "__main__":
    main()
