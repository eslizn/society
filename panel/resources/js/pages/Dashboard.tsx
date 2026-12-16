import { Link } from '@inertiajs/react';

import { usePanelT } from '../i18n';
import { Icon, icons } from '../icons';
import type { PanelShell, Stat } from '../types';
import {
    Badge,
    BotStateBadge,
    EmptyState,
    Page,
    Section,
    Shell,
    StatsGrid,
    WebhookBadge,
    buttonClass,
    panelURL,
} from '../ui';

export default function Dashboard({ panel, stats }: { panel: PanelShell; stats?: Stat[] }) {
    const t = usePanelT();
    const accounts = panel.accounts ?? [];

    return (
        <Shell>
            <Page
                title={t('dashboard.title')}
                subheading={t('dashboard.subheading')}
                widgets={<StatsGrid stats={stats} />}
                actions={
                    <Link
                        href={
                            accounts.length > 0
                                ? `${panelURL(panel.path, 'accounts')}#register`
                                : panelURL(panel.path, 'accounts')
                        }
                        className={buttonClass.primary}
                    >
                        <Icon d={icons.plus} className="fi-size-sm" />
                        {t('dashboard.register_bot')}
                    </Link>
                }
            >
                {accounts.length === 0 ? (
                    <EmptyState
                        contained
                        icon="paperAirplane"
                        heading={t('dashboard.empty_heading')}
                        description={t('dashboard.empty_description')}
                        action={
                            <Link href={panelURL(panel.path, 'accounts')} className={buttonClass.primary}>
                                <Icon d={icons.plus} className="fi-size-sm" />
                                {t('dashboard.empty_action')}
                            </Link>
                        }
                    />
                ) : (
                    <Section
                        title={t('dashboard.accounts_title')}
                        description={t('dashboard.accounts_description')}
                        flush
                        actions={
                            <Link href={panelURL(panel.path, 'accounts')} className={buttonClass.gray}>
                                {t('dashboard.view_all')}
                            </Link>
                        }
                    >
                        <div className="fi-ta-content">
                            <table className="fi-ta-table">
                                <thead>
                                    <tr>
                                        <th className="fi-ta-header-cell">{t('dashboard.col_account')}</th>
                                        <th className="fi-ta-header-cell">{t('dashboard.col_type')}</th>
                                        <th className="fi-ta-header-cell">{t('dashboard.col_state')}</th>
                                        <th className="fi-ta-header-cell">{t('dashboard.col_connection')}</th>
                                        <th className="fi-ta-header-cell" />
                                    </tr>
                                </thead>
                                <tbody>
                                    {accounts.map((account) => {
                                        const label = account.username
                                            ? `@${account.username}`
                                            : account.display_name ||
                                              t('dashboard.account_fallback', { id: account.id });
                                        return (
                                            <tr key={account.id} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text fi-ta-text-has-descriptions">
                                                            <Link
                                                                href={panelURL(
                                                                    panel.path,
                                                                    `account_overview?account=${account.id}`,
                                                                )}
                                                                className="fi-ta-text-item font-medium hover:underline"
                                                            >
                                                                {label}
                                                            </Link>
                                                            {account.display_name && account.username ? (
                                                                <span className="fi-ta-text-description">
                                                                    {account.display_name}
                                                                </span>
                                                            ) : null}
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text flex flex-wrap gap-1.5">
                                                            {account.platform === 'wechat_oa' ? (
                                                                <>
                                                                    <Badge color="success">
                                                                        {t('switcher.wechat_oa')}
                                                                    </Badge>
                                                                    <Badge color="info">
                                                                        {account.kind === 'subscription'
                                                                            ? t('switcher.subscription')
                                                                            : t('switcher.service')}
                                                                    </Badge>
                                                                </>
                                                            ) : account.platform === 'x' ? (
                                                                <Badge color="gray">{t('switcher.x')}</Badge>
                                                            ) : account.platform === 'instagram' ? (
                                                                <>
                                                                    <Badge color="danger">
                                                                        {t('switcher.instagram')}
                                                                    </Badge>
                                                                    <Badge color="primary">
                                                                        {account.kind === 'creator'
                                                                            ? t('switcher.creator')
                                                                            : t('switcher.business')}
                                                                    </Badge>
                                                                </>
                                                            ) : account.platform === 'xiaohongshu' ? (
                                                                <>
                                                                    <Badge color="danger">
                                                                        {t('switcher.xiaohongshu')}
                                                                    </Badge>
                                                                    <Badge color="warning">{t('switcher.rpa')}</Badge>
                                                                </>
                                                            ) : account.platform === 'douyin' ? (
                                                                <>
                                                                    <Badge color="gray">{t('switcher.douyin')}</Badge>
                                                                    <Badge color="warning">{t('switcher.rpa')}</Badge>
                                                                </>
                                                            ) : account.platform === 'wechat_channels' ? (
                                                                <>
                                                                    <Badge color="success">
                                                                        {t('switcher.wechat_channels')}
                                                                    </Badge>
                                                                    <Badge color="warning">{t('switcher.rpa')}</Badge>
                                                                </>
                                                            ) : (
                                                                <>
                                                                    <Badge
                                                                        color={
                                                                            account.kind === 'bot' ? 'info' : 'primary'
                                                                        }
                                                                    >
                                                                        {account.kind === 'bot'
                                                                            ? t('switcher.bot')
                                                                            : t('switcher.personal')}
                                                                    </Badge>
                                                                    {account.kind === 'personal' &&
                                                                    !account.write_enabled ? (
                                                                        <Badge color="warning">
                                                                            {t('switcher.read_only')}
                                                                        </Badge>
                                                                    ) : null}
                                                                </>
                                                            )}
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text">
                                                            <BotStateBadge enabled={account.enabled} />
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text">
                                                            <WebhookBadge status={account.status ?? 'pending'} />
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-actions fi-align-end">
                                                        <Link
                                                            href={panelURL(
                                                                panel.path,
                                                                `account_overview?account=${account.id}`,
                                                            )}
                                                            className={buttonClass.gray.replace(
                                                                'fi-size-md',
                                                                'fi-size-sm',
                                                            )}
                                                        >
                                                            {t('dashboard.open')}
                                                            <Icon d={icons.arrowRight} className="fi-size-sm" />
                                                        </Link>
                                                    </div>
                                                </td>
                                            </tr>
                                        );
                                    })}
                                </tbody>
                            </table>
                        </div>
                    </Section>
                )}
            </Page>
        </Shell>
    );
}
