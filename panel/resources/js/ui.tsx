import { Chart, registerables } from 'chart.js';
import { Form, Link, usePage } from '@inertiajs/react';

Chart.register(...registerables);
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, TextareaHTMLAttributes } from 'react';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';

import { Icon, icons } from './icons';
import type { Notification, PanelShell, Stat } from './types';

export function panelURL(base: string, suffix = '') {
    const root = base === '/' ? '' : base.replace(/\/$/, '');
    const tail = suffix.replace(/^\/+/, '');
    if (tail === '') {
        return root || '/';
    }

    return `${root}/${tail}`;
}

const assets = [
    {
        id: 'filament-font',
        href: 'https://fonts.bunny.net/css?family=albert-sans:400,500,600,700&display=swap',
    },
    { id: 'filament-stock', href: '/vendor/panel/filament.css' },
    { id: 'filament-theme', href: '/vendor/panel/theme.css?v=9' },
];

let assetUsers = 0;

function mountFilamentAssets() {
    document.documentElement.classList.add('fi');
    for (const asset of assets) {
        if (document.getElementById(asset.id)) {
            continue;
        }
        const link = document.createElement('link');
        link.id = asset.id;
        link.rel = 'stylesheet';
        link.href = asset.href;
        document.head.appendChild(link);
    }
}

function unmountFilamentAssets() {
    document.documentElement.classList.remove('fi');
    for (const asset of assets) {
        document.getElementById(asset.id)?.remove();
    }
}

function useFilamentAssets() {
    useLayoutEffect(() => {
        assetUsers += 1;
        mountFilamentAssets();
        return () => {
            assetUsers -= 1;
            if (assetUsers === 0) {
                unmountFilamentAssets();
            }
        };
    }, []);
}

export const buttonClass = {
    primary:
        'fi-btn fi-size-md fi-color fi-color-primary fi-bg-color-600 hover:fi-bg-color-500 dark:fi-bg-color-600 dark:hover:fi-bg-color-500 fi-text-color-0 hover:fi-text-color-0 dark:fi-text-color-0 dark:hover:fi-text-color-0',
    gray: 'fi-btn fi-size-md',
    danger: 'fi-btn fi-size-md fi-color fi-color-danger fi-bg-color-600 hover:fi-bg-color-500 dark:fi-bg-color-600 dark:hover:fi-bg-color-500 fi-text-color-0 hover:fi-text-color-0 dark:fi-text-color-0 dark:hover:fi-text-color-0',
} as const;

export function TextInput({
    invalid,
    prefix,
    ...props
}: InputHTMLAttributes<HTMLInputElement> & { invalid?: boolean; prefix?: string }) {
    return (
        <div className={`fi-fo-text-input fi-input-wrp${invalid ? ' fi-invalid' : ''}`}>
            {prefix ? (
                <div className="fi-input-wrp-prefix">
                    <span className="fi-input-wrp-label">{prefix}</span>
                </div>
            ) : null}
            <div className="fi-input-wrp-content-ctn">
                <input {...props} className="fi-input" />
            </div>
        </div>
    );
}

export function TextArea({ invalid, ...props }: TextareaHTMLAttributes<HTMLTextAreaElement> & { invalid?: boolean }) {
    return (
        <div className={`fi-fo-textarea fi-input-wrp${invalid ? ' fi-invalid' : ''}`}>
            <div className="fi-input-wrp-content-ctn">
                <textarea {...props} />
            </div>
        </div>
    );
}

export function DateInput({ invalid, ...props }: InputHTMLAttributes<HTMLInputElement> & { invalid?: boolean }) {
    return (
        <div className={`fi-fo-date-time-picker fi-input-wrp${invalid ? ' fi-invalid' : ''}`}>
            <div className="fi-input-wrp-content-ctn">
                <input {...props} type="date" className="fi-input" />
            </div>
        </div>
    );
}

