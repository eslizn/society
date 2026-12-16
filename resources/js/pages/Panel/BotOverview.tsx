import { useState } from 'react';
import { Link, useForm } from '@inertiajs/react';

import { Icon, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell, Stat } from '../../../../panel/resources/js/types';
import {
    Badge,
    BotStateBadge,
    Button,
    Callout,
    CopyButton,
    DescriptionList,
    DescriptionRow,
    EmptyState,
    Modal,
    Page,
    Section,
    Shell,
    StatsGrid,
    WebhookBadge,
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';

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

export default function BotOverview({ panel, bot, stats, modules }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const [confirmingDisable, setConfirmingDisable] = useState(false);

    const toggleForm = useForm({ enabled: !bot.enabled });
    const webhookForm = useForm({});

    function setBotState(nextEnabled: boolean) {
        toggleForm.transform(() => ({ enabled: nextEnabled }));
        toggleForm.post(`${prefix}/bots/${bot.id}/enabled`, {
            preserveScroll: true,
            only: ['panel', 'bot', 'stats', 'modules'],
            onFinish: () => setConfirmingDisable(false),
        });
    }

    function retryWebhook() {
        webhookForm.post(`${prefix}/bots/${bot.id}/webhook`, {
            preserveScroll: true,
            only: ['panel', 'bot'],
        });
    }

    return (
        <Shell>
            <Page
                title={`@${bot.username}`}
                subheading={bot.display_name || undefined}
                badge={<BotStateBadge enabled={bot.enabled} />}
                widgets={<StatsGrid stats={stats} />}
                actions={
                    <div className="flex flex-wrap items-center gap-2">
                        <Link href={panelURL(panel.path, `bot_settings?bot=${bot.id}`)} className={buttonClass.gray}>
                            <Icon d={icons.cog} className="fi-size-sm" />
                            Settings
                        </Link>
                        {bot.enabled ? (
                            <Button
                                color="danger"
                                outlined
                                type="button"
                                icon="power"
                                loading={toggleForm.processing}
                                onClick={() => setConfirmingDisable(true)}
                            >
                                Disable bot
                            </Button>
                        ) : (
                            <Button
                                color="primary"
                                type="button"
                                icon="power"
                                loading={toggleForm.processing}
                                onClick={() => setBotState(true)}
                            >
                                {toggleForm.processing ? 'Enabling…' : 'Enable bot'}
                            </Button>
                        )}
                    </div>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {bot.webhook_error ? (
                        <Callout
                            color="danger"
                            title="Webhook delivery issue"
                            description={bot.webhook_error}
                            actions={
                                <Button
                                    color="danger"
                                    size="sm"
                                    type="button"
                                    icon="refresh"
                                    loading={webhookForm.processing}
                                    onClick={retryWebhook}
                                >
                                    {webhookForm.processing ? 'Registering…' : 'Retry webhook'}
                                </Button>
                            }
                        />
                    ) : null}

                    <Section
                        icon="globe"
                        title="Bot details"
                        description="Telegram identity and active webhook endpoint."
                        actions={
                            <Link
                                href={panelURL(panel.path, `bot_members?bot=${bot.id}`)}
                                className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                            >
                                <Icon d={icons.users} className="fi-size-sm" />
                                Manage members
                            </Link>
                        }
                    >
                        <DescriptionList>
                            <DescriptionRow label="Display name">{bot.display_name || '—'}</DescriptionRow>
                            <DescriptionRow label="Telegram bot ID">
                                <span className="fi-mono">{bot.telegram_bot_id}</span>
                                <CopyButton value={bot.telegram_bot_id} label="Copy Telegram bot ID" />
                            </DescriptionRow>
                            <DescriptionRow label="State">
                                <BotStateBadge enabled={bot.enabled} />
                            </DescriptionRow>
                            <DescriptionRow label="Webhook status">
                                <WebhookBadge status={bot.webhook_status} />
                            </DescriptionRow>
                            <DescriptionRow label="Webhook URL">
                                <span className="fi-mono break-all text-end">{bot.webhook_url}</span>
                                <CopyButton value={bot.webhook_url} label="Copy webhook URL" />
                            </DescriptionRow>
                        </DescriptionList>
                    </Section>

                    <Section icon="paperClip" title="Modules" description="Capabilities configured for this bot." flush>
                        {modules.length === 0 ? (
                            <EmptyState
                                icon="paperClip"
                                heading="No modules registered"
                                description="Modules registered in code will appear here automatically."
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">Module</th>
                                            <th className="fi-ta-header-cell">State</th>
                                            <th className="fi-ta-header-cell" />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {modules.map((module) => (
                                            <tr key={module.key} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped">
                                                            <span className="fi-ta-text-item font-medium">
                                                                {module.label}
                                                            </span>
                                                            <span className="fi-ta-text-description">
                                                                {module.description}
                                                            </span>
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text">
                                                            <Badge color={module.enabled ? 'success' : 'gray'} dot>
                                                                {module.enabled ? 'Enabled' : 'Disabled'}
                                                            </Badge>
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-actions fi-align-end">
                                                        <Link
                                                            href={panelURL(
                                                                panel.path,
                                                                `${module.page_key}?bot=${bot.id}`,
                                                            )}
                                                            className={buttonClass.gray.replace(
                                                                'fi-size-md',
                                                                'fi-size-sm',
                                                            )}
                                                        >
                                                            Configure
                                                            <Icon d={icons.chevronRight} className="fi-size-sm" />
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
                </div>

                {confirmingDisable ? (
                    <Modal
                        icon="exclamationTriangle"
                        color="danger"
                        title={`Disable @${bot.username}?`}
                        description="Incoming Telegram updates will stop immediately, pending deliveries will be cancelled, and the webhook will be removed from Telegram."
                        onClose={() => {
                            if (!toggleForm.processing) {
                                setConfirmingDisable(false);
                            }
                        }}
                    >
                        <Button
                            color="gray"
                            type="button"
                            disabled={toggleForm.processing}
                            onClick={() => setConfirmingDisable(false)}
                        >
                            Cancel
                        </Button>
                        <Button
                            color="danger"
                            type="button"
                            loading={toggleForm.processing}
                            onClick={() => setBotState(false)}
                        >
                            {toggleForm.processing ? 'Disabling…' : 'Disable bot'}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
