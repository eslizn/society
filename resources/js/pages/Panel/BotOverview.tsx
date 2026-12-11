import { Form, Link } from '@inertiajs/react';

import type { PanelShell, Stat } from '../../../../panel/resources/js/types';
import { Button, Page, Section, Shell, StatsGrid, buttonClass, panelURL } from '../../../../panel/resources/js/ui';

interface Bot {
    id: number;
    username: string;
    display_name: string;
    telegram_bot_id: string;
    enabled: boolean;
    webhook_status: string;
    webhook_error: string | null;
    webhook_url: string;
}

interface ModuleSummary {
    key: string;
    label: string;
    description: string;
    enabled: boolean;
    page_key: string;
}

interface Props {
    panel: PanelShell;
    bot: Bot;
    stats: Stat[];
    modules: ModuleSummary[];
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div className="flex flex-wrap items-center justify-between gap-3 border-b py-2 last:border-0 dark:border-gray-700">
            <span className="text-sm text-gray-500 dark:text-gray-400">{label}</span>
            <span className="font-medium">{children}</span>
        </div>
    );
}

export default function BotOverview({ panel, bot, stats, modules }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;

    return (
        <Shell>
            <Page
                title={`@${bot.username}`}
                widgets={<StatsGrid stats={stats} />}
                actions={
                    <Form
                        action={`${prefix}/bots/${bot.id}/enabled`}
                        method="post"
                        options={{ preserveScroll: true, only: ['bot', 'stats', 'modules'] }}
                    >
                        {({ processing }) => (
                            <>
                                <input type="hidden" name="enabled" value={bot.enabled ? 'false' : 'true'} />
                                <Button color={bot.enabled ? 'gray' : 'primary'} type="submit" disabled={processing}>
                                    {bot.enabled ? 'Disable bot' : 'Enable bot'}
                                </Button>
                            </>
                        )}
                    </Form>
                }
            >
                <div className="grid gap-6">
                    <Section title="Bot" description="Identity and webhook for this bot.">
                        <Row label="Display name">{bot.display_name}</Row>
                        <Row label="Telegram ID">{bot.telegram_bot_id}</Row>
                        <Row label="State">{bot.enabled ? 'Enabled' : 'Disabled'}</Row>
                        <Row label="Webhook status">{bot.webhook_status}</Row>
                        <Row label="Webhook URL">
                            <span style={{ wordBreak: 'break-all' }}>{bot.webhook_url}</span>
                        </Row>
                        {bot.webhook_error ? (
                            <p className="pt-2 text-sm text-red-600 dark:text-red-400">{bot.webhook_error}</p>
                        ) : null}
                    </Section>

                    <Section title="Modules" description="Functions registered for this bot.">
                        {modules.length === 0 ? (
                            <p className="text-sm text-gray-500 dark:text-gray-400">No modules available.</p>
                        ) : (
                            <ul>
                                {modules.map((module) => (
                                    <li
                                        key={module.key}
                                        className="flex flex-wrap items-center justify-between gap-3 border-b py-3 last:border-0 dark:border-gray-700"
                                    >
                                        <div className="grid gap-1">
                                            <span className="font-medium">{module.label}</span>
                                            <span className="text-sm text-gray-500 dark:text-gray-400">
                                                {module.description} · {module.enabled ? 'Enabled' : 'Disabled'}
                                            </span>
                                        </div>
                                        <Link
                                            href={panelURL(panel.path, `${module.page_key}?bot=${bot.id}`)}
                                            className={buttonClass.gray}
                                        >
                                            Configure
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
