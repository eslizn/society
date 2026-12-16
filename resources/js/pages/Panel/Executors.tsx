import type { FormEvent } from 'react';
import { useState } from 'react';
import { Link, useForm } from '@inertiajs/react';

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
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';
import type { ExecutorNodeSummary } from '../../components/panelHelpers';
import { PlatformBadge } from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface RemoteTaskItem {
    id: number;
    platform: string;
    platform_label: string;
    account_id: number;
    account_label: string;
    executor_node_id: number | null;
    node_name: string;
    action_type: string;
    status: string;
    attempts: number;
    lease_expires_at: string;
    result_code: string;
    created_at: string;
}

interface IssuedToken {
    node_id: number;
    node_name: string;
    token: string;
}

interface RPAPlatformOption {
    key: string;
    label: string;
}

interface Props {
    panel: PanelShell;
    nodes: ExecutorNodeSummary[];
    recent_tasks: RemoteTaskItem[];
    issued_token?: IssuedToken | null;
    server_url: string;
    rpa_platforms: RPAPlatformOption[];
}

function taskStatusColor(status: string): 'success' | 'warning' | 'danger' | 'info' | 'gray' {
    switch (status) {
        case 'done':
            return 'success';
        case 'sending':
            return 'info';
        case 'pending':
            return 'warning';
        case 'failed':
        case 'delivery_unknown':
            return 'danger';
        default:
            return 'gray';
    }
}

