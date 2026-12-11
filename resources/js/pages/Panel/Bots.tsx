import { Form, usePage } from '@inertiajs/react';

import type { PanelShell } from '../../../../panel/resources/js/types';
import { Button, Field, Page, Shell, TextInput } from '../../../../panel/resources/js/ui';

interface BotModule {
    key: string;
    label: string;
    description: string;
    enabled: boolean;
    kinds: string[];
    silent: boolean;
    updated_at: string;
}

interface BotMember {
    telegram_user_id: string;
}

interface Bot {
    id: number;
    username: string;
    display_name: string;
    telegram_bot_id: string;
    enabled: boolean;
    webhook_status: string;
    webhook_error: string | null;
    webhook_url: string;
    members: BotMember[];
    modules: BotModule[];
}

interface Props {
    panel: PanelShell;
    bots: Bot[];
    media_kinds: string[];
}

export default function Bots({ panel, bots, media_kinds: mediaKinds }: Props) {
    const flash = usePage().flash as { toast?: unknown; error?: unknown } | undefined;
    const toast = typeof flash?.toast === 'string' ? flash.toast : null;
    const error = typeof flash?.error === 'string' ? flash.error : null;
    const prefix = panel.path === '/' ? '' : panel.path;
    const botAction = (bot: Bot, suffix: string) => `${prefix}/bots/${bot.id}${suffix}`;

    return (
        <Shell>
            <Page title="Bots">
                <div className="grid gap-6">
                    {toast ? <p className="text-green-700 dark:text-green-300">{toast}</p> : null}
                    {error ? <p className="text-red-600 dark:text-red-400">{error}</p> : null}

                    <section className="fi-section">
                        <div className="fi-section-content-ctn">
                            <div className="fi-section-content">
                                <h2 className="text-lg font-semibold">Register a bot</h2>
                                <p className="text-sm text-gray-500 dark:text-gray-400">
                                    Paste the token from @BotFather. The bot is registered to your account only, and its
                                    webhook is configured automatically.
                                </p>
                                <Form action={`${prefix}/bots`} method="post">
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
                            </div>
                        </div>
                    </section>

                    {bots.map((bot) => (
                        <section className="fi-section" key={bot.id}>
                            <div className="fi-section-content-ctn">
                                <div className="fi-section-content grid gap-5">
                                    <div>
                                        <h2 className="text-lg font-semibold">
                                            @{bot.username}{' '}
                                            <span className="font-normal text-gray-500 dark:text-gray-400">
                                                {bot.display_name}
                                            </span>
                                        </h2>
                                        <p className="text-sm text-gray-500 dark:text-gray-400">
                                            Telegram ID {bot.telegram_bot_id} · {bot.enabled ? 'Enabled' : 'Disabled'} ·
                                            Webhook {bot.webhook_status}
                                        </p>
                                        <p className="text-sm text-gray-500 dark:text-gray-400">
                                            Webhook URL: {bot.webhook_url}
                                        </p>
                                        {bot.webhook_error ? (
                                            <p className="text-sm text-red-600 dark:text-red-400">
                                                {bot.webhook_error}
                                            </p>
                                        ) : null}
                                    </div>

                                    <div className="flex flex-wrap gap-2">
                                        {bot.enabled ? (
                                            <Form action={botAction(bot, '/enabled')} method="post">
                                                {({ processing }) => (
                                                    <>
                                                        <input type="hidden" name="enabled" value="false" />
                                                        <Button color="gray" type="submit" disabled={processing}>
                                                            Disable bot
                                                        </Button>
                                                    </>
                                                )}
                                            </Form>
                                        ) : (
                                            <Form action={botAction(bot, '/enabled')} method="post">
                                                {({ processing }) => (
                                                    <>
                                                        <input type="hidden" name="enabled" value="true" />
                                                        <Button type="submit" disabled={processing}>
                                                            Enable bot
                                                        </Button>
                                                    </>
                                                )}
                                            </Form>
                                        )}
                                        <Form action={botAction(bot, '/webhook')} method="post">
                                            {({ processing }) => (
                                                <Button color="gray" type="submit" disabled={processing}>
                                                    Register webhook
                                                </Button>
                                            )}
                                        </Form>
                                    </div>

                                    <Form action={botAction(bot, '/token')} method="post">
                                        {({ processing, errors }) => (
                                            <div className="flex flex-wrap items-end gap-2">
                                                <Field label="Replace token" error={errors.token}>
                                                    <TextInput
                                                        name="token"
                                                        type="password"
                                                        autoComplete="off"
                                                        placeholder="New bot token"
                                                    />
                                                </Field>
                                                <Button color="gray" type="submit" disabled={processing}>
                                                    Update token
                                                </Button>
                                            </div>
                                        )}
                                    </Form>

                                    <div>
                                        <h3 className="font-semibold">Authorized Telegram users</h3>
                                        {bot.members.length === 0 ? (
                                            <p className="text-sm text-gray-500 dark:text-gray-400">
                                                No users authorized yet.
                                            </p>
                                        ) : (
                                            <ul className="grid gap-1">
                                                {bot.members.map((member) => (
                                                    <li
                                                        key={member.telegram_user_id}
                                                        className="flex items-center gap-2"
                                                    >
                                                        <span>{member.telegram_user_id}</span>
                                                        <Form action={botAction(bot, '/members/remove')} method="post">
                                                            {({ processing }) => (
                                                                <>
                                                                    <input
                                                                        type="hidden"
                                                                        name="telegram_user_id"
                                                                        value={member.telegram_user_id}
                                                                    />
                                                                    <Button
                                                                        color="danger"
                                                                        type="submit"
                                                                        disabled={processing}
                                                                    >
                                                                        Remove
                                                                    </Button>
                                                                </>
                                                            )}
                                                        </Form>
                                                    </li>
                                                ))}
                                            </ul>
                                        )}
                                        <Form action={botAction(bot, '/members')} method="post">
                                            {({ processing, errors }) => (
                                                <div className="flex flex-wrap items-end gap-2">
                                                    <Field
                                                        label="Telegram user ID"
                                                        required
                                                        error={errors.telegram_user_id}
                                                    >
                                                        <TextInput
                                                            name="telegram_user_id"
                                                            inputMode="numeric"
                                                            required
                                                            placeholder="e.g. 123456789"
                                                        />
                                                    </Field>
                                                    <Button type="submit" disabled={processing}>
                                                        Authorize user
                                                    </Button>
                                                </div>
                                            )}
                                        </Form>
                                    </div>

                                    {bot.modules.map((module) => (
                                        <Form
                                            key={`${module.key}-${module.updated_at}`}
                                            action={botAction(bot, '/modules')}
                                            method="post"
                                        >
                                            {({ processing }) => (
                                                <div className="grid gap-3 border-t pt-4 dark:border-gray-700">
                                                    <div>
                                                        <h3 className="font-semibold">{module.label}</h3>
                                                        <p className="text-sm text-gray-500 dark:text-gray-400">
                                                            {module.description}
                                                        </p>
                                                    </div>
                                                    <input type="hidden" name="module_key" value={module.key} />
                                                    <Field label="Module state">
                                                        <select
                                                            name="enabled"
                                                            defaultValue={module.enabled ? 'true' : 'false'}
                                                            className="rounded border px-2 py-1 dark:border-gray-600 dark:bg-gray-800"
                                                        >
                                                            <option value="true">Enabled</option>
                                                            <option value="false">Disabled</option>
                                                        </select>
                                                    </Field>
                                                    <Field label="Attachment types">
                                                        <div className="flex flex-wrap gap-3">
                                                            {mediaKinds.map((kind) => (
                                                                <label key={kind} className="flex items-center gap-1">
                                                                    <input
                                                                        type="checkbox"
                                                                        name="kinds[]"
                                                                        value={kind}
                                                                        defaultChecked={module.kinds.includes(kind)}
                                                                    />
                                                                    {kind}
                                                                </label>
                                                            ))}
                                                        </div>
                                                    </Field>
                                                    <Field label="Silent replies">
                                                        <select
                                                            name="silent"
                                                            defaultValue={module.silent ? 'true' : 'false'}
                                                            className="rounded border px-2 py-1 dark:border-gray-600 dark:bg-gray-800"
                                                        >
                                                            <option value="false">Notify</option>
                                                            <option value="true">Silent</option>
                                                        </select>
                                                    </Field>
                                                    <div>
                                                        <Button type="submit" disabled={processing}>
                                                            Save module
                                                        </Button>
                                                    </div>
                                                </div>
                                            )}
                                        </Form>
                                    ))}
                                </div>
                            </div>
                        </section>
                    ))}
                </div>
            </Page>
        </Shell>
    );
}
