import type { FormEvent } from 'react';
import { useEffect, useRef, useState } from 'react';
import { router } from '@inertiajs/react';

import { Badge, Button, Callout, Field, TextInput, panelURL } from '../../../panel/resources/js/ui';
import { useT } from '../i18n';

interface LoginSessionView {
    id: string;
    method: 'qr' | 'phone';
    state:
        | 'starting'
        | 'qr_ready'
        | 'code_required'
        | 'password_required'
        | 'saving'
        | 'completed'
        | 'failed'
        | 'expired'
        | 'cancelled';
    qr_url?: string;
    qr_svg?: string;
    qr_expires_at?: string;
    expires_at: string;
    error?: string;
    account_id?: number;
    account_label?: string;
    phone_hint?: string;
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
        // Ignore empty or non-JSON bodies on transport failures.
    }

    if (!res.ok) {
        const message = typeof payload.message === 'string' ? payload.message : undefined;
        return { ok: false, status: res.status, message };
    }

    return { ok: true, status: res.status, data: payload as unknown as T };
}

function isTerminal(state: LoginSessionView['state']): boolean {
    return state === 'completed' || state === 'failed' || state === 'expired' || state === 'cancelled';
}

export function PersonalLoginPanel({
    configured,
    prefix,
    panelPath,
}: {
    configured: boolean;
    prefix: string;
    panelPath: string;
}) {
    const t = useT();
    const [method, setMethod] = useState<'qr' | 'phone'>('qr');
    const [phone, setPhone] = useState('');
    const [code, setCode] = useState('');
    const [password, setPassword] = useState('');
    const [session, setSession] = useState<LoginSessionView | null>(null);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const activeSessionId = useRef<string | null>(null);

    useEffect(() => {
        activeSessionId.current = session && !isTerminal(session.state) ? session.id : null;
    }, [session]);

    // Cancel any active login session cleanly if the user navigates away.
    useEffect(() => {
        return () => {
            const id = activeSessionId.current;
            if (id) {
                void apiRequest(`${prefix}/accounts/personal/login/${id}/cancel`, { method: 'POST' });
            }
        };
    }, [prefix]);

    // Poll active login sessions every 1.5s for QR token refreshes, scan completion, or 2FA prompt.
    useEffect(() => {
        if (!session || isTerminal(session.state)) {
            return;
        }
        const timer = window.setInterval(() => {
            void apiRequest<LoginSessionView>(`${prefix}/accounts/personal/login/${session.id}`).then((res) => {
                if (!res.ok || !res.data) {
                    setError(res.message || t('personal_login.session_expired'));
                    setSession(null);
                    return;
                }
                setSession(res.data);
                if (res.data.state === 'completed' && res.data.account_id) {
                    router.visit(panelURL(panelPath, `account_overview?account=${res.data.account_id}`));
                }
            });
        }, 1500);

        return () => window.clearInterval(timer);
    }, [session, prefix, panelPath, t]);

    if (!configured) {
        return (
            <Callout
                color="info"
                title={t('personal_login.not_configured_title')}
                description={t('personal_login.not_configured_description')}
            />
        );
    }

    async function startLogin(selectedMethod: 'qr' | 'phone') {
        setBusy(true);
        setError(null);
        setCode('');
        setPassword('');

        const res = await apiRequest<LoginSessionView>(`${prefix}/accounts/personal/login`, {
            method: 'POST',
            body: JSON.stringify({
                method: selectedMethod,
                phone: selectedMethod === 'phone' ? phone.trim() : '',
            }),
        });
        setBusy(false);

        if (!res.ok || !res.data) {
            setError(
                res.message ||
                    (res.status ? t('personal_login.request_failed', { status: res.status }) : '') ||
                    t('personal_login.start_failed'),
            );
            return;
        }
        setSession(res.data);
    }

    async function submitCode(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        if (!session) {
            return;
        }
        setBusy(true);
        setError(null);
        const res = await apiRequest<LoginSessionView>(`${prefix}/accounts/personal/login/${session.id}/code`, {
            method: 'POST',
            body: JSON.stringify({ code: code.trim() }),
        });
        setBusy(false);
        if (!res.ok || !res.data) {
            setError(res.message || t('personal_login.code_failed'));
            return;
        }
        setCode('');
        setSession(res.data);
    }

    async function submitPassword(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        if (!session) {
            return;
        }
        setBusy(true);
        setError(null);
        const res = await apiRequest<LoginSessionView>(`${prefix}/accounts/personal/login/${session.id}/password`, {
            method: 'POST',
            body: JSON.stringify({ password }),
        });
        setBusy(false);
        if (!res.ok || !res.data) {
            setError(res.message || t('personal_login.password_failed'));
            return;
        }
        setPassword('');
        setSession(res.data);
    }

    async function cancelSession() {
        if (!session) {
            return;
        }
        setBusy(true);
        await apiRequest(`${prefix}/accounts/personal/login/${session.id}/cancel`, { method: 'POST' });
        setBusy(false);
        setSession(null);
        setError(null);
        setCode('');
        setPassword('');
    }

    if (!session || isTerminal(session.state)) {
        return (
            <div className="grid max-w-xl gap-4">
                {session?.state === 'failed' || session?.state === 'expired' ? (
                    <Callout
                        color="danger"
                        title={
                            session.state === 'expired'
                                ? t('personal_login.expired_title')
                                : t('personal_login.failed_title')
                        }
                        description={session.error || t('personal_login.retry_hint')}
                    />
                ) : null}
                {error ? (
                    <Callout color="danger" title={t('personal_login.start_error_title')} description={error} />
                ) : null}

                <Callout
                    color="info"
                    title={t('personal_login.readonly_title')}
                    description={t('personal_login.readonly_description')}
                />

                <div className="fi-segmented-tabs w-fit">
                    <button
                        type="button"
                        onClick={() => {
                            setMethod('qr');
                            setError(null);
                        }}
                        className={`fi-segmented-tab${method === 'qr' ? ' fi-segmented-tab-active' : ''}`}
                    >
                        {t('personal_login.method_qr')}
                    </button>
                    <button
                        type="button"
                        onClick={() => {
                            setMethod('phone');
                            setError(null);
                        }}
                        className={`fi-segmented-tab${method === 'phone' ? ' fi-segmented-tab-active' : ''}`}
                    >
                        {t('personal_login.method_phone')}
                    </button>
                </div>

                {method === 'qr' ? (
                    <div className="grid gap-3">
                        <p className="text-sm text-gray-600 dark:text-gray-400">{t('personal_login.qr_intro')}</p>
                        <div>
                            <Button type="button" icon="shieldCheck" loading={busy} onClick={() => startLogin('qr')}>
                                {busy ? t('personal_login.generating_qr') : t('personal_login.start_qr')}
                            </Button>
                        </div>
                    </div>
                ) : (
                    <form
                        onSubmit={(e) => {
                            e.preventDefault();
                            void startLogin('phone');
                        }}
                        className="grid gap-4"
                    >
                        <Field
                            label={t('personal_login.phone_label')}
                            htmlFor="personal-phone"
                            required
                            hint={t('personal_login.phone_hint')}
                        >
                            <TextInput
                                id="personal-phone"
                                name="phone"
                                type="tel"
                                required
                                autoComplete="off"
                                placeholder="+15551234567"
                                value={phone}
                                onChange={(e) => setPhone(e.target.value)}
                            />
                        </Field>
                        <div>
                            <Button type="submit" icon="shieldCheck" loading={busy}>
                                {busy ? t('personal_login.sending_code') : t('personal_login.send_code')}
                            </Button>
                        </div>
                    </form>
                )}
            </div>
        );
    }

    return (
        <div className="grid max-w-xl gap-4">
            {error ? <Callout color="danger" title={t('personal_login.auth_error_title')} description={error} /> : null}

            <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="inline-flex items-center gap-2">
                    <Badge color="info" dot>
                        {session.state === 'starting'
                            ? t('personal_login.state_starting')
                            : session.state === 'qr_ready'
                              ? t('personal_login.state_qr_ready')
                              : session.state === 'code_required'
                                ? t('personal_login.state_code_required')
                                : session.state === 'password_required'
                                  ? t('personal_login.state_password_required')
                                  : t('personal_login.state_saving')}
                    </Badge>
                    {session.phone_hint ? <Badge color="gray">{session.phone_hint}</Badge> : null}
                </div>
                <Button color="gray" size="sm" type="button" disabled={busy} onClick={() => void cancelSession()}>
                    {t('common.cancel')}
                </Button>
            </div>

            {session.state === 'qr_ready' && session.qr_svg ? (
                <div className="flex flex-col items-start gap-4 rounded-xl border border-gray-200 bg-gray-50/70 p-5 sm:flex-row sm:items-center dark:border-white/10 dark:bg-white/[0.03]">
                    <img
                        src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(session.qr_svg)}`}
                        alt={t('personal_login.qr_alt')}
                        className="h-48 w-48 shrink-0 rounded-lg border border-gray-200 bg-white p-2 shadow-xs"
                    />
                    <div className="grid gap-2 text-sm text-gray-600 dark:text-gray-300">
                        <p className="font-medium text-gray-950 dark:text-white">{t('personal_login.qr_heading')}</p>
                        <ol className="list-decimal space-y-1 pl-4 text-xs text-gray-600 dark:text-gray-400">
                            <li>{t('personal_login.qr_step_1')}</li>
                            <li>{t('personal_login.qr_step_2')}</li>
                            <li>{t('personal_login.qr_step_3')}</li>
                        </ol>
                    </div>
                </div>
            ) : null}

            {session.state === 'code_required' ? (
                <form onSubmit={submitCode} className="grid gap-4">
                    <Field
                        label={t('personal_login.code_label')}
                        htmlFor="personal-login-code"
                        required
                        hint={t('personal_login.code_hint')}
                    >
                        <TextInput
                            id="personal-login-code"
                            inputMode="numeric"
                            autoFocus
                            required
                            autoComplete="one-time-code"
                            placeholder="12345"
                            value={code}
                            onChange={(e) => setCode(e.target.value)}
                        />
                    </Field>
                    <div>
                        <Button type="submit" loading={busy} icon="check">
                            {busy ? t('personal_login.verifying') : t('personal_login.verify_code')}
                        </Button>
                    </div>
                </form>
            ) : null}

            {session.state === 'password_required' ? (
                <form onSubmit={submitPassword} className="grid gap-4">
                    <Field
                        label={t('personal_login.password_label')}
                        htmlFor="personal-2fa-password"
                        required
                        hint={t('personal_login.password_hint')}
                    >
                        <TextInput
                            id="personal-2fa-password"
                            type="password"
                            revealable
                            autoFocus
                            required
                            autoComplete="current-password"
                            placeholder={t('personal_login.password_placeholder')}
                            value={password}
                            onChange={(e) => setPassword(e.target.value)}
                        />
                    </Field>
                    <div>
                        <Button type="submit" loading={busy} icon="shieldCheck">
                            {busy ? t('personal_login.signing_in') : t('personal_login.complete_signin')}
                        </Button>
                    </div>
                </form>
            ) : null}
        </div>
    );
}
