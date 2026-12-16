import type { FormEvent } from 'react';
import { useMemo, useState } from 'react';
import { Link, router, useForm } from '@inertiajs/react';

import { Icon, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    Button,
    Callout,
    CopyButton,
    EmptyState,
    Field,
    Modal,
    Page,
    Section,
    Shell,
    TextInput,
    Toggle,
    panelURL,
} from '../../../../panel/resources/js/ui';
import type { AccountContext, SupportLevel, TargetPermissions } from '../../components/panelHelpers';
import { ChatTypeBadge, RoleBadge } from '../../components/panelHelpers';

interface TargetPluginStatus {
    key: string;
    label: string;
    enabled: boolean;
    mode: string;
    support: SupportLevel;
    href: string;
}

interface TargetView {
    id: number;
    telegram_chat_id: string;
    chat_type: string;
    title: string;
    username: string;
    label: string;
    managed: boolean;
    role: string;
    active: boolean;
    permissions: TargetPermissions;
    last_synced_at: string;
    plugins: TargetPluginStatus[];
}

interface Props {
    panel: PanelShell;
    account: AccountContext;
    targets: TargetView[];
}

type TypeFilter = 'all' | 'group' | 'channel' | 'private';

function permissionChips(perms: TargetPermissions): string[] {
    const out: string[] = [];
    if (perms.can_post_messages) {
        out.push('Post');
    }
    if (perms.can_send_messages) {
        out.push('Send');
    }
    if (perms.can_send_media) {
        out.push('Media');
    }
    if (perms.can_delete_messages) {
        out.push('Delete');
    }
    if (perms.can_restrict_members) {
        out.push('Restrict');
    }
    if (perms.can_pin_messages) {
        out.push('Pin');
    }
    return out;
}

function pluginSupportDot(level: SupportLevel, enabled: boolean): string {
    if (level === 'unsupported') {
        return 'bg-red-500';
    }
    if (enabled) {
        return level === 'partial' ? 'bg-amber-500' : 'bg-emerald-500';
    }
    return 'bg-gray-300 dark:bg-gray-600';
}

