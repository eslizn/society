/**
 * Zero-dependency Node.js 22+ Remote Bridge SDK for Society v2.
 *
 * Uses only Node.js built-ins (node:http, node:https, node:buffer) to speak
 * ConnectRPC JSON unary calls and 5-byte enveloped ServerStream WatchCommands.
 */

import http from "node:http";
import https from "node:https";

/**
 * Encode a JSON object into a 5-byte ConnectRPC envelope frame.
 * @param {Record<string, unknown>} payload
 * @param {number} [flags=0]
 * @returns {Buffer}
 */
export function encodeEnvelope(payload, flags = 0) {
  const raw = Buffer.from(JSON.stringify(payload), "utf8");
  const frame = Buffer.allocUnsafe(5 + raw.length);
  frame.writeUInt8(flags, 0);
  frame.writeUInt32BE(raw.length, 1);
  raw.copy(frame, 5);
  return frame;
}

/**
 * Build a proto3 camelCase ProviderInfo object for BridgeService/RegisterNode.
 * @param {object} opts
 * @param {string} opts.providerId
 * @param {string} opts.displayName
 * @param {string} opts.nodeId
 * @param {string[]} opts.staticCaps
 * @param {string} [opts.platform]
 * @param {string} [opts.description]
 * @param {string} [opts.version="1.0.0"]
 */
export function makeProviderDescriptor({
  providerId,
  displayName,
  nodeId,
  staticCaps,
  platform = "",
  description = "",
  version = "1.0.0",
}) {
  const resolvedPlatform = platform || (providerId.includes(".") ? providerId.split(".", 1)[0] : providerId);
  const caps = [...staticCaps];
  if (!caps.includes("runtime.remote_bridge")) {
    caps.unshift("runtime.remote_bridge");
  }
  return {
    providerId,
    platform: resolvedPlatform,
    displayName,
    description: description || `Remote bridge provider ${providerId}`,
    version,
    remote: true,
    nodeId,
    capabilities: {
      staticCaps: caps,
    },
  };
}

export class BridgeClient {
  /**
   * @param {string} baseUrl
   * @param {string} nodeId
   * @param {object} [opts]
   * @param {string} [opts.name]
   * @param {string} [opts.version="1.0.0"]
   * @param {Array<Record<string, unknown>>} [opts.providers=[]]
   * @param {string} [opts.apiKey=""]
   * @param {Record<string, string>} [opts.labels={}]
   */
  constructor(baseUrl, nodeId, opts = {}) {
    const url = new URL(baseUrl.replace(/\/+$/, ""));
    if (url.protocol !== "http:" && url.protocol !== "https:") {
      throw new Error(`Unsupported protocol in baseUrl: ${baseUrl}`);
    }
    this.url = url;
    this.transport = url.protocol === "https:" ? https : http;
    this.basePath = url.pathname.replace(/\/+$/, "");
    this.nodeId = nodeId;
    this.name = opts.name || nodeId;
    this.version = opts.version || "1.0.0";
    this.providers = opts.providers || [];
    this.apiKey = opts.apiKey || "";
    this.labels = opts.labels || {};
  }

  _headers(contentType) {
    /** @type {Record<string, string>} */
    const hdrs = {
      "Content-Type": contentType,
      "Connect-Protocol-Version": "1",
    };
    if (this.apiKey) {
      hdrs["Authorization"] = `Bearer ${this.apiKey}`;
    }
    return hdrs;
  }

  /**
   * Invoke any ConnectRPC unary JSON endpoint.
   * @param {string} service
   * @param {string} method
   * @param {Record<string, unknown>} payload
   * @param {number} [timeoutMs=30000]
   * @returns {Promise<any>}
   */
  callUnary(service, method, payload, timeoutMs = 30000) {
    const body = Buffer.from(JSON.stringify(payload), "utf8");
    const reqPath = `${this.basePath}/${service}/${method}`;
    const headers = this._headers("application/json");
    headers["Content-Length"] = String(body.length);

    return new Promise((resolve, reject) => {
      const req = this.transport.request(
        {
          hostname: this.url.hostname,
          port: this.url.port || (this.url.protocol === "https:" ? 443 : 80),
          path: reqPath,
          method: "POST",
          headers,
          timeout: timeoutMs,
        },
        (res) => {
          const chunks = [];
          res.on("data", (c) => chunks.push(c));
          res.on("end", () => {
            const raw = Buffer.concat(chunks).toString("utf8");
            const code = res.statusCode || 0;
            if (code < 200 || code >= 300) {
              reject(new Error(`ConnectRPC ${service}/${method} HTTP ${code}: ${raw}`));
              return;
            }
            if (!raw) {
              resolve({});
              return;
            }
            try {
              resolve(JSON.parse(raw));
            } catch (err) {
              reject(err);
            }
          });
        }
      );
      req.on("timeout", () => req.destroy(new Error(`ConnectRPC ${service}/${method} timed out`)));
      req.on("error", reject);
      req.write(body);
      req.end();
    });
  }

  registerNode() {
    return this.callUnary("society.v1.BridgeService", "RegisterNode", {
      nodeId: this.nodeId,
      name: this.name,
      version: this.version,
      providers: this.providers,
      labels: this.labels,
    });
  }

  heartbeat({
    status = "BRIDGE_NODE_STATUS_ONLINE",
    activeAccountIds = [],
    accountStatuses = {},
  } = {}) {
    return this.callUnary("society.v1.BridgeService", "Heartbeat", {
      nodeId: this.nodeId,
      status,
      activeAccountIds,
      accountStatuses,
    });
  }

