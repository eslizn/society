import { useMemo, useState } from 'react';
import { Link, router } from '@inertiajs/react';

import { Icon, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell, Stat } from '../../../../panel/resources/js/types';
import {
    Badge,
    Button,
    EmptyState,
    Page,
    Section,
    Shell,
    StatsGrid,
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';
import type { AccountContext } from '../../components/panelHelpers';
import { PlatformBadge } from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface AnalyticsSummary {
    total_followers: number;
    followers_delta: number;
    total_views: number;
    total_likes: number;
    total_comments: number;
    total_shares: number;
    inbound_events_7d: number;
    synced_accounts: number;
    eligible_count: number;
}

interface TrendPoint {
    date: string;
    platform: string;
    followers: number;
    views: number;
    likes: number;
    comments: number;
    shares: number;
}

interface AnalyticsAccountRow {
    id: number;
    platform: string;
    platform_label: string;
    label: string;
    account_type: string;
    api_tier?: string;
    status: string;
    enabled: boolean;
    can_sync: boolean;
    metrics_synced_at?: string;
    followers: number;
    followers_delta: number;
    following: number;
    posts_count: number;
    views: number;
    likes: number;
    comments: number;
    shares: number;
}

interface AnalyticsPostRow {
    account_id: number;
    account_label: string;
    platform: string;
    platform_label: string;
    external_object_id: string;
    object_title: string;
    snapshot_date: string;
    views: number;
    likes: number;
    comments: number;
    shares: number;
    permalink?: string;
}

interface InboundEventRow {
    id: number;
    account_id: number;
    account_label: string;
    platform: string;
    platform_label: string;
    event_kind: string;
    sender_name: string;
    body_excerpt: string;
    occurred_at: string;
}

interface Props {
    panel: PanelShell;
    account?: AccountContext | null;
    summary: AnalyticsSummary;
    trend: TrendPoint[];
    accounts: AnalyticsAccountRow[];
    top_posts: AnalyticsPostRow[];
    inbound_events: InboundEventRow[];
}

type MetricKey = 'followers' | 'views' | 'likes' | 'comments';

function formatNumber(n: number): string {
    if (Math.abs(n) >= 1_000_000) {
        return `${(n / 1_000_000).toFixed(1)}M`;
    }
    if (Math.abs(n) >= 10_000) {
        return `${(n / 1_000).toFixed(1)}K`;
    }
    return n.toLocaleString();
}

function formatDelta(n: number): string {
    if (n > 0) {
        return `+${formatNumber(n)}`;
    }
    if (n < 0) {
        return formatNumber(n);
    }
    return '0';
}

export default function Analytics({
    panel,
    account = null,
    summary,
    trend,
    accounts,
    top_posts: topPosts,
    inbound_events: inboundEvents,
}: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const [platformFilter, setPlatformFilter] = useState<string>('all');
    const [metric, setMetric] = useState<MetricKey>('followers');
    const [syncingAll, setSyncingAll] = useState(false);
    const [syncingAccountId, setSyncingAccountId] = useState<number | null>(null);

    const platformsPresent = useMemo(() => {
        const seen = new Map<string, string>();
        for (const row of accounts) {
            if (!seen.has(row.platform)) {
                seen.set(row.platform, row.platform_label);
            }
        }
        return Array.from(seen.entries());
    }, [accounts]);

    const filteredAccounts = useMemo(() => {
        if (platformFilter === 'all') {
            return accounts;
        }
        return accounts.filter((a) => a.platform === platformFilter);
    }, [accounts, platformFilter]);

    const filteredPosts = useMemo(() => {
        if (platformFilter === 'all') {
            return topPosts;
        }
        return topPosts.filter((p) => p.platform === platformFilter);
    }, [topPosts, platformFilter]);

    const filteredEvents = useMemo(() => {
        if (platformFilter === 'all') {
            return inboundEvents;
        }
        return inboundEvents.filter((e) => e.platform === platformFilter);
    }, [inboundEvents, platformFilter]);

    const dailySeries = useMemo(() => {
        const byDate = new Map<
            string,
            { date: string; followers: number; views: number; likes: number; comments: number }
        >();
        for (const pt of trend) {
            if (platformFilter !== 'all' && pt.platform !== platformFilter) {
                continue;
            }
            const cur = byDate.get(pt.date) ?? {
                date: pt.date,
                followers: 0,
                views: 0,
                likes: 0,
                comments: 0,
            };
            cur.followers += pt.followers;
            cur.views += pt.views;
            cur.likes += pt.likes;
            cur.comments += pt.comments;
            byDate.set(pt.date, cur);
        }
        return Array.from(byDate.values()).sort((a, b) => a.date.localeCompare(b.date));
    }, [trend, platformFilter]);

    const kpiStats = useMemo<Stat[]>(() => {
        const followers = filteredAccounts.reduce((acc, a) => acc + a.followers, 0);
        const delta = filteredAccounts.reduce((acc, a) => acc + a.followers_delta, 0);
        const views = filteredAccounts.reduce((acc, a) => acc + a.views, 0);
        const likes = filteredAccounts.reduce((acc, a) => acc + a.likes, 0);
        const comments = filteredAccounts.reduce((acc, a) => acc + a.comments, 0);
        const shares = filteredAccounts.reduce((acc, a) => acc + a.shares, 0);

        return [
            {
                label: t('analytics.kpi_followers'),
                value: formatNumber(platformFilter === 'all' ? summary.total_followers : followers),
                hint: t('analytics.kpi_followers_delta', {
                    delta: formatDelta(platformFilter === 'all' ? summary.followers_delta : delta),
                }),
                icon: 'users',
                color: (platformFilter === 'all' ? summary.followers_delta : delta) > 0 ? 'success' : undefined,
                chart: dailySeries.map((d) => d.followers),
            },
            {
                label: t('analytics.kpi_views'),
                value: formatNumber(platformFilter === 'all' ? summary.total_views : views),
                hint: t('analytics.kpi_synced_hint', {
                    synced: summary.synced_accounts,
                    eligible: summary.eligible_count,
                }),
                icon: 'eye',
                color: 'info',
                chart: dailySeries.map((d) => d.views),
            },
            {
                label: t('analytics.kpi_engagement'),
                value: formatNumber(likes + comments + shares),
                hint: t('analytics.kpi_engagement_breakdown', {
                    likes: formatNumber(likes),
                    comments: formatNumber(comments),
                    shares: formatNumber(shares),
                }),
                icon: 'chartBar',
                color: 'primary',
            },
            {
                label: t('analytics.kpi_inbound'),
                value: formatNumber(platformFilter === 'all' ? summary.inbound_events_7d : filteredEvents.length),
                hint: t('analytics.inbound_title'),
                icon: 'chatBubbleLeftRight',
            },
        ];
    }, [dailySeries, filteredAccounts, filteredEvents.length, platformFilter, summary, t]);

    function triggerSyncAll() {
        setSyncingAll(true);
        const endpoint = account ? `${prefix}/accounts/${account.id}/analytics/sync` : `${prefix}/analytics/sync`;
        router.post(
            endpoint,
            {},
            {
                preserveScroll: true,
                onFinish: () => setSyncingAll(false),
            },
        );
    }

    function triggerSyncRow(accountId: number) {
        setSyncingAccountId(accountId);
        router.post(
            `${prefix}/accounts/${accountId}/analytics/sync`,
            {},
            {
                preserveScroll: true,
                onFinish: () => setSyncingAccountId(null),
            },
        );
    }

    function eventKindLabel(kind: string): string {
        switch (kind) {
            case 'comment':
                return t('analytics.event_comment');
            case 'mention':
                return t('analytics.event_mention');
            case 'direct_message':
                return t('analytics.event_direct_message');
            case 'member_joined':
                return t('analytics.event_member_joined');
            default:
                return t('analytics.event_message');
        }
    }

    const chartGeometry = useMemo(() => {
        if (dailySeries.length === 0) {
            return null;
        }
        const width = 760;
        const height = 210;
        const padLeft = 48;
        const padRight = 18;
        const padTop = 16;
        const padBottom = 28;
        const plotW = width - padLeft - padRight;
        const plotH = height - padTop - padBottom;

        const values = dailySeries.map((d) => d[metric]);
        const maxVal = Math.max(...values, 1);
        const minVal = Math.min(...values, 0);
        const span = Math.max(maxVal - minVal, 1);

        const coords = dailySeries.map((d, idx) => {
            const x =
                dailySeries.length === 1 ? padLeft + plotW / 2 : padLeft + (idx / (dailySeries.length - 1)) * plotW;
            const y = padTop + plotH - ((d[metric] - minVal) / span) * plotH;
            return { x, y, date: d.date, value: d[metric] };
        });

        const linePath = coords.map((p, i) => `${i === 0 ? 'M' : 'L'} ${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join(' ');
        const baselineY = padTop + plotH;
        const areaPath =
            coords.length > 1
                ? `${linePath} L ${coords[coords.length - 1].x.toFixed(1)} ${baselineY} L ${coords[0].x.toFixed(1)} ${baselineY} Z`
                : '';

        const yTicks = [0, 0.5, 1].map((ratio) => ({
            y: padTop + plotH - ratio * plotH,
            label: formatNumber(Math.round(minVal + ratio * span)),
        }));

        return { width, height, padLeft, padRight, plotW, coords, linePath, areaPath, yTicks, baselineY };
    }, [dailySeries, metric]);

    return (
        <Shell>
            <Page
                title={t('analytics.title')}
                subheading={
                    account ? t('analytics.scoped_subheading', { label: account.label }) : t('analytics.subheading')
                }
                badge={
                    account ? <PlatformBadge platform={account.platform} label={account.platform_label} /> : undefined
                }
                widgets={<StatsGrid stats={kpiStats} />}
                actions={
                    <div className="flex flex-wrap items-center gap-2">
                        {!account && platformsPresent.length > 1 ? (
                            <div className="fi-segmented-tabs">
                                <button
                                    type="button"
                                    onClick={() => setPlatformFilter('all')}
                                    className={`fi-segmented-tab${platformFilter === 'all' ? ' fi-segmented-tab-active' : ''}`}
                                >
                                    <span>{t('analytics.filter_all')}</span>
                                </button>
                                {platformsPresent.map(([key, label]) => (
                                    <button
                                        key={key}
                                        type="button"
                                        onClick={() => setPlatformFilter(key)}
                                        className={`fi-segmented-tab${platformFilter === key ? ' fi-segmented-tab-active' : ''}`}
                                    >
                                        <span>{label}</span>
                                    </button>
                                ))}
                            </div>
                        ) : null}
                        <Button
                            type="button"
                            color="primary"
                            icon="refresh"
                            loading={syncingAll}
                            disabled={summary.eligible_count === 0}
                            onClick={triggerSyncAll}
                        >
                            {syncingAll
                                ? t('analytics.syncing')
                                : account
                                  ? t('analytics.sync_account')
                                  : t('analytics.sync_all')}
                        </Button>
                    </div>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    <Section
                        icon="chartBar"
                        title={t('analytics.trend_title')}
                        description={t('analytics.trend_desc')}
                        actions={
                            <div className="fi-segmented-tabs">
                                {(
                                    [
                                        ['followers', t('analytics.metric_followers')],
                                        ['views', t('analytics.metric_views')],
                                        ['likes', t('analytics.metric_likes')],
                                        ['comments', t('analytics.metric_comments')],
                                    ] as const
                                ).map(([key, label]) => (
                                    <button
                                        key={key}
                                        type="button"
                                        onClick={() => setMetric(key)}
                                        className={`fi-segmented-tab${metric === key ? ' fi-segmented-tab-active' : ''}`}
                                    >
                                        <span>{label}</span>
                                    </button>
                                ))}
                            </div>
                        }
                    >
                        {!chartGeometry ? (
                            <EmptyState
                                icon="chartBar"
                                heading={t('analytics.trend_empty_heading')}
                                description={t('analytics.trend_empty_desc')}
                            />
                        ) : (
                            <div className="fi-chart-card">
                                <svg
                                    viewBox={`0 0 ${chartGeometry.width} ${chartGeometry.height}`}
                                    className="h-56 w-full"
                                    role="img"
                                    aria-label={t('analytics.trend_title')}
                                >
                                    <defs>
                                        <linearGradient id="analyticsAreaFill" x1="0" y1="0" x2="0" y2="1">
                                            <stop offset="0%" stopColor="var(--primary-500)" stopOpacity="0.28" />
                                            <stop offset="100%" stopColor="var(--primary-500)" stopOpacity="0.02" />
                                        </linearGradient>
                                    </defs>
                                    {chartGeometry.yTicks.map((tick) => (
                                        <g key={tick.y}>
                                            <line
                                                x1={chartGeometry.padLeft}
                                                y1={tick.y}
                                                x2={chartGeometry.width - chartGeometry.padRight}
                                                y2={tick.y}
                                                className="fi-chart-grid-line"
                                                strokeDasharray="3 3"
                                            />
                                            <text
                                                x={chartGeometry.padLeft - 8}
                                                y={tick.y + 4}
                                                textAnchor="end"
                                                className="fi-chart-axis-text"
                                            >
                                                {tick.label}
                                            </text>
                                        </g>
                                    ))}
                                    {chartGeometry.areaPath ? (
                                        <path d={chartGeometry.areaPath} fill="url(#analyticsAreaFill)" />
                                    ) : null}
                                    {chartGeometry.coords.length > 1 ? (
                                        <path
                                            d={chartGeometry.linePath}
                                            fill="none"
                                            stroke="var(--primary-500)"
                                            strokeWidth="2.5"
                                            strokeLinecap="round"
                                            strokeLinejoin="round"
                                        />
                                    ) : null}
                                    {chartGeometry.coords.map((pt, idx) => (
                                        <g key={pt.date}>
                                            <circle
                                                cx={pt.x}
                                                cy={pt.y}
                                                r="4"
                                                fill="var(--primary-500)"
                                                stroke="var(--color-white)"
                                                strokeWidth="1.5"
                                            >
                                                <title>{`${pt.date}: ${formatNumber(pt.value)}`}</title>
                                            </circle>
                                            {idx === 0 ||
                                            idx === chartGeometry.coords.length - 1 ||
                                            idx === Math.floor(chartGeometry.coords.length / 2) ? (
                                                <text
                                                    x={pt.x}
                                                    y={chartGeometry.height - 6}
                                                    textAnchor="middle"
                                                    className="fi-chart-axis-text"
                                                >
                                                    {pt.date.slice(5)}
                                                </text>
                                            ) : null}
                                        </g>
                                    ))}
                                </svg>
                            </div>
                        )}
                    </Section>

                    {!account ? (
                        <Section
                            icon="users"
                            title={t('analytics.accounts_title')}
                            description={t('analytics.accounts_desc')}
                            flush
                        >
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">{t('analytics.col_account')}</th>
                                            <th className="fi-ta-header-cell">{t('analytics.col_followers')}</th>
                                            <th className="fi-ta-header-cell">{t('analytics.col_posts')}</th>
                                            <th className="fi-ta-header-cell">{t('analytics.col_views')}</th>
                                            <th className="fi-ta-header-cell">{t('analytics.col_engagement')}</th>
                                            <th className="fi-ta-header-cell">{t('analytics.col_synced')}</th>
                                            <th className="fi-ta-header-cell" />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {filteredAccounts.map((row) => (
                                            <tr key={row.id} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="flex flex-wrap items-center gap-2">
                                                            <Link
                                                                href={panelURL(
                                                                    panel.path,
                                                                    row.can_sync
                                                                        ? `account_analytics?account=${row.id}`
                                                                        : `account_overview?account=${row.id}`,
                                                                )}
                                                                className="font-medium hover:underline"
                                                            >
                                                                {row.label}
                                                            </Link>
                                                            <PlatformBadge
                                                                platform={row.platform}
                                                                label={row.platform_label}
                                                            />
                                                            {row.api_tier ? (
                                                                <Badge color="gray">{row.api_tier.toUpperCase()}</Badge>
                                                            ) : null}
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <span className="font-medium">
                                                            {formatNumber(row.followers)}
                                                        </span>
                                                        {row.followers_delta !== 0 ? (
                                                            <Badge
                                                                color={row.followers_delta > 0 ? 'success' : 'danger'}
                                                            >
                                                                {formatDelta(row.followers_delta)}
                                                            </Badge>
                                                        ) : null}
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">{formatNumber(row.posts_count)}</div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">{formatNumber(row.views)}</div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col text-xs text-gray-600 dark:text-gray-300">
                                                        {`${formatNumber(row.likes)} / ${formatNumber(row.comments)} / ${formatNumber(row.shares)}`}
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col text-xs text-gray-500 dark:text-gray-400">
                                                        {row.metrics_synced_at
                                                            ? row.metrics_synced_at.replace('T', ' ').slice(0, 16)
                                                            : t('analytics.not_synced')}
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-actions fi-align-end">
                                                        {row.can_sync ? (
                                                            <Button
                                                                type="button"
                                                                size="sm"
                                                                color="gray"
                                                                icon="refresh"
                                                                loading={syncingAccountId === row.id}
                                                                onClick={() => triggerSyncRow(row.id)}
                                                            >
                                                                {t('analytics.sync_row')}
                                                            </Button>
                                                        ) : (
                                                            <Link
                                                                href={panelURL(
                                                                    panel.path,
                                                                    `account_settings?account=${row.id}`,
                                                                )}
                                                                className="text-xs text-gray-500 hover:underline dark:text-gray-400"
                                                            >
                                                                {t('analytics.unsupported_hint')}
                                                            </Link>
                                                        )}
                                                    </div>
                                                </td>
                                            </tr>
                                        ))}
                                    </tbody>
                                </table>
                            </div>
                        </Section>
                    ) : null}

                    <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
                        <Section
                            icon="news"
                            title={t('analytics.top_posts_title')}
                            description={t('analytics.top_posts_desc')}
                        >
                            {filteredPosts.length === 0 ? (
                                <p className="py-4 text-center text-sm text-gray-500 dark:text-gray-400">
                                    {t('analytics.top_posts_empty')}
                                </p>
                            ) : (
                                <div className="grid gap-2.5">
                                    {filteredPosts.map((post) => (
                                        <div
                                            key={`${post.account_id}-${post.external_object_id}`}
                                            className="fi-pub-row"
                                        >
                                            <div className="min-w-0 flex-1">
                                                <div className="flex flex-wrap items-center gap-1.5">
                                                    <PlatformBadge
                                                        platform={post.platform}
                                                        label={post.platform_label}
                                                    />
                                                    <span className="text-xs font-medium">{post.account_label}</span>
                                                    <span className="text-xs text-gray-400 dark:text-gray-500">
                                                        {post.snapshot_date}
                                                    </span>
                                                </div>
                                                {post.permalink ? (
                                                    <a
                                                        href={post.permalink}
                                                        target="_blank"
                                                        rel="noreferrer"
                                                        className="mt-1 block line-clamp-2 text-sm font-medium hover:underline"
                                                    >
                                                        {post.object_title || post.external_object_id}
                                                    </a>
                                                ) : (
                                                    <p className="mt-1 line-clamp-2 text-sm font-medium">
                                                        {post.object_title || post.external_object_id}
                                                    </p>
                                                )}
                                                <div className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
                                                    <Badge color="gray">
                                                        {t('analytics.col_views')}: {formatNumber(post.views)}
                                                    </Badge>
                                                    <span>
                                                        {t('analytics.kpi_engagement_breakdown', {
                                                            likes: formatNumber(post.likes),
                                                            comments: formatNumber(post.comments),
                                                            shares: formatNumber(post.shares),
                                                        })}
                                                    </span>
                                                </div>
                                            </div>
                                        </div>
                                    ))}
                                </div>
                            )}
                        </Section>

                        <Section
                            icon="chatBubbleLeftRight"
                            title={t('analytics.inbound_title')}
                            description={t('analytics.inbound_desc')}
                        >
                            {filteredEvents.length === 0 ? (
                                <p className="py-4 text-center text-sm text-gray-500 dark:text-gray-400">
                                    {t('analytics.inbound_empty')}
                                </p>
                            ) : (
                                <div className="grid gap-2.5">
                                    {filteredEvents.map((evt) => (
                                        <div key={evt.id} className="fi-pub-row">
                                            <div className="min-w-0 flex-1">
                                                <div className="flex flex-wrap items-center gap-1.5">
                                                    <PlatformBadge platform={evt.platform} label={evt.platform_label} />
                                                    <Badge color="info">{eventKindLabel(evt.event_kind)}</Badge>
                                                    <span className="text-xs font-medium">{evt.account_label}</span>
                                                    {evt.sender_name ? (
                                                        <Badge color="gray">{evt.sender_name}</Badge>
                                                    ) : null}
                                                </div>
                                                {evt.body_excerpt ? (
                                                    <p className="mt-1 line-clamp-2 text-xs text-gray-700 dark:text-gray-300">
                                                        {evt.body_excerpt}
                                                    </p>
                                                ) : null}
                                            </div>
                                            <span className="shrink-0 text-xs text-gray-400 dark:text-gray-500">
                                                {evt.occurred_at}
                                            </span>
                                        </div>
                                    ))}
                                </div>
                            )}
                        </Section>
                    </div>

                    {account ? (
                        <div className="flex justify-end">
                            <Link
                                href={panelURL(panel.path, `account_overview?account=${account.id}`)}
                                className={buttonClass.gray}
                            >
                                <Icon d={icons.arrowLeft} className="fi-size-sm" />
                                {account.label}
                            </Link>
                        </div>
                    ) : null}
                </div>
            </Page>
        </Shell>
    );
}
