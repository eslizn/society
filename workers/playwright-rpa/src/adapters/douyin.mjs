import { applyAccountCredentials } from '../client.mjs';

const DOUYIN_LOGIN_URL = 'https://creator.douyin.com/';
const DOUYIN_UPLOAD_URL = 'https://creator.douyin.com/creator-micro/content/upload';

export const douyinAdapter = {
    platform: 'douyin',
    defaultDomain: '.douyin.com',

    async runQRLogin({ browser, session, reportProgress, timeoutMs = 240_000 }) {
        const context = await browser.newContext({
            viewport: { width: 1280, height: 860 },
            locale: 'zh-CN',
        });
        const page = await context.newPage();

        try {
            await page.goto(DOUYIN_LOGIN_URL, { waitUntil: 'domcontentloaded', timeout: 30_000 });
            await page.waitForTimeout(1500);

            const qrTarget = page.locator('canvas, img[src^="data:image"], [class*="qrcode"] img').first();
            const png = (await qrTarget.count())
                ? await qrTarget.screenshot()
                : await page.screenshot({ fullPage: false });

            await reportProgress({
                status: 'qr_ready',
                qr_image_data_url: `data:image/png;base64,${png.toString('base64')}`,
            });

            await page.waitForURL((url) => url.pathname.includes('/creator-micro/'), {
                timeout: timeoutMs,
            });

            const storageState = await context.storageState();
            await reportProgress({
                status: 'authorized',
                display_name: session.display_name || 'Douyin Creator',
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
            await page.goto(DOUYIN_UPLOAD_URL, { waitUntil: 'domcontentloaded', timeout: 30_000 });
            if (!page.url().includes('/creator-micro/')) {
                const err = new Error('Douyin creator session expired');
                err.code = 'auth_expired';
                throw err;
            }

            const filePaths = localFiles.map((f) => f.localPath);
            if (filePaths.length === 0) {
                throw new Error('Douyin upload requires a video or image attachment');
            }

            await page.locator('input[type="file"]').first().setInputFiles(filePaths);
            const caption = page.locator('[contenteditable="true"], textarea').first();
            await caption.waitFor({ state: 'visible', timeout: 60_000 });
            await caption.fill([claim.payload?.title, claim.payload?.text].filter(Boolean).join('\n\n'));

            if (claim.action_type === 'social.save_draft') {
                const draftBtn = page.getByRole('button', { name: /存草稿/i }).first();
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

            await page
                .getByRole('button', { name: /^发布$/i })
                .first()
                .click();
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
