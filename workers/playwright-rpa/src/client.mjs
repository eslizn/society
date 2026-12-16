import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';

/**
 * HTTP client for the Control Plane Remote Executor Protocol.
 * Authenticates via `Authorization: Bearer exec_...` against the 5 JSON endpoints.
 */
export class ExecutorClient {
    constructor({ serverUrl, token, fetchImpl = fetch }) {
        if (!serverUrl) {
            throw new Error('serverUrl is required');
        }
        if (!token) {
            throw new Error('token is required');
        }
        this.baseUrl = serverUrl.replace(/\/+$/, '');
        this.token = token;
        this.fetch = fetchImpl;
    }

    async request(method, pathname, body) {
        const url = `${this.baseUrl}${pathname}`;
        const res = await this.fetch(url, {
            method,
            headers: {
                Authorization: `Bearer ${this.token}`,
                'Content-Type': 'application/json',
                Accept: 'application/json',
            },
            body: body === undefined ? undefined : JSON.stringify(body),
        });

        const text = await res.text();
        let json = {};
        if (text) {
            try {
                json = JSON.parse(text);
            } catch {
                throw new Error(`HTTP ${res.status} non-JSON response from ${pathname}: ${text.slice(0, 200)}`);
            }
        }

        if (!res.ok) {
            throw new Error(`HTTP ${res.status} from ${pathname}: ${json.error || res.statusText}`);
        }

        return json;
    }

    heartbeat(payload) {
        return this.request('POST', '/api/executors/heartbeat', payload);
    }

    claimTask(payload = {}) {
        return this.request('POST', '/api/executors/tasks/claim', payload);
    }

    reportTask(taskId, report) {
        return this.request('POST', `/api/executors/tasks/${taskId}/report`, report);
    }

    pushEvents(payload) {
        return this.request('POST', '/api/executors/events', payload);
    }

    updateAuthSession(sessionId, payload) {
        return this.request('POST', `/api/executors/auth/${encodeURIComponent(sessionId)}/update`, payload);
    }

    /**
     * Downloads signed media assets attached to a claimed DeliveryTask into an
     * isolated temporary directory and returns a cleanup callback.
     */
    async downloadMedia(mediaItems = []) {
        const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'rpa-media-'));
        const downloaded = [];

        try {
            for (const item of mediaItems) {
                if (!item?.signed_url) {
                    continue;
                }
                const res = await this.fetch(item.signed_url);
                if (!res.ok) {
                    throw new Error(`Failed to fetch signed media #${item.id}: HTTP ${res.status}`);
                }
                const buf = Buffer.from(await res.arrayBuffer());
                const safeName = path
                    .basename(item.original_name || `asset_${item.id}`)
                    .replace(/[^a-zA-Z0-9._-]/g, '_');
                const filePath = path.join(dir, `${item.id}_${safeName}`);
                await fs.writeFile(filePath, buf);
                downloaded.push({
                    ...item,
                    localPath: filePath,
                });
            }
        } catch (err) {
            await fs.rm(dir, { recursive: true, force: true });
            throw err;
        }

        return {
            files: downloaded,
            cleanup: () => fs.rm(dir, { recursive: true, force: true }),
        };
    }
}

/**
 * Restores stored Playwright storageState or Cookie header string onto a BrowserContext.
 */
export async function applyAccountCredentials(context, account, defaultDomain) {
    const creds = account?.credentials || {};
    if (creds.storage_state?.cookies && Array.isArray(creds.storage_state.cookies)) {
        await context.addCookies(creds.storage_state.cookies);
        return;
    }
    if (Array.isArray(creds.cookies) && creds.cookies.length > 0) {
        await context.addCookies(creds.cookies);
        return;
    }
    if (typeof creds.cookie_header === 'string' && creds.cookie_header.trim() !== '' && defaultDomain) {
        const parsed = creds.cookie_header
            .split(';')
            .map((pair) => pair.trim())
            .filter(Boolean)
            .map((pair) => {
                const idx = pair.indexOf('=');
                if (idx <= 0) return null;
                return {
                    name: pair.slice(0, idx).trim(),
                    value: pair.slice(idx + 1).trim(),
                    domain: defaultDomain,
                    path: '/',
                };
            })
            .filter(Boolean);
        if (parsed.length > 0) {
            await context.addCookies(parsed);
        }
    }
}

/**
 * Maps an adapter error or captcha page detection to a normalized report payload.
 */
export function classifyWorkerError(err) {
    const msg = err?.message || String(err);
    if (err?.code === 'auth_expired' || /login|unauth|expired|cookie/i.test(msg)) {
        return { outcome: 'auth_expired', error_message: msg };
    }
    if (err?.code === 'risk_challenge' || /captcha|slider|verify|risk|forbidden/i.test(msg)) {
        return { outcome: 'risk_challenge', cooldown_seconds: 1800, error_message: msg };
    }
    if (err?.code === 'rate_limited' || /rate limit|too many/i.test(msg)) {
        return { outcome: 'rate_limited', retry_after_seconds: 120, error_message: msg };
    }
    return { outcome: 'failed', error_message: msg };
}
