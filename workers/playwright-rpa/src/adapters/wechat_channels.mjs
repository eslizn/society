import { applyAccountCredentials } from '../client.mjs';

const CHANNELS_LOGIN_URL = 'https://channels.weixin.qq.com/login.html';
const CHANNELS_CREATE_URL = 'https://channels.weixin.qq.com/platform/post/create';

export const wechatChannelsAdapter = {
    platform: 'wechat_channels',
    defaultDomain: '.qq.com',

    async runQRLogin({ browser, session, reportProgress, timeoutMs = 240_000 }) {
        const context = await browser.newContext({
            viewport: { width: 1280, height: 860 },
            locale: 'zh-CN',
        });
        const page = await context.newPage();

        try {
            await page.goto(CHANNELS_LOGIN_URL, { waitUntil: 'domcontentloaded', timeout: 30_000 });
            await page.waitForTimeout(1500);

            const qrTarget = page.locator('img[class*="qrcode"], canvas').first();
            const png = (await qrTarget.count())
                ? await qrTarget.screenshot()
                : await page.screenshot({ fullPage: false });

            await reportProgress({
                status: 'qr_ready',
                qr_image_data_url: `data:image/png;base64,${png.toString('base64')}`,
            });

            await page.waitForURL((url) => url.pathname.startsWith('/platform'), {
                timeout: timeoutMs,
            });

            const storageState = await context.storageState();
            await reportProgress({
                status: 'authorized',
                display_name: session.display_name || 'WeChat Channels',
                credentials: { storage_state: storageState },
            });
        } finally {
            await context.close();
        }
    },

    async executeTask({ browser, claim, localFiles }) {
        const context = await browser.newContext({
            viewport: { width: 1366, height: 900 },
            locale: 'zh-CN',
        });
        await applyAccountCredentials(context, claim.account, this.defaultDomain);
        const page = await context.newPage();

        try {
            await page.goto(CHANNELS_CREATE_URL, { waitUntil: 'domcontentloaded', timeout: 30_000 });
            if (page.url().includes('/login')) {
                const err = new Error('WeChat Channels session expired; redirected to /login');
                err.code = 'auth_expired';
                throw err;
            }

            const filePaths = localFiles.map((f) => f.localPath);
            if (filePaths.length === 0) {
                throw new Error('WeChat Channels upload requires a video or image attachment');
            }

            await page.locator('input[type="file"]').first().setInputFiles(filePaths);
            const editor = page.locator('[contenteditable="true"], textarea').first();
            await editor.waitFor({ state: 'visible', timeout: 60_000 });
            await editor.fill([claim.payload?.title, claim.payload?.text].filter(Boolean).join('\n\n'));

            if (claim.action_type === 'social.save_draft') {
                const draftBtn = page.getByRole('button', { name: /保存草稿/i }).first();
                if (await draftBtn.count()) {
                    await draftBtn.click();
                    await page.waitForTimeout(1500);
                }
                return {
                    outcome: 'draft_saved',
                    remote_url: page.url(),
                    updated_credentials: { storage_state: await context.storageState() },
                };
            }

            await page.getByRole('button', { name: /发表/i }).first().click();
            await page.waitForTimeout(2500);

            return {
                outcome: 'done',
                remote_url: page.url(),
                updated_credentials: { storage_state: await context.storageState() },
            };
        } finally {
            await context.close();
        }
    },
};
