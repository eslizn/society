import { useEffect, useRef } from 'react';
import { Form, Link } from '@inertiajs/react';

import { Icon, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    BotStateBadge,
    Button,
    EmptyState,
    Field,
    Page,
    Section,
    Shell,
    TextInput,
    WebhookBadge,
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';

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

export default function Bots({ panel, bots }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const tokenInput = useRef<HTMLInputElement>(null);

    const focusRegister = () => {
        document.getElementById('register')?.scrollIntoView({ behavior: 'smooth', block: 'center' });
        window.setTimeout(() => tokenInput.current?.focus(), 200);
    };

    useEffect(() => {
        if (window.location.hash === '#register') {
            focusRegister();
        }
    }, []);

    const registerSection = (
        <div id="register" className="min-w-0">
            <Section
                icon="plus"
                title="Register a bot"
                description="Paste a token from @BotFather. The token is stored encrypted and its webhook is configured automatically."
            >
                <Form action={`${prefix}/bots`} method="post">
                    {({ processing, errors }) => (
                        <div className="grid max-w-xl gap-4">
                            <Field
                                label="Bot token"
                                htmlFor="register-bot-token"
                                required
                                hint="Create or retrieve a bot token by messaging @BotFather on Telegram."
                                error={errors.token}
                            >
                                <TextInput
                                    id="register-bot-token"
                                    inputRef={tokenInput}
                                    name="token"
                                    type="password"
                                    revealable
                                    required
                                    autoComplete="off"
                                    placeholder="123456789:AA…"
                                    invalid={Boolean(errors.token)}
                                />
                            </Field>
                            <div>
                                <Button type="submit" loading={processing} icon="paperAirplane">
                                    {processing ? 'Registering…' : 'Register bot'}
                                </Button>
                            </div>
                        </div>
                    )}
                </Form>
            </Section>
        </div>
    );

    const listSection = (
        <Section
            title="Your bots"
            description={
                bots.length === 0
                    ? 'Registered bots will appear here.'
                    : `${bots.length} bot${bots.length === 1 ? '' : 's'} managed under your account.`
            }
            flush
        >
            {bots.length === 0 ? (
                <EmptyState
                    icon="paperAirplane"
                    heading="No bots registered yet"
                    description="Register your first Telegram bot above to manage authorized users and modules."
                />
            ) : (
                <div className="fi-ta-content">
                    <table className="fi-ta-table">
                        <thead>
                            <tr>
                                <th className="fi-ta-header-cell">Bot</th>
                                <th className="fi-ta-header-cell">State</th>
                                <th className="fi-ta-header-cell">Webhook</th>
                                <th className="fi-ta-header-cell">Members</th>
                                <th className="fi-ta-header-cell" />
                            </tr>
                        </thead>
                        <tbody>
                            {bots.map((bot) => (
                                <tr key={bot.id} className="fi-ta-row">
                                    <td className="fi-ta-cell">
                                        <div className="fi-ta-col">
                                            <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-md">
                                                <Link
                                                    href={panelURL(panel.path, `bot_overview?bot=${bot.id}`)}
                                                    className="fi-ta-text-item font-medium hover:underline"
                                                >
                                                    @{bot.username}
                                                </Link>
                                                <span className="fi-ta-text-description">
                                                    {bot.display_name} · ID{' '}
                                                    <span className="fi-mono">{bot.telegram_bot_id}</span>
                                                </span>
                                                {bot.webhook_error ? (
                                                    <span className="block break-words text-xs text-red-600 dark:text-red-400">
                                                        {bot.webhook_error}
                                                    </span>
                                                ) : null}
                                            </div>
                                        </div>
                                    </td>
                                    <td className="fi-ta-cell">
                                        <div className="fi-ta-col">
                                            <div className="fi-ta-text">
                                                <BotStateBadge enabled={bot.enabled} />
                                            </div>
                                        </div>
                                    </td>
                                    <td className="fi-ta-cell">
                                        <div className="fi-ta-col">
                                            <div className="fi-ta-text">
                                                <WebhookBadge status={bot.webhook_status} />
                                            </div>
                                        </div>
                                    </td>
                                    <td className="fi-ta-cell">
                                        <div className="fi-ta-col">
                                            <div className="fi-ta-text fi-numeric">
                                                <span className="fi-ta-text-item text-sm text-gray-600 dark:text-gray-300">
                                                    {bot.member_count}
                                                </span>
                                            </div>
                                        </div>
                                    </td>
                                    <td className="fi-ta-cell">
                                        <div className="fi-ta-actions fi-align-end">
                                            <Link
                                                href={panelURL(panel.path, `bot_overview?bot=${bot.id}`)}
                                                className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                            >
                                                Open
                                                <Icon d={icons.arrowRight} className="fi-size-sm" />
                                            </Link>
                                        </div>
                                    </td>
                                </tr>
                            ))}
                        </tbody>
                    </table>
                </div>
            )}
        </Section>
    );

    return (
        <Shell>
            <Page
                title="Bots"
                subheading="Manage your Telegram bots or register a new one."
                actions={
                    bots.length > 0 ? (
                        <Button type="button" icon="plus" onClick={focusRegister}>
                            Register bot
                        </Button>
                    ) : undefined
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {bots.length === 0 ? (
                        <>
                            {registerSection}
                            {listSection}
                        </>
                    ) : (
                        <>
                            {listSection}
                            {registerSection}
                        </>
                    )}
                </div>
            </Page>
        </Shell>
    );
}
