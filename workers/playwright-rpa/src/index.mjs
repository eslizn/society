import os from 'node:os';
import { chromium } from 'playwright';

import { ExecutorClient, classifyWorkerError } from './client.mjs';
import { douyinAdapter } from './adapters/douyin.mjs';
import { wechatChannelsAdapter } from './adapters/wechat_channels.mjs';
import { xiaohongshuAdapter } from './adapters/xiaohongshu.mjs';

const ADAPTERS = {
    xiaohongshu: xiaohongshuAdapter,
    douyin: douyinAdapter,
    wechat_channels: wechatChannelsAdapter,
};

function parsePlatforms(raw) {
    const list = (raw || 'xiaohongshu,douyin,wechat_channels')
        .split(',')
        .map((s) => s.trim().toLowerCase())
        .filter((p) => Boolean(ADAPTERS[p]));
    return list.length > 0 ? list : ['xiaohongshu'];
}

export async function runWorkerLoop({
    client,
    browser,
    platforms = ['xiaohongshu', 'douyin', 'wechat_channels'],
    regionTag = '',
    heartbeatIntervalMs = 15_000,
    pollIntervalMs = 3_000,
    leaseSeconds = 180,
    signal,
    logger = console,
}) {
    const activeAuthSessions = new Set();
    let activeJobs = 0;
    let lastError = '';

    async function sendHeartbeat() {
        const res = await client.heartbeat({
            status: lastError ? 'degraded' : 'online',
            platforms,
            region_tag: regionTag,
            max_concurrency: 1,
            worker_version: '0.1.0',
            browser: `chromium/${browser.version()}`,
            active_jobs: activeJobs,
            host: os.hostname(),
            last_error: lastError,
        });

        const pendingAuth = Array.isArray(res?.pending_auth_sessions) ? res.pending_auth_sessions : [];
        for (const sess of pendingAuth) {
            if (activeAuthSessions.has(sess.session_id)) {
                continue;
            }
            const adapter = ADAPTERS[sess.platform];
            if (!adapter) {
                continue;
            }
            activeAuthSessions.add(sess.session_id);
            void adapter
                .runQRLogin({
                    browser,
                    session: sess,
                    reportProgress: (payload) => client.updateAuthSession(sess.session_id, payload),
                })
                .catch(async (err) => {
                    logger.error(`[auth:${sess.session_id}] failed:`, err?.message || err);
                    await client
                        .updateAuthSession(sess.session_id, {
                            status: 'failed',
                            error_message: err?.message || String(err),
                        })
                        .catch(() => {});
                })
                .finally(() => {
                    activeAuthSessions.delete(sess.session_id);
                });
        }
    }

    async function processOneTask() {
        const claimed = await client.claimTask({
            platforms,
            lease_seconds: leaseSeconds,
        });
        const claim = claimed?.task;
        if (!claim) {
            return false;
        }

        const adapter = ADAPTERS[claim.platform];
        if (!adapter) {
            await client.reportTask(claim.id, {
                outcome: 'failed',
                error_message: `No Playwright adapter loaded for platform ${claim.platform}`,
            });
            return true;
        }

        activeJobs++;
        let mediaBundle = { files: [], cleanup: async () => {} };
        try {
            mediaBundle = await client.downloadMedia(claim.media || []);
            const result = await adapter.executeTask({
                browser,
                claim,
                localFiles: mediaBundle.files,
            });
            lastError = '';
            await client.reportTask(claim.id, {
                outcome: result?.outcome || 'done',
                remote_post_id: result?.remote_post_id || '',
                remote_url: result?.remote_url || '',
                updated_credentials: result?.updated_credentials,
            });
        } catch (err) {
            lastError = err?.message || String(err);
            logger.error(`[task:${claim.id}] execution failed:`, lastError);
            await client.reportTask(claim.id, classifyWorkerError(err));
        } finally {
            activeJobs = Math.max(0, activeJobs - 1);
            await mediaBundle.cleanup().catch(() => {});
        }

        return true;
    }

    let nextHeartbeatAt = 0;
    while (!signal?.aborted) {
        const now = Date.now();
        if (now >= nextHeartbeatAt) {
            try {
                await sendHeartbeat();
                nextHeartbeatAt = Date.now() + heartbeatIntervalMs;
            } catch (err) {
                logger.error('[heartbeat] error:', err?.message || err);
                nextHeartbeatAt = Date.now() + Math.min(heartbeatIntervalMs, 5_000);
            }
        }

        try {
            const processed = await processOneTask();
            if (processed) {
                continue;
            }
        } catch (err) {
            lastError = err?.message || String(err);
            logger.error('[claim] error:', lastError);
        }

        await new Promise((resolve) => setTimeout(resolve, pollIntervalMs));
    }
}

async function main() {
    const serverUrl = process.env.EXECUTOR_SERVER_URL || 'http://127.0.0.1:8090';
    const token = process.env.EXECUTOR_TOKEN || '';
    if (!token) {
        console.error('EXECUTOR_TOKEN is required. Issue a node token under Executor nodes in the web console.');
        process.exit(1);
    }

    const platforms = parsePlatforms(process.env.EXECUTOR_PLATFORMS);
    const headless = process.env.EXECUTOR_HEADLESS !== 'false';
    const heartbeatIntervalMs = Number(process.env.EXECUTOR_HEARTBEAT_MS || 15_000);
    const pollIntervalMs = Number(process.env.EXECUTOR_POLL_MS || 3_000);
    const leaseSeconds = Number(process.env.EXECUTOR_LEASE_SECONDS || 180);
    const regionTag = process.env.EXECUTOR_REGION_TAG || '';

    const client = new ExecutorClient({ serverUrl, token });
    const browser = await chromium.launch({ headless });
    const ac = new AbortController();

    for (const sig of ['SIGINT', 'SIGTERM']) {
        process.on(sig, () => ac.abort());
    }

    console.log(`[rpa-worker] connecting to ${serverUrl} (platforms: ${platforms.join(', ')}, headless: ${headless})`);

    try {
        await runWorkerLoop({
            client,
            browser,
            platforms,
            regionTag,
            heartbeatIntervalMs,
            pollIntervalMs,
            leaseSeconds,
            signal: ac.signal,
        });
    } finally {
        await browser.close();
    }
}

if (import.meta.url === `file://${process.argv[1]}`) {
    main().catch((err) => {
        console.error(err);
        process.exit(1);
    });
}
