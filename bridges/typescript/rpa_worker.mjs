/**
 * Reference multi-platform RPA worker built on society_bridge.mjs.
 * Registers wechat.personal, wechat.channels, xhs.rpa, and tiktok.rpa.
 */

import { BridgeClient, makeProviderDescriptor } from "./society_bridge.mjs";

export function defaultProviders(nodeId) {
  return [
    makeProviderDescriptor({
      providerId: "wechat.personal",
      displayName: "WeChat Personal (RPA)",
      nodeId,
      staticCaps: [
        "auth.qr",
        "messaging.send",
        "messaging.reply",
        "directory.targets",
        "directory.contacts",
        "room.read",
      ],
    }),
    makeProviderDescriptor({
      providerId: "wechat.channels",
      displayName: "WeChat Channels (RPA)",
      nodeId,
      staticCaps: ["auth.qr", "publish.video", "publish.draft", "analytics.content"],
    }),
    makeProviderDescriptor({
      providerId: "xhs.rpa",
      displayName: "Xiaohongshu (RPA)",
      nodeId,
      staticCaps: [
        "auth.qr",
        "messaging.send",
        "publish.text",
        "publish.gallery",
        "publish.video",
        "engage.comments_read",
        "engage.comments_reply",
      ],
    }),
    makeProviderDescriptor({
      providerId: "tiktok.rpa",
      displayName: "TikTok (RPA)",
      nodeId,
      staticCaps: ["auth.qr", "publish.video", "publish.draft", "analytics.account"],
    }),
  ];
}

export function buildStubHandlers() {
  const activeAccounts = new Set();
  let seq = 0;
  const nextId = (prefix) => `${prefix}-${++seq}`;
  const parsePayload = (cmd) => JSON.parse(cmd.payloadJson || "{}");

  return {
    "account.start": (cmd) => {
      activeAccounts.add(cmd.accountId);
      return { status: "online", message: `ts worker started ${cmd.accountId}` };
    },
    "account.stop": (cmd) => {
      activeAccounts.delete(cmd.accountId);
      return { status: "stopped" };
    },
    "account.health": (cmd) => ({
      status: activeAccounts.has(cmd.accountId) ? "online" : "stopped",
      message: "typescript rpa worker ready",
    }),
    "messaging.send": (cmd) => {
      const req = parsePayload(cmd);
      return {
        message_id: nextId("ts-msg"),
        account_id: cmd.accountId,
        target_id: req.target_id || "",
        kind: req.kind || "text",
        text: req.text || "",
        is_outgoing: true,
      };
    },
    "publishing.publish": (cmd) => {
      const req = parsePayload(cmd);
      const pid = cmd.providerId || "";
      const platform = pid.includes(".") ? pid.split(".", 1)[0] : pid;
      return {
        publication_id: nextId("ts-pub"),
        account_id: cmd.accountId,
        platform,
        kind: req.kind || "post",
        title: req.title || "",
        body: req.body || "",
        status: "published",
      };
    },
  };
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const args = process.argv.slice(2);
  const getArg = (flag, fallback) => {
    const idx = args.indexOf(flag);
    return idx >= 0 && args[idx + 1] ? args[idx + 1] : fallback;
  };
  const hub = getArg("--hub", "http://127.0.0.1:8080");
  const nodeId = getArg("--node-id", "ts-rpa-worker-1");
  const apiKey = getArg("--api-key", "");

  const client = new BridgeClient(hub, nodeId, {
    name: "TypeScript RPA Reference Worker",
    providers: defaultProviders(nodeId),
    apiKey,
  });

  const ac = new AbortController();
  process.on("SIGINT", () => ac.abort());
  process.on("SIGTERM", () => ac.abort());

  console.log(`starting TypeScript RPA worker ${nodeId} -> ${hub}`);
  client.runWorker(buildStubHandlers(), { signal: ac.signal });
}
