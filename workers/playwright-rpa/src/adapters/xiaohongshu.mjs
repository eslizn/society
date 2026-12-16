import { applyAccountCredentials } from '../client.mjs';

const CREATOR_LOGIN_URL = 'https://creator.xiaohongshu.com/login';
const CREATOR_PUBLISH_URL = 'https://creator.xiaohongshu.com/publish/publish';
const CREATOR_HOME_URL = 'https://creator.xiaohongshu.com/new/home';

function taggedBody(payload) {
    const tags = Array.isArray(payload?.tags)
        ? payload.tags.map((t) => (t.startsWith('#') ? t : `#${t}`)).join(' ')
        : '';
    return [payload?.text || '', tags].filter(Boolean).join('\n\n').trim();
}

export const xiaohongshuAdapter = {
    platform: 'xiaohongshu',
    defaultDomain: '.xiaohongshu.com',

    /**
     * Captures the QR login screenshot from Xiaohongshu Creator Studio and waits
     * for redirect to `/new/home` to extract Playwright storageState credentials.
     */
    async runQRLogin({ browser, session, reportProgress, timeoutMs = 240_000 }) {
        const context = await browser.newContext({
            viewport: { width: 1280, height: 860 },
            locale: 'zh-CN',
        });
        const page = await context.newPage();

        try {
            await page.goto(CREATOR_LOGIN_URL, { waitUntil: 'domcontentloaded', timeout: 30_000 });
            await page.waitForTimeout(1500);

            // Switch to QR tab if phone login tab is active by default.
            const qrToggle = page.locator('.qr-code-icon, [class*="qrcode"], img[alt*="二维码"]').first();
            if (await qrToggle.count()) {
                await qrToggle.click().catch(() => {});
                await page.waitForTimeout(800);
            }

            const qrTarget = page.locator('canvas, img[src^="data:image"], .qrcode-img').first();
            const png = (await qrTarget.count())
                ? await qrTarget.screenshot()
                : await page.screenshot({ fullPage: false });

            await reportProgress({
                status: 'qr_ready',
                qr_image_data_url: `data:image/png;base64,${png.toString('base64')}`,
            });

            await page.waitForURL((url) => url.pathname.includes('/new/') || url.pathname.includes('/publish'), {
                timeout: timeoutMs,
            });

            const storageState = await context.storageState();
            const profile = await page
                .evaluate(() => ({
                    name:
                        document.querySelector('[class*="user-name"], [class*="nickname"]')?.textContent?.trim() || '',
                }))
                .catch(() => ({ name: '' }));

            await reportProgress({
                status: 'authorized',
                display_name: profile.name || session.display_name || 'Xiaohongshu Creator',
                credentials: { storage_state: storageState },
            });
        } finally {
            await context.close();
        }
    },

    /**
     * Executes one claimed DeliveryTask (`social.publish_post`, `social.save_draft`,
     * or `engage.reply_comment`) using restored cookies + downloaded temp media.
     */
    async executeTask({ browser, claim, localFiles }) {
        const context = await browser.newContext({
            viewport: { width: 1366, height: 900 },
            locale: 'zh-CN',
        });
        await applyAccountCredentials(context, claim.account, this.defaultDomain);
        const page = await context.newPage();

        try {
            if (claim.action_type === 'engage.reply_comment') {
                return await replyComment(page, claim);
            }

            await page.goto(CREATOR_PUBLISH_URL, { waitUntil: 'domcontentloaded', timeout: 30_000 });
            if (page.url().includes('/login')) {
                const err = new Error('Xiaohongshu creator session expired; redirected to /login');
                err.code = 'auth_expired';
                throw err;
            }

            const bodyLower = (await page.content()).toLowerCase();
            if (bodyLower.includes('captcha') || bodyLower.includes('滑动验证')) {
                const err = new Error('Xiaohongshu triggered slider/captcha verification');
                err.code = 'risk_challenge';
                throw err;
            }

            const filePaths = localFiles.map((f) => f.localPath);
            if (filePaths.length === 0) {
                throw new Error('Xiaohongshu requires at least one image or video file');
            }

            const hasVideo = localFiles.some((f) => f.media_kind === 'video');
            if (!hasVideo) {
                const imageTab = page.getByText('上传图文', { exact: false }).first();
                if (await imageTab.count()) {
                    await imageTab.click().catch(() => {});
                }
            }

            const fileInput = page.locator('input[type="file"]').first();
            await fileInput.setInputFiles(filePaths);

            const titleInput = page.locator('input[placeholder*="标题"], input[name="title"]').first();
            await titleInput.waitFor({ state: 'visible', timeout: 45_000 });
            await titleInput.fill((claim.payload?.title || '').slice(0, 20));

            const editor = page.locator('[contenteditable="true"], textarea[placeholder*="正文"]').first();
            await editor.fill(taggedBody(claim.payload));

            if (claim.action_type === 'social.save_draft') {
                const draftBtn = page.getByRole('button', { name: /暂存离开|存草稿/i }).first();
                await draftBtn.click();
                await page.waitForTimeout(1500);
                return {
                    outcome: 'draft_saved',
                    remote_url: CREATOR_HOME_URL,
                    updated_credentials: { storage_state: await context.storageState() },
                };
            }

            const publishBtn = page.getByRole('button', { name: /^发布$/i }).first();
            await publishBtn.click();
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

async function replyComment(page, claim) {
    const commentManageUrl = 'https://creator.xiaohongshu.com/new/comment';
    await page.goto(commentManageUrl, { waitUntil: 'domcontentloaded', timeout: 30_000 });
    if (page.url().includes('/login')) {
        const err = new Error('Xiaohongshu creator session expired; redirected to /login');
        err.code = 'auth_expired';
        throw err;
    }

    const targetId = claim.payload?.external_reply_to || claim.dest_external_id;
    if (targetId) {
        const item = page.locator(`[data-comment-id="${targetId}"]`).first();
        if (await item.count()) {
            const replyTrigger = item.getByRole('button', { name: /回复/i }).first();
            await replyTrigger.click();
            const box = page.locator('textarea, input[placeholder*="回复"]').first();
            await box.fill(claim.payload?.text || '');
            await page
                .getByRole('button', { name: /发送|确认/i })
                .first()
                .click();
            await page.waitForTimeout(1000);
        }
    }

    return {
        outcome: 'done',
        remote_post_id: targetId || '',
    };
}
