import { Link } from '@inertiajs/react';

import type { PanelShell, Stat } from '../types';
import { Page, Shell, StatsGrid, panelURL } from '../ui';

export default function Dashboard({ panel, stats }: { panel: PanelShell; stats?: Stat[] }) {
    return (
        <Shell>
            <Page title="Welcome" widgets={<StatsGrid stats={stats} />}>
                <div className="fi-page-content grid gap-6">
                    <p>
                        Manage your Telegram bots, authorized users, and modules from{' '}
                        <Link href={panelURL(panel.path, 'bots')}>the Bots page</Link>.
                    </p>
                </div>
            </Page>
        </Shell>
    );
}
