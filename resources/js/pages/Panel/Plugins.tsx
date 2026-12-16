import { useMemo, useState } from 'react';
import { Link } from '@inertiajs/react';

import { Icon, iconFor, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import { Badge, EmptyState, Page, Section, Shell, buttonClass, panelURL } from '../../../../panel/resources/js/ui';
import type { PlatformCatalogItem, SupportReport } from '../../components/panelHelpers';
import { AccountKindBadge, PlatformBadge, PluginCategoryBadge, SupportLevelBadge } from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface MatrixAccount {
    id: number;
    platform: string;
    platform_label: string;
    kind: string;
    account_type: string;
    label: string;
    enabled: boolean;
    write_enabled: boolean;
    status: string;
}

interface PluginMatrixCell {
    account_id: number;
    support: SupportReport;
    enabled: boolean;
    active_targets: number;
    degraded: boolean;
    href: string;
}

interface PluginMatrixRow {
    key: string;
    label: string;
    description: string;
    category: string;
    icon: string;
    scopes: string[];
    evaluations: PluginMatrixCell[];
}

interface Props {
    panel: PanelShell;
    accounts: MatrixAccount[];
    plugins: PluginMatrixRow[];
    platforms: PlatformCatalogItem[];
}

export default function Plugins({ panel, accounts, plugins, platforms }: Props) {
    const t = useT();
    const [category, setCategory] = useState<string>('all');

    const categories = useMemo(() => {
        const counts = new Map<string, number>();
        for (const p of plugins) {
            const cat = p.category || 'im';
            counts.set(cat, (counts.get(cat) ?? 0) + 1);
        }
        const items: { key: string; label: string; count: number }[] = [
            { key: 'all', label: t('plugins_catalog.filter_all'), count: plugins.length },
        ];
        const labelFor = (cat: string) => {
            switch (cat) {
                case 'im':
                    return t('badge.cat_im');
                case 'relay':
                    return t('badge.cat_relay');
                case 'publishing':
                    return t('badge.cat_publishing');
                case 'engagement':
                    return t('badge.cat_engagement');
                case 'analytics':
                    return t('badge.cat_analytics');
                default:
                    return cat;
            }
        };
        for (const [key, count] of counts.entries()) {
            items.push({ key, label: labelFor(key), count });
        }
        return items;
    }, [plugins, t]);

    const filtered = useMemo(() => {
        if (category === 'all') {
            return plugins;
        }
        return plugins.filter((p) => (p.category || 'im') === category);
    }, [plugins, category]);

    const activeBindings = useMemo(() => {
        let count = 0;
        for (const row of plugins) {
            for (const cell of row.evaluations) {
                if (cell.enabled) {
                    count++;
                }
            }
        }
        return count;
    }, [plugins]);

    const platformCategoryLabel = (cat: string) => {
        switch (cat) {
            case 'im':
                return t('plugins_catalog.platform_category_im');
            case 'social':
                return t('plugins_catalog.platform_category_social');
            case 'hybrid':
                return t('plugins_catalog.platform_category_hybrid');
            default:
                return cat;
        }
    };

    return (
        <Shell>
            <Page
                title={t('plugins_catalog.title')}
                subheading={t('plugins_catalog.subheading')}
                badge={
                    <Badge color={activeBindings > 0 ? 'success' : 'gray'}>
                        {t('plugins_catalog.badge_summary', { active: activeBindings, total: plugins.length })}
                    </Badge>
                }
                actions={
                    <Link href={panelURL(panel.path, 'accounts')} className={buttonClass.gray}>
                        <Icon d={icons.paperAirplane} className="fi-size-sm" />
                        {t('plugins_catalog.go_to_accounts')}
                    </Link>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    <Section
                        icon="stack"
                        title={t('plugins_catalog.matrix_title')}
                        description={t('plugins_catalog.matrix_desc')}
                        actions={
                            categories.length > 2 ? (
                                <div className="fi-segmented-tabs">
                                    {categories.map((tab) => {
                                        const active = category === tab.key;
                                        return (
                                            <button
                                                key={tab.key}
                                                type="button"
                                                onClick={() => setCategory(tab.key)}
                                                className={`fi-segmented-tab${active ? ' fi-segmented-tab-active' : ''}`}
                                            >
                                                <span>{tab.label}</span>
                                                <Badge color={active ? 'primary' : 'gray'}>{tab.count}</Badge>
                                            </button>
                                        );
                                    })}
                                </div>
                            ) : undefined
                        }
                        flush
                    >
                        {accounts.length === 0 ? (
                            <EmptyState
                                icon="stack"
                                heading={t('plugins_catalog.no_accounts_heading')}
                                description={t('plugins_catalog.no_accounts_desc')}
                                action={
                                    <Link href={panelURL(panel.path, 'accounts')} className={buttonClass.primary}>
                                        <Icon d={icons.plus} className="fi-size-sm" />
                                        {t('plugins_catalog.go_to_accounts')}
                                    </Link>
                                }
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">{t('plugins_catalog.col_plugin')}</th>
                                            {accounts.map((acc) => (
                                                <th key={acc.id} className="fi-ta-header-cell">
                                                    <div className="flex flex-col gap-1">
                                                        <Link
                                                            href={panelURL(
                                                                panel.path,
                                                                `account_overview?account=${acc.id}`,
                                                            )}
                                                            className="font-medium hover:underline"
                                                        >
                                                            {acc.label}
                                                        </Link>
                                                        <div className="flex flex-wrap items-center gap-1">
                                                            <PlatformBadge
                                                                platform={acc.platform}
                                                                label={acc.platform_label}
                                                            />
                                                            <AccountKindBadge
                                                                kind={acc.account_type || acc.kind}
                                                                writeEnabled={acc.write_enabled}
                                                            />
                                                        </div>
                                                    </div>
                                                </th>
                                            ))}
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {filtered.map((row) => (
                                            <tr key={row.key} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-sm">
                                                            <span className="fi-ta-text-item flex flex-wrap items-center gap-1.5 font-medium">
                                                                <Icon
                                                                    d={iconFor(row.icon)}
                                                                    className="fi-size-sm text-gray-400 dark:text-gray-500"
                                                                />
                                                                <span>{row.label}</span>
                                                                <PluginCategoryBadge category={row.category} />
                                                            </span>
                                                            <span className="fi-ta-text-description">
                                                                {row.description}
                                                            </span>
                                                            <div className="mt-1 flex flex-wrap gap-1">
                                                                {row.scopes.map((scope) => (
                                                                    <Badge key={scope} color="gray">
                                                                        {scope === 'account'
                                                                            ? t('badge.scope_account')
                                                                            : t('badge.scope_target')}
                                                                    </Badge>
                                                                ))}
                                                            </div>
                                                        </div>
                                                    </div>
                                                </td>
                                                {row.evaluations.map((cell) => {
                                                    const detail =
                                                        cell.support.missing?.[0] ||
                                                        cell.support.limitations?.[0] ||
                                                        cell.support.summary ||
                                                        '';
                                                    return (
                                                        <td key={cell.account_id} className="fi-ta-cell fi-matrix-td">
                                                            <Link
                                                                href={panelURL(panel.path, cell.href)}
                                                                title={detail}
                                                                className="fi-matrix-cell"
                                                            >
                                                                <div className="flex flex-wrap items-center justify-between gap-1.5">
                                                                    <SupportLevelBadge level={cell.support.level} />
                                                                    {cell.degraded ? (
                                                                        <Badge color="danger" dot>
                                                                            {t('plugins_catalog.cell_degraded')}
                                                                        </Badge>
                                                                    ) : cell.enabled ? (
                                                                        <Badge color="success" dot>
                                                                            {cell.active_targets > 0
                                                                                ? t('plugins_catalog.cell_targets', {
                                                                                      count: cell.active_targets,
                                                                                  })
                                                                                : t('plugins_catalog.cell_on')}
                                                                        </Badge>
                                                                    ) : (
                                                                        <Badge color="gray">
                                                                            {t('plugins_catalog.cell_off')}
                                                                        </Badge>
                                                                    )}
                                                                </div>
                                                                {detail ? (
                                                                    <p className="fi-matrix-cell-detail">{detail}</p>
                                                                ) : null}
                                                            </Link>
                                                        </td>
                                                    );
                                                })}
                                            </tr>
                                        ))}
                                    </tbody>
                                </table>
                            </div>
                        )}
                    </Section>

                    <Section
                        icon="globe"
                        title={t('plugins_catalog.platforms_title')}
                        description={t('plugins_catalog.platforms_desc')}
                    >
                        <div className="grid grid-cols-1 gap-3 md:grid-cols-2 lg:grid-cols-3">
                            {platforms.map((platform) => (
                                <div key={platform.key} className="fi-platform-card">
                                    <div>
                                        <div className="flex items-start justify-between gap-2">
                                            <div className="fi-platform-card-title">
                                                <Icon
                                                    d={iconFor(platform.icon)}
                                                    className="fi-size-sm text-gray-500 dark:text-gray-400"
                                                />
                                                <span>{platform.label}</span>
                                            </div>
                                            <Badge color={platform.integrated ? 'success' : 'gray'} dot>
                                                {platform.integrated ? t('badge.integrated') : t('badge.planned')}
                                            </Badge>
                                        </div>
                                        <p className="fi-platform-card-desc">{platform.description}</p>
                                    </div>
                                    <div className="flex flex-wrap items-center gap-1.5">
                                        <Badge color={platform.tier === 'official_api' ? 'info' : 'warning'}>
                                            {platform.tier === 'official_api'
                                                ? t('badge.tier_official')
                                                : t('badge.tier_rpa')}
                                        </Badge>
                                        <Badge color="gray">{platformCategoryLabel(platform.category)}</Badge>
                                    </div>
                                </div>
                            ))}
                        </div>
                    </Section>
                </div>
            </Page>
        </Shell>
    );
}
