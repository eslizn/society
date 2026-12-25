/**
 * Live E2E test for the zero-dependency Node.js 22 Remote Bridge SDK.
 *
 * Usage:
 *   node bridges/typescript/test_bridge_e2e.mjs /path/to/society-binary
 */

import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import http from "node:http";
import net from "node:net";

import { buildStubHandlers } from "./rpa_worker.mjs";
import { BridgeClient, encodeEnvelope, makeProviderDescriptor } from "./society_bridge.mjs";

function pickFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      srv.close(() => resolve(addr.port));
    });
    srv.on("error", reject);
  });
}

async function waitHealthz(baseUrl, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const ok = await new Promise((resolve) => {
        const req = http.get(`${baseUrl}/healthz`, { timeout: 1000 }, (res) => {
          res.resume();
          resolve(res.statusCode === 200);
        });
        req.on("error", () => resolve(false));
        req.on("timeout", () => {
          req.destroy();
          resolve(false);
        });
      });
      if (ok) return;
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`society server did not become healthy at ${baseUrl}`);
}

async function main() {
  const binary = process.argv[2];
  assert.ok(binary, "usage: test_bridge_e2e.mjs /path/to/society-bin");

  const port = await pickFreePort();
  const baseUrl = `http://127.0.0.1:${port}`;
  const proc = spawn(binary, ["serve", "--listen", `127.0.0.1:${port}`, "--storage", "memory"], {
    stdio: ["ignore", "pipe", "pipe"],
  });

  const ac = new AbortController();
  let workerPromise = null;

  try {
    await waitHealthz(baseUrl);

    const nodeId = "ts-e2e-node-1";
    const bridge = new BridgeClient(baseUrl, nodeId, {
      name: "TypeScript E2E Bridge",
      providers: [
        makeProviderDescriptor({
          providerId: "xhs.rpa",
          displayName: "Xiaohongshu RPA",
          nodeId,
          staticCaps: ["auth.qr", "messaging.send", "publish.text"],
        }),
        makeProviderDescriptor({
          providerId: "wechat.channels",
          displayName: "WeChat Channels RPA",
          nodeId,
          staticCaps: ["auth.qr", "publish.video"],
        }),
      ],
    });

    let resolveReady;
    const readyPromise = new Promise((r) => (resolveReady = r));
    workerPromise = bridge.runWorker(buildStubHandlers(), {
      signal: ac.signal,
      heartbeatIntervalMs: 2000,
      onReady: resolveReady,
    });

    await Promise.race([
      readyPromise,
      new Promise((_, reject) => setTimeout(() => reject(new Error("WatchCommands ready timeout")), 10000)),
    ]);

    const createRes = await bridge.callUnary("society.v1.AccountService", "CreateAccount", {
      accountId: "xhs-ts-1",
      providerId: "xhs.rpa",
      displayName: "XHS TypeScript Bot",
      writeEnabled: true,
    });
    assert.equal(createRes.account.accountId, "xhs-ts-1");

    const startRes = await bridge.callUnary("society.v1.AccountService", "StartAccount", {
      accountId: "xhs-ts-1",
    });
    assert.equal(startRes.account.status, "ACCOUNT_STATUS_ONLINE");

    const sendRes = await bridge.callUnary("society.v1.MessagingService", "SendMessage", {
      accountId: "xhs-ts-1",
      targetId: "user-99",
      kind: "MESSAGE_KIND_TEXT",
      text: "hello from typescript bridge",
    });
    assert.ok(sendRes.message.messageId.startsWith("ts-msg-"));
    assert.equal(sendRes.message.text, "hello from typescript bridge");

    const pubRes = await bridge.callUnary("society.v1.PublishingService", "PublishContent", {
      accountId: "xhs-ts-1",
      kind: "CONTENT_KIND_POST",
      title: "TS Note",
      body: "published via typescript bridge",
    });
    assert.ok(pubRes.publication.publicationId.startsWith("ts-pub-"));

    const pushRes = await bridge.pushEvents([
      {
        eventId: "ts-evt-1",
        topic: "message.received",
        accountId: "xhs-ts-1",
        platform: "xhs",
        targetId: "user-99",
        message: {
          messageId: "in-ts-1",
          accountId: "xhs-ts-1",
          platform: "xhs",
          targetId: "user-99",
          senderId: "user-99",
          kind: "MESSAGE_KIND_TEXT",
          text: "inbound from typescript",
        },
      },
    ]);
    assert.equal(pushRes.acceptedCount, 1);

    const subFrame = encodeEnvelope({
      cursor: 0,
      accountIds: ["xhs-ts-1"],
      topics: ["message.received"],
      includeBackfill: true,
    });
    const replayedEventId = await new Promise((resolve, reject) => {
      const req = http.request(
        {
          hostname: "127.0.0.1",
          port,
          path: "/society.v1.EventService/SubscribeEvents",
          method: "POST",
          headers: {
            "Content-Type": "application/connect+json",
            Accept: "application/connect+json",
            "Connect-Protocol-Version": "1",
            "Content-Length": String(subFrame.length),
          },
          timeout: 5000,
        },
        (res) => {
          if (res.statusCode !== 200) {
            reject(new Error(`SubscribeEvents HTTP ${res.statusCode}`));
            return;
          }
          let buf = Buffer.alloc(0);
          res.on("data", (chunk) => {
            buf = buf.length === 0 ? chunk : Buffer.concat([buf, chunk]);
            while (buf.length >= 5) {
              const flags = buf.readUInt8(0);
              const len = buf.readUInt32BE(1);
              if (buf.length < 5 + len) break;
              const payload = buf.subarray(5, 5 + len);
              buf = buf.subarray(5 + len);
              if (flags & 0x02) {
                res.destroy();
                reject(new Error("SubscribeEvents ended before replaying ts-evt-1"));
                return;
              }
              if (payload.length > 0) {
                const frame = JSON.parse(payload.toString("utf8"));
                if (frame.event && frame.event.eventId === "ts-evt-1") {
                  res.destroy();
                  resolve(frame.event.eventId);
                  return;
                }
              }
            }
          });
          res.on("error", reject);
        }
      );
      req.on("timeout", () => req.destroy(new Error("SubscribeEvents timed out")));
      req.on("error", reject);
      req.write(subFrame);
      req.end();
    });
    assert.equal(replayedEventId, "ts-evt-1");

    console.log(
      JSON.stringify({
        ok: true,
        bridge: "typescript",
        message_id: sendRes.message.messageId,
        publication_id: pubRes.publication.publicationId,
        replayed_event_id: replayedEventId,
        latest_cursor: pushRes.latestCursor,
      })
    );
  } finally {
    ac.abort();
    if (workerPromise) {
      await Promise.race([workerPromise.catch(() => {}), new Promise((r) => setTimeout(r, 2000))]);
    }
    proc.kill("SIGTERM");
    await new Promise((resolve) => {
      const t = setTimeout(() => {
        proc.kill("SIGKILL");
        resolve();
      }, 3000);
      proc.once("exit", () => {
        clearTimeout(t);
        resolve();
      });
    });
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