export default function AccountTargets({ panel, account, targets }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const [filter, setFilter] = useState<TypeFilter>('all');
    const [syncOpen, setSyncOpen] = useState(false);
    const [busyTargetId, setBusyTargetId] = useState<number | null>(null);

    const syncForm = useForm({ chat_ref: '' });
    const dialogSyncForm = useForm({});

    function requestDialogSync() {
        dialogSyncForm.post(`${prefix}/accounts/${account.id}/dialogs/sync`, {
            preserveScroll: true,
            only: ['targets', 'account', 'panel'],
        });
    }

    const counts = useMemo(() => {
        let group = 0;
        let channel = 0;
        let priv = 0;
        let managed = 0;
        for (const t of targets) {
            if (t.managed) {
                managed++;
            }
            if (t.chat_type === 'group' || t.chat_type === 'supergroup') {
                group++;
            } else if (t.chat_type === 'channel') {
                channel++;
            } else if (t.chat_type === 'private') {
                priv++;
            }
        }
        return { all: targets.length, group, channel, private: priv, managed };
    }, [targets]);

    const filtered = useMemo(() => {
        if (filter === 'all') {
            return targets;
        }
        if (filter === 'group') {
            return targets.filter((t) => t.chat_type === 'group' || t.chat_type === 'supergroup');
        }
        return targets.filter((t) => t.chat_type === filter);
    }, [targets, filter]);

    function closeSyncModal() {
        if (syncForm.processing) {
            return;
        }
        setSyncOpen(false);
        syncForm.reset();
        syncForm.clearErrors();
    }

    function submitSync(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        syncForm.post(`${prefix}/accounts/${account.id}/targets/sync`, {
            preserveScroll: true,
            only: ['targets', 'account', 'panel'],
            onSuccess: (page) => {
                const notice = page.flash?.notification as { status?: string } | undefined;
                if (notice?.status !== 'danger') {
                    setSyncOpen(false);
                    syncForm.reset();
                }
            },
        });
    }

    function toggleManaged(target: TargetView, nextManaged: boolean) {
        setBusyTargetId(target.id);
        router.post(
            `${prefix}/accounts/${account.id}/targets/${target.id}/managed`,
            { managed: nextManaged },
            {
                preserveScroll: true,
                only: ['targets', 'panel'],
                onFinish: () => setBusyTargetId(null),
            },
        );
    }

    function refreshPermissions(target: TargetView) {
        setBusyTargetId(target.id);
        router.post(
            `${prefix}/accounts/${account.id}/targets/${target.id}/refresh`,
            {},
            {
                preserveScroll: true,
                only: ['targets', 'panel'],
                onFinish: () => setBusyTargetId(null),
            },
        );
    }

    const tabs: { key: TypeFilter; label: string; count: number }[] = [
        { key: 'all', label: 'All', count: counts.all },
        { key: 'group', label: 'Groups', count: counts.group },
        { key: 'channel', label: 'Channels', count: counts.channel },
        { key: 'private', label: 'Private', count: counts.private },
    ];

    return (
        <Shell>
            <Page
                title="Targets"
                subheading={
                    account.last_dialogs_sync_at
                        ? `${account.label} · Last synced ${account.last_dialogs_sync_at.slice(0, 16).replace('T', ' ')} UTC`
                        : account.label
                }
                badge={
                    <Badge color={counts.managed > 0 ? 'success' : 'gray'}>
                        {counts.managed} managed · {counts.all} total
                    </Badge>
                }
                actions={
                    account.kind === 'bot' ? (
                        <Button type="button" icon="plus" onClick={() => setSyncOpen(true)}>
                            Sync target
                        </Button>
                    ) : (
                        <Button
                            type="button"
                            icon="refresh"
                            loading={dialogSyncForm.processing}
                            onClick={requestDialogSync}
                        >
                            {dialogSyncForm.processing ? 'Requesting…' : 'Sync dialogs'}
                        </Button>
                    )
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {account.kind === 'bot' && account.webhook_outdated ? (
                        <Callout
                            color="warning"
                            title="Webhook needs upgrade for automatic discovery"
                            description="Re-register this bot's webhook on Settings or Overview so Telegram sends my_chat_member and channel_post updates automatically."
                        />
                    ) : null}

                    <Section
                        icon="megaphone"
                        title="Discovered chats, groups & channels"
                        description="Enable management on targets you want plugins to act on, then configure plugins per target."
                        actions={
                            <div className="inline-flex flex-wrap items-center gap-1 rounded-lg bg-gray-100 p-1 dark:bg-white/5">
                                {tabs.map((tab) => {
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
                        }
                        flush
                    >
                        {filtered.length === 0 ? (
                            <EmptyState
                                icon="megaphone"
                                heading={targets.length === 0 ? 'No targets discovered yet' : `No ${filter} targets`}
                                description={
                                    targets.length === 0
                                        ? account.kind === 'bot'
                                            ? 'Add this bot to a group or channel to discover it automatically via Telegram webhook, or click "Sync target" with a @username or numeric chat ID.'
                                            : 'Connected Personal accounts sync joined channels, groups, and chats automatically via telegram:mtproto. Click "Sync dialogs" above to trigger a fresh sync.'
                                        : 'Try another filter tab above.'
                                }
                                action={
                                    targets.length === 0 ? (
                                        account.kind === 'bot' ? (
                                            <Button type="button" icon="plus" onClick={() => setSyncOpen(true)}>
                                                Sync target
                                            </Button>
                                        ) : (
                                            <Button
                                                type="button"
                                                icon="refresh"
                                                loading={dialogSyncForm.processing}
                                                onClick={requestDialogSync}
                                            >
                                                Sync dialogs
                                            </Button>
                                        )
                                    ) : undefined
                                }
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">Target</th>
                                            <th className="fi-ta-header-cell">Role & Permissions</th>
                                            <th className="fi-ta-header-cell">Plugins</th>
                                            <th className="fi-ta-header-cell">Managed</th>
                                            <th className="fi-ta-header-cell" />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {filtered.map((target) => {
                                            const chips = permissionChips(target.permissions);
                                            const busy = busyTargetId === target.id;
                                            return (
                                                <tr key={target.id} className="fi-ta-row">
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-sm">
                                                                <span className="fi-ta-text-item flex flex-wrap items-center gap-1.5 font-medium">
                                                                    <span>{target.label}</span>
                                                                    <ChatTypeBadge chatType={target.chat_type} />
                                                                    {target.permissions.has_protected_content ? (
                                                                        <Badge color="warning">Protected</Badge>
                                                                    ) : null}
                                                                </span>
                                                                <span className="fi-ta-text-description inline-flex flex-wrap items-center gap-1.5">
                                                                    {target.username ? `@${target.username} · ` : ''}
                                                                    <span className="fi-mono">
                                                                        {target.telegram_chat_id}
                                                                    </span>
                                                                    <CopyButton
                                                                        value={target.telegram_chat_id}
                                                                        label={`Copy chat ID ${target.telegram_chat_id}`}
                                                                    />
                                                                </span>
                                                            </div>
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-xs">
                                                                <div className="flex flex-wrap items-center gap-1">
                                                                    <RoleBadge role={target.role} />
                                                                    {chips.map((chip) => (
                                                                        <Badge key={chip} color="gray">
                                                                            {chip}
                                                                        </Badge>
                                                                    ))}
                                                                </div>
                                                                {target.last_synced_at ? (
                                                                    <span className="fi-ta-text-description">
                                                                        Synced {target.last_synced_at}
                                                                    </span>
                                                                ) : null}
                                                            </div>
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <div className="flex flex-wrap gap-1.5">
                                                                {target.plugins.map((pl) => (
                                                                    <Link
                                                                        key={pl.key}
                                                                        href={panelURL(panel.path, pl.href)}
                                                                        className="inline-flex items-center gap-1.5 rounded-md border border-gray-200 bg-white px-2 py-1 text-xs font-medium text-gray-700 transition hover:border-primary-500 hover:text-primary-700 dark:border-white/10 dark:bg-white/5 dark:text-gray-200 dark:hover:border-primary-400"
                                                                        title={`${pl.label}: ${pl.support} (${pl.enabled ? 'enabled' : 'disabled'})`}
                                                                    >
                                                                        <span
                                                                            className={`h-2 w-2 rounded-full ${pluginSupportDot(pl.support, pl.enabled)}`}
                                                                            aria-hidden
                                                                        />
                                                                        <span>{pl.label}</span>
                                                                        <Icon
                                                                            d={icons.chevronRight}
                                                                            className="fi-size-sm opacity-60"
                                                                        />
                                                                    </Link>
                                                                ))}
                                                            </div>
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <Toggle
                                                                checked={target.managed}
                                                                disabled={busy}
                                                                label={`Manage ${target.label}`}
                                                                onChange={(next) => toggleManaged(target, next)}
                                                            />
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-actions fi-align-end">
                                                            {account.kind === 'bot' ? (
                                                                <Button
                                                                    color="gray"
                                                                    size="sm"
                                                                    type="button"
                                                                    icon="refresh"
                                                                    loading={busy}
                                                                    onClick={() => refreshPermissions(target)}
                                                                >
                                                                    Refresh
                                                                </Button>
                                                            ) : null}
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
                </div>

                {syncOpen ? (
                    <Modal
                        icon="megaphone"
                        color="primary"
                        title="Sync group or channel"
                        description="Fetch chat metadata and this bot's live admin permissions directly from Telegram."
                        onClose={closeSyncModal}
                        body={
                            <form id="sync-target-form" onSubmit={submitSync}>
                                <Field
                                    label="Chat ID or @username"
                                    htmlFor="sync-chat-ref"
                                    required
                                    hint="Enter a public @channel_username or a numeric Telegram chat ID (for example -1001234567890). The bot must already be a member or admin of that chat."
                                    error={syncForm.errors.chat_ref}
                                >
                                    <TextInput
                                        id="sync-chat-ref"
                                        name="chat_ref"
                                        required
                                        autoFocus
                                        placeholder="@my_channel or -1001234567890"
                                        value={syncForm.data.chat_ref}
                                        onChange={(event) => syncForm.setData('chat_ref', event.target.value)}
                                        invalid={Boolean(syncForm.errors.chat_ref)}
                                    />
                                </Field>
                            </form>
                        }
                    >
                        <Button color="gray" type="button" disabled={syncForm.processing} onClick={closeSyncModal}>
                            Cancel
                        </Button>
                        <Button type="submit" form="sync-target-form" loading={syncForm.processing} icon="refresh">
                            {syncForm.processing ? 'Syncing…' : 'Sync target'}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
