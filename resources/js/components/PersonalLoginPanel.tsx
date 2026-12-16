import type { FormEvent } from 'react';
import { useEffect, useRef, useState } from 'react';
import { router } from '@inertiajs/react';

import { Badge, Button, Callout, Field, TextInput, panelURL } from '../../../panel/resources/js/ui';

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
): Promise<{ ok: boolean; data?: T; message?: string }> {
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
        const message = typeof payload.message === 'string' ? payload.message : `Request failed (${res.status})`;
        return { ok: false, message };
    }

    return { ok: true, data: payload as unknown as T };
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
                    setError(res.message || 'Login session expired.');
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
    }, [session, prefix, panelPath]);

    if (!configured) {
        return (
            <Callout
                color="info"
                title="MTProto credentials not configured"
                description="Set TELEGRAM_API_ID and TELEGRAM_API_HASH (from https://my.telegram.org/apps) in your environment or Fly Secrets to connect Personal Telegram accounts via QR or phone login."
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
            setError(res.message || 'Could not start personal login.');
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
            setError(res.message || 'Could not submit verification code.');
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
            setError(res.message || 'Could not submit 2FA password.');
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
                        title={session.state === 'expired' ? 'Login session expired' : 'Personal login failed'}
                        description={session.error || 'Start a new login attempt below.'}
                    />
                ) : null}
                {error ? <Callout color="danger" title="Could not start login" description={error} /> : null}

                <Callout
                    color="info"
                    title="Starts in Read-only Safe Mode"
                    description="New Personal accounts connect read-only by default. You can sync channels/groups and relay via an enabled Bot immediately, or unlock active write later in Settings."
                />

                <div className="inline-flex w-fit items-center gap-1 rounded-lg bg-gray-100 p-1 dark:bg-white/5">
                    <button
                        type="button"
                        onClick={() => {
                            setMethod('qr');
                            setError(null);
                        }}
                        className={`rounded-md px-3 py-1.5 text-xs font-medium transition ${
                            method === 'qr'
                                ? 'bg-white text-gray-950 shadow-xs dark:bg-gray-800 dark:text-white'
                                : 'text-gray-600 hover:text-gray-950 dark:text-gray-400 dark:hover:text-white'
                        }`}
                    >
                        QR code (Recommended)
                    </button>
                    <button
                        type="button"
                        onClick={() => {
                            setMethod('phone');
                            setError(null);
                        }}
                        className={`rounded-md px-3 py-1.5 text-xs font-medium transition ${
                            method === 'phone'
                                ? 'bg-white text-gray-950 shadow-xs dark:bg-gray-800 dark:text-white'
                                : 'text-gray-600 hover:text-gray-950 dark:text-gray-400 dark:hover:text-white'
                        }`}
                    >
                        Phone number
                    </button>
                </div>

                {method === 'qr' ? (
                    <div className="grid gap-3">
                        <p className="text-sm text-gray-600 dark:text-gray-400">
                            Scan a temporary QR code from Telegram Mobile (Settings → Devices → Link Desktop Device).
                            The code refreshes automatically every 30 seconds and expires after 5 minutes.
                        </p>
                        <div>
                            <Button type="button" icon="shieldCheck" loading={busy} onClick={() => startLogin('qr')}>
                                {busy ? 'Generating QR…' : 'Start QR login'}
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
                            label="Phone number"
                            htmlFor="personal-phone"
                            required
                            hint="Include country code, for example +15551234567 or +8613800138000."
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
                                {busy ? 'Sending code…' : 'Send login code'}
                            </Button>
                        </div>
                    </form>
                )}
            </div>
        );
    }

    return (
        <div className="grid max-w-xl gap-4">
            {error ? <Callout color="danger" title="Authentication error" description={error} /> : null}

            <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="inline-flex items-center gap-2">
                    <Badge color="info" dot>
                        {session.state === 'starting'
                            ? 'Connecting to Telegram…'
                            : session.state === 'qr_ready'
                              ? 'Waiting for QR scan'
                              : session.state === 'code_required'
                                ? 'Enter login code'
                                : session.state === 'password_required'
                                  ? '2FA password required'
                                  : 'Saving encrypted session…'}
                    </Badge>
                    {session.phone_hint ? <Badge color="gray">{session.phone_hint}</Badge> : null}
                </div>
                <Button color="gray" size="sm" type="button" disabled={busy} onClick={() => void cancelSession()}>
                    Cancel
                </Button>
            </div>

            {session.state === 'qr_ready' && session.qr_svg ? (
                <div className="flex flex-col items-start gap-4 rounded-xl border border-gray-200 bg-gray-50/70 p-5 sm:flex-row sm:items-center dark:border-white/10 dark:bg-white/[0.03]">
                    <img
                        src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(session.qr_svg)}`}
                        alt="Telegram QR login code"
                        className="h-48 w-48 shrink-0 rounded-lg border border-gray-200 bg-white p-2 shadow-xs"
                    />
                    <div className="grid gap-2 text-sm text-gray-600 dark:text-gray-300">
                        <p className="font-medium text-gray-950 dark:text-white">Scan with Telegram on your phone</p>
                        <ol className="list-decimal space-y-1 pl-4 text-xs text-gray-600 dark:text-gray-400">
                            <li>Open Telegram on your phone</li>
                            <li>Go to Settings → Devices → Link Desktop Device</li>
                            <li>Point your camera at this code (auto-refreshes every ~30s)</li>
                        </ol>
                    </div>
                </div>
            ) : null}

            {session.state === 'code_required' ? (
                <form onSubmit={submitCode} className="grid gap-4">
                    <Field
                        label="Telegram verification code"
                        htmlFor="personal-login-code"
                        required
                        hint="Enter the numeric login code sent to your Telegram app or via SMS."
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
                            {busy ? 'Verifying…' : 'Verify code'}
                        </Button>
                    </div>
                </form>
            ) : null}

            {session.state === 'password_required' ? (
                <form onSubmit={submitPassword} className="grid gap-4">
                    <Field
                        label="Two-Step Verification (2FA) password"
                        htmlFor="personal-2fa-password"
                        required
                        hint="Your password is sent directly to Telegram SRP auth and is never stored."
                    >
                        <TextInput
                            id="personal-2fa-password"
                            type="password"
                            revealable
                            autoFocus
                            required
                            autoComplete="current-password"
                            placeholder="Enter 2FA cloud password"
                            value={password}
                            onChange={(e) => setPassword(e.target.value)}
                        />
                    </Field>
                    <div>
                        <Button type="submit" loading={busy} icon="shieldCheck">
                            {busy ? 'Signing in…' : 'Complete sign-in'}
                        </Button>
                    </div>
                </form>
            ) : null}
        </div>
    );
}
