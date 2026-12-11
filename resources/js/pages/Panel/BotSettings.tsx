import { useState } from 'react';
import { Form } from '@inertiajs/react';

import type { PanelShell } from '../../../../panel/resources/js/types';
import { Button, Field, Modal, Page, Section, Shell, TextInput } from '../../../../panel/resources/js/ui';

interface Bot {
    id: number;
    username: string;
    webhook_status: string;
    webhook_error: string | null;
    webhook_url: string;
}

interface Props {
    panel: PanelShell;
    bot: Bot;
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div className="flex flex-wrap items-center justify-between gap-3 border-b py-2 last:border-0 dark:border-gray-700">
            <span className="text-sm text-gray-500 dark:text-gray-400">{label}</span>
            <span className="font-medium">{children}</span>
        </div>
    );
}

export default function BotSettings({ panel, bot }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const [replacing, setReplacing] = useState(false);

    return (
        <Shell>
            <Page title="Settings">
                <div className="grid gap-6">
                    <Section
                        title="Bot token"
                        description="A token is saved for this bot. Replace it only with a token issued by @BotFather for this same bot."
                    >
                        <Button type="button" onClick={() => setReplacing(true)}>
                            Replace token
                        </Button>
                    </Section>

                    <Section title="Webhook" description="Where Telegram delivers updates for this bot.">
                        <Row label="Status">{bot.webhook_status}</Row>
                        <Row label="URL">
                            <span style={{ wordBreak: 'break-all' }}>{bot.webhook_url}</span>
                        </Row>
                        {bot.webhook_error ? (
                            <p className="pt-2 text-sm text-red-600 dark:text-red-400">{bot.webhook_error}</p>
                        ) : null}
                        <div className="pt-3">
                            <Form
                                action={`${prefix}/bots/${bot.id}/webhook`}
                                method="post"
                                options={{ preserveScroll: true, only: ['bot'] }}
                            >
                                {({ processing }) => (
                                    <Button color="gray" type="submit" disabled={processing}>
                                        Register webhook
                                    </Button>
                                )}
                            </Form>
                        </div>
                    </Section>
                </div>

                {replacing ? (
                    <Modal
                        title="Replace bot token"
                        description="The new token must belong to this same bot. The webhook registration is refreshed immediately."
                        onClose={() => setReplacing(false)}
                    >
                        <Form
                            action={`${prefix}/bots/${bot.id}/token`}
                            method="post"
                            resetOnSuccess
                            options={{ preserveScroll: true, only: ['bot'] }}
                        >
                            {({ processing, errors }) => (
                                <>
                                    <Field label="New bot token" required error={errors.token}>
                                        <TextInput
                                            name="token"
                                            type="password"
                                            required
                                            autoComplete="off"
                                            placeholder="123456789:AA…"
                                        />
                                    </Field>
                                    <Button color="gray" type="button" onClick={() => setReplacing(false)}>
                                        Cancel
                                    </Button>
                                    <Button type="submit" disabled={processing}>
                                        Update token
                                    </Button>
                                </>
                            )}
                        </Form>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