export default function Executors({
    panel,
    nodes,
    recent_tasks: recentTasks,
    issued_token: issuedToken = null,
    server_url: serverUrl,
    rpa_platforms: rpaPlatforms,
}: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const [deletingNode, setDeletingNode] = useState<ExecutorNodeSummary | null>(null);
    const rotateForm = useForm({});
    const deleteForm = useForm({});

    const createForm = useForm({
        name: '',
        region_tag: 'cn-home',
        max_concurrency: 1,
        platforms: ['xiaohongshu', 'douyin', 'wechat_channels'] as string[],
    });

    function togglePlatform(key: string) {
        const cur = createForm.data.platforms;
        if (cur.includes(key)) {
            if (cur.length === 1) {
                return;
            }
            createForm.setData(
                'platforms',
                cur.filter((p) => p !== key),
            );
        } else {
            createForm.setData('platforms', [...cur, key]);
        }
    }

    function submitCreate(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        createForm.post(`${prefix}/executors`, {
            preserveScroll: true,
            onSuccess: () => {
                createForm.setData('name', '');
            },
        });
    }

    function rotateToken(nodeId: number) {
        rotateForm.post(`${prefix}/executors/${nodeId}/rotate-token`, {
            preserveScroll: true,
        });
    }

    function confirmDelete() {
        if (!deletingNode) {
            return;
        }
        deleteForm.post(`${prefix}/executors/${deletingNode.id}/delete`, {
            preserveScroll: true,
            onFinish: () => setDeletingNode(null),
        });
    }

    const sampleCommand = issuedToken
        ? `EXECUTOR_SERVER_URL=${serverUrl || 'http://127.0.0.1:8090'} EXECUTOR_TOKEN=${issuedToken.token} node workers/playwright-rpa/src/index.mjs`
        : '';

    return (
        <Shell>
            <Page
                title={t('executors.title')}
                subheading={t('executors.subheading')}
                actions={
                    <Link href={panelURL(panel.path, 'accounts')} className={buttonClass.gray}>
                        <Icon d={icons.userPlus} className="fi-size-sm" />
                        {t('executors.connect_account_btn')}
                    </Link>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {issuedToken ? (
                        <Section
                            icon="key"
                            title={t('executors.token_issued_title', { name: issuedToken.node_name })}
                            description={t('executors.token_issued_desc')}
                        >
                            <div className="grid gap-3">
                                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-300/80 bg-amber-50/70 px-3 py-2.5 dark:border-amber-700/60 dark:bg-amber-950/30">
                                    <span className="fi-mono break-all text-xs font-medium text-amber-950 dark:text-amber-200">
                                        {issuedToken.token}
                                    </span>
                                    <CopyButton value={issuedToken.token} label={t('executors.copy_token')} />
                                </div>
                                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-gray-200 bg-gray-50 px-3 py-2 dark:border-white/10 dark:bg-white/5">
                                    <code className="fi-mono break-all text-xs text-gray-800 dark:text-gray-200">
                                        {sampleCommand}
                                    </code>
                                    <CopyButton value={sampleCommand} label={t('executors.copy_cmd')} />
                                </div>
                            </div>
                        </Section>
                    ) : null}

                    <Section
                        icon="plus"
                        title={t('executors.register_title')}
                        description={t('executors.register_desc')}
                    >
                        <form onSubmit={submitCreate} className="grid max-w-2xl gap-4">
                            <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-3">
                                <Field
                                    label={t('executors.field_name')}
                                    htmlFor="exec-name"
                                    required
                                    error={createForm.errors.name}
                                >
                                    <TextInput
                                        id="exec-name"
                                        required
                                        value={createForm.data.name}
                                        onChange={(e) => createForm.setData('name', e.target.value)}
                                        placeholder={t('executors.field_name_placeholder')}
                                        invalid={Boolean(createForm.errors.name)}
                                    />
                                </Field>
                                <Field label={t('executors.field_region')} htmlFor="exec-region">
                                    <TextInput
                                        id="exec-region"
                                        value={createForm.data.region_tag}
                                        onChange={(e) => createForm.setData('region_tag', e.target.value)}
                                        placeholder="cn-shanghai"
                                    />
                                </Field>
                                <Field label={t('executors.field_concurrency')} htmlFor="exec-conc">
                                    <TextInput
                                        id="exec-conc"
                                        type="number"
                                        min={1}
                                        max={10}
                                        value={String(createForm.data.max_concurrency)}
                                        onChange={(e) =>
                                            createForm.setData(
                                                'max_concurrency',
                                                Math.max(1, Number(e.target.value) || 1),
                                            )
                                        }
                                    />
                                </Field>
                            </div>

                            <Field label={t('executors.field_platforms')}>
                                <div className="flex flex-wrap gap-2">
                                    {rpaPlatforms.map((plat) => {
                                        const active = createForm.data.platforms.includes(plat.key);
                                        return (
                                            <button
                                                key={plat.key}
                                                type="button"
                                                onClick={() => togglePlatform(plat.key)}
                                                className={`fi-segmented-tab${active ? ' fi-segmented-tab-active' : ''}`}
                                            >
                                                <span>{plat.label}</span>
                                                {active ? <Icon d={icons.check} className="fi-size-sm" /> : null}
                                            </button>
                                        );
                                    })}
                                </div>
                            </Field>

                            <div>
                                <Button type="submit" icon="computer" loading={createForm.processing}>
                                    {t('executors.create_btn')}
                                </Button>
                            </div>
                        </form>
                    </Section>

                    <Section
                        icon="computer"
                        title={t('executors.nodes_title')}
                        description={t('executors.nodes_desc')}
                        flush
                    >
                        {nodes.length === 0 ? (
                            <EmptyState
                                icon="computer"
                                heading={t('executors.empty_heading')}
                                description={t('executors.empty_desc')}
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">{t('executors.col_node')}</th>
                                            <th className="fi-ta-header-cell">{t('executors.col_status')}</th>
                                            <th className="fi-ta-header-cell">{t('executors.col_platforms')}</th>
                                            <th className="fi-ta-header-cell">{t('executors.col_load')}</th>
                                            <th className="fi-ta-header-cell" />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {nodes.map((node) => (
                                            <tr key={node.id} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col flex flex-col gap-1">
                                                        <span className="font-medium">{node.name}</span>
                                                        <div className="flex flex-wrap items-center gap-1.5 text-xs text-gray-500 dark:text-gray-400">
                                                            <span className="fi-mono">{node.token_prefix}…</span>
                                                            {node.region_tag ? (
                                                                <Badge color="gray">{node.region_tag}</Badge>
                                                            ) : null}
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col flex flex-col items-start gap-1">
                                                        <Badge
                                                            color={
                                                                node.live
                                                                    ? node.status === 'degraded'
                                                                        ? 'warning'
                                                                        : 'success'
                                                                    : 'gray'
                                                            }
                                                            dot
                                                        >
                                                            {node.live
                                                                ? node.status === 'degraded'
                                                                    ? t('executors.status_degraded')
                                                                    : t('executors.status_online')
                                                                : t('executors.status_offline')}
                                                        </Badge>
                                                        {node.last_heartbeat_at ? (
                                                            <span className="text-xs text-gray-500 dark:text-gray-400">
                                                                {node.last_heartbeat_at.replace('T', ' ').slice(0, 16)}{' '}
                                                                UTC
                                                            </span>
                                                        ) : (
                                                            <span className="text-xs text-gray-400 dark:text-gray-500">
                                                                {t('executors.never_connected')}
                                                            </span>
                                                        )}
                                                        {node.browser || node.worker_version ? (
                                                            <span className="text-xs text-gray-500 dark:text-gray-400">
                                                                {node.browser || 'playwright'}
                                                                {node.worker_version
                                                                    ? ` · v${node.worker_version}`
                                                                    : ''}
                                                            </span>
                                                        ) : null}
                                                        {node.last_error ? (
                                                            <span className="text-xs text-red-600 dark:text-red-400">
                                                                {node.last_error}
                                                            </span>
                                                        ) : null}
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="flex flex-wrap gap-1.5">
                                                            {node.platforms.map((p) => (
                                                                <PlatformBadge
                                                                    key={p}
                                                                    platform={p}
                                                                    label={
                                                                        rpaPlatforms.find((rp) => rp.key === p)
                                                                            ?.label ?? p
                                                                    }
                                                                />
                                                            ))}
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col flex flex-col gap-1 text-xs text-gray-600 dark:text-gray-300">
                                                        <span>
                                                            {t('executors.load_accounts', {
                                                                count: node.account_count,
                                                            })}
                                                        </span>
                                                        <span className="text-gray-400 dark:text-gray-500">
                                                            {t('executors.load_tasks', {
                                                                pending: node.pending_tasks,
                                                                max: node.max_concurrency,
                                                            })}
                                                        </span>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-actions fi-align-end flex flex-wrap justify-end gap-2">
                                                        <Button
                                                            type="button"
                                                            size="sm"
                                                            color="gray"
                                                            icon="key"
                                                            className="whitespace-nowrap"
                                                            loading={rotateForm.processing}
                                                            onClick={() => rotateToken(node.id)}
                                                        >
                                                            {t('executors.rotate_token')}
                                                        </Button>
                                                        <Button
                                                            type="button"
                                                            size="sm"
                                                            color="danger"
                                                            outlined
                                                            icon="trash"
                                                            className="whitespace-nowrap"
                                                            onClick={() => setDeletingNode(node)}
                                                        >
                                                            {t('executors.delete_btn')}
                                                        </Button>
                                                    </div>
                                                </td>
                                            </tr>
                                        ))}
                                    </tbody>
                                </table>
                            </div>
                        )}
                    </Section>

                    <Section
                        icon="clock"
                        title={t('executors.tasks_title')}
                        description={t('executors.tasks_desc')}
                        flush
                    >
                        {recentTasks.length === 0 ? (
                            <div className="p-6 text-center text-sm text-gray-500 dark:text-gray-400">
                                {t('executors.tasks_empty')}
                            </div>
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">{t('executors.col_task')}</th>
                                            <th className="fi-ta-header-cell">{t('executors.col_account')}</th>
                                            <th className="fi-ta-header-cell">{t('executors.col_node')}</th>
                                            <th className="fi-ta-header-cell">{t('executors.col_status')}</th>
                                            <th className="fi-ta-header-cell">{t('executors.col_result')}</th>
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {recentTasks.map((task) => (
                                            <tr key={task.id} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="flex flex-wrap items-center gap-1.5">
                                                            <span className="fi-mono text-xs">#{task.id}</span>
                                                            <PlatformBadge
                                                                platform={task.platform}
                                                                label={task.platform_label}
                                                            />
                                                            <Badge color="gray">{task.action_type}</Badge>
                                                        </div>
                                                        <span className="mt-0.5 text-xs text-gray-400">
                                                            {task.created_at}
                                                        </span>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <Link
                                                        href={panelURL(
                                                            panel.path,
                                                            `account_overview?account=${task.account_id}`,
                                                        )}
                                                        className="text-sm font-medium hover:underline"
                                                    >
                                                        {task.account_label}
                                                    </Link>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <span className="text-xs text-gray-600 dark:text-gray-300">
                                                        {task.node_name || '—'}
                                                    </span>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <Badge color={taskStatusColor(task.status)}>
                                                            {task.status}
                                                        </Badge>
                                                        {task.lease_expires_at ? (
                                                            <span className="mt-0.5 text-xs text-gray-400">
                                                                lease {task.lease_expires_at.slice(11, 19)} UTC
                                                            </span>
                                                        ) : null}
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <span className="fi-mono text-xs text-gray-600 dark:text-gray-300">
                                                        {task.result_code || `attempts: ${task.attempts}`}
                                                    </span>
                                                </td>
                                            </tr>
                                        ))}
                                    </tbody>
                                </table>
                            </div>
                        )}
                    </Section>

                    <Callout
                        color="info"
                        title={t('executors.protocol_title')}
                        description={t('executors.protocol_desc')}
                    />
                </div>

                {deletingNode ? (
                    <Modal
                        icon="trash"
                        color="danger"
                        title={t('executors.delete_confirm_title')}
                        description={t('executors.delete_confirm_desc', { name: deletingNode.name })}
                        onClose={() => !deleteForm.processing && setDeletingNode(null)}
                    >
                        <Button
                            type="button"
                            color="gray"
                            outlined
                            disabled={deleteForm.processing}
                            onClick={() => setDeletingNode(null)}
                        >
                            {t('common.cancel')}
                        </Button>
                        <Button type="button" color="danger" loading={deleteForm.processing} onClick={confirmDelete}>
                            {t('executors.delete_btn')}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
