import { useEffect, useMemo, useRef, useState } from 'react';
import { Form, Link } from '@inertiajs/react';

import { Icon, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    BotStateBadge,
    Button,
    EmptyState,
    Field,
    Page,
    Section,
    Shell,
    TextInput,
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';
import { PersonalLoginPanel } from '../../components/PersonalLoginPanel';
import type { AccountSummary } from '../../components/panelHelpers';
import { AccountConnectionBadge, AccountKindBadge } from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface Props {
    panel: PanelShell;
    accounts: AccountSummary[];
    personal_auth_configured: boolean;
}

type KindFilter = 'all' | 'bot' | 'personal';

export default function Accounts({ panel, accounts, personal_auth_configured: personalAuthConfigured }: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const tokenInput = useRef<HTMLInputElement>(null);
    const [filter, setFilter] = useState<KindFilter>('all');

    const focusRegister = () => {
        document.getElementById('register')?.scrollIntoView({ behavior: 'smooth', block: 'center' });
        window.setTimeout(() => tokenInput.current?.focus(), 200);
    };

    useEffect(() => {
        if (window.location.hash === '#register') {
            focusRegister();
        }
    }, []);

    const counts = useMemo(() => {
        let bots = 0;
        let personal = 0;
        for (const acc of accounts) {
            if (acc.kind === 'bot') {
                bots++;
            } else {
                personal++;
            }
        }
        return { all: accounts.length, bot: bots, personal };
    }, [accounts]);

    const filtered = useMemo(() => {
        if (filter === 'all') {
            return accounts;
        }
        return accounts.filter((acc) => acc.kind === filter);
    }, [accounts, filter]);

    const registerSection = (
        <div id="register" className="min-w-0">
            <Section
                icon="plus"
                title={t('accounts.register_section_title')}
                description={t('accounts.register_section_description')}
            >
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
            </Section>
        </div>
    );

    const personalSection = (
        <div id="personal" className="min-w-0">
            <Section
                icon="shieldCheck"
                title={t('accounts.personal_section_title')}
                description={t('accounts.personal_section_description')}
            >
                <PersonalLoginPanel configured={personalAuthConfigured} prefix={prefix} panelPath={panel.path} />
            </Section>
        </div>
    );

    const filterTabs: { key: KindFilter; label: string; count: number }[] = [
        { key: 'all', label: t('accounts.filter_all'), count: counts.all },
        { key: 'bot', label: t('accounts.filter_bots'), count: counts.bot },
        { key: 'personal', label: t('accounts.filter_personal'), count: counts.personal },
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
                    <div className="fi-segmented-tabs">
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
                                                        <span className="fi-mono">{account.telegram_id}</span>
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
                                                <div className="fi-ta-text">
                                                    <AccountKindBadge
                                                        kind={account.kind}
                                                        writeEnabled={account.write_enabled}
                                                    />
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

    return (
        <Shell>
            <Page
                title={t('accounts.title')}
                subheading={t('accounts.subheading')}
                actions={
                    accounts.length > 0 ? (
                        <Button type="button" icon="plus" onClick={focusRegister}>
                            {t('accounts.register_bot')}
                        </Button>
                    ) : undefined
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {accounts.length === 0 ? (
                        <>
                            {registerSection}
                            {listSection}
                            {personalSection}
                        </>
                    ) : (
                        <>
                            {listSection}
                            {registerSection}
                            {personalSection}
                        </>
                    )}
                </div>
            </Page>
        </Shell>
    );
}