  reportResult(
    commandId,
    { ok = true, payload = {}, payloadJson = undefined, errorCode = "", errorMessage = "", retryable = false } = {}
  ) {
    return this.callUnary("society.v1.BridgeService", "ReportResult", {
      nodeId: this.nodeId,
      commandId,
      ok,
      errorCode,
      errorMessage,
      retryable,
      payloadJson: payloadJson !== undefined ? payloadJson : JSON.stringify(payload),
    });
  }

  pushEvents(events) {
    return this.callUnary("society.v1.BridgeService", "PushEvents", {
      nodeId: this.nodeId,
      events,
    });
  }

  /**
   * Open ConnectRPC ServerStream WatchCommands and yield decoded envelope objects.
   * @param {object} [opts]
   * @param {number} [opts.maxInflight=8]
   * @param {number} [opts.heartbeatIntervalMs=15000]
   * @param {AbortSignal} [opts.signal]
   * @returns {AsyncGenerator<any, void, unknown>}
   */
  async *watchCommands({ maxInflight = 8, heartbeatIntervalMs = 15000, signal } = {}) {
    const reqFrame = encodeEnvelope({
      nodeId: this.nodeId,
      maxInflight,
      heartbeatIntervalMs,
    });
    const reqPath = `${this.basePath}/society.v1.BridgeService/WatchCommands`;
    const headers = this._headers("application/connect+json");
    headers["Accept"] = "application/connect+json";
    headers["Content-Length"] = String(reqFrame.length);

    const res = await new Promise((resolve, reject) => {
      const req = this.transport.request(
        {
          hostname: this.url.hostname,
          port: this.url.port || (this.url.protocol === "https:" ? 443 : 80),
          path: reqPath,
          method: "POST",
          headers,
          signal,
        },
        (response) => {
          const code = response.statusCode || 0;
          if (code < 200 || code >= 300) {
            const chunks = [];
            response.on("data", (c) => chunks.push(c));
            response.on("end", () => {
              reject(new Error(`WatchCommands HTTP ${code}: ${Buffer.concat(chunks).toString("utf8")}`));
            });
            return;
          }
          resolve(response);
        }
      );
      req.on("error", reject);
      req.write(reqFrame);
      req.end();
    });

    let buf = Buffer.alloc(0);
    for await (const chunk of res) {
      buf = buf.length === 0 ? chunk : Buffer.concat([buf, chunk]);
      while (buf.length >= 5) {
        const flags = buf.readUInt8(0);
        const len = buf.readUInt32BE(1);
        if (buf.length < 5 + len) {
          break;
        }
        const payload = buf.subarray(5, 5 + len);
        buf = buf.subarray(5 + len);
        if (flags & 0x02) {
          if (payload.length > 0) {
            const endObj = JSON.parse(payload.toString("utf8"));
            if (endObj.error) {
              throw new Error(`WatchCommands stream error: ${JSON.stringify(endObj.error)}`);
            }
          }
          return;
        }
        if (flags & 0x01) {
          throw new Error("Compressed ConnectRPC envelopes are not supported by zero-dep Node client");
        }
        if (payload.length > 0) {
          yield JSON.parse(payload.toString("utf8"));
        }
      }
    }
  }

  /**
   * Register node, maintain heartbeat timer, and dispatch incoming commands until aborted.
   * @param {Record<string, (cmd: any) => Promise<any> | any>} handlers
   * @param {object} [opts]
   * @param {AbortSignal} [opts.signal]
   * @param {() => void} [opts.onReady]
   * @param {number} [opts.reconnectDelayMs=1000]
   * @param {number} [opts.heartbeatIntervalMs=10000]
   * @param {() => string[]} [opts.activeAccountIds]
   */
  async runWorker(
    handlers,
    {
      signal,
      onReady,
      reconnectDelayMs = 1000,
      heartbeatIntervalMs = 10000,
      activeAccountIds,
    } = {}
  ) {
    let registered = false;
    let readyFired = false;
    const hbTimer = setInterval(async () => {
      if (signal?.aborted || !registered) {
        return;
      }
      try {
        const ids = activeAccountIds ? activeAccountIds() : [];
        const resp = await this.heartbeat({ activeAccountIds: ids });
        if (resp?.reRegisterRequired) {
          await this.registerNode();
        }
      } catch {
        // Ignore transient heartbeat errors; watch stream reconnects.
      }
    }, heartbeatIntervalMs);
    hbTimer.unref?.();

    try {
      while (!signal?.aborted) {
        try {
          if (!registered) {
            await this.registerNode();
            registered = true;
          }
          for await (const frame of this.watchCommands({ heartbeatIntervalMs, signal })) {
            if (signal?.aborted) {
              return;
            }
            if (frame.control && !readyFired) {
              readyFired = true;
              onReady?.();
            }
            if (frame.command) {
              await this._dispatchCommand(frame.command, handlers);
            }
          }
        } catch (err) {
          if (signal?.aborted) {
            return;
          }
          registered = false;
          await new Promise((r) => setTimeout(r, reconnectDelayMs));
        }
      }
    } finally {
      clearInterval(hbTimer);
    }
  }

  async _dispatchCommand(cmd, handlers) {
    const cmdId = cmd.commandId || "";
    const method = cmd.method || "";
    const handler = handlers[method];
    if (!handler) {
      await this.reportResult(cmdId, {
        ok: false,
        errorCode: "unsupported_capability",
        errorMessage: `typescript bridge handler not implemented for method ${JSON.stringify(method)}`,
        retryable: false,
      });
      return;
    }
    try {
      const result = await handler(cmd);
      await this.reportResult(cmdId, { ok: true, payload: result ?? {} });
    } catch (err) {
      await this.reportResult(cmdId, {
        ok: false,
        errorCode: "upstream_temporary",
        errorMessage: err instanceof Error ? err.message : String(err),
        retryable: false,
      });
    }
  }
}
