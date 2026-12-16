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

interface Props {
    panel: PanelShell;
    accounts: AccountSummary[];
    personal_auth_configured: boolean;
}

type KindFilter = 'all' | 'bot' | 'personal';

export default function Accounts({ panel, accounts, personal_auth_configured: personalAuthConfigured }: Props) {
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
                title="Register a bot"
                description="Paste a token from @BotFather. The token is stored encrypted and its webhook is configured automatically for private chats, groups, and channels."
            >
                <Form action={`${prefix}/accounts/bots`} method="post">
                    {({ processing, errors }) => (
                        <div className="grid max-w-xl gap-4">
                            <Field
                                label="Bot token"
                                htmlFor="register-bot-token"
                                required
                                hint="Create or retrieve a bot token by messaging @BotFather on Telegram."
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
                                    {processing ? 'Registering…' : 'Register bot'}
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
                title="Connect a personal account (MTProto)"
                description="Monitor channels, groups, and chats using an encrypted MTProto user session (Read-only Safe Mode by default)."
            >
                <PersonalLoginPanel configured={personalAuthConfigured} prefix={prefix} panelPath={panel.path} />
            </Section>
        </div>
    );

    const filterTabs: { key: KindFilter; label: string; count: number }[] = [
        { key: 'all', label: 'All', count: counts.all },
        { key: 'bot', label: 'Bots', count: counts.bot },
        { key: 'personal', label: 'Personal', count: counts.personal },
    ];

    const listSection = (
        <Section
            title="Your accounts"
            description={
                accounts.length === 0
                    ? 'Registered Telegram accounts will appear here.'
                    : `${accounts.length} account${accounts.length === 1 ? '' : 's'} managed under your workspace.`
            }
            actions={
                accounts.length > 0 ? (
                    <div className="inline-flex flex-wrap items-center gap-1 rounded-lg bg-gray-100 p-1 dark:bg-white/5">
                        {filterTabs.map((tab) => {
                            const active = filter === tab.key;
                            return (
                                <button
                                    key={tab.key}
                                    type="button"
                                    onClick={() => setFilter(tab.key)}
                                    className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition ${
                                        active
                                            ? 'bg-white text-gray-950 shadow-xs dark:bg-gray-800 dark:text-white'
                                            : 'text-gray-600 hover:text-gray-950 dark:text-gray-400 dark:hover:text-white'
                                    }`}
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
                    heading={accounts.length === 0 ? 'No accounts registered yet' : `No ${filter} accounts`}
                    description={
                        accounts.length === 0
                            ? 'Register your first Telegram bot above to manage targets, authorized users, and plugins.'
                            : 'Switch filters above or register a new account below.'
                    }
                />
            ) : (
                <div className="fi-ta-content">
                    <table className="fi-ta-table">
                        <thead>
                            <tr>
                                <th className="fi-ta-header-cell">Account</th>
                                <th className="fi-ta-header-cell">Type</th>
                                <th className="fi-ta-header-cell">State</th>
                                <th className="fi-ta-header-cell">Connection</th>
                                <th className="fi-ta-header-cell">Targets</th>
                                <th className="fi-ta-header-cell">Members</th>
                                <th className="fi-ta-header-cell" />
                            </tr>
                        </thead>
                        <tbody>
                            {filtered.map((account) => {
                                const label = account.username
                                    ? `@${account.username}`
                                    : account.display_name || `Account #${account.id}`;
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
                                                    Open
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
                title="Accounts"
                subheading="Manage Telegram bots and personal accounts across private chats, groups, and channels."
                actions={
                    accounts.length > 0 ? (
                        <Button type="button" icon="plus" onClick={focusRegister}>
                            Register bot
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
