import { Link } from '@inertiajs/react';

import type { PanelShell, Stat } from '../types';
import { Page, Section, Shell, StatsGrid, buttonClass, panelURL } from '../ui';

export default function Dashboard({ panel, stats }: { panel: PanelShell; stats?: Stat[] }) {
    const botsStat = stats?.find((stat) => stat.label === 'Bots');
    const hasBots = botsStat !== undefined && botsStat.value !== '0';

    return (
        <Shell>
            <Page title="Welcome" widgets={<StatsGrid stats={stats} />}>
                <div className="fi-page-content grid gap-6">
                    {hasBots ? (
                        <p>
                            Manage your Telegram bots, authorized users, and modules from{' '}
                            <Link href={panelURL(panel.path, 'bots')}>the Bots page</Link>.
                        </p>
                    ) : (
                        <Section
                            title="Get started"
                            description="Register your first Telegram bot to start authorizing users and enabling modules."
                        >
                            <Link href={panelURL(panel.path, 'bots')} className={buttonClass.primary}>
                                Register a bot
                            </Link>
                        </Section>
                    )}
                </div>
            </Page>
        </Shell>
    );
}
