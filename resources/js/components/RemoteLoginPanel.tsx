import type { FormEvent } from 'react';
import { useEffect, useRef, useState } from 'react';
import { Link, router, useForm } from '@inertiajs/react';

import {
    Badge,
    Button,
    Callout,
    Field,
    SelectField,
    TextArea,
    TextInput,
    buttonClass,
    panelURL,
} from '../../../panel/resources/js/ui';
import { useT } from '../i18n';
import type { ExecutorNodeSummary } from './panelHelpers';

interface RemoteAuthSessionView {
    session_id: string;
    platform: string;
    account_type: string;
    status: 'pending' | 'qr_ready' | 'scanned' | 'authorized' | 'expired' | 'failed' | 'cancelled';
    qr_image_data_url?: string;
    qr_text?: string;
    account_id?: number;
    username?: string;
    display_name?: string;
    error_message?: string;
    expires_at: string;
}

function readCookie(name: string): string {
    const prefix = `${name}=`;
    for (const part of document.cookie.split(';')) {
        const trimmed = part.trim();
        if (trimmed.startsWith(prefix)) {
            return decodeURIComponent(trimmed.slice(prefix.length));
        }
    }
    return '';
}

async function apiRequest<T>(
    url: string,
    init: RequestInit = {},
): Promise<{ ok: boolean; status: number; data?: T; message?: string }> {
    const headers = new Headers(init.headers);
    headers.set('Accept', 'application/json');
    if (init.method && init.method.toUpperCase() !== 'GET') {
        headers.set('Content-Type', 'application/json');
        const xsrf = readCookie('XSRF-TOKEN');
        if (xsrf) {
            headers.set('X-XSRF-TOKEN', xsrf);
        }
    }

    const res = await fetch(url, {
        ...init,
        credentials: 'same-origin',
        headers,
    });

    let payload: Record<string, unknown> = {};
    try {
        payload = (await res.json()) as Record<string, unknown>;
    } catch {
        // Ignore empty or non-JSON bodies.
    }

    if (!res.ok) {
        const message = typeof payload.message === 'string' ? payload.message : undefined;
        return { ok: false, status: res.status, message };
    }

    return { ok: true, status: res.status, data: payload as unknown as T };
}

function isTerminal(status: RemoteAuthSessionView['status']): boolean {
    return status === 'authorized' || status === 'expired' || status === 'failed' || status === 'cancelled';
}

