import { useState } from 'react';
import { Link, useForm } from '@inertiajs/react';

import { Icon, iconFor, icons } from '../../../../panel/resources/js/icons';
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
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';
import type { AccountContext, SupportReport } from '../../components/panelHelpers';
import { AccountConnectionBadge, AccountKindBadge, SupportLevelBadge, badgeColor } from '../../components/panelHelpers';

interface PluginSummary {
    key: string;
    label: string;
    description: string;
    icon: string;
    scopes: string[];
    enabled: boolean;
    active_count: number;
    support: SupportReport;
    page_key: string;
}

interface Props {
    panel: PanelShell;
    account: AccountContext;
    stats: Stat[];
    plugins: PluginSummary[];
}

export default function AccountOverview({ panel, account, stats, plugins }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const [confirmingDisable, setConfirmingDisable] = useState(false);

    const toggleForm = useForm({ enabled: !account.enabled });
    const webhookForm = useForm({});

    function setAccountState(nextEnabled: boolean) {
        toggleForm.transform(() => ({ enabled: nextEnabled }));
        toggleForm.post(`${prefix}/accounts/${account.id}/enabled`, {
            preserveScroll: true,
            only: ['panel', 'account', 'stats', 'plugins'],
            onFinish: () => setConfirmingDisable(false),
        });
    }

    function syncWebhook() {
        webhookForm.post(`${prefix}/accounts/${account.id}/webhook`, {
            preserveScroll: true,
            only: ['panel', 'account'],
        });
    }

    return (
        <Shell>
            <Page
                title={account.label}
                subheading={account.display_name && account.username ? account.display_name : undefined}
                badge={
                    <span className="inline-flex flex-wrap items-center gap-1.5">
                        <BotStateBadge enabled={account.enabled} />
                        <AccountKindBadge kind={account.kind} writeEnabled={account.write_enabled} />
                    </span>
                }
                widgets={<StatsGrid stats={stats} />}
                actions={
                    <div className="flex flex-wrap items-center gap-2">
                        <Link
                            href={panelURL(panel.path, `account_settings?account=${account.id}`)}
                            className={buttonClass.gray}
                        >
                            <Icon d={icons.cog} className="fi-size-sm" />
                            Settings
                        </Link>
                        {account.enabled ? (
                            <Button
                                color="danger"
                                outlined
                                type="button"
                                icon="power"
                                loading={toggleForm.processing}
                                onClick={() => setConfirmingDisable(true)}
                            >
                                Disable
                            </Button>
                        ) : (
                            <Button
                                color="primary"
                                type="button"
                                icon="power"
                                loading={toggleForm.processing}
                                onClick={() => setAccountState(true)}
                            >
                                {toggleForm.processing ? 'Enabling…' : 'Enable'}
                            </Button>
                        )}
                    </div>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {account.status_error ? (
                        <Callout
                            color="danger"
                            title={account.kind === 'bot' ? 'Webhook delivery issue' : 'Account connection issue'}
                            description={account.status_error}
                            actions={
                                account.kind === 'bot' ? (
                                    <Button
                                        color="danger"
                                        size="sm"
                                        type="button"
                                        icon="refresh"
                                        loading={webhookForm.processing}
                                        onClick={syncWebhook}
                                    >
                                        {webhookForm.processing ? 'Registering…' : 'Retry webhook'}
                                    </Button>
                                ) : (
                                    <Link
                                        href={panelURL(panel.path, `account_settings?account=${account.id}`)}
                                        className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                    >
                                        Open Settings
                                    </Link>
                                )
                            }
                        />
                    ) : account.kind === 'bot' && account.webhook_outdated ? (
                        <Callout
                            color="warning"
                            title="Webhook update subscription is outdated"
                            description="Re-register this bot's webhook to subscribe to channel posts and membership events (my_chat_member / chat_member) needed for automatic target discovery and Chat Guard."
                            actions={
                                <Button
                                    color="primary"
                                    size="sm"
                                    type="button"
                                    icon="refresh"
                                    loading={webhookForm.processing}
                                    onClick={syncWebhook}
                                >
                                    {webhookForm.processing ? 'Upgrading…' : 'Upgrade webhook'}
                                </Button>
                            }
                        />
                    ) : null}

                    <Section
                        icon="globe"
                        title="Account details"
                        description="Telegram identity, runtime capabilities, and connection details."
                        actions={
                            <div className="flex flex-wrap items-center gap-2">
                                <Link
                                    href={panelURL(panel.path, `account_targets?account=${account.id}`)}
                                    className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                >
                                    <Icon d={icons.megaphone} className="fi-size-sm" />
                                    Targets
                                </Link>
                                {account.kind === 'bot' ? (
                                    <Link
                                        href={panelURL(panel.path, `account_members?account=${account.id}`)}
                                        className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                    >
                                        <Icon d={icons.users} className="fi-size-sm" />
                                        Members
                                    </Link>
                                ) : null}
                            </div>
                        }
                    >
                        <DescriptionList>
                            <DescriptionRow label="Display name">{account.display_name || '—'}</DescriptionRow>
                            <DescriptionRow label="Telegram ID">
                                <span className="fi-mono">{account.telegram_id}</span>
                                <CopyButton value={account.telegram_id} label="Copy Telegram ID" />
                            </DescriptionRow>
                            <DescriptionRow label="Account type">
                                <AccountKindBadge kind={account.kind} writeEnabled={account.write_enabled} />
                            </DescriptionRow>
                            <DescriptionRow label="State">
                                <BotStateBadge enabled={account.enabled} />
                            </DescriptionRow>
                            <DescriptionRow label="Connection">
                                <AccountConnectionBadge kind={account.kind} status={account.status} />
                            </DescriptionRow>
                            {account.kind === 'bot' ? (
                                <DescriptionRow label="Group message visibility">
                                    <Badge color={account.can_read_all_group_messages ? 'success' : 'warning'}>
                                        {account.can_read_all_group_messages
                                            ? 'Privacy mode off (reads all group messages)'
                                            : 'Privacy mode on (admin or mentions/replies only)'}
                                    </Badge>
                                </DescriptionRow>
                            ) : null}
                            {account.kind === 'personal' && account.phone_hint ? (
                                <DescriptionRow label="Phone">{account.phone_hint}</DescriptionRow>
                            ) : null}
                            {account.kind === 'personal' && account.last_dialogs_sync_at ? (
                                <DescriptionRow label="Last dialogs sync">
                                    {account.last_dialogs_sync_at.slice(0, 16).replace('T', ' ')} UTC
                                </DescriptionRow>
                            ) : null}
                            {account.webhook_url ? (
                                <DescriptionRow label="Webhook URL">
                                    <span className="fi-mono break-all text-end">{account.webhook_url}</span>
                                    <CopyButton value={account.webhook_url} label="Copy webhook URL" />
                                </DescriptionRow>
                            ) : null}
                            {account.capabilities.length > 0 ? (
                                <DescriptionRow label="Live capabilities">
                                    <div className="flex flex-wrap justify-end gap-1.5">
                                        {account.capabilities.map((chip) => (
                                            <Badge key={chip.label} color={badgeColor(chip.color)}>
                                                {chip.label}
                                            </Badge>
                                        ))}
                                    </div>
                                </DescriptionRow>
                            ) : null}
                        </DescriptionList>
                    </Section>

                    <Section
                        icon="paperClip"
                        title="Plugins"
                        description="Live capability evaluation and dynamic configuration for this account."
                        flush
                    >
                        {plugins.length === 0 ? (
                            <EmptyState
                                icon="paperClip"
                                heading="No plugins registered"
                                description="Plugins registered in Go will appear here automatically."
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">Plugin</th>
                                            <th className="fi-ta-header-cell">Scope</th>
                                            <th className="fi-ta-header-cell">Support</th>
                                            <th className="fi-ta-header-cell">State</th>
                                            <th className="fi-ta-header-cell" />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {plugins.map((plugin) => (
                                            <tr key={plugin.key} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-md">
                                                            <span className="fi-ta-text-item inline-flex items-center gap-1.5 font-medium">
                                                                <Icon
                                                                    d={iconFor(plugin.icon)}
                                                                    className="fi-size-sm text-gray-400 dark:text-gray-500"
                                                                />
                                                                {plugin.label}
                                                            </span>
                                                            <span className="fi-ta-text-description">
                                                                {plugin.description}
                                                            </span>
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text flex flex-wrap gap-1">
                                                            {plugin.scopes.map((scope) => (
                                                                <Badge key={scope} color="gray">
                                                                    {scope === 'account' ? 'Account' : 'Target'}
                                                                </Badge>
                                                            ))}
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-xs">
                                                            <SupportLevelBadge level={plugin.support.level} />
                                                            {plugin.support.summary ? (
                                                                <span className="fi-ta-text-description">
                                                                    {plugin.support.summary}
                                                                </span>
                                                            ) : null}
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text">
                                                            <Badge color={plugin.enabled ? 'success' : 'gray'} dot>
                                                                {plugin.active_count > 0
                                                                    ? `${plugin.active_count} target${plugin.active_count === 1 ? '' : 's'}`
                                                                    : plugin.enabled
                                                                      ? 'Enabled'
                                                                      : 'Disabled'}
                                                            </Badge>
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-actions fi-align-end">
                                                        <Link
                                                            href={panelURL(
                                                                panel.path,
                                                                `${plugin.page_key}?account=${account.id}`,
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
                        title={`Disable ${account.label}?`}
                        description={
                            account.kind === 'bot'
                                ? 'Incoming Telegram updates will stop immediately, pending deliveries will be cancelled, and the webhook will be removed from Telegram.'
                                : 'Plugin automation and pending deliveries for this personal account will be paused immediately.'
                        }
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
                            onClick={() => setAccountState(false)}
                        >
                            {toggleForm.processing ? 'Disabling…' : 'Disable account'}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
