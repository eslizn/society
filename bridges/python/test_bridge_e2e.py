"""Live E2E test for the zero-dependency Python Remote Bridge SDK.

Usage:
    python3 bridges/python/test_bridge_e2e.py /path/to/society-binary
"""

from __future__ import annotations

import json
import socket
import struct
import subprocess
import sys
import threading
import time
import urllib.request
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from rpa_worker import build_stub_handlers
from society_bridge import BridgeClient, _read_exact, make_provider_descriptor


def pick_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def wait_healthz(url: str, timeout: float = 10.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            with urllib.request.urlopen(url + "/healthz", timeout=1.0) as resp:
                if resp.status == 200:
                    return
        except Exception:
            time.sleep(0.1)
    raise TimeoutError(f"society server did not become healthy at {url}")


def main() -> None:
    if len(sys.argv) < 2:
        raise SystemExit("usage: test_bridge_e2e.py /path/to/society-bin")
    binary = sys.argv[1]
    port = pick_free_port()
    base_url = f"http://127.0.0.1:{port}"

    proc = subprocess.Popen(
        [binary, "serve", "--listen", f"127.0.0.1:{port}", "--storage", "memory"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    stop_event = threading.Event()
    ready_event = threading.Event()
    worker_thread: threading.Thread | None = None

    try:
        wait_healthz(base_url)

        node_id = "py-e2e-node-1"
        bridge = BridgeClient(
            base_url,
            node_id,
            name="Python E2E Bridge",
            providers=[
                make_provider_descriptor(
                    "xhs.rpa",
                    "Xiaohongshu RPA",
                    node_id,
                    ["auth.qr", "messaging.send", "publish.text"],
                ),
                make_provider_descriptor(
                    "wechat.personal",
                    "WeChat Personal",
                    node_id,
                    ["auth.qr", "messaging.send"],
                ),
            ],
        )

        worker_thread = threading.Thread(
            target=bridge.run_worker,
            kwargs={
                "handlers": build_stub_handlers(),
                "stop_event": stop_event,
                "ready_event": ready_event,
                "heartbeat_interval": 2.0,
                "heartbeat_interval_ms": 2000,
            },
            daemon=True,
        )
        worker_thread.start()
        if not ready_event.wait(timeout=10.0):
            raise RuntimeError("Python bridge WatchCommands stream did not emit ready frame")

        # Create and start an account on xhs.rpa via ConnectRPC JSON.
        create_res = bridge.call_unary(
            "society.v1.AccountService",
            "CreateAccount",
            {
                "accountId": "xhs-py-1",
                "providerId": "xhs.rpa",
                "displayName": "XHS Python Bot",
                "writeEnabled": True,
            },
        )
        assert create_res["account"]["accountId"] == "xhs-py-1", create_res

        start_res = bridge.call_unary(
            "society.v1.AccountService",
            "StartAccount",
            {"accountId": "xhs-py-1"},
        )
        assert start_res["account"]["status"] == "ACCOUNT_STATUS_ONLINE", start_res

        # Dispatch SendMessage through hub -> WatchCommands -> Python handler -> ReportResult.
        send_res = bridge.call_unary(
            "society.v1.MessagingService",
            "SendMessage",
            {
                "accountId": "xhs-py-1",
                "targetId": "user-42",
                "kind": "MESSAGE_KIND_TEXT",
                "text": "hello from python bridge",
            },
        )
        msg = send_res["message"]
        assert msg["messageId"].startswith("py-msg-"), msg
        assert msg["text"] == "hello from python bridge", msg

        # Dispatch PublishContent through hub -> WatchCommands -> Python handler -> ReportResult.
        pub_res = bridge.call_unary(
            "society.v1.PublishingService",
            "PublishContent",
            {
                "accountId": "xhs-py-1",
                "kind": "CONTENT_KIND_POST",
                "title": "XHS Note",
                "body": "published via python bridge",
            },
        )
        pub = pub_res["publication"]
        assert pub["publicationId"].startswith("py-pub-"), pub

        # Push an inbound event and verify persistence via EventService.
        push_res = bridge.push_events(
            [
                {
                    "eventId": "py-evt-1",
                    "topic": "message.received",
                    "accountId": "xhs-py-1",
                    "platform": "xhs",
                    "targetId": "user-42",
                    "message": {
                        "messageId": "in-py-1",
                        "accountId": "xhs-py-1",
                        "platform": "xhs",
                        "targetId": "user-42",
                        "senderId": "user-42",
                        "kind": "MESSAGE_KIND_TEXT",
                        "text": "inbound from python",
                    },
                }
            ]
        )
        assert push_res["acceptedCount"] == 1, push_res
        # Verify the pushed event is persisted and replayed via EventService/SubscribeEvents.
        replayed_event_id = ""
        req_frame = struct.pack(
            ">BI",
            0,
            len(
                (
                    sub_raw := json.dumps(
                        {
                            "cursor": 0,
                            "accountIds": ["xhs-py-1"],
                            "topics": ["message.received"],
                            "includeBackfill": True,
                        }
                    ).encode("utf-8")
                )
            ),
        ) + sub_raw
        sub_conn = bridge._connect(timeout=5.0)
        try:
            hdrs = bridge._headers("application/connect+json")
            hdrs["Accept"] = "application/connect+json"
            sub_conn.request("POST", "/society.v1.EventService/SubscribeEvents", body=req_frame, headers=hdrs)
            sub_resp = sub_conn.getresponse()
            assert sub_resp.status == 200, f"SubscribeEvents HTTP {sub_resp.status}"
            for _ in range(10):
                fhdr = _read_exact(sub_resp, 5)
                if not fhdr:
                    break
                flags, length = struct.unpack(">BI", fhdr)
                fdata = _read_exact(sub_resp, length) if length > 0 else b""
                if flags & 0x02 or not fdata:
                    break
                frame = json.loads(fdata.decode("utf-8"))
                ev = frame.get("event")
                if ev and ev.get("eventId") == "py-evt-1":
                    replayed_event_id = ev["eventId"]
                    break
        finally:
            sub_conn.close()
        assert replayed_event_id == "py-evt-1", "pushed event py-evt-1 not replayed via SubscribeEvents"

        print(
            json.dumps(
                {
                    "ok": True,
                    "bridge": "python",
                    "message_id": msg["messageId"],
                    "publication_id": pub["publicationId"],
                    "replayed_event_id": replayed_event_id,
                    "latest_cursor": push_res.get("latestCursor"),
                }
            )
        )
    finally:
        stop_event.set()
        if worker_thread is not None:
            worker_thread.join(timeout=3.0)
        proc.terminate()
        try:
            proc.wait(timeout=5.0)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=2.0)


if __name__ == "__main__":
    main()
