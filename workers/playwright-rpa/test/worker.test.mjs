import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import test from 'node:test';

import { ExecutorClient, applyAccountCredentials, classifyWorkerError } from '../src/client.mjs';

test('ExecutorClient sends bearer auth and parses JSON responses across protocol endpoints', async () => {
    const seen = [];
    const fakeFetch = async (url, init = {}) => {
        seen.push({ url, method: init.method || 'GET', headers: init.headers, body: init.body });
        if (url.endsWith('/api/executors/heartbeat')) {
            return new Response(JSON.stringify({ ok: true, pending_auth_sessions: [{ session_id: 'qr_1' }] }), {
                status: 200,
            });
        }
        if (url.includes('/api/media/signed/')) {
            return new Response(Buffer.from('PNG_BYTES'), { status: 200 });
        }
        return new Response(JSON.stringify({ ok: true }), { status: 200 });
    };

    const client = new ExecutorClient({
        serverUrl: 'https://panel.example.com/',
        token: 'exec_test_token',
        fetchImpl: fakeFetch,
    });

    const hb = await client.heartbeat({ status: 'online', platforms: ['xiaohongshu'] });
    assert.equal(hb.ok, true);
    assert.equal(hb.pending_auth_sessions.length, 1);
    assert.equal(seen[0].headers.Authorization, 'Bearer exec_test_token');

    const bundle = await client.downloadMedia([
        { id: 9, original_name: 'cover photo.png', signed_url: 'https://panel.example.com/api/media/signed/9?sig=abc' },
    ]);
    assert.equal(bundle.files.length, 1);
    const content = await fs.readFile(bundle.files[0].localPath, 'utf8');
    assert.equal(content, 'PNG_BYTES');
    await bundle.cleanup();
});

test('applyAccountCredentials restores storage_state cookies or parses Cookie header strings', async () => {
    const added = [];
    const fakeContext = {
        addCookies: async (cookies) => added.push(...cookies),
    };

    await applyAccountCredentials(
        fakeContext,
        { credentials: { cookie_header: 'a1=abc123; web_session=xyz789' } },
        '.xiaohongshu.com',
    );
    assert.equal(added.length, 2);
    assert.deepEqual(added[0], {
        name: 'a1',
        value: 'abc123',
        domain: '.xiaohongshu.com',
        path: '/',
    });
});

test('classifyWorkerError maps expired sessions, captchas, and rate limits consistently', () => {
    const auth = classifyWorkerError(Object.assign(new Error('redirected to login'), { code: 'auth_expired' }));
    assert.equal(auth.outcome, 'auth_expired');

    const risk = classifyWorkerError(new Error('Slider captcha detected on publish page'));
    assert.equal(risk.outcome, 'risk_challenge');
    assert.equal(risk.cooldown_seconds, 1800);

    const rl = classifyWorkerError(new Error('Rate limit exceeded'));
    assert.equal(rl.outcome, 'rate_limited');
});