export function SelectField({
    id,
    invalid,
    multiple = false,
    options = [],
    placeholder = 'Select an option',
    searchable = true,
    source,
    value,
    onChange,
}: {
    id?: string;
    invalid?: boolean;
    multiple?: boolean;
    options?: { value: string; label: string }[];
    placeholder?: string;
    searchable?: boolean;
    source?: string;
    value: string | string[];
    onChange: (value: string | string[]) => void;
}) {
    const root = useRef<HTMLDivElement>(null);
    const search = useRef<HTMLInputElement>(null);
    const [open, setOpen] = useState(false);
    const [query, setQuery] = useState('');
    const [loaded, setLoaded] = useState<{ value: string; label: string }[]>([]);
    const [loading, setLoading] = useState(false);
    const selected = new Set(Array.isArray(value) ? value : value ? [value] : []);
    const pool = source ? loaded : options;
    const visible = source
        ? pool
        : pool.filter((option) => option.label.toLowerCase().includes(query.trim().toLowerCase()));

    useEffect(() => {
        if (!source || !open) {
            return;
        }
        const timer = window.setTimeout(
            () => {
                setLoading(true);
                void fetch(`${source}?q=${encodeURIComponent(query.trim())}`, {
                    headers: { Accept: 'application/json' },
                })
                    .then((response) => response.json())
                    .then((rows: { value: string; label: string }[]) => setLoaded(rows))
                    .catch(() => setLoaded([]))
                    .finally(() => setLoading(false));
            },
            query.trim() ? 250 : 0,
        );
        return () => window.clearTimeout(timer);
    }, [source, open, query]);

    useEffect(() => {
        function close(event: MouseEvent) {
            if (!root.current?.contains(event.target as Node)) {
                setOpen(false);
            }
        }
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, []);

    useEffect(() => {
        if (open && searchable) {
            search.current?.focus();
        }
    }, [open, searchable]);

    function choose(next: string) {
        if (multiple) {
            const values = new Set(selected);
            if (values.has(next)) {
                values.delete(next);
            } else {
                values.add(next);
            }
            onChange([...values]);
            return;
        }
        onChange(next);
        setOpen(false);
        setQuery('');
    }

    function remove(next: string) {
        onChange([...selected].filter((item) => item !== next));
    }

    const labelFor = (item: string) => pool.find((option) => option.value === item)?.label ?? item;
    const summary = [...selected].map(labelFor).join(', ');

    return (
        <div className={`fi-fo-select fi-input-wrp${invalid ? ' fi-invalid' : ''}`}>
            <div className="fi-input-wrp-content-ctn">
                <div className="fi-select-input" ref={root}>
                    <div
                        className={`fi-select-input-ctn${multiple ? ' fi-select-input-ctn-multiple' : ''}${!multiple && summary ? ' fi-select-input-ctn-clearable' : ''}`}
                    >
                        <button
                            id={id}
                            type="button"
                            className="fi-select-input-btn"
                            aria-haspopup="listbox"
                            aria-expanded={open}
                            onClick={() => setOpen((current) => !current)}
                        >
                            {multiple ? <span className="fi-sr-only">{summary || placeholder}</span> : null}
                            {multiple ? null : (
                                <span className="fi-select-input-value-ctn">
                                    {summary ? (
                                        <span className="fi-select-input-value-label">{summary}</span>
                                    ) : (
                                        <span className="fi-select-input-placeholder">{placeholder}</span>
                                    )}
                                </span>
                            )}
                        </button>
                        {multiple ? (
                            <div className="fi-select-input-value-ctn">
                                {summary ? (
                                    <div className="fi-select-input-value-badges-ctn">
                                        {[...selected].map((item) => {
                                            const option = { value: item, label: labelFor(item) };
                                            return (
                                                <span
                                                    key={option.value}
                                                    className="fi-badge fi-size-md fi-color fi-color-primary fi-text-color-700 dark:fi-text-color-200"
                                                >
                                                    <span className="fi-badge-label-ctn">
                                                        <span className="fi-badge-label">{option.label}</span>
                                                    </span>
                                                    <button
                                                        type="button"
                                                        className="fi-badge-delete-btn"
                                                        aria-label={`Remove ${option.label}`}
                                                        onClick={(event) => {
                                                            event.stopPropagation();
                                                            remove(option.value);
                                                        }}
                                                    >
                                                        <span className="fi-badge-delete-btn-icon" aria-hidden />
                                                    </button>
                                                </span>
                                            );
                                        })}
                                    </div>
                                ) : (
                                    <span className="fi-select-input-placeholder">{placeholder}</span>
                                )}
                            </div>
                        ) : null}
                        {!multiple && summary ? (
                            <button
                                type="button"
                                className="fi-select-input-value-remove-btn"
                                aria-label="Clear selection"
                                onClick={(event) => {
                                    event.stopPropagation();
                                    onChange('');
                                    setOpen(false);
                                }}
                            />
                        ) : null}
                        {open ? (
                            <div className="fi-dropdown-panel fi-scrollable">
                                {searchable ? (
                                    <div className="fi-select-input-search-ctn">
                                        <input
                                            ref={search}
                                            className="fi-input"
                                            type="text"
                                            placeholder="Start typing to search"
                                            aria-label="Search"
                                            value={query}
                                            onChange={(event) => setQuery(event.target.value)}
                                        />
                                    </div>
                                ) : null}
                                {loading ? (
                                    <div className="fi-select-input-message">Loading...</div>
                                ) : visible.length === 0 ? (
                                    <div className="fi-select-input-message">
                                        {query ? 'No options match your search.' : 'No options available.'}
                                    </div>
                                ) : (
                                    <ul className="fi-dropdown-list" role="listbox" aria-multiselectable={multiple}>
                                        {visible.map((option) => (
                                            <li
                                                key={option.value}
                                                role="option"
                                                aria-selected={selected.has(option.value)}
                                                className={`fi-dropdown-list-item fi-select-input-option${selected.has(option.value) ? ' fi-selected' : ''}`}
                                                onMouseDown={(event) => event.preventDefault()}
                                                onClick={() => choose(option.value)}
                                            >
                                                <span>{option.label}</span>
                                            </li>
                                        ))}
                                    </ul>
                                )}
                            </div>
                        ) : null}
                    </div>
                </div>
            </div>
        </div>
    );
}

export function Toggle({
    checked,
    onChange,
    label,
}: {
    checked: boolean;
    onChange: (checked: boolean) => void;
    label: string;
}) {
    return (
        <button
            type="button"
            role="switch"
            aria-checked={checked}
            aria-label={label}
            onClick={() => onChange(!checked)}
            className={
                checked
                    ? 'fi-toggle fi-toggle-on fi-color fi-color-primary fi-bg-color-500 fi-text-color-500 dark:fi-bg-color-400'
                    : 'fi-toggle fi-toggle-off'
            }
        >
            <span />
        </button>
    );
}

export function Button({
    color = 'primary',
    className = '',
    children,
    ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { color?: keyof typeof buttonClass }) {
    return (
        <button {...props} className={`${buttonClass[color]} ${className}`.trim()}>
            {children}
        </button>
    );
}

export function Field({
    label,
    required,
    htmlFor,
    error,
    children,
}: {
    label: string;
    required?: boolean;
    htmlFor?: string;
    error?: string;
    children: ReactNode;
}) {
    return (
        <div className="fi-fo-field">
            <div className="fi-fo-field-label-col">
                <div className="fi-fo-field-label-ctn">
                    <label className="fi-fo-field-label" htmlFor={htmlFor}>
                        <span className="fi-fo-field-label-content">
                            {label}
                            {required ? <sup className="fi-fo-field-label-required-mark">*</sup> : null}
                        </span>
                    </label>
                </div>
            </div>
            <div className="fi-fo-field-content-col">
                {children}
                <FieldError message={error} />
            </div>
        </div>
    );
}

export function FieldError({ message }: { message?: string }) {
    if (!message) {
        return null;
    }

    return <p className="fi-fo-field-wrp-error-message">{message}</p>;
}

export function LoginCard({ panel }: { panel: PanelShell }) {
    const { mode, setMode } = useTheme();
    useFilamentAssets();

    return (
        <div className="fi-body">
            <div className="fi-simple-layout">
                <div className="fi-simple-layout-header">
                    <ThemeSwitcher mode={mode} setMode={setMode} />
                </div>
                <div className="fi-simple-main-ctn">
                    <main className="fi-simple-main fi-width-lg">
                        <div className="fi-simple-page">
                            <div className="fi-simple-page-content">
                                <header className="fi-simple-header">
                                    <div className="fi-logo">{panel.brand}</div>
                                    <h1 className="fi-simple-header-heading">Sign in</h1>
                                </header>
                                <Form action={panelURL(panel.path, 'login')} method="post" className="fi-sc-form">
                                    {({ errors, processing }) => (
                                        <>
                                            <Field label="Email address" htmlFor="email" required error={errors.email}>
                                                <TextInput
                                                    id="email"
                                                    type="email"
                                                    name="email"
                                                    autoComplete="username"
                                                    autoFocus
                                                    required
                                                    invalid={Boolean(errors.email)}
                                                />
                                            </Field>
                                            <Field label="Password" htmlFor="password" required error={errors.password}>
                                                <TextInput
                                                    id="password"
                                                    type="password"
                                                    name="password"
                                                    autoComplete="current-password"
                                                    required
                                                    invalid={Boolean(errors.password)}
                                                />
                                            </Field>
                                            <div className="fi-fo-field">
                                                <label className="fi-fo-field-label">
                                                    <input
                                                        type="checkbox"
                                                        name="remember"
                                                        value="1"
                                                        className="fi-checkbox-input"
                                                    />
                                                    <span className="fi-fo-field-label-content">Remember me</span>
                                                </label>
                                            </div>
                                            <Button type="submit" disabled={processing}>
                                                {processing ? 'Signing in…' : 'Sign in'}
                                            </Button>
                                        </>
                                    )}
                                </Form>
                            </div>
                        </div>
                    </main>
                </div>
            </div>
        </div>
    );
}

const notificationMeta: Record<string, { icon: string; color: string }> = {
    success: { icon: icons.checkCircle, color: '#16a34a' },
    danger: { icon: icons.xCircle, color: '#dc2626' },
    warning: { icon: icons.exclamationTriangle, color: '#d97706' },
    info: { icon: icons.informationCircle, color: '#2563eb' },
};

function NotificationCard({ notification }: { notification: Notification }) {
    const [visible, setVisible] = useState(true);

    useEffect(() => {
        if (notification.status === 'danger') {
            return;
        }
        const timer = setTimeout(() => setVisible(false), 6000);

        return () => clearTimeout(timer);
    }, [notification]);

    if (!visible) {
        return null;
    }

    const meta = notificationMeta[notification.status] ?? notificationMeta.info;

    return (
        <div className="fi-no-notification" style={{ visibility: 'visible' }}>
            <div className="fi-section" style={{ width: '20rem' }}>
                <div className="fi-section-content-ctn">
                    <div className="fi-section-content">
                        <div style={{ display: 'flex', gap: '0.75rem', alignItems: 'flex-start' }}>
                            <span style={{ color: meta.color, flexShrink: 0, marginTop: '0.125rem' }}>
                                <Icon d={meta.icon} />
                            </span>
                            <div style={{ flex: 1, minWidth: 0 }}>
                                <p style={{ fontWeight: 600 }}>{notification.title}</p>
                                {notification.body ? (
                                    <p style={{ fontSize: '0.875rem', opacity: 0.75 }}>{notification.body}</p>
                                ) : null}
                            </div>
                            <button
                                type="button"
                                className="fi-icon-btn"
                                aria-label="Dismiss notification"
                                onClick={() => setVisible(false)}
                            >
                                <Icon d={icons.x} />
                            </button>
                        </div>
                    </div>
                </div>
            </div>
        </div>
    );
}

function BotSwitcher({ panel, url }: { panel: PanelShell; url: string }) {
    const [open, setOpen] = useState(false);
    const bots = panel.bots ?? [];
    const current = bots.find((bot) => bot.id === panel.current_bot_id) ?? bots[0];

    if (!current) {
        return null;
    }

    const base = panel.path === '/' ? '' : panel.path;
    const segment = base && url.startsWith(base + '/') ? url.slice(base.length + 1) : url.replace(/^\//, '');
    const scopedPages = ['bot_overview', 'bot_members', 'bot_settings'];
    const target = scopedPages.includes(segment) || segment.startsWith('module_') ? segment : 'bot_overview';
    const botURL = (id: number) => `${base}/${target}?bot=${id}`;
    const dot = (enabled: boolean) => (
        <span
            style={{
                width: '0.5rem',
                height: '0.5rem',
                borderRadius: '9999px',
                backgroundColor: enabled ? '#16a34a' : '#9ca3af',
                flexShrink: 0,
                display: 'inline-block',
            }}
        />
    );

    return (
        <div style={{ position: 'relative', padding: '0 1rem 0.5rem' }}>
            <button
                type="button"
                className="fi-btn fi-size-md"
                style={{ width: '100%', justifyContent: 'space-between' }}
                aria-haspopup="listbox"
                aria-expanded={open}
                onClick={() => setOpen((value) => !value)}
            >
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.5rem', overflow: 'hidden' }}>
                    {dot(current.enabled)}
                    <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        @{current.username}
                    </span>
                </span>
                <Icon d={icons.chevronDown} />
            </button>
            {open ? (
                <>
                    <button
                        type="button"
                        aria-label="Close bot switcher"
                        style={{ position: 'fixed', inset: 0, zIndex: 40, cursor: 'default' }}
                        onClick={() => setOpen(false)}
                    />
                    <div
                        className="fi-dropdown-panel"
                        role="listbox"
                        style={{
                            position: 'absolute',
                            zIndex: 50,
                            insetInlineStart: '1rem',
                            insetInlineEnd: '1rem',
                            top: 'calc(100% + 0.25rem)',
                        }}
                    >
                        <ul className="fi-dropdown-list">
                            {bots.map((bot) => (
                                <li key={bot.id}>
                                    <Link
                                        href={botURL(bot.id)}
                                        className="fi-dropdown-list-item"
                                        onClick={() => setOpen(false)}
                                    >
                                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.5rem' }}>
                                            {dot(bot.enabled)}@{bot.username}
                                            {bot.id === current.id ? <Icon d={icons.check} /> : null}
                                        </span>
                                    </Link>
                                </li>
                            ))}
                            <li>
                                <Link
                                    href={panelURL(panel.path, 'bots')}
                                    className="fi-dropdown-list-item"
                                    onClick={() => setOpen(false)}
                                >
                                    All bots
                                </Link>
                            </li>
                            <li>
                                <Link
                                    href={`${panelURL(panel.path, 'bots')}#register`}
                                    className="fi-dropdown-list-item"
                                    onClick={() => setOpen(false)}
                                >
                                    Register a bot
                                </Link>
                            </li>
                        </ul>
                    </div>
                </>
            ) : null}
        </div>
    );
}

export function Shell({ children }: { children: ReactNode }) {
    const page = usePage<{ panel: PanelShell }>();
    const panel = page.props.panel;
    const flashNotification: Notification | null = (() => {
        const raw = page.flash.notification as Partial<Notification> | undefined;
        if (raw && typeof raw.title === 'string') {
            return {
                status: typeof raw.status === 'string' ? raw.status : 'info',
                title: raw.title,
                body: typeof raw.body === 'string' ? raw.body : undefined,
            };
        }
        const toast = page.flash.toast;

        return typeof toast === 'string' && toast !== '' ? { status: 'success', title: toast } : null;
    })();
    const [open, setOpen] = useState(true);
    const [collapsed, setCollapsed] = useState<string[]>([]);
    const { mode, setMode } = useTheme();
    const url = page.url.split('?')[0] ?? '';
    useFilamentAssets();

    useLayoutEffect(() => {
        if (!window.matchMedia('(min-width: 64rem)').matches) {
            setOpen(false);
        }
        const stored = window.localStorage.getItem('filament:sidebar:collapsed_groups');
        if (stored) {
            try {
                const parsed = JSON.parse(stored) as string[];
                if (Array.isArray(parsed)) {
                    setCollapsed(parsed);
                }
            } catch {
                setCollapsed([]);
            }
        }
    }, []);

    return (
        <div className="fi-body fi-body-has-navigation">
            {open ? <div className="fi-sidebar-close-overlay" onClick={() => setOpen(false)} /> : null}
            {open ? null : (
                <div className="fi-layout-sidebar-toggle-btn-ctn lg:fi-hidden">
                    <button
                        type="button"
                        className="fi-icon-btn fi-layout-sidebar-toggle-btn"
                        aria-label="Open sidebar"
                        onClick={() => setOpen(true)}
                    >
                        <Icon d={icons.bars} className="fi-size-lg" />
                    </button>
                </div>
            )}
            <div className="fi-layout">
                <aside id="fi-main-sidebar" className={`fi-sidebar fi-main-sidebar${open ? ' fi-sidebar-open' : ''}`}>
                    <div className="fi-sidebar-header-ctn">
                        <header className="fi-sidebar-header">
                            <div className="fi-sidebar-header-logo-ctn">
                                <Link href={panel.path}>
                                    <img
                                        alt={`${panel.brand} logo`}
                                        src="/vendor/panel/logo-dark.svg"
                                        className="fi-logo fi-logo-light"
                                        style={{ height: '1.5rem' }}
                                    />
                                    <img
                                        alt=""
                                        src="/vendor/panel/logo-primary.svg"
                                        className="fi-logo fi-logo-dark"
                                        style={{ height: '1.5rem' }}
                                    />
                                </Link>
                            </div>
                        </header>
                        <div className="fi-sidebar-header-controls">
                            <div className="fi-global-search-ctn">
                                <GlobalSearch path={panel.path} />
                            </div>
                            {panel.bots && panel.bots.length > 0 ? <BotSwitcher panel={panel} url={url} /> : null}
                        </div>
                    </div>
                    <nav className="fi-sidebar-nav" aria-label="Navigation">
                        <ul className="fi-sidebar-nav-groups">
                            {panel.navigation.map((group) => (
                                <li
                                    key={group.group || 'pages'}
                                    className={`fi-sidebar-group${group.group ? ' fi-collapsible' : ''}${group.group && collapsed.includes(group.group) ? ' fi-collapsed' : ''}`}
                                    data-group-label={group.group || undefined}
                                >
                                    {group.group ? (
                                        <div
                                            className="fi-sidebar-group-btn"
                                            onClick={() => {
                                                setCollapsed((current) => {
                                                    const next = current.includes(group.group)
                                                        ? current.filter((name) => name !== group.group)
                                                        : [...current, group.group];
                                                    window.localStorage.setItem(
                                                        'filament:sidebar:collapsed_groups',
                                                        JSON.stringify(next),
                                                    );
                                                    return next;
                                                });
                                            }}
                                        >
                                            <span className="fi-sidebar-group-label">{group.group}</span>
                                            <button
                                                type="button"
                                                className="fi-icon-btn fi-sidebar-group-collapse-btn"
                                                aria-label={group.group}
                                            >
                                                <Icon d={icons.chevronUp} className="fi-size-md" />
                                            </button>
                                        </div>
                                    ) : null}
                                    {group.group && collapsed.includes(group.group) ? null : (
                                        <ul className="fi-sidebar-group-items">
                                            {group.items.map((item) => (
                                                <NavItem
                                                    key={item.key}
                                                    href={item.href}
                                                    icon={item.icon || 'document'}
                                                    badge={item.badge}
                                                    active={
                                                        item.exact
                                                            ? url === item.href
                                                            : url === item.href || url.startsWith(`${item.href}/`)
                                                    }
                                                    onClick={() => closeOnMobile(setOpen)}
                                                >
                                                    {item.label}
                                                </NavItem>
                                            ))}
                                        </ul>
                                    )}
                                </li>
                            ))}
                        </ul>
                    </nav>
                    <div className="fi-sidebar-footer">
                        <Notifications />
                        <UserMenu panel={panel} mode={mode} setMode={setMode} />
                    </div>
                </aside>
                <div className="fi-main-ctn" style={{ display: 'flex', opacity: 1 }}>
                    <main id="fi-main-content" className="fi-main fi-width-7xl">
                        {children}
                    </main>
                </div>
            </div>
            {flashNotification ? (
                <div className="fi-no fi-align-end fi-vertical-align-start">
                    <NotificationCard
                        key={`${flashNotification.status}:${flashNotification.title}:${flashNotification.body ?? ''}`}
                        notification={flashNotification}
                    />
                </div>
            ) : null}
        </div>
    );
}

function closeOnMobile(setOpen: (open: boolean) => void) {
    if (!window.matchMedia('(min-width: 64rem)').matches) {
        setOpen(false);
    }
}

const navIcons: Record<string, string> = {
    home: icons.home,
    document: icons.document,
    bag: icons.bag,
    users: icons.users,
    tag: icons.tag,
    stack: icons.stack,
    news: icons.news,
    calendar: icons.calendar,
    clock: icons.clock,
    cash: icons.cash,
    building: icons.building,
    briefcase: icons.briefcase,
    clipboard: icons.clipboard,
    folder: icons.folder,
};

function NavItem({
    href,
    active,
    icon,
    badge,
    children,
    onClick,
}: {
    href: string;
    active: boolean;
    icon: string;
    badge?: string;
    children: ReactNode;
    onClick: () => void;
}) {
    return (
        <li className={`fi-sidebar-item fi-sidebar-item-has-url${active ? ' fi-active' : ''}`}>
            <Link
                href={href}
                onClick={onClick}
                className="fi-sidebar-item-btn"
                aria-current={active ? 'page' : undefined}
            >
                <Icon d={navIcons[icon] ?? icons.document} className="fi-size-lg" />
                <span className="fi-sidebar-item-label">{children}</span>
                {badge ? (
                    <span className="fi-sidebar-item-badge-ctn">
                        <span className="fi-badge">{badge}</span>
                    </span>
                ) : null}
            </Link>
        </li>
    );
}

function GlobalSearch({ path }: { path: string }) {
    const input = useRef<HTMLInputElement>(null);
    const [term, setTerm] = useState('');
    const [hits, setHits] = useState<{ title: string; detail: string; href: string }[]>([]);

    useEffect(() => {
        function focus(event: KeyboardEvent) {
            if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
                event.preventDefault();
                input.current?.focus();
            }
        }
        window.addEventListener('keydown', focus);
        return () => window.removeEventListener('keydown', focus);
    }, []);

    useEffect(() => {
        if (term.trim().length < 2) {
            setHits([]);
            return;
        }
        const timer = window.setTimeout(() => {
            void fetch(`${panelURL(path, 'search')}?q=${encodeURIComponent(term.trim())}`, {
                headers: { Accept: 'application/json' },
            })
                .then((response) => response.json())
                .then((rows: { title: string; detail: string; href: string }[]) => setHits(rows))
                .catch(() => setHits([]));
        }, 250);
        return () => window.clearTimeout(timer);
    }, [path, term]);

    return (
        <div className="fi-global-search">
            <div className="fi-input-wrp">
                <div className="fi-input-wrp-prefix">
                    <Icon d={icons.search} />
                </div>
                <div className="fi-input-wrp-content-ctn">
                    <input
                        ref={input}
                        value={term}
                        onChange={(event) => setTerm(event.target.value)}
                        className="fi-input"
                        placeholder="Search"
                        aria-label="Global search"
                    />
                </div>
                <div className="fi-input-wrp-suffix">
                    <span className="text-xs" style={{ color: 'var(--gray-400)' }}>
                        Ctrl+K
                    </span>
                </div>
            </div>
            {hits.length > 0 ? (
                <div className="fi-global-search-results-ctn">
                    <ul className="fi-dropdown-list">
                        {hits.map((hit) => (
                            <li key={hit.href}>
                                <Link href={hit.href} className="fi-dropdown-list-item" onClick={() => setTerm('')}>
                                    <span className="fi-dropdown-list-item-label">{hit.title}</span>
                                    <span className="fi-account-widget-user-name">{hit.detail}</span>
                                </Link>
                            </li>
                        ))}
                    </ul>
                </div>
            ) : null}
        </div>
    );
}

type ThemeMode = 'light' | 'dark' | 'system';

function ThemeSwitcher({ mode, setMode }: { mode: ThemeMode; setMode: (mode: ThemeMode) => void }) {
    return (
        <div className="fi-theme-switcher" role="group" aria-label="Theme">
            <ThemeButton mode="light" current={mode} setMode={setMode} icon={icons.sun} label="Light mode" />
            <ThemeButton mode="dark" current={mode} setMode={setMode} icon={icons.moon} label="Dark mode" />
            <ThemeButton mode="system" current={mode} setMode={setMode} icon={icons.computer} label="System theme" />
        </div>
    );
}

function ThemeButton({
    mode,
    current,
    setMode,
    icon,
    label,
}: {
    mode: ThemeMode;
    current: ThemeMode;
    setMode: (mode: ThemeMode) => void;
    icon: string;
    label: string;
}) {
    const active = current === mode;

    return (
        <button
            type="button"
            className={`fi-theme-switcher-btn${active ? ' fi-active' : ''}`}
            aria-label={label}
            aria-checked={active}
            role="menuitemradio"
            onClick={() => setMode(mode)}
        >
            <Icon d={icon} />
        </button>
    );
}

function Notifications() {
    const [open, setOpen] = useState(false);
    const menu = useRef<HTMLDivElement>(null);

    useEffect(() => {
        function close(event: MouseEvent) {
            if (!menu.current?.contains(event.target as Node)) {
                setOpen(false);
            }
        }
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, []);

    return (
        <div className="fi-dropdown" ref={menu}>
            <button
                type="button"
                className="fi-sidebar-database-notifications-btn"
                aria-label="Notifications"
                aria-expanded={open}
                onClick={() => setOpen((value) => !value)}
            >
                <Icon d={icons.bell} className="fi-size-lg" />
                <span className="fi-sidebar-database-notifications-btn-label">Notifications</span>
            </button>
            {open ? (
                <div className="fi-dropdown-panel fi-user-menu-panel-up">
                    <div className="fi-dropdown-header">
                        <span>Notifications</span>
                    </div>
                    <div className="fi-dropdown-list">
                        <div className="fi-dropdown-list-item">No notifications</div>
                    </div>
                </div>
            ) : null}
        </div>
    );
}

function UserMenu({
    panel,
    mode,
    setMode,
}: {
    panel: PanelShell;
    mode: ThemeMode;
    setMode: (mode: ThemeMode) => void;
}) {
    const [open, setOpen] = useState(false);
    const menu = useRef<HTMLDivElement>(null);
    const name = panel.user?.name ?? panel.brand;

    useEffect(() => {
        function close(event: MouseEvent) {
            if (!menu.current?.contains(event.target as Node)) {
                setOpen(false);
            }
        }
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, []);

    return (
        <div className="fi-dropdown fi-user-menu" ref={menu}>
            <button
                type="button"
                className="fi-user-menu-trigger"
                aria-label={name}
                aria-expanded={open}
                onClick={() => setOpen((value) => !value)}
            >
                <img alt="" className="fi-avatar fi-circular fi-size-md fi-user-avatar" src={avatarSrc(name)} />
                <span className="fi-user-menu-trigger-text">{name}</span>
                <Icon d={icons.chevronUpSolid} className="fi-size-md" filled />
            </button>
            {open ? (
                <div className="fi-dropdown-panel fi-user-menu-panel-up" role="menu">
                    <div className="fi-dropdown-header">
                        <Icon d={icons.userSolid} filled />
                        <span>{name}</span>
                    </div>
                    <div className="fi-dropdown-list" role="group">
                        <ThemeSwitcher
                            mode={mode}
                            setMode={(next) => {
                                setMode(next);
                                setOpen(false);
                            }}
                        />
                    </div>
                    <div className="fi-dropdown-list">
                        <Form action={panel.logout} method="post">
                            {({ processing }) => (
                                <button type="submit" disabled={processing} className="fi-dropdown-list-item">
                                    <Icon d={icons.logout} />
                                    <span className="fi-dropdown-list-item-label">Sign out</span>
                                </button>
                            )}
                        </Form>
                    </div>
                </div>
            ) : null}
        </div>
    );
}

function avatarSrc(name: string) {
    const initials = name
        .split(/\s+/)
        .filter(Boolean)
        .slice(0, 2)
        .map((part) => part.slice(0, 1).toUpperCase())
        .join('');
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><rect width="64" height="64" fill="#09090b"/><text x="32" y="38" text-anchor="middle" fill="#fff" font-family="Albert Sans,sans-serif" font-size="26">${initials}</text></svg>`;
    return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

function useTheme() {
    const [mode, setModeState] = useState<ThemeMode>('system');

    useLayoutEffect(() => {
        const stored = window.localStorage.getItem('filament:theme:mode');
        if (stored === 'light' || stored === 'dark' || stored === 'system') {
            setModeState(stored);
            return;
        }
        const legacy = window.localStorage.getItem('theme');
        if (legacy === 'light' || legacy === 'dark') {
            setModeState(legacy);
        }
    }, []);

    useLayoutEffect(() => {
        const media = window.matchMedia('(prefers-color-scheme: dark)');
        const apply = () => {
            const dark = mode === 'dark' || (mode === 'system' && media.matches);
            document.documentElement.classList.toggle('dark', dark);
        };
        apply();
        media.addEventListener('change', apply);
        return () => {
            media.removeEventListener('change', apply);
            document.documentElement.classList.remove('dark');
        };
    }, [mode]);

    function setMode(next: ThemeMode) {
        setModeState(next);
        window.localStorage.setItem('filament:theme:mode', next);
    }

    return { mode, setMode };
}

export function Section({
    title,
    description,
    actions,
    children,
}: {
    title?: string;
    description?: string;
    actions?: ReactNode;
    children: ReactNode;
}) {
    return (
        <section className="fi-section">
            {title || description || actions ? (
                <header className="fi-section-header">
                    <div className="fi-section-header-text-ctn">
                        {title ? <h3 className="fi-section-header-heading">{title}</h3> : null}
                        {description ? <p className="fi-section-header-description">{description}</p> : null}
                    </div>
                    {actions}
                </header>
            ) : null}
            <div className="fi-section-content-ctn">
                <div className="fi-section-content">{children}</div>
            </div>
        </section>
    );
}

export function Page({
    title,
    actions,
    widgets,
    children,
}: {
    title: string;
    actions?: ReactNode;
    widgets?: ReactNode;
    children: ReactNode;
}) {
    return (
        <div className="fi-page">
            <div className="fi-page-header-main-ctn">
                <header className="fi-header">
                    <div>
                        <h1 className="fi-header-heading">{title}</h1>
                    </div>
                    {actions ? <div className="fi-header-actions-ctn">{actions}</div> : null}
                </header>
                {widgets}
                <div className="fi-page-content">{children}</div>
            </div>
        </div>
    );
}

function StatChart({ values, color }: { values: number[]; color?: string }) {
    const canvas = useRef<HTMLCanvasElement>(null);
    const background = useRef<HTMLSpanElement>(null);
    const border = useRef<HTMLSpanElement>(null);

    useEffect(() => {
        const node = canvas.current;
        const backgroundNode = background.current;
        const borderNode = border.current;
        if (!node || !backgroundNode || !borderNode) {
            return;
        }
        const chart = new Chart(node, {
            type: 'line',
            data: {
                labels: values.map((_, index) => index),
                datasets: [
                    {
                        data: values,
                        borderWidth: 2,
                        fill: 'start',
                        tension: 0.5,
                        backgroundColor: getComputedStyle(backgroundNode).color,
                        borderColor: getComputedStyle(borderNode).color,
                        pointRadius: 0,
                    },
                ],
            },
            options: {
                animation: false,
                maintainAspectRatio: false,
                plugins: { legend: { display: false }, tooltip: { enabled: false } },
                scales: { x: { display: false }, y: { display: false } },
            },
        });
        return () => chart.destroy();
    }, [values, color]);

    return (
        <div className={`fi-wi-stats-overview-stat-chart${color ? ` fi-color fi-color-${color}` : ''}`}>
            <canvas ref={canvas} aria-hidden />
            <span ref={background} className="fi-wi-stats-overview-stat-chart-bg-color" />
            <span ref={border} className="fi-wi-stats-overview-stat-chart-border-color" />
        </div>
    );
}

export function StatsGrid({ stats }: { stats?: Stat[] }) {
    if (!stats?.length) {
        return null;
    }
    const columns = Math.min(stats.length, 4);

    return (
        <div
            className="fi-grid sm:fi-grid-cols xl:fi-grid-cols"
            style={{
                ['--cols-default' as string]: 'repeat(1, minmax(0, 1fr))',
                ['--cols-sm' as string]: `repeat(${Math.min(columns, 2)}, minmax(0, 1fr))`,
                ['--cols-xl' as string]: `repeat(${columns}, minmax(0, 1fr))`,
                gap: 'calc(var(--spacing) * 4)',
            }}
        >
            {stats.map((stat) => (
                <div key={stat.label} className="fi-wi-stats-overview-stat">
                    <div className="fi-wi-stats-overview-stat-content">
                        <div className="fi-wi-stats-overview-stat-label-ctn">
                            <span className="fi-wi-stats-overview-stat-label">{stat.label}</span>
                        </div>
                        <div className="fi-wi-stats-overview-stat-value">{stat.value}</div>
                        {stat.hint ? (
                            <div
                                className={`fi-wi-stats-overview-stat-description${stat.color ? ` fi-color fi-color-${stat.color}` : ''}`}
                            >
                                {stat.icon && stat.icon in icons ? (
                                    <Icon d={icons[stat.icon as keyof typeof icons]} className="fi-size-sm" />
                                ) : null}
                                <span>{stat.hint}</span>
                            </div>
                        ) : null}
                    </div>
                    {stat.chart && stat.chart.length > 1 ? <StatChart values={stat.chart} color={stat.color} /> : null}
                </div>
            ))}
        </div>
    );
}

export function Modal({
    title,
    description,
    onClose,
    children,
}: {
    title: string;
    description: string;
    onClose: () => void;
    children: ReactNode;
}) {
    return (
        <div className="fi-modal">
            <button type="button" className="fi-modal-close-overlay" aria-label="Close dialog" onClick={onClose} />
            <div className="fi-modal-window-ctn">
                <div className="fi-modal-window fi-width-md">
                    <div className="fi-modal-header">
                        <h2 className="fi-modal-heading">{title}</h2>
                    </div>
                    <div className="fi-modal-content">
                        <p className="fi-modal-description">{description}</p>
                    </div>
                    <div className="fi-modal-footer fi-align-end">
                        <div className="fi-modal-footer-actions">{children}</div>
                    </div>
                </div>
            </div>
        </div>
    );
}
