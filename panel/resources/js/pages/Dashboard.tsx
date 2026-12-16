import { Link } from '@inertiajs/react';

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
    const accounts = panel.accounts ?? [];

    return (
        <Shell>
            <Page
                title="Welcome"
                subheading="Overview of your Telegram accounts, managed targets, and plugin activity."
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
                        Register bot
                    </Link>
                }
            >
                {accounts.length === 0 ? (
                    <EmptyState
                        contained
                        icon="paperAirplane"
                        heading="No Telegram accounts yet"
                        description="Register your first bot with a token from @BotFather to manage groups, channels, authorized users, and plugins."
                        action={
                            <Link href={panelURL(panel.path, 'accounts')} className={buttonClass.primary}>
                                <Icon d={icons.plus} className="fi-size-sm" />
                                Register your first bot
                            </Link>
                        }
                    />
                ) : (
                    <Section
                        title="Your accounts"
                        description="Jump directly into any account workspace."
                        flush
                        actions={
                            <Link href={panelURL(panel.path, 'accounts')} className={buttonClass.gray}>
                                View all
                            </Link>
                        }
                    >
                        <div className="fi-ta-content">
                            <table className="fi-ta-table">
                                <thead>
                                    <tr>
                                        <th className="fi-ta-header-cell">Account</th>
                                        <th className="fi-ta-header-cell">Type</th>
                                        <th className="fi-ta-header-cell">State</th>
                                        <th className="fi-ta-header-cell">Connection</th>
                                        <th className="fi-ta-header-cell" />
                                    </tr>
                                </thead>
                                <tbody>
                                    {accounts.map((account) => {
                                        const label = account.username
                                            ? `@${account.username}`
                                            : account.display_name || `Account #${account.id}`;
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
                                                            <Badge color={account.kind === 'bot' ? 'info' : 'primary'}>
                                                                {account.kind === 'bot' ? 'Bot' : 'Personal'}
                                                            </Badge>
                                                            {account.kind === 'personal' && !account.write_enabled ? (
                                                                <Badge color="warning">Read-only</Badge>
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
                    </Section>
                )}
            </Page>
        </Shell>
    );
}
