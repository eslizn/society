import { Link } from '@inertiajs/react';

import { Icon, icons } from '../icons';
import type { PanelShell, Stat } from '../types';
import { BotStateBadge, EmptyState, Page, Section, Shell, StatsGrid, WebhookBadge, buttonClass, panelURL } from '../ui';

export default function Dashboard({ panel, stats }: { panel: PanelShell; stats?: Stat[] }) {
    const bots = panel.bots ?? [];

    return (
        <Shell>
            <Page
                title="Welcome"
                subheading="Overview of your registered Telegram bots and delivery activity."
                widgets={<StatsGrid stats={stats} />}
                actions={
                    <Link
                        href={
                            bots.length > 0 ? `${panelURL(panel.path, 'bots')}#register` : panelURL(panel.path, 'bots')
                        }
                        className={buttonClass.primary}
                    >
                        <Icon d={icons.plus} className="fi-size-sm" />
                        Register bot
                    </Link>
                }
            >
                {bots.length === 0 ? (
                    <EmptyState
                        contained
                        icon="paperAirplane"
                        heading="No Telegram bots yet"
                        description="Register your first bot with a token from @BotFather to authorize users and enable modules."
                        action={
                            <Link href={panelURL(panel.path, 'bots')} className={buttonClass.primary}>
                                <Icon d={icons.plus} className="fi-size-sm" />
                                Register your first bot
                            </Link>
                        }
                    />
                ) : (
                    <Section
                        title="Your bots"
                        description="Jump directly into any bot workspace."
                        flush
                        actions={
                            <Link href={panelURL(panel.path, 'bots')} className={buttonClass.gray}>
                                View all
                            </Link>
                        }
                    >
                        <div className="fi-ta-content">
                            <table className="fi-ta-table">
                                <thead>
                                    <tr>
                                        <th className="fi-ta-header-cell">Bot</th>
                                        <th className="fi-ta-header-cell">State</th>
                                        <th className="fi-ta-header-cell">Webhook</th>
                                        <th className="fi-ta-header-cell" />
                                    </tr>
                                </thead>
                                <tbody>
                                    {bots.map((bot) => (
                                        <tr key={bot.id} className="fi-ta-row">
                                            <td className="fi-ta-cell">
                                                <div className="fi-ta-col">
                                                    <div className="fi-ta-text fi-ta-text-has-descriptions">
                                                        <Link
                                                            href={panelURL(panel.path, `bot_overview?bot=${bot.id}`)}
                                                            className="fi-ta-text-item font-medium hover:underline"
                                                        >
                                                            @{bot.username}
                                                        </Link>
                                                        {bot.display_name ? (
                                                            <span className="fi-ta-text-description">
                                                                {bot.display_name}
                                                            </span>
                                                        ) : null}
                                                    </div>
                                                </div>
                                            </td>
                                            <td className="fi-ta-cell">
                                                <div className="fi-ta-col">
                                                    <div className="fi-ta-text">
                                                        <BotStateBadge enabled={bot.enabled} />
                                                    </div>
                                                </div>
                                            </td>
                                            <td className="fi-ta-cell">
                                                <div className="fi-ta-col">
                                                    <div className="fi-ta-text">
                                                        <WebhookBadge status={bot.webhook_status ?? 'pending'} />
                                                    </div>
                                                </div>
                                            </td>
                                            <td className="fi-ta-cell">
                                                <div className="fi-ta-actions fi-align-end">
                                                    <Link
                                                        href={panelURL(panel.path, `bot_overview?bot=${bot.id}`)}
                                                        className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                                    >
                                                        Open
                                                        <Icon d={icons.arrowRight} className="fi-size-sm" />
                                                    </Link>
                                                </div>
                                            </td>
                                        </tr>
                                    ))}
                                </tbody>
                            </table>
                        </div>
                    </Section>
                )}
            </Page>
        </Shell>
    );
}
