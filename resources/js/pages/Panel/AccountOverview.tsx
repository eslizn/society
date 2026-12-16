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
import {
    AccountConnectionBadge,
    AccountKindBadge,
    PlatformBadge,
    PluginCategoryBadge,
    SupportLevelBadge,
    badgeColor,
} from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface PluginSummary {
    key: string;
    label: string;
    description: string;
    category?: string;
    icon: string;
    scopes: string[];
    enabled: boolean;
    active_count: number;
    degraded?: boolean;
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
    const t = useT();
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
                        <PlatformBadge platform={account.platform} label={account.platform_label} />
                        <AccountKindBadge
                            kind={account.account_type || account.kind}
                            writeEnabled={account.write_enabled}
                        />
                        {account.platform === 'wechat_oa' ? (
                            <Badge color={account.verified ? 'success' : 'warning'}>
                                {account.verified ? t('badge.verified') : t('badge.unverified')}
                            </Badge>
                        ) : null}
                        {account.platform === 'x' && account.api_tier ? (
                            <Badge color="gray">{`X ${account.api_tier.toUpperCase()}`}</Badge>
                        ) : null}
                        {account.token_expiring_soon ? (
                            <Badge color="warning" icon="clock">
                                {t('accounts.token_expiring_badge')}
                            </Badge>
                        ) : null}
                    </span>
                }
                widgets={<StatsGrid stats={stats} />}
                actions={
                    <div className="flex flex-wrap items-center gap-2">
                        {account.platform === 'instagram' ||
                        account.platform === 'xiaohongshu' ||
                        account.platform === 'douyin' ||
                        account.platform === 'wechat_channels' ||
                        (account.platform === 'x' && account.api_tier && account.api_tier !== 'free') ||
                        (account.platform === 'wechat_oa' && account.verified) ? (
                            <Link
                                href={panelURL(panel.path, `account_analytics?account=${account.id}`)}
                                className={buttonClass.gray}
                            >
                                <Icon d={icons.chartBar} className="fi-size-sm" />
                                {t('overview.open_analytics')}
                            </Link>
                        ) : null}
                        <Link
                            href={panelURL(panel.path, `account_settings?account=${account.id}`)}
                            className={buttonClass.gray}
                        >
                            <Icon d={icons.cog} className="fi-size-sm" />
                            {t('common.settings')}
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
                                {t('overview.disable')}
                            </Button>
                        ) : (
                            <Button
                                color="primary"
                                type="button"
                                icon="power"
                                loading={toggleForm.processing}
                                onClick={() => setAccountState(true)}
                            >
                                {toggleForm.processing ? t('overview.enabling') : t('overview.enable')}
                            </Button>
                        )}
                    </div>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {account.status_error ? (
                        <Callout
                            color="danger"
                            title={
                                account.kind === 'bot' ? t('overview.webhook_issue') : t('overview.connection_issue')
                            }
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
                                        {webhookForm.processing
                                            ? t('overview.registering')
                                            : t('overview.retry_webhook')}
                                    </Button>
                                ) : (
                                    <Link
                                        href={panelURL(panel.path, `account_settings?account=${account.id}`)}
                                        className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                    >
                                        {t('overview.open_settings')}
                                    </Link>
                                )
                            }
                        />
                    ) : account.token_expiring_soon ? (
                        <Callout
                            color="warning"
                            title={t('settings.token_expiring_warn_title')}
                            description={t('settings.token_expiring_warn_desc')}
                            actions={
                                <Link
                                    href={panelURL(panel.path, `account_settings?account=${account.id}`)}
                                    className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                >
                                    {t('overview.open_settings')}
                                </Link>
                            }
                        />
                    ) : account.kind === 'bot' && account.webhook_outdated ? (
                        <Callout
                            color="warning"
                            title={t('overview.webhook_outdated_title')}
                            description={t('overview.webhook_outdated_description')}
                            actions={
                                <Button
                                    color="primary"
                                    size="sm"
                                    type="button"
                                    icon="refresh"
                                    loading={webhookForm.processing}
                                    onClick={syncWebhook}
                                >
                                    {webhookForm.processing ? t('overview.upgrading') : t('overview.upgrade_webhook')}
                                </Button>
                            }
                        />
                    ) : null}

                    <Section
                        icon="globe"
                        title={t('overview.details_title')}
                        description={t('overview.details_description')}
                        actions={
                            <div className="flex flex-wrap items-center gap-2">
                                <Link
                                    href={panelURL(panel.path, `account_targets?account=${account.id}`)}
                                    className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                >
                                    <Icon d={icons.megaphone} className="fi-size-sm" />
                                    {t('common.targets')}
                                </Link>
                                {account.kind === 'bot' ? (
                                    <Link
                                        href={panelURL(panel.path, `account_members?account=${account.id}`)}
                                        className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                    >
                                        <Icon d={icons.users} className="fi-size-sm" />
                                        {t('common.members')}
                                    </Link>
                                ) : null}
                            </div>
                        }
                    >
                        <DescriptionList>
                            <DescriptionRow label={t('overview.row_platform')}>
                                <PlatformBadge platform={account.platform} label={account.platform_label} />
                            </DescriptionRow>
                            <DescriptionRow label={t('overview.row_display_name')}>
                                {account.display_name || '—'}
                            </DescriptionRow>
                            <DescriptionRow
                                label={
                                    account.platform && account.platform !== 'telegram'
                                        ? t('overview.row_external_id')
                                        : t('overview.row_telegram_id')
                                }
                            >
                                <span className="fi-mono">{account.external_id || account.telegram_id}</span>
                                <CopyButton
                                    value={account.external_id || account.telegram_id}
                                    label={t('overview.copy_telegram_id')}
                                />
                            </DescriptionRow>
                            <DescriptionRow label={t('overview.row_account_type')}>
                                <AccountKindBadge
                                    kind={account.account_type || account.kind}
                                    writeEnabled={account.write_enabled}
                                />
                            </DescriptionRow>
                            {account.platform === 'wechat_oa' ? (
                                <DescriptionRow label={t('overview.row_verification')}>
                                    <Badge color={account.verified ? 'success' : 'warning'}>
                                        {account.verified ? t('badge.verified') : t('badge.unverified')}
                                    </Badge>
                                </DescriptionRow>
                            ) : null}
                            {account.platform === 'x' && account.api_tier ? (
                                <DescriptionRow label={t('overview.row_api_tier')}>
                                    <Badge
                                        color={
                                            account.api_tier === 'pro'
                                                ? 'primary'
                                                : account.api_tier === 'basic'
                                                  ? 'success'
                                                  : 'gray'
                                        }
                                    >
                                        {account.api_tier.toUpperCase()}
                                    </Badge>
                                </DescriptionRow>
                            ) : null}
                            {account.instagram_page_name ? (
                                <DescriptionRow label={t('overview.row_ig_page')}>
                                    {account.instagram_page_name}
                                </DescriptionRow>
                            ) : null}
                            {account.token_expires_at ? (
                                <DescriptionRow label={t('overview.row_token_expires')}>
                                    <span
                                        className={
                                            account.token_expiring_soon
                                                ? 'font-medium text-amber-600 dark:text-amber-400'
                                                : ''
                                        }
                                    >
                                        {account.token_expires_at}
                                    </span>
                                </DescriptionRow>
                            ) : null}
                            {account.metrics_synced_at ? (
                                <DescriptionRow label={t('overview.row_metrics_synced')}>
                                    {account.metrics_synced_at.replace('T', ' ').slice(0, 16)} UTC
                                </DescriptionRow>
                            ) : null}
                            {account.executor_node_id ? (
                                <DescriptionRow label={t('overview.row_executor_node')}>
                                    <div className="flex flex-wrap items-center gap-2">
                                        <span className="font-medium">
                                            {account.executor_node_name || `#${account.executor_node_id}`}
                                        </span>
                                        <Badge color={account.executor_node_online ? 'success' : 'danger'} dot>
                                            {account.executor_node_online
                                                ? t('executors.status_online')
                                                : t('executors.status_offline')}
                                        </Badge>
                                    </div>
                                </DescriptionRow>
                            ) : null}
                            {account.risk_cooldown_until ? (
                                <DescriptionRow label={t('overview.row_cooldown')}>
                                    <Badge color="warning" icon="clock">
                                        {account.risk_cooldown_until}
                                    </Badge>
                                </DescriptionRow>
                            ) : null}
                            <DescriptionRow label={t('overview.row_state')}>
                                <BotStateBadge enabled={account.enabled} />
                            </DescriptionRow>
                            <DescriptionRow label={t('overview.row_connection')}>
                                <AccountConnectionBadge kind={account.kind} status={account.status} />
                            </DescriptionRow>
                            {account.kind === 'bot' ? (
                                <DescriptionRow label={t('overview.row_group_visibility')}>
                                    <Badge color={account.can_read_all_group_messages ? 'success' : 'warning'}>
                                        {account.can_read_all_group_messages
                                            ? t('overview.privacy_off')
                                            : t('overview.privacy_on')}
                                    </Badge>
                                </DescriptionRow>
                            ) : null}
                            {account.kind === 'personal' && account.phone_hint ? (
                                <DescriptionRow label={t('overview.row_phone')}>{account.phone_hint}</DescriptionRow>
                            ) : null}
                            {account.kind === 'personal' && account.last_dialogs_sync_at ? (
                                <DescriptionRow label={t('overview.row_last_sync')}>
                                    {t('common.utc_time', {
                                        time: account.last_dialogs_sync_at.slice(0, 16).replace('T', ' '),
                                    })}
                                </DescriptionRow>
                            ) : null}
                            {account.webhook_url ? (
                                <DescriptionRow label={t('overview.row_webhook_url')}>
                                    <span className="fi-mono break-all text-end">{account.webhook_url}</span>
                                    <CopyButton value={account.webhook_url} label={t('overview.copy_webhook_url')} />
                                </DescriptionRow>
                            ) : null}
                            {account.capabilities.length > 0 ? (
                                <DescriptionRow label={t('overview.row_capabilities')}>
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
                        title={t('overview.plugins_title')}
                        description={t('overview.plugins_description')}
                        actions={
                            <Link
                                href={panelURL(panel.path, 'plugins')}
                                className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                            >
                                <Icon d={icons.stack} className="fi-size-sm" />
                                {t('plugins_catalog.view_matrix')}
                            </Link>
                        }
                        flush
                    >
                        {plugins.length === 0 ? (
                            <EmptyState
                                icon="paperClip"
                                heading={t('overview.plugins_empty_heading')}
                                description={t('overview.plugins_empty_description')}
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">{t('overview.col_plugin')}</th>
                                            <th className="fi-ta-header-cell">{t('overview.col_scope')}</th>
                                            <th className="fi-ta-header-cell">{t('overview.col_support')}</th>
                                            <th className="fi-ta-header-cell">{t('overview.col_state')}</th>
                                            <th className="fi-ta-header-cell" />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {plugins.map((plugin) => (
                                            <tr key={plugin.key} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-md">
                                                            <span className="fi-ta-text-item inline-flex flex-wrap items-center gap-1.5 font-medium">
                                                                <Icon
                                                                    d={iconFor(plugin.icon)}
                                                                    className="fi-size-sm text-gray-400 dark:text-gray-500"
                                                                />
                                                                <span>{plugin.label}</span>
                                                                <PluginCategoryBadge category={plugin.category} />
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
                                                                    {scope === 'account'
                                                                        ? t('badge.scope_account')
                                                                        : t('badge.scope_target')}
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
                                                            {plugin.degraded ? (
                                                                <Badge color="danger" dot>
                                                                    {t('badge.degraded')}
                                                                </Badge>
                                                            ) : (
                                                                <Badge color={plugin.enabled ? 'success' : 'gray'} dot>
                                                                    {plugin.active_count > 0
                                                                        ? plugin.active_count === 1
                                                                            ? t('overview.active_targets_one', {
                                                                                  count: plugin.active_count,
                                                                              })
                                                                            : t('overview.active_targets_other', {
                                                                                  count: plugin.active_count,
                                                                              })
                                                                        : plugin.enabled
                                                                          ? t('common.enabled')
                                                                          : t('common.disabled')}
                                                                </Badge>
                                                            )}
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
                                                            {t('common.configure')}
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
                        title={t('overview.disable_modal_title', { label: account.label })}
                        description={
                            account.kind === 'bot'
                                ? t('overview.disable_modal_bot_desc')
                                : t('overview.disable_modal_personal_desc')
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
                            {t('common.cancel')}
                        </Button>
                        <Button
                            color="danger"
                            type="button"
                            loading={toggleForm.processing}
                            onClick={() => setAccountState(false)}
                        >
                            {toggleForm.processing ? t('overview.disabling') : t('overview.disable_account')}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
