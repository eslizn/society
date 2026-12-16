import { useEffect, useMemo, useRef, useState } from 'react';
import { Form, Link, useForm } from '@inertiajs/react';

import { Icon, iconFor, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    BotStateBadge,
    Button,
    Callout,
    CopyButton,
    EmptyState,
    Field,
    Page,
    Section,
    SelectField,
    Shell,
    TextInput,
    Toggle,
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';
import { PersonalLoginPanel } from '../../components/PersonalLoginPanel';
import { RemoteLoginPanel } from '../../components/RemoteLoginPanel';
import type { AccountSummary, ExecutorNodeSummary, PlatformCatalogItem } from '../../components/panelHelpers';
import { AccountConnectionBadge, AccountKindBadge, PlatformBadge } from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface Props {
    panel: PanelShell;
    accounts: AccountSummary[];
    platforms?: PlatformCatalogItem[];
    executor_nodes?: ExecutorNodeSummary[];
    personal_auth_configured: boolean;
    x_oauth_configured?: boolean;
    instagram_oauth_configured?: boolean;
    x_callback_url?: string;
    instagram_callback_url?: string;
}

type KindFilter = 'all' | 'bot' | 'personal' | 'wechat_oa' | 'x' | 'instagram' | 'rpa';
type ConnectTab = 'tg_bot' | 'tg_personal' | 'wechat_oa' | 'x' | 'instagram' | 'rpa';

export default function Accounts({
    panel,
    accounts,
    platforms = [],
    executor_nodes: executorNodes = [],
    personal_auth_configured: personalAuthConfigured,
    x_oauth_configured: xOAuthConfigured = false,
    instagram_oauth_configured: igOAuthConfigured = false,
    x_callback_url: xCallbackUrl = '',
    instagram_callback_url: igCallbackUrl = '',
}: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const tokenInput = useRef<HTMLInputElement>(null);
    const [filter, setFilter] = useState<KindFilter>('all');
    const [connectTab, setConnectTab] = useState<ConnectTab>('tg_bot');

    const wechatForm = useForm({
        display_name: '',
        account_type: 'service_account',
        verified: true,
        app_id: '',
        app_secret: '',
        webhook_token: '',
        encoding_aes_key: '',
    });

    const xForm = useForm({
        api_tier: 'free',
        access_token: '',
        refresh_token: '',
    });

    const igForm = useForm({
        account_type: 'business',
        access_token: '',
        ig_user_id: '',
        webhook_token: '',
    });

    const focusRegister = () => {
        document.getElementById('register')?.scrollIntoView({ behavior: 'smooth', block: 'center' });
        window.setTimeout(() => tokenInput.current?.focus(), 200);
    };

    useEffect(() => {
        if (window.location.hash === '#register') {
            focusRegister();
        }
    }, []);

    const isRPAPlatform = (p?: string) => p === 'xiaohongshu' || p === 'douyin' || p === 'wechat_channels';

    const counts = useMemo(() => {
        let bots = 0;
        let personal = 0;
        let wechat = 0;
        let xCount = 0;
        let igCount = 0;
        let rpaCount = 0;
        for (const acc of accounts) {
            if (isRPAPlatform(acc.platform)) {
                rpaCount++;
            } else if (acc.platform === 'wechat_oa') {
                wechat++;
            } else if (acc.platform === 'x') {
                xCount++;
            } else if (acc.platform === 'instagram') {
                igCount++;
            } else if (acc.kind === 'bot') {
                bots++;
            } else {
                personal++;
            }
        }
        return {
            all: accounts.length,
            bot: bots,
            personal,
            wechat_oa: wechat,
            x: xCount,
            instagram: igCount,
            rpa: rpaCount,
        };
    }, [accounts]);

    const filtered = useMemo(() => {
        if (filter === 'all') {
            return accounts;
        }
        if (filter === 'rpa') {
            return accounts.filter((acc) => isRPAPlatform(acc.platform));
        }
        if (filter === 'wechat_oa' || filter === 'x' || filter === 'instagram') {
            return accounts.filter((acc) => acc.platform === filter);
        }
        return accounts.filter((acc) => (acc.platform || 'telegram') === 'telegram' && acc.kind === filter);
    }, [accounts, filter]);

    const connectSection = (
        <div id="register" className="min-w-0">
            <Section
                icon="plus"
                title={t('accounts.connect_title')}
                description={t('accounts.connect_desc')}
                actions={
                    <div className="fi-segmented-tabs flex-wrap">
                        <button
                            type="button"
                            onClick={() => setConnectTab('tg_bot')}
                            className={`fi-segmented-tab${connectTab === 'tg_bot' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <span>{t('accounts.tab_tg_bot')}</span>
                        </button>
                        <button
                            type="button"
                            onClick={() => setConnectTab('tg_personal')}
                            className={`fi-segmented-tab${connectTab === 'tg_personal' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <span>{t('accounts.tab_tg_personal')}</span>
                        </button>
                        <button
                            type="button"
                            onClick={() => setConnectTab('wechat_oa')}
                            className={`fi-segmented-tab${connectTab === 'wechat_oa' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <span>{t('accounts.tab_wechat_oa')}</span>
                        </button>
                        <button
                            type="button"
                            onClick={() => setConnectTab('x')}
                            className={`fi-segmented-tab${connectTab === 'x' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <span>{t('accounts.tab_x')}</span>
                        </button>
                        <button
                            type="button"
                            onClick={() => setConnectTab('instagram')}
                            className={`fi-segmented-tab${connectTab === 'instagram' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <span>{t('accounts.tab_instagram')}</span>
                        </button>
                        <button
                            type="button"
                            onClick={() => setConnectTab('rpa')}
                            className={`fi-segmented-tab${connectTab === 'rpa' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <span>{t('accounts.tab_rpa')}</span>
                        </button>
                    </div>
                }
            >
                {connectTab === 'tg_bot' ? (
                    <Form action={`${prefix}/accounts/bots`} method="post">
                        {({ processing, errors }) => (
                            <div className="grid max-w-xl gap-4">
                                <Field
                                    label={t('accounts.bot_token')}
                                    htmlFor="register-bot-token"
                                    required
                                    hint={t('accounts.bot_token_hint')}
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
                                        {processing ? t('accounts.registering') : t('accounts.register_bot')}
                                    </Button>
                                </div>
                            </div>
                        )}
                    </Form>
                ) : connectTab === 'tg_personal' ? (
                    <PersonalLoginPanel configured={personalAuthConfigured} prefix={prefix} panelPath={panel.path} />
                ) : connectTab === 'wechat_oa' ? (
                    <form
                        onSubmit={(e) => {
                            e.preventDefault();
                            wechatForm.post(`${prefix}/accounts/wechat-oa`, { preserveScroll: true });
                        }}
                        className="grid max-w-2xl gap-4"
                    >
                        <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                            <Field
                                label={t('accounts.wechat_name')}
                                htmlFor="wechat-display-name"
                                error={wechatForm.errors.display_name}
                            >
                                <TextInput
                                    id="wechat-display-name"
                                    value={wechatForm.data.display_name}
                                    onChange={(e) => wechatForm.setData('display_name', e.target.value)}
                                    placeholder={t('accounts.wechat_name_placeholder')}
                                />
                            </Field>
                            <Field label={t('accounts.wechat_account_type')} htmlFor="wechat-account-type">
                                <SelectField
                                    id="wechat-account-type"
                                    searchable={false}
                                    value={wechatForm.data.account_type}
                                    onChange={(val) =>
                                        wechatForm.setData('account_type', Array.isArray(val) ? (val[0] ?? '') : val)
                                    }
                                    options={[
                                        { value: 'service_account', label: t('accounts.wechat_type_service') },
                                        { value: 'subscription', label: t('accounts.wechat_type_subscription') },
                                    ]}
                                />
                            </Field>
                        </div>

                        <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                            <Field
                                label={t('accounts.wechat_app_id')}
                                htmlFor="wechat-app-id"
                                required
                                error={wechatForm.errors.app_id}
                            >
                                <TextInput
                                    id="wechat-app-id"
                                    value={wechatForm.data.app_id}
                                    onChange={(e) => wechatForm.setData('app_id', e.target.value)}
                                    placeholder="wx1234567890abcdef"
                                    required
                                    autoComplete="off"
                                    invalid={Boolean(wechatForm.errors.app_id)}
                                />
                            </Field>
                            <Field
                                label={t('accounts.wechat_app_secret')}
                                htmlFor="wechat-app-secret"
                                required
                                hint={t('accounts.wechat_app_secret_hint')}
                                error={wechatForm.errors.app_secret}
                            >
                                <TextInput
                                    id="wechat-app-secret"
                                    type="password"
                                    revealable
                                    value={wechatForm.data.app_secret}
                                    onChange={(e) => wechatForm.setData('app_secret', e.target.value)}
                                    required
                                    autoComplete="off"
                                    invalid={Boolean(wechatForm.errors.app_secret)}
                                />
                            </Field>
                        </div>

                        <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                            <Field
                                label={t('accounts.wechat_webhook_token')}
                                htmlFor="wechat-webhook-token"
                                hint={t('accounts.wechat_webhook_token_hint')}
                            >
                                <TextInput
                                    id="wechat-webhook-token"
                                    value={wechatForm.data.webhook_token}
                                    onChange={(e) => wechatForm.setData('webhook_token', e.target.value)}
                                    autoComplete="off"
                                />
                            </Field>
                            <Field
                                label={t('accounts.wechat_aes_key')}
                                htmlFor="wechat-aes-key"
                                hint={t('accounts.wechat_aes_key_hint')}
                            >
                                <TextInput
                                    id="wechat-aes-key"
                                    type="password"
                                    revealable
                                    value={wechatForm.data.encoding_aes_key}
                                    onChange={(e) => wechatForm.setData('encoding_aes_key', e.target.value)}
                                    autoComplete="off"
                                />
                            </Field>
                        </div>

                        <Field label={t('accounts.wechat_verified')} hint={t('accounts.wechat_verified_hint')}>
                            <Toggle
                                checked={wechatForm.data.verified}
                                onChange={(checked) => wechatForm.setData('verified', checked)}
                                label={t('accounts.wechat_verified')}
                            />
                        </Field>

                        <div>
                            <Button type="submit" loading={wechatForm.processing} icon="megaphone">
                                {wechatForm.processing ? t('accounts.wechat_connecting') : t('accounts.wechat_connect')}
                            </Button>
                        </div>
                    </form>
                ) : connectTab === 'x' ? (
                    <div className="grid max-w-2xl gap-5">
                        <div className="fi-oauth-box">
                            <div className="min-w-0 flex-1">
                                <div className="flex flex-wrap items-center gap-2">
                                    <span className="text-sm font-semibold">{t('accounts.oauth_connect_x')}</span>
                                    {xOAuthConfigured ? (
                                        <Badge color="success" dot>
                                            {t('accounts.oauth_ready')}
                                        </Badge>
                                    ) : null}
                                </div>
                                {xCallbackUrl ? (
                                    <div className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
                                        <span>{t('accounts.oauth_callback_url')}:</span>
                                        <span className="fi-mono break-all">{xCallbackUrl}</span>
                                        <CopyButton value={xCallbackUrl} label={t('accounts.oauth_copy_callback')} />
                                    </div>
                                ) : null}
                            </div>
                            {xOAuthConfigured ? (
                                <a
                                    href={`${prefix}/oauth/x/start?api_tier=${encodeURIComponent(xForm.data.api_tier)}`}
                                    className={buttonClass.primary}
                                >
                                    <Icon d={icons.paperAirplane} className="fi-size-sm" />
                                    {t('accounts.oauth_connect_x')}
                                </a>
                            ) : null}
                        </div>

                        {!xOAuthConfigured ? (
                            <Callout
                                color="info"
                                title={t('accounts.oauth_not_configured_title')}
                                description={t('accounts.oauth_not_configured_x')}
                            />
                        ) : null}

                        <form
                            onSubmit={(e) => {
                                e.preventDefault();
                                xForm.post(`${prefix}/accounts/x`, { preserveScroll: true });
                            }}
                            className="grid gap-4"
                        >
                            <p className="text-xs font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">
                                {t('accounts.token_fallback_title')}
                            </p>
                            <Field label={t('accounts.x_api_tier')} htmlFor="x-api-tier">
                                <SelectField
                                    id="x-api-tier"
                                    searchable={false}
                                    value={xForm.data.api_tier}
                                    onChange={(val) =>
                                        xForm.setData('api_tier', Array.isArray(val) ? (val[0] ?? 'free') : val)
                                    }
                                    options={[
                                        { value: 'free', label: t('accounts.x_tier_free') },
                                        { value: 'basic', label: t('accounts.x_tier_basic') },
                                        { value: 'pro', label: t('accounts.x_tier_pro') },
                                    ]}
                                />
                            </Field>
                            <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                                <Field
                                    label={t('accounts.x_access_token')}
                                    htmlFor="x-access-token"
                                    required
                                    error={xForm.errors.access_token}
                                >
                                    <TextInput
                                        id="x-access-token"
                                        type="password"
                                        revealable
                                        required
                                        autoComplete="off"
                                        value={xForm.data.access_token}
                                        onChange={(e) => xForm.setData('access_token', e.target.value)}
                                        invalid={Boolean(xForm.errors.access_token)}
                                    />
                                </Field>
                                <Field label={t('accounts.x_refresh_token')} htmlFor="x-refresh-token">
                                    <TextInput
                                        id="x-refresh-token"
                                        type="password"
                                        revealable
                                        autoComplete="off"
                                        value={xForm.data.refresh_token}
                                        onChange={(e) => xForm.setData('refresh_token', e.target.value)}
                                    />
                                </Field>
                            </div>
                            <div>
                                <Button type="submit" loading={xForm.processing} icon="paperAirplane">
                                    {xForm.processing ? t('accounts.wechat_connecting') : t('accounts.x_connect_btn')}
                                </Button>
                            </div>
                        </form>
                    </div>
                ) : connectTab === 'instagram' ? (
                    <div className="grid max-w-2xl gap-5">
                        <div className="fi-oauth-box">
                            <div className="min-w-0 flex-1">
                                <div className="flex flex-wrap items-center gap-2">
                                    <span className="text-sm font-semibold">{t('accounts.oauth_connect_ig')}</span>
                                    {igOAuthConfigured ? (
                                        <Badge color="success" dot>
                                            {t('accounts.oauth_ready')}
                                        </Badge>
                                    ) : null}
                                </div>
                                <p className="mt-1 text-xs text-gray-500 dark:text-gray-400">
                                    {t('accounts.ig_prereq_note')}
                                </p>
                                {igCallbackUrl ? (
                                    <div className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
                                        <span>{t('accounts.oauth_callback_url')}:</span>
                                        <span className="fi-mono break-all">{igCallbackUrl}</span>
                                        <CopyButton value={igCallbackUrl} label={t('accounts.oauth_copy_callback')} />
                                    </div>
                                ) : null}
                            </div>
                            {igOAuthConfigured ? (
                                <a
                                    href={`${prefix}/oauth/instagram/start?account_type=${encodeURIComponent(igForm.data.account_type)}`}
                                    className={buttonClass.primary}
                                >
                                    <Icon d={icons.photo} className="fi-size-sm" />
                                    {t('accounts.oauth_connect_ig')}
                                </a>
                            ) : null}
                        </div>

                        {!igOAuthConfigured ? (
                            <Callout
                                color="info"
                                title={t('accounts.oauth_not_configured_title')}
                                description={t('accounts.oauth_not_configured_ig')}
                            />
                        ) : null}

                        <form
                            onSubmit={(e) => {
                                e.preventDefault();
                                igForm.post(`${prefix}/accounts/instagram`, { preserveScroll: true });
                            }}
                            className="grid gap-4"
                        >
                            <p className="text-xs font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">
                                {t('accounts.token_fallback_title')}
                            </p>
                            <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                                <Field label={t('accounts.ig_account_type')} htmlFor="ig-account-type">
                                    <SelectField
                                        id="ig-account-type"
                                        searchable={false}
                                        value={igForm.data.account_type}
                                        onChange={(val) =>
                                            igForm.setData(
                                                'account_type',
                                                Array.isArray(val) ? (val[0] ?? 'business') : val,
                                            )
                                        }
                                        options={[
                                            { value: 'business', label: t('accounts.ig_type_business') },
                                            { value: 'creator', label: t('accounts.ig_type_creator') },
                                        ]}
                                    />
                                </Field>
                                <Field
                                    label={t('accounts.ig_access_token')}
                                    htmlFor="ig-access-token"
                                    required
                                    error={igForm.errors.access_token}
                                >
                                    <TextInput
                                        id="ig-access-token"
                                        type="password"
                                        revealable
                                        required
                                        autoComplete="off"
                                        value={igForm.data.access_token}
                                        onChange={(e) => igForm.setData('access_token', e.target.value)}
                                        invalid={Boolean(igForm.errors.access_token)}
                                    />
                                </Field>
                            </div>
                            <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                                <Field
                                    label={t('accounts.ig_user_id')}
                                    htmlFor="ig-user-id"
                                    hint={t('accounts.ig_user_id_hint')}
                                >
                                    <TextInput
                                        id="ig-user-id"
                                        autoComplete="off"
                                        value={igForm.data.ig_user_id}
                                        onChange={(e) => igForm.setData('ig_user_id', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('accounts.ig_webhook_token')} htmlFor="ig-webhook-token">
                                    <TextInput
                                        id="ig-webhook-token"
                                        autoComplete="off"
                                        value={igForm.data.webhook_token}
                                        onChange={(e) => igForm.setData('webhook_token', e.target.value)}
                                    />
                                </Field>
                            </div>
                            <div>
                                <Button type="submit" loading={igForm.processing} icon="photo">
                                    {igForm.processing ? t('accounts.wechat_connecting') : t('accounts.ig_connect_btn')}
                                </Button>
                            </div>
                        </form>
                    </div>
                ) : (
                    <RemoteLoginPanel nodes={executorNodes} prefix={prefix} panelPath={panel.path} />
                )}
            </Section>
        </div>
    );

    const filterTabs: { key: KindFilter; label: string; count: number }[] = [
        { key: 'all', label: t('accounts.filter_all'), count: counts.all },
        { key: 'bot', label: t('accounts.filter_bots'), count: counts.bot },
        { key: 'personal', label: t('accounts.filter_personal'), count: counts.personal },
        { key: 'wechat_oa', label: t('accounts.filter_wechat'), count: counts.wechat_oa },
        { key: 'x', label: t('accounts.filter_x'), count: counts.x },
        { key: 'instagram', label: t('accounts.filter_instagram'), count: counts.instagram },
        { key: 'rpa', label: t('accounts.filter_rpa'), count: counts.rpa },
    ];

    const listSection = (
        <Section
            title={t('accounts.list_title')}
            description={
                accounts.length === 0
                    ? t('accounts.list_empty_description')
                    : accounts.length === 1
                      ? t('accounts.list_count_one', { count: accounts.length })
                      : t('accounts.list_count_other', { count: accounts.length })
            }
            actions={
                accounts.length > 0 ? (
                    <div className="fi-segmented-tabs flex-wrap">
                        {filterTabs.map((tab) => {
                            const active = filter === tab.key;
                            return (
                                <button
                                    key={tab.key}
                                    type="button"
                                    onClick={() => setFilter(tab.key)}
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
            {filtered.length === 0 ? (
                <EmptyState
                    icon="paperAirplane"
                    heading={
                        accounts.length === 0
                            ? t('accounts.empty_heading')
                            : filter === 'bot'
                              ? t('accounts.empty_filtered_bot')
                              : filter === 'wechat_oa'
                                ? t('accounts.empty_filtered_wechat')
                                : t('accounts.empty_filtered_personal')
                    }
                    description={
                        accounts.length === 0
                            ? t('accounts.empty_description')
                            : t('accounts.empty_filtered_description')
                    }
                />
            ) : (
                <div className="fi-ta-content">
                    <table className="fi-ta-table">
                        <thead>
                            <tr>
                                <th className="fi-ta-header-cell">{t('accounts.col_account')}</th>
                                <th className="fi-ta-header-cell">{t('accounts.col_type')}</th>
                                <th className="fi-ta-header-cell">{t('accounts.col_state')}</th>
                                <th className="fi-ta-header-cell">{t('accounts.col_connection')}</th>
                                <th className="fi-ta-header-cell">{t('accounts.col_targets')}</th>
                                <th className="fi-ta-header-cell">{t('accounts.col_members')}</th>
                                <th className="fi-ta-header-cell" />
                            </tr>
                        </thead>
                        <tbody>
                            {filtered.map((account) => {
                                const label = account.username
                                    ? `@${account.username}`
                                    : account.display_name || t('accounts.account_fallback', { id: account.id });
                                return (
                                    <tr key={account.id} className="fi-ta-row">
                                        <td className="fi-ta-cell">
                                            <div className="fi-ta-col">
                                                <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-md">
                                                    <Link
                                                        href={panelURL(
                                                            panel.path,
                                                            `account_overview?account=${account.id}`,
                                                        )}
                                                        className="fi-ta-text-item font-medium hover:underline"
                                                    >
                                                        {label}
                                                    </Link>
                                                    <span className="fi-ta-text-description">
                                                        {account.display_name ? `${account.display_name} · ` : ''}ID{' '}
                                                        <span className="fi-mono">
                                                            {account.external_id || account.telegram_id}
                                                        </span>
                                                    </span>
                                                    {account.status_error ? (
                                                        <span className="block break-words text-xs text-red-600 dark:text-red-400">
                                                            {account.status_error}
                                                        </span>
                                                    ) : null}
                                                </div>
                                            </div>
                                        </td>
                                        <td className="fi-ta-cell">
                                            <div className="fi-ta-col">
                                                <div className="fi-ta-text flex flex-wrap items-center gap-1.5">
                                                    <PlatformBadge
                                                        platform={account.platform}
                                                        label={account.platform_label}
                                                    />
                                                    <AccountKindBadge
                                                        kind={account.account_type || account.kind}
                                                        writeEnabled={account.write_enabled}
                                                    />
                                                    {isRPAPlatform(account.platform) && !account.write_enabled ? (
                                                        <Badge color="warning">{t('badge.read_only')}</Badge>
                                                    ) : null}
                                                    {account.executor_node_name ? (
                                                        <Badge color="info" icon="computer">
                                                            {account.executor_node_name}
                                                        </Badge>
                                                    ) : null}
                                                    {account.api_tier ? (
                                                        <Badge color="gray">{account.api_tier.toUpperCase()}</Badge>
                                                    ) : null}
                                                    {account.token_expiring_soon ? (
                                                        <Badge color="warning" icon="clock">
                                                            {t('accounts.token_expiring_badge')}
                                                        </Badge>
                                                    ) : null}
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
                                                    <AccountConnectionBadge
                                                        kind={account.kind}
                                                        status={account.status}
                                                    />
                                                </div>
                                            </div>
                                        </td>
                                        <td className="fi-ta-cell">
                                            <div className="fi-ta-col">
                                                <div className="fi-ta-text fi-numeric">
                                                    <span className="fi-ta-text-item text-sm text-gray-600 dark:text-gray-300">
                                                        {account.managed_count}/{account.target_count}
                                                    </span>
                                                </div>
                                            </div>
                                        </td>
                                        <td className="fi-ta-cell">
                                            <div className="fi-ta-col">
                                                <div className="fi-ta-text fi-numeric">
                                                    <span className="fi-ta-text-item text-sm text-gray-600 dark:text-gray-300">
                                                        {account.kind === 'bot' ? account.member_count : '—'}
                                                    </span>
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
                                                    className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                                >
                                                    {t('common.open')}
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
            )}
        </Section>
    );

    const platformsSection =
        platforms.length > 0 ? (
            <Section
                icon="globe"
                title={t('accounts.platforms_title')}
                description={t('accounts.platforms_desc')}
                actions={
                    <Link
                        href={panelURL(panel.path, 'plugins')}
                        className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                    >
                        <Icon d={icons.stack} className="fi-size-sm" />
                        {t('plugins_catalog.view_matrix')}
                    </Link>
                }
            >
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
                    {platforms.map((platform) => (
                        <div key={platform.key} className="fi-platform-card">
                            <div>
                                <div className="flex items-start justify-between gap-2">
                                    <span className="fi-platform-card-title">
                                        <Icon
                                            d={iconFor(platform.icon)}
                                            className="fi-size-sm text-gray-500 dark:text-gray-400"
                                        />
                                        {platform.label}
                                    </span>
                                    <Badge color={platform.integrated ? 'success' : 'gray'} dot>
                                        {platform.integrated ? t('badge.integrated') : t('badge.planned')}
                                    </Badge>
                                </div>
                                <p className="fi-platform-card-desc">{platform.description}</p>
                            </div>
                            <div className="flex flex-wrap gap-1.5">
                                <Badge color={platform.tier === 'official_api' ? 'info' : 'warning'}>
                                    {platform.tier === 'official_api' ? t('badge.tier_official') : t('badge.tier_rpa')}
                                </Badge>
                            </div>
                        </div>
                    ))}
                </div>
            </Section>
        ) : null;

    return (
        <Shell>
            <Page
                title={t('accounts.title')}
                subheading={t('accounts.subheading')}
                actions={
                    accounts.length > 0 ? (
                        <Button type="button" icon="plus" onClick={focusRegister}>
                            {t('accounts.connect_title')}
                        </Button>
                    ) : undefined
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {accounts.length === 0 ? (
                        <>
                            {connectSection}
                            {listSection}
                            {platformsSection}
                        </>
                    ) : (
                        <>
                            {listSection}
                            {connectSection}
                            {platformsSection}
                        </>
                    )}
                </div>
            </Page>
        </Shell>
    );
}
