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
import { useT } from '../../i18n';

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
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const [filter, setFilter] = useState<TypeFilter>('all');
    const [syncOpen, setSyncOpen] = useState(false);
    const [busyTargetId, setBusyTargetId] = useState<number | null>(null);

    const syncForm = useForm({ chat_ref: '' });
    const dialogSyncForm = useForm({});

    function permissionChips(perms: TargetPermissions): string[] {
        const out: string[] = [];
        if (perms.can_post_messages) {
            out.push(t('perm.post'));
        }
        if (perms.can_send_messages) {
            out.push(t('perm.send'));
        }
        if (perms.can_send_media) {
            out.push(t('perm.media'));
        }
        if (perms.can_delete_messages) {
            out.push(t('perm.delete'));
        }
        if (perms.can_restrict_members) {
            out.push(t('perm.restrict'));
        }
        if (perms.can_pin_messages) {
            out.push(t('perm.pin'));
        }
        return out;
    }

    function supportLabel(level: SupportLevel): string {
        if (level === 'full') {
            return t('badge.support_full');
        }
        if (level === 'partial') {
            return t('badge.support_partial');
        }
        return t('badge.support_unsupported');
    }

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
        for (const tgt of targets) {
            if (tgt.managed) {
                managed++;
            }
            if (tgt.chat_type === 'group' || tgt.chat_type === 'supergroup') {
                group++;
            } else if (tgt.chat_type === 'channel') {
                channel++;
            } else if (tgt.chat_type === 'private') {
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
            return targets.filter((tgt) => tgt.chat_type === 'group' || tgt.chat_type === 'supergroup');
        }
        return targets.filter((tgt) => tgt.chat_type === filter);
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
        { key: 'all', label: t('targets.tab_all'), count: counts.all },
        { key: 'group', label: t('targets.tab_group'), count: counts.group },
        { key: 'channel', label: t('targets.tab_channel'), count: counts.channel },
        { key: 'private', label: t('targets.tab_private'), count: counts.private },
    ];

    const emptyHeading =
        targets.length === 0
            ? t('targets.empty_heading')
            : filter === 'group'
              ? t('targets.empty_filtered_group')
              : filter === 'channel'
                ? t('targets.empty_filtered_channel')
                : t('targets.empty_filtered_private');

    return (
        <Shell>
            <Page
                title={t('targets.title')}
                subheading={
                    account.last_dialogs_sync_at
                        ? t('targets.subheading_synced', {
                              label: account.label,
                              time: account.last_dialogs_sync_at.slice(0, 16).replace('T', ' '),
                          })
                        : account.label
                }
                badge={
                    <Badge color={counts.managed > 0 ? 'success' : 'gray'}>
                        {t('targets.badge_summary', { managed: counts.managed, total: counts.all })}
                    </Badge>
                }
                actions={
                    account.kind === 'bot' ? (
                        <Button type="button" icon="plus" onClick={() => setSyncOpen(true)}>
                            {t('targets.sync_target')}
                        </Button>
                    ) : (
                        <Button
                            type="button"
                            icon="refresh"
                            loading={dialogSyncForm.processing}
                            onClick={requestDialogSync}
                        >
                            {dialogSyncForm.processing ? t('targets.requesting') : t('targets.sync_dialogs')}
                        </Button>
                    )
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {account.kind === 'bot' && account.webhook_outdated ? (
                        <Callout
                            color="warning"
                            title={t('targets.webhook_warning_title')}
                            description={t('targets.webhook_warning_description')}
                        />
                    ) : null}

                    <Section
                        icon="megaphone"
                        title={t('targets.section_title')}
                        description={t('targets.section_description')}
                        actions={
                            <div className="fi-segmented-tabs">
                                {tabs.map((tab) => {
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
                        }
                        flush
                    >
                        {filtered.length === 0 ? (
                            <EmptyState
                                icon="megaphone"
                                heading={emptyHeading}
                                description={
                                    targets.length === 0
                                        ? account.kind === 'bot'
                                            ? t('targets.empty_bot_description')
                                            : t('targets.empty_personal_description')
                                        : t('targets.empty_filtered_description')
                                }
                                action={
                                    targets.length === 0 ? (
                                        account.kind === 'bot' ? (
                                            <Button type="button" icon="plus" onClick={() => setSyncOpen(true)}>
                                                {t('targets.sync_target')}
                                            </Button>
                                        ) : (
                                            <Button
                                                type="button"
                                                icon="refresh"
                                                loading={dialogSyncForm.processing}
                                                onClick={requestDialogSync}
                                            >
                                                {t('targets.sync_dialogs')}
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
                                            <th className="fi-ta-header-cell">{t('targets.col_target')}</th>
                                            <th className="fi-ta-header-cell">{t('targets.col_role')}</th>
                                            <th className="fi-ta-header-cell">{t('targets.col_plugins')}</th>
                                            <th className="fi-ta-header-cell">{t('targets.col_managed')}</th>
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
                                                                        <Badge color="warning">
                                                                            {t('perm.protected')}
                                                                        </Badge>
                                                                    ) : null}
                                                                </span>
                                                                <span className="fi-ta-text-description flex flex-wrap items-center gap-x-2 gap-y-0.5">
                                                                    {target.username ? (
                                                                        <span>@{target.username}</span>
                                                                    ) : null}
                                                                    <span className="inline-flex items-center gap-1">
                                                                        <span className="fi-mono">
                                                                            {target.telegram_chat_id}
                                                                        </span>
                                                                        <CopyButton
                                                                            value={target.telegram_chat_id}
                                                                            label={t('targets.copy_chat_id', {
                                                                                id: target.telegram_chat_id,
                                                                            })}
                                                                        />
                                                                    </span>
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
                                                                        {t('targets.synced_at', {
                                                                            time: target.last_synced_at,
                                                                        })}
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
                                                                        className="fi-plugin-chip"
                                                                        title={t('targets.plugin_title', {
                                                                            label: pl.label,
                                                                            support: supportLabel(pl.support),
                                                                            state: pl.enabled
                                                                                ? t('common.enabled')
                                                                                : t('common.disabled'),
                                                                        })}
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
                                                                label={t('targets.manage_aria', {
                                                                    label: target.label,
                                                                })}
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
                                                                    {t('common.refresh')}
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
                        title={t('targets.sync_modal_title')}
                        description={t('targets.sync_modal_description')}
                        onClose={closeSyncModal}
                        body={
                            <form id="sync-target-form" onSubmit={submitSync}>
                                <Field
                                    label={t('targets.sync_field_label')}
                                    htmlFor="sync-chat-ref"
                                    required
                                    hint={t('targets.sync_field_hint')}
                                    error={syncForm.errors.chat_ref}
                                >
                                    <TextInput
                                        id="sync-chat-ref"
                                        name="chat_ref"
                                        required
                                        autoFocus
                                        placeholder={t('targets.sync_field_placeholder')}
                                        value={syncForm.data.chat_ref}
                                        onChange={(event) => syncForm.setData('chat_ref', event.target.value)}
                                        invalid={Boolean(syncForm.errors.chat_ref)}
                                    />
                                </Field>
                            </form>
                        }
                    >
                        <Button color="gray" type="button" disabled={syncForm.processing} onClick={closeSyncModal}>
                            {t('common.cancel')}
                        </Button>
                        <Button type="submit" form="sync-target-form" loading={syncForm.processing} icon="refresh">
                            {syncForm.processing ? t('targets.syncing') : t('targets.sync_target')}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
