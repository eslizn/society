import { Form, Link } from '@inertiajs/react';

import type { PanelShell } from '../../../../panel/resources/js/types';
import { Button, Field, Page, Section, Shell, TextInput, buttonClass } from '../../../../panel/resources/js/ui';

interface BotSummary {
    id: number;
    username: string;
    display_name: string;
    telegram_bot_id: string;
    enabled: boolean;
    webhook_status: string;
    webhook_error: string | null;
    member_count: number;
}

interface Props {
    panel: PanelShell;
    bots: BotSummary[];
}

function StatusDot({ enabled }: { enabled: boolean }) {
    return (
        <span
            style={{
                width: '0.5rem',
                height: '0.5rem',
                borderRadius: '9999px',
                backgroundColor: enabled ? '#16a34a' : '#9ca3af',
                display: 'inline-block',
                flexShrink: 0,
            }}
        />
    );
}

export default function Bots({ panel, bots }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;

    return (
        <Shell>
            <Page title="Bots">
                <div className="grid gap-6">
                    <div id="register">
                        <Section
                            title="Register a bot"
                            description="Paste the token from @BotFather. The bot is registered to your account only, and its webhook is configured automatically."
                        >
                            <Form action={`${prefix}/bots`} method="post" resetOnSuccess>
                                {({ processing, errors }) => (
                                    <div className="grid gap-3">
                                        <Field label="Bot token" required error={errors.token}>
                                            <TextInput
                                                name="token"
                                                type="password"
                                                required
                                                autoComplete="off"
                                                placeholder="123456789:AA…"
                                            />
                                        </Field>
                                        <div>
                                            <Button type="submit" disabled={processing}>
                                                Register bot
                                            </Button>
                                        </div>
                                    </div>
                                )}
                            </Form>
                        </Section>
                    </div>

                    <Section title="Your bots" description="Select a bot to open its workspace.">
                        {bots.length === 0 ? (
                            <p className="text-sm text-gray-500 dark:text-gray-400">
                                No bots registered yet. Register one above to get started.
                            </p>
                        ) : (
                            <ul>
                                {bots.map((bot) => (
                                    <li
                                        key={bot.id}
                                        className="flex flex-wrap items-center justify-between gap-3 border-b py-3 last:border-0 dark:border-gray-700"
                                    >
                                        <div className="grid gap-1">
                                            <span className="font-medium">
                                                <span className="inline-flex items-center gap-2">
                                                    <StatusDot enabled={bot.enabled} />@{bot.username}
                                                </span>{' '}
                                                <span className="font-normal text-gray-500 dark:text-gray-400">
                                                    {bot.display_name}
                                                </span>
                                            </span>
                                            <span className="text-sm text-gray-500 dark:text-gray-400">
                                                Telegram ID {bot.telegram_bot_id} ·{' '}
                                                {bot.enabled ? 'Enabled' : 'Disabled'} · Webhook {bot.webhook_status} ·{' '}
                                                {bot.member_count} authorized user
                                                {bot.member_count === 1 ? '' : 's'}
                                            </span>
                                            {bot.webhook_error ? (
                                                <span className="text-sm text-red-600 dark:text-red-400">
                                                    {bot.webhook_error}
                                                </span>
                                            ) : null}
                                        </div>
                                        <Link
                                            href={`${prefix}/bot-overview?bot=${bot.id}`}
                                            className={buttonClass.gray}
                                        >
                                            Open
                                        </Link>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Section>
                </div>
            </Page>
        </Shell>
    );
}