export function RemoteLoginPanel({
    nodes,
    prefix,
    panelPath,
    fixedPlatform,
    fixedNodeId,
    reconnectAccountId,
    qrOnly = false,
    onAuthorized,
}: {
    nodes: ExecutorNodeSummary[];
    prefix: string;
    panelPath: string;
    fixedPlatform?: string;
    fixedNodeId?: number | null;
    reconnectAccountId?: number;
    qrOnly?: boolean;
    onAuthorized?: (accountId?: number) => void;
}) {
    const t = useT();
    const defaultNodeId = fixedNodeId || nodes.find((n) => n.live)?.id || nodes[0]?.id || 0;
    const [platform, setPlatform] = useState(fixedPlatform || 'xiaohongshu');
    const [nodeId, setNodeId] = useState<number>(defaultNodeId);
    const [mode, setMode] = useState<'qr' | 'cookie'>('qr');
    const [displayName, setDisplayName] = useState('');
    const [session, setSession] = useState<RemoteAuthSessionView | null>(null);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const activeSessionId = useRef<string | null>(null);

    const cookieForm = useForm({
        platform: fixedPlatform || 'xiaohongshu',
        account_type: 'creator',
        display_name: '',
        username: '',
        external_id: '',
        cookies: '',
        executor_node_id: defaultNodeId,
    });

    useEffect(() => {
        activeSessionId.current = session && !isTerminal(session.status) ? session.session_id : null;
    }, [session]);

    useEffect(() => {
        return () => {
            const id = activeSessionId.current;
            if (id) {
                void apiRequest(`${prefix}/accounts/remote/auth/${id}/cancel`, { method: 'POST' });
            }
        };
    }, [prefix]);

    useEffect(() => {
        if (!session || isTerminal(session.status)) {
            return;
        }
        const timer = window.setInterval(() => {
            void apiRequest<RemoteAuthSessionView>(`${prefix}/accounts/remote/auth/${session.session_id}`).then(
                (res) => {
                    if (!res.ok || !res.data) {
                        return;
                    }
                    setSession(res.data);
                    if (res.data.status === 'authorized') {
                        window.clearInterval(timer);
                        if (onAuthorized) {
                            onAuthorized(res.data.account_id);
                        } else if (res.data.account_id) {
                            router.visit(panelURL(panelPath, `account_overview?account=${res.data.account_id}`));
                        }
                    }
                },
            );
        }, 1500);

        return () => window.clearInterval(timer);
    }, [session, prefix, panelPath, onAuthorized]);

    async function startQR() {
        setError(null);
        setBusy(true);
        const res = await apiRequest<RemoteAuthSessionView>(`${prefix}/accounts/remote/auth/start`, {
            method: 'POST',
            body: JSON.stringify({
                platform,
                account_type: 'creator',
                display_name: displayName,
                executor_node_id: nodeId,
                account_id: reconnectAccountId || undefined,
            }),
        });
        setBusy(false);
        if (!res.ok || !res.data) {
            setError(res.message || t('rpa.qr_start_failed'));
            return;
        }
        setSession(res.data);
    }

    async function cancelQR() {
        if (!session) {
            return;
        }
        setBusy(true);
        await apiRequest(`${prefix}/accounts/remote/auth/${session.session_id}/cancel`, { method: 'POST' });
        setBusy(false);
        setSession(null);
    }

    function submitCookie(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        cookieForm.transform((data) => ({
            ...data,
            platform,
            executor_node_id: nodeId,
        }));
        cookieForm.post(`${prefix}/accounts/remote/cookie`, { preserveScroll: true });
    }

    if (nodes.length === 0) {
        return (
            <Callout
                color="warning"
                title={t('rpa.no_nodes_title')}
                description={t('rpa.no_nodes_desc')}
                actions={
                    <Link
                        href={panelURL(panelPath, 'executors')}
                        className={buttonClass.primary.replace('fi-size-md', 'fi-size-sm')}
                    >
                        {t('rpa.go_to_executors')}
                    </Link>
                }
            />
        );
    }

    const selectedNode = nodes.find((n) => n.id === nodeId);

    return (
        <div className="grid max-w-2xl gap-4">
            <Callout color="warning" title={t('rpa.readonly_title')} description={t('rpa.readonly_desc')} />

            {!qrOnly ? (
                <div className="fi-segmented-tabs w-fit">
                    <button
                        type="button"
                        onClick={() => setMode('qr')}
                        className={`fi-segmented-tab${mode === 'qr' ? ' fi-segmented-tab-active' : ''}`}
                    >
                        <span>{t('rpa.mode_qr')}</span>
                    </button>
                    <button
                        type="button"
                        onClick={() => setMode('cookie')}
                        className={`fi-segmented-tab${mode === 'cookie' ? ' fi-segmented-tab-active' : ''}`}
                    >
                        <span>{t('rpa.mode_cookie')}</span>
                    </button>
                </div>
            ) : null}

            <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                {!fixedPlatform ? (
                    <Field label={t('rpa.field_platform')} htmlFor="rpa-platform">
                        <SelectField
                            id="rpa-platform"
                            searchable={false}
                            value={platform}
                            onChange={(val) => setPlatform(Array.isArray(val) ? (val[0] ?? 'xiaohongshu') : val)}
                            options={[
                                { value: 'xiaohongshu', label: t('rpa.platform_xhs') },
                                { value: 'douyin', label: t('rpa.platform_douyin') },
                                { value: 'wechat_channels', label: t('rpa.platform_channels') },
                            ]}
                        />
                    </Field>
                ) : null}

                <Field
                    label={t('rpa.field_node')}
                    htmlFor="rpa-node"
                    hint={
                        selectedNode
                            ? selectedNode.live
                                ? t('rpa.node_online_hint')
                                : t('rpa.node_offline_hint')
                            : undefined
                    }
                >
                    <SelectField
                        id="rpa-node"
                        searchable={false}
                        value={String(nodeId)}
                        onChange={(val) => setNodeId(Number(Array.isArray(val) ? val[0] : val) || 0)}
                        options={nodes.map((n) => ({
                            value: String(n.id),
                            label: `${n.name} (${n.live ? t('executors.status_online') : t('executors.status_offline')})`,
                        }))}
                    />
                </Field>
            </div>

            {error ? <Callout color="danger" title={t('rpa.qr_error_title')} description={error} /> : null}

            {mode === 'qr' || qrOnly ? (
                <div className="grid gap-4">
                    {!reconnectAccountId ? (
                        <Field label={t('rpa.field_display_name')} htmlFor="rpa-qr-display-name">
                            <TextInput
                                id="rpa-qr-display-name"
                                value={displayName}
                                onChange={(e) => setDisplayName(e.target.value)}
                                placeholder={t('rpa.field_display_name_placeholder')}
                            />
                        </Field>
                    ) : null}

                    {!session ? (
                        <div className="flex flex-wrap items-center gap-3">
                            <Button
                                type="button"
                                icon="computer"
                                loading={busy}
                                disabled={!selectedNode?.live}
                                onClick={startQR}
                            >
                                {t('rpa.start_qr_btn')}
                            </Button>
                            {!selectedNode?.live ? (
                                <span className="text-xs text-amber-600 dark:text-amber-400">
                                    {t('rpa.qr_requires_online')}
                                </span>
                            ) : null}
                        </div>
                    ) : (
                        <div className="rounded-xl border border-gray-200 bg-gray-50 p-4 dark:border-white/10 dark:bg-white/5">
                            <div className="flex flex-wrap items-center justify-between gap-2">
                                <div className="flex items-center gap-2">
                                    <Badge
                                        color={
                                            session.status === 'authorized'
                                                ? 'success'
                                                : session.status === 'failed' || session.status === 'expired'
                                                  ? 'danger'
                                                  : 'info'
                                        }
                                    >
                                        {session.status}
                                    </Badge>
                                    <span className="fi-mono text-xs text-gray-500">{session.session_id}</span>
                                </div>
                                {!isTerminal(session.status) ? (
                                    <Button type="button" size="sm" color="gray" outlined onClick={cancelQR}>
                                        {t('common.cancel')}
                                    </Button>
                                ) : (
                                    <Button type="button" size="sm" color="primary" onClick={startQR}>
                                        {t('rpa.retry_qr_btn')}
                                    </Button>
                                )}
                            </div>

                            {session.status === 'pending' ? (
                                <p className="mt-3 text-sm text-gray-600 dark:text-gray-300">
                                    {t('rpa.qr_waiting_worker')}
                                </p>
                            ) : null}

                            {session.qr_image_data_url && !isTerminal(session.status) ? (
                                <div className="mt-4 flex flex-col items-center gap-3">
                                    <img
                                        src={session.qr_image_data_url}
                                        alt="Platform QR Login"
                                        className="h-52 w-52 rounded-lg border border-gray-200 bg-white p-2"
                                    />
                                    <p className="text-xs text-gray-500 dark:text-gray-400">
                                        {session.status === 'scanned'
                                            ? t('rpa.qr_scanned_hint')
                                            : t('rpa.qr_scan_hint')}
                                    </p>
                                </div>
                            ) : null}

                            {session.error_message ? (
                                <p className="mt-2 text-xs text-red-600 dark:text-red-400">{session.error_message}</p>
                            ) : null}
                        </div>
                    )}
                </div>
            ) : (
                <form onSubmit={submitCookie} className="grid gap-4">
                    <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                        <Field label={t('rpa.field_display_name')} htmlFor="rpa-cookie-name">
                            <TextInput
                                id="rpa-cookie-name"
                                value={cookieForm.data.display_name}
                                onChange={(e) => cookieForm.setData('display_name', e.target.value)}
                                placeholder={t('rpa.field_display_name_placeholder')}
                            />
                        </Field>
                        <Field label={t('rpa.field_external_id')} htmlFor="rpa-cookie-ext-id">
                            <TextInput
                                id="rpa-cookie-ext-id"
                                value={cookieForm.data.external_id}
                                onChange={(e) => cookieForm.setData('external_id', e.target.value)}
                                placeholder={t('rpa.field_external_id_placeholder')}
                            />
                        </Field>
                    </div>
                    <Field
                        label={t('rpa.field_cookies')}
                        htmlFor="rpa-cookies"
                        required
                        hint={t('rpa.field_cookies_hint')}
                        error={cookieForm.errors.cookies}
                    >
                        <TextArea
                            id="rpa-cookies"
                            rows={4}
                            required
                            value={cookieForm.data.cookies}
                            onChange={(e) => cookieForm.setData('cookies', e.target.value)}
                            placeholder='{"cookies":[{"name":"web_session","value":"..."}]}'
                        />
                    </Field>
                    <div>
                        <Button type="submit" icon="key" loading={cookieForm.processing}>
                            {t('rpa.connect_cookie_btn')}
                        </Button>
                    </div>
                </form>
            )}
        </div>
    );
}
