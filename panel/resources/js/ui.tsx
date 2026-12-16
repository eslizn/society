import { Form, Link, usePage } from '@inertiajs/react';
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, Ref, TextareaHTMLAttributes } from 'react';
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';

import { translateFieldError, useI18n, usePanelT } from './i18n';
import { Icon, iconFor, icons } from './icons';
import type { LocalePreference, Notification, PanelShell, Stat } from './types';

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
    { id: 'filament-theme', href: '/vendor/panel/theme.css?v=19' },
];

function mountFilamentAssets() {
    document.documentElement.classList.add('fi');
    for (const asset of assets) {
        const existing = document.getElementById(asset.id) as HTMLLinkElement | null;
        if (existing) {
            if (existing.getAttribute('href') !== asset.href) {
                existing.href = asset.href;
            }
            continue;
        }
        const link = document.createElement('link');
        link.id = asset.id;
        link.rel = 'stylesheet';
        link.href = asset.href;
        document.head.appendChild(link);
    }
}

function useFilamentAssets() {
    useLayoutEffect(() => {
        mountFilamentAssets();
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
    revealable,
    type,
    inputRef,
    ...props
}: InputHTMLAttributes<HTMLInputElement> & {
    invalid?: boolean;
    prefix?: string;
    revealable?: boolean;
    inputRef?: Ref<HTMLInputElement>;
}) {
    const t = usePanelT();
    const [revealed, setRevealed] = useState(false);
    const resolvedType = revealable && type === 'password' ? (revealed ? 'text' : 'password') : type;

    return (
        <div className={`fi-fo-text-input fi-input-wrp${invalid ? ' fi-invalid' : ''}`}>
            {prefix ? (
                <div className="fi-input-wrp-prefix">
                    <span className="fi-input-wrp-label">{prefix}</span>
                </div>
            ) : null}
            <div className="fi-input-wrp-content-ctn">
                <input {...props} ref={inputRef} type={resolvedType} className="fi-input" />
            </div>
            {revealable && type === 'password' ? (
                <div className="fi-input-wrp-suffix">
                    <button
                        type="button"
                        className="fi-input-reveal-btn"
                        aria-label={revealed ? t('input.hide_value') : t('input.show_value')}
                        aria-pressed={revealed}
                        onClick={() => setRevealed((current) => !current)}
                    >
                        <Icon d={revealed ? icons.eyeSlash : icons.eye} className="fi-size-sm" />
                    </button>
                </div>
            ) : null}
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
    placeholder,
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
    const t = usePanelT();
    const resolvedPlaceholder = placeholder ?? t('select.placeholder');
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
                            {multiple ? <span className="fi-sr-only">{summary || resolvedPlaceholder}</span> : null}
                            {multiple ? null : (
                                <span className="fi-select-input-value-ctn">
                                    {summary ? (
                                        <span className="fi-select-input-value-label">{summary}</span>
                                    ) : (
                                        <span className="fi-select-input-placeholder">{resolvedPlaceholder}</span>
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
                                                        aria-label={t('select.remove_item', { label: option.label })}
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
                                    <span className="fi-select-input-placeholder">{resolvedPlaceholder}</span>
                                )}
                            </div>
                        ) : null}
                        {!multiple && summary ? (
                            <button
                                type="button"
                                className="fi-select-input-value-remove-btn"
                                aria-label={t('select.clear')}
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
                                            placeholder={t('select.search_placeholder')}
                                            aria-label={t('select.search_aria')}
                                            value={query}
                                            onChange={(event) => setQuery(event.target.value)}
                                        />
                                    </div>
                                ) : null}
                                {loading ? (
                                    <div className="fi-select-input-message">{t('select.loading')}</div>
                                ) : visible.length === 0 ? (
                                    <div className="fi-select-input-message">
                                        {query ? t('select.no_matches') : t('select.no_options')}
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
    disabled = false,
}: {
    checked: boolean;
    onChange: (checked: boolean) => void;
    label: string;
    disabled?: boolean;
}) {
    return (
        <button
            type="button"
            role="switch"
            aria-checked={checked}
            aria-label={label}
            disabled={disabled}
            onClick={() => {
                if (!disabled) {
                    onChange(!checked);
                }
            }}
            className={`${
                checked
                    ? 'fi-toggle fi-toggle-on fi-color fi-color-primary fi-bg-color-500 fi-text-color-500 dark:fi-bg-color-400'
                    : 'fi-toggle fi-toggle-off'
            }${disabled ? ' cursor-not-allowed opacity-50' : ''}`}
        >
            <span />
        </button>
    );
}

export function Button({
    color = 'primary',
    size = 'md',
    outlined = false,
    loading = false,
    icon,
    className = '',
    disabled,
    children,
    ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
    color?: keyof typeof buttonClass;
    size?: 'sm' | 'md';
    outlined?: boolean;
    loading?: boolean;
    icon?: string;
}) {
    const base = outlined
        ? `fi-btn fi-size-${size} fi-outlined${color !== 'gray' ? ` fi-color fi-color-${color} fi-text-color-600 dark:fi-text-color-400` : ''}`
        : size === 'sm'
          ? buttonClass[color].replace('fi-size-md', 'fi-size-sm')
          : buttonClass[color];

    return (
        <button {...props} disabled={disabled || loading} className={`${base} ${className}`.trim()}>
            {loading ? (
                <span className="fi-spinner" aria-hidden />
            ) : icon ? (
                <Icon d={iconFor(icon)} className="fi-size-sm" />
            ) : null}
            {children}
        </button>
    );
}

export type BadgeColor = 'success' | 'danger' | 'warning' | 'info' | 'primary' | 'gray';

export function Badge({
    color = 'gray',
    dot = false,
    icon,
    children,
}: {
    color?: BadgeColor;
    dot?: boolean;
    icon?: string;
    children: ReactNode;
}) {
    const classes =
        color === 'gray'
            ? 'fi-badge fi-size-sm'
            : `fi-badge fi-size-sm fi-color fi-color-${color} fi-text-color-700 dark:fi-text-color-400`;
    const dotClass =
        color === 'success' || color === 'danger' || color === 'warning'
            ? `fi-status-dot fi-status-dot-${color}`
            : 'fi-status-dot';

    return (
        <span className={classes}>
            {dot ? <span className={dotClass} aria-hidden /> : null}
            {icon ? <Icon d={iconFor(icon)} className="fi-size-sm" /> : null}
            <span className="fi-badge-label-ctn">
                <span className="fi-badge-label">{children}</span>
            </span>
        </span>
    );
}

export function BotStateBadge({ enabled }: { enabled: boolean }) {
    const t = usePanelT();
    return (
        <Badge color={enabled ? 'success' : 'gray'} dot>
            {enabled ? t('state.enabled') : t('state.disabled')}
        </Badge>
    );
}

export function WebhookBadge({ status }: { status: string }) {
    const t = usePanelT();
    switch (status) {
        case 'ok':
            return (
                <Badge color="success" icon="checkCircle">
                    {t('status.ok')}
                </Badge>
            );
        case 'connected':
            return (
                <Badge color="success" icon="checkCircle">
                    {t('status.connected')}
                </Badge>
            );
        case 'ready':
            return (
                <Badge color="info" icon="clock">
                    {t('status.ready')}
                </Badge>
            );
        case 'connecting':
            return (
                <Badge color="warning" icon="clock">
                    {t('status.connecting')}
                </Badge>
            );
        case 'pending':
            return (
                <Badge color="warning" icon="clock">
                    {t('status.pending')}
                </Badge>
            );
        case 'failed':
            return (
                <Badge color="danger" icon="xCircle">
                    {t('status.failed')}
                </Badge>
            );
        case 'revoked':
        case 'reauth_required':
        case 'auth_required':
            return (
                <Badge color="danger" icon="exclamationTriangle">
                    {t('status.reauth_required')}
                </Badge>
            );
        case 'disconnected':
            return <Badge color="gray">{t('status.disconnected')}</Badge>;
        case 'removed':
            return <Badge color="gray">{t('status.removed')}</Badge>;
        default:
            return <Badge color="gray">{status || t('status.unknown')}</Badge>;
    }
}

export function Callout({
    color = 'info',
    title,
    description,
    actions,
}: {
    color?: 'danger' | 'warning' | 'info' | 'success';
    title: string;
    description?: string;
    actions?: ReactNode;
}) {
    const iconName =
        color === 'danger'
            ? icons.xCircle
            : color === 'warning'
              ? icons.exclamationTriangle
              : color === 'success'
                ? icons.checkCircle
                : icons.informationCircle;

    return (
        <div
            className={`fi-callout fi-color fi-color-${color}`}
            role={color === 'danger' || color === 'warning' ? 'alert' : 'status'}
        >
            <span className={`fi-callout-icon fi-color fi-color-${color}`}>
                <Icon d={iconName} className="fi-size-lg" />
            </span>
            <div className="fi-callout-main">
                <div className="fi-callout-text">
                    <h4 className="fi-callout-heading">{title}</h4>
                    {description ? <p className="fi-callout-description">{description}</p> : null}
                </div>
                {actions ? <div className="fi-callout-footer">{actions}</div> : null}
            </div>
        </div>
    );
}

export function EmptyState({
    icon = 'folder',
    heading,
    description,
    action,
    contained = false,
}: {
    icon?: string;
    heading: string;
    description?: string;
    action?: ReactNode;
    contained?: boolean;
}) {
    return (
        <div className={`fi-empty-state${contained ? '' : ' fi-empty-state-not-contained fi-table-empty'}`}>
            <div className="fi-empty-state-content">
                <div className="fi-empty-state-icon-bg">
                    <Icon d={iconFor(icon)} className="fi-size-lg" />
                </div>
                <div className="fi-empty-state-text-ctn">
                    <h3 className="fi-empty-state-heading">{heading}</h3>
                    {description ? <p className="fi-empty-state-description">{description}</p> : null}
                </div>
                {action ? <div className="fi-empty-state-footer mt-5">{action}</div> : null}
            </div>
        </div>
    );
}

export function CopyButton({ value, label }: { value: string; label?: string }) {
    const t = usePanelT();
    const resolvedLabel = label ?? t('copy.copy');
    const [copied, setCopied] = useState(false);

    useEffect(() => {
        if (!copied) {
            return;
        }
        const timer = window.setTimeout(() => setCopied(false), 1800);
        return () => window.clearTimeout(timer);
    }, [copied]);

    function copy() {
        if (navigator.clipboard?.writeText) {
            void navigator.clipboard.writeText(value).then(() => setCopied(true));
            return;
        }
        const area = document.createElement('textarea');
        area.value = value;
        area.style.position = 'fixed';
        area.style.opacity = '0';
        document.body.appendChild(area);
        area.select();
        document.execCommand('copy');
        document.body.removeChild(area);
        setCopied(true);
    }

    return (
        <button
            type="button"
            className={`fi-copy-btn${copied ? ' fi-copied' : ''}`}
            aria-label={copied ? t('copy.copied') : resolvedLabel}
            title={copied ? t('copy.copied') : resolvedLabel}
            onClick={copy}
        >
            <Icon d={copied ? icons.check : icons.copy} className="fi-size-sm" />
            <span>{copied ? t('copy.copied') : t('copy.copy')}</span>
        </button>
    );
}

export function DescriptionList({ children }: { children: ReactNode }) {
    return <dl className="fi-dl">{children}</dl>;
}

export function DescriptionRow({ label, children }: { label: string; children: ReactNode }) {
    return (
        <div className="fi-dl-row">
            <dt className="fi-dl-label">{label}</dt>
            <dd className="fi-dl-value">{children}</dd>
        </div>
    );
}

export function Field({
    label,
    required,
    htmlFor,
    hint,
    error,
    children,
}: {
    label: string;
    required?: boolean;
    htmlFor?: string;
    hint?: string;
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
                {hint ? <p className="fi-fo-field-wrp-helper-text">{hint}</p> : null}
                <FieldError message={error} />
            </div>
        </div>
    );
}

export function FieldError({ message }: { message?: string }) {
    const { locale } = useI18n();
    const resolved = translateFieldError(locale, message);
    if (!resolved) {
        return null;
    }

    return <p className="fi-fo-field-wrp-error-message">{resolved}</p>;
}

export function LoginCard({ panel }: { panel: PanelShell }) {
    const t = usePanelT();
    const { mode, setMode } = useTheme();
    useFilamentAssets();

    return (
        <div className="fi-body">
            <div className="fi-simple-layout">
                <div className="fi-simple-layout-header">
                    <LanguageSwitcher />
                    <ThemeSwitcher mode={mode} setMode={setMode} />
                </div>
                <div className="fi-simple-main-ctn">
                    <main className="fi-simple-main fi-width-lg">
                        <div className="fi-simple-page">
                            <div className="fi-simple-page-content">
                                <header className="fi-simple-header">
                                    <div className="flex justify-center">
                                        <img
                                            alt={panel.brand}
                                            src="/vendor/panel/logo-dark.svg?v=2"
                                            className="fi-logo fi-logo-light"
                                            style={{ height: '1.75rem' }}
                                        />
                                        <img
                                            alt=""
                                            src="/vendor/panel/logo-primary.svg?v=2"
                                            className="fi-logo fi-logo-dark"
                                            style={{ height: '1.75rem' }}
                                        />
                                    </div>
                                    <h1 className="fi-simple-header-heading">{t('login.title')}</h1>
                                    <p className="fi-simple-header-subheading">{t('login.subtitle')}</p>
                                </header>
                                <Form action={panelURL(panel.path, 'login')} method="post" className="fi-sc-form">
                                    {({ errors, processing }) => (
                                        <>
                                            <Field
                                                label={t('login.email')}
                                                htmlFor="email"
                                                required
                                                error={errors.email}
                                            >
                                                <TextInput
                                                    id="email"
                                                    type="email"
                                                    name="email"
                                                    autoComplete="username"
                                                    autoFocus
                                                    required
                                                    placeholder="you@example.com"
                                                    invalid={Boolean(errors.email)}
                                                />
                                            </Field>
                                            <Field
                                                label={t('login.password')}
                                                htmlFor="password"
                                                required
                                                error={errors.password}
                                            >
                                                <TextInput
                                                    id="password"
                                                    type="password"
                                                    name="password"
                                                    autoComplete="current-password"
                                                    required
                                                    revealable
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
                                                    <span className="fi-fo-field-label-content">
                                                        {t('login.remember')}
                                                    </span>
                                                </label>
                                            </div>
                                            <Button
                                                type="submit"
                                                loading={processing}
                                                className="w-full justify-center"
                                            >
                                                {processing ? t('login.signing_in') : t('login.submit')}
                                            </Button>
                                        </>
                                    )}
                                </Form>
                            </div>
                        </div>
                    </main>
                </div>
            </div>
            <FlashNotifications />
        </div>
    );
}

const notificationIcons: Record<string, string> = {
    success: icons.checkCircle,
    danger: icons.xCircle,
    warning: icons.exclamationTriangle,
    info: icons.informationCircle,
};

function NotificationCard({ notification, onDismiss }: { notification: Notification; onDismiss: () => void }) {
    const t = usePanelT();
    const [paused, setPaused] = useState(false);
    const status = notification.status in notificationIcons ? notification.status : 'info';

    useEffect(() => {
        if (status === 'danger' || paused) {
            return;
        }
        const timer = window.setTimeout(onDismiss, 6000);
        return () => window.clearTimeout(timer);
    }, [status, paused, onDismiss]);

    return (
        <div
            className={`fi-no-notification fi-no-visible fi-color fi-color-${status}`}
            role={status === 'danger' ? 'alert' : 'status'}
            aria-live={status === 'danger' ? 'assertive' : 'polite'}
            onMouseEnter={() => setPaused(true)}
            onMouseLeave={() => setPaused(false)}
        >
            <span className={`fi-no-notification-icon fi-color fi-color-${status}`}>
                <Icon d={notificationIcons[status]} className="fi-size-lg" />
            </span>
            <div className="fi-no-notification-main">
                <div className="fi-no-notification-text">
                    <p className="fi-no-notification-title">{notification.title}</p>
                    {notification.body ? <p className="fi-no-notification-body">{notification.body}</p> : null}
                </div>
            </div>
            <button
                type="button"
                className="fi-icon-btn fi-size-sm"
                aria-label={t('notification.dismiss')}
                onClick={onDismiss}
            >
                <Icon d={icons.x} className="fi-size-sm" />
            </button>
        </div>
    );
}

function AccountSwitcher({ panel, url, onNavigate }: { panel: PanelShell; url: string; onNavigate: () => void }) {
    const t = usePanelT();
    const [open, setOpen] = useState(false);
    const root = useRef<HTMLDivElement>(null);
    const accounts = panel.accounts ?? [];
    const selectedId = panel.current_account_id ?? 0;
    const current = selectedId ? accounts.find((account) => account.id === selectedId) : undefined;

    useEffect(() => {
        if (!open) {
            return;
        }
        function handlePointer(event: MouseEvent) {
            if (!root.current?.contains(event.target as Node)) {
                setOpen(false);
            }
        }
        function handleKey(event: KeyboardEvent) {
            if (event.key === 'Escape') {
                setOpen(false);
            }
        }
        document.addEventListener('mousedown', handlePointer);
        document.addEventListener('keydown', handleKey);
        return () => {
            document.removeEventListener('mousedown', handlePointer);
            document.removeEventListener('keydown', handleKey);
        };
    }, [open]);

    if (accounts.length === 0) {
        return null;
    }

    const base = panel.path === '/' ? '' : panel.path;
    const segment = base && url.startsWith(base + '/') ? url.slice(base.length + 1) : url.replace(/^\//, '');
    const scopedPages = ['account_overview', 'account_targets', 'account_members', 'account_settings'];
    const targetSegment = (kind: string) => {
        if (segment === 'account_members' && kind !== 'bot') {
            return 'account_overview';
        }
        if (scopedPages.includes(segment) || segment.startsWith('plugin_')) {
            return segment;
        }
        return 'account_overview';
    };
    const accountURL = (id: number, kind: string) => `${base}/${targetSegment(kind)}?account=${id}`;
    const displayLabel = (acc: { username: string; display_name?: string; kind: string }) =>
        acc.username ? `@${acc.username}` : acc.display_name || acc.kind;

    const choose = () => {
        setOpen(false);
        onNavigate();
    };

    return (
        <div className="fi-bot-switcher" ref={root}>
            <button
                type="button"
                className="fi-btn fi-size-md fi-bot-switcher-trigger"
                aria-haspopup="listbox"
                aria-expanded={open}
                onClick={() => setOpen((value) => !value)}
            >
                <span className="inline-flex min-w-0 items-center gap-2 overflow-hidden">
                    {current ? (
                        <>
                            <span
                                className={`fi-status-dot${current.enabled ? ' fi-status-dot-success' : ''}`}
                                aria-hidden
                            />
                            <span className="truncate font-medium">{displayLabel(current)}</span>
                        </>
                    ) : (
                        <>
                            <Icon d={icons.paperAirplane} className="fi-size-sm shrink-0 opacity-60" />
                            <span className="truncate text-gray-500 dark:text-gray-400">
                                {t('switcher.placeholder')}
                            </span>
                        </>
                    )}
                </span>
                <Icon d={open ? icons.chevronUp : icons.chevronDown} className="fi-size-sm shrink-0 opacity-70" />
            </button>
            {open ? (
                <div className="fi-dropdown-panel fi-bot-switcher-panel" role="listbox" aria-label={t('switcher.aria')}>
                    <ul className="fi-dropdown-list">
                        {accounts.map((account) => {
                            const active = account.id === selectedId;
                            return (
                                <li key={account.id} role="option" aria-selected={active}>
                                    <Link
                                        href={accountURL(account.id, account.kind)}
                                        className={`fi-dropdown-list-item${active ? ' fi-selected' : ''}`}
                                        onClick={choose}
                                    >
                                        <span
                                            className={`fi-status-dot${account.enabled ? ' fi-status-dot-success' : ''}`}
                                            aria-hidden
                                        />
                                        <span className="fi-dropdown-list-item-label min-w-0 flex-1 truncate">
                                            {displayLabel(account)}
                                        </span>
                                        <span className="text-[11px] font-medium uppercase tracking-wide text-gray-400 dark:text-gray-500">
                                            {account.platform === 'wechat_oa'
                                                ? t('switcher.wechat_oa')
                                                : account.platform === 'x'
                                                  ? t('switcher.x')
                                                  : account.platform === 'instagram'
                                                    ? t('switcher.instagram')
                                                    : account.kind === 'personal'
                                                      ? account.write_enabled
                                                          ? t('switcher.personal')
                                                          : t('switcher.read_only')
                                                      : t('switcher.bot')}
                                        </span>
                                        {active ? (
                                            <Icon
                                                d={icons.check}
                                                className="fi-size-sm shrink-0 text-primary-600 dark:text-primary-400"
                                            />
                                        ) : null}
                                    </Link>
                                </li>
                            );
                        })}
                    </ul>
                    <ul className="fi-dropdown-list">
                        <li>
                            <Link
                                href={panelURL(panel.path, 'accounts')}
                                className="fi-dropdown-list-item"
                                onClick={choose}
                            >
                                <Icon d={icons.squares2x2} className="fi-size-sm" />
                                <span className="fi-dropdown-list-item-label">{t('switcher.all_accounts')}</span>
                            </Link>
                        </li>
                        <li>
                            <Link
                                href={`${panelURL(panel.path, 'accounts')}#register`}
                                className="fi-dropdown-list-item"
                                onClick={choose}
                            >
                                <Icon d={icons.plus} className="fi-size-sm" />
                                <span className="fi-dropdown-list-item-label">{t('switcher.register_bot')}</span>
                            </Link>
                        </li>
                    </ul>
                </div>
            ) : null}
        </div>
    );
}

function readFlashNotification(flash: Record<string, unknown>): Notification | null {
    const raw = flash.notification as Partial<Notification> | undefined;
    if (raw && typeof raw.title === 'string' && raw.title !== '') {
        return {
            status: typeof raw.status === 'string' ? raw.status : 'info',
            title: raw.title,
            body: typeof raw.body === 'string' ? raw.body : undefined,
        };
    }
    const toast = flash.toast;
    return typeof toast === 'string' && toast !== '' ? { status: 'success', title: toast } : null;
}

function FlashNotifications() {
    const page = usePage();
    const [activeToast, setActiveToast] = useState<{ id: number; notification: Notification } | null>(() => {
        const initial = readFlashNotification(page.flash);
        return initial ? { id: 1, notification: initial } : null;
    });
    const toastSeq = useRef(1);
    const lastFlashRef = useRef<Record<string, unknown>>(page.flash);

    useEffect(() => {
        if (page.flash === lastFlashRef.current) {
            return;
        }
        lastFlashRef.current = page.flash;
        const incoming = readFlashNotification(page.flash);
        if (incoming) {
            toastSeq.current += 1;
            setActiveToast({ id: toastSeq.current, notification: incoming });
        }
    }, [page.flash]);

    if (!activeToast) {
        return null;
    }

    return (
        <div className="fi-no fi-align-end fi-vertical-align-start">
            <NotificationCard
                key={activeToast.id}
                notification={activeToast.notification}
                onDismiss={() => setActiveToast(null)}
            />
        </div>
    );
}

export function Shell({ children }: { children: ReactNode }) {
    const t = usePanelT();
    const page = usePage<{ panel: PanelShell }>();
    const panel = page.props.panel;

    const [open, setOpen] = useState(true);
    const [collapsed, setCollapsed] = useState<string[]>([]);
    const { mode, setMode } = useTheme();
    const url = page.url.split('?')[0] ?? '';
    useFilamentAssets();

    useLayoutEffect(() => {
        const media = window.matchMedia('(min-width: 64rem)');
        const syncSidebar = () => setOpen(media.matches);
        syncSidebar();
        media.addEventListener('change', syncSidebar);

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

        return () => media.removeEventListener('change', syncSidebar);
    }, []);

    return (
        <div className="fi-body fi-body-has-navigation">
            {open ? <div className="fi-sidebar-close-overlay" onClick={() => setOpen(false)} /> : null}
            {open ? null : (
                <div className="fi-layout-sidebar-toggle-btn-ctn lg:fi-hidden">
                    <button
                        type="button"
                        className="fi-icon-btn fi-layout-sidebar-toggle-btn"
                        aria-label={t('shell.open_sidebar')}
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
                                <Link href={panel.path} aria-label={panel.brand} onClick={() => closeOnMobile(setOpen)}>
                                    <img
                                        alt=""
                                        src="/vendor/panel/logo-dark.svg?v=2"
                                        className="fi-logo fi-logo-light"
                                        style={{ height: '1.5rem' }}
                                    />
                                    <img
                                        alt=""
                                        src="/vendor/panel/logo-primary.svg?v=2"
                                        className="fi-logo fi-logo-dark"
                                        style={{ height: '1.5rem' }}
                                    />
                                </Link>
                            </div>
                        </header>
                        <div className="fi-sidebar-header-controls">
                            <div className="fi-global-search-ctn">
                                <GlobalSearch path={panel.path} onNavigate={() => closeOnMobile(setOpen)} />
                            </div>
                            {panel.accounts && panel.accounts.length > 0 ? (
                                <AccountSwitcher panel={panel} url={url} onNavigate={() => closeOnMobile(setOpen)} />
                            ) : null}
                        </div>
                    </div>
                    <nav className="fi-sidebar-nav" aria-label={t('shell.navigation')}>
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
                                                aria-expanded={!collapsed.includes(group.group)}
                                            >
                                                <Icon d={icons.chevronUp} className="fi-size-md" />
                                            </button>
                                        </div>
                                    ) : null}
                                    {group.group && collapsed.includes(group.group) ? null : (
                                        <ul className="fi-sidebar-group-items">
                                            {group.items.map((item) => {
                                                const itemPath = item.href.split('?')[0] ?? item.href;
                                                const active = item.exact
                                                    ? url === itemPath
                                                    : url === itemPath || url.startsWith(`${itemPath}/`);
                                                return (
                                                    <NavItem
                                                        key={item.key}
                                                        href={item.href}
                                                        icon={item.icon || 'document'}
                                                        badge={item.badge}
                                                        active={active}
                                                        onClick={() => closeOnMobile(setOpen)}
                                                    >
                                                        {item.label}
                                                    </NavItem>
                                                );
                                            })}
                                        </ul>
                                    )}
                                </li>
                            ))}
                        </ul>
                    </nav>
                    <div className="fi-sidebar-footer">
                        <UserMenu panel={panel} mode={mode} setMode={setMode} />
                    </div>
                </aside>
                <div className="fi-main-ctn" style={{ display: 'flex', opacity: 1 }}>
                    <main id="fi-main-content" className="fi-main fi-width-7xl">
                        {children}
                    </main>
                </div>
            </div>
            <FlashNotifications />
        </div>
    );
}

function closeOnMobile(setOpen: (open: boolean) => void) {
    if (!window.matchMedia('(min-width: 64rem)').matches) {
        setOpen(false);
    }
}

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
                <Icon d={iconFor(icon)} className="fi-size-lg" />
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

function GlobalSearch({ path, onNavigate }: { path: string; onNavigate: () => void }) {
    const t = usePanelT();
    const root = useRef<HTMLDivElement>(null);
    const input = useRef<HTMLInputElement>(null);
    const [term, setTerm] = useState('');
    const [open, setOpen] = useState(false);
    const [loading, setLoading] = useState(false);
    const [searched, setSearched] = useState(false);
    const [hits, setHits] = useState<{ title: string; detail: string; href: string }[]>([]);
    const [shortcut, setShortcut] = useState('Ctrl+K');

    useEffect(() => {
        if (typeof navigator !== 'undefined' && /mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent)) {
            setShortcut('⌘K');
        }
    }, []);

    useEffect(() => {
        function handleKey(event: KeyboardEvent) {
            if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
                event.preventDefault();
                input.current?.focus();
                setOpen(true);
            } else if (event.key === 'Escape' || event.key === 'Esc' || event.code === 'Escape') {
                setOpen(false);
                if (document.activeElement === input.current) {
                    input.current?.blur();
                }
            }
        }
        function handleClickOutside(event: MouseEvent) {
            if (!root.current?.contains(event.target as Node)) {
                setOpen(false);
            }
        }
        window.addEventListener('keydown', handleKey, true);
        document.addEventListener('mousedown', handleClickOutside);
        return () => {
            window.removeEventListener('keydown', handleKey, true);
            document.removeEventListener('mousedown', handleClickOutside);
        };
    }, []);

    useEffect(() => {
        const trimmed = term.trim();
        if (trimmed.length < 2) {
            setHits([]);
            setLoading(false);
            setSearched(false);
            return;
        }
        setLoading(true);
        const controller = new AbortController();
        const timer = window.setTimeout(() => {
            void fetch(`${panelURL(path, 'search')}?q=${encodeURIComponent(trimmed)}`, {
                headers: { Accept: 'application/json' },
                signal: controller.signal,
            })
                .then((response) => response.json())
                .then((rows: { title: string; detail: string; href: string }[]) => {
                    setHits(Array.isArray(rows) ? rows : []);
                    setSearched(true);
                })
                .catch((error: unknown) => {
                    if (error instanceof DOMException && error.name === 'AbortError') {
                        return;
                    }
                    setHits([]);
                    setSearched(true);
                })
                .finally(() => setLoading(false));
        }, 200);
        return () => {
            window.clearTimeout(timer);
            controller.abort();
        };
    }, [path, term]);

    const showResults = open && term.trim().length >= 2 && (loading || searched);

    return (
        <div
            className="fi-global-search"
            ref={root}
            onBlur={(event) => {
                if (!root.current?.contains(event.relatedTarget as Node | null)) {
                    setOpen(false);
                }
            }}
        >
            <div className="fi-input-wrp">
                <div className="fi-input-wrp-prefix">
                    <Icon d={icons.search} />
                </div>
                <div className="fi-input-wrp-content-ctn">
                    <input
                        ref={input}
                        value={term}
                        onFocus={() => setOpen(true)}
                        onKeyDown={(event) => {
                            if (event.key === 'Escape' || event.key === 'Esc' || event.code === 'Escape') {
                                event.preventDefault();
                                setOpen(false);
                                event.currentTarget.blur();
                            }
                        }}
                        onChange={(event) => {
                            setTerm(event.target.value);
                            setOpen(true);
                        }}
                        className="fi-input"
                        placeholder={t('search.placeholder')}
                        aria-label={t('search.aria')}
                    />
                </div>
                <div className="fi-input-wrp-suffix">
                    {term ? (
                        <button
                            type="button"
                            className="fi-input-reveal-btn"
                            aria-label={t('search.clear')}
                            onClick={() => {
                                setTerm('');
                                setHits([]);
                                setSearched(false);
                                input.current?.focus();
                            }}
                        >
                            <Icon d={icons.x} className="fi-size-sm" />
                        </button>
                    ) : (
                        <kbd className="text-xs font-sans" style={{ color: 'var(--gray-400)' }}>
                            {shortcut}
                        </kbd>
                    )}
                </div>
            </div>
            {showResults ? (
                <div className="fi-global-search-results-ctn">
                    {loading && hits.length === 0 ? (
                        <div className="fi-global-search-empty">{t('search.searching')}</div>
                    ) : hits.length === 0 ? (
                        <div className="fi-global-search-empty">{t('search.empty', { term: term.trim() })}</div>
                    ) : (
                        <ul className="fi-dropdown-list">
                            {hits.map((hit) => (
                                <li key={hit.href}>
                                    <Link
                                        href={hit.href}
                                        className="fi-dropdown-list-item"
                                        onClick={() => {
                                            setTerm('');
                                            setOpen(false);
                                            onNavigate();
                                        }}
                                    >
                                        <span className="grid min-w-0 flex-1 text-start">
                                            <span className="fi-dropdown-list-item-label truncate">{hit.title}</span>
                                            {hit.detail ? (
                                                <span className="truncate text-xs text-gray-500 dark:text-gray-400">
                                                    {hit.detail}
                                                </span>
                                            ) : null}
                                        </span>
                                    </Link>
                                </li>
                            ))}
                        </ul>
                    )}
                </div>
            ) : null}
        </div>
    );
}

export type ThemeMode = 'light' | 'dark' | 'system';

function ThemeSwitcher({ mode, setMode }: { mode: ThemeMode; setMode: (mode: ThemeMode) => void }) {
    const t = usePanelT();
    return (
        <div className="fi-theme-switcher" role="group" aria-label={t('theme.group')}>
            <ThemeButton mode="light" current={mode} setMode={setMode} icon={icons.sun} label={t('theme.light')} />
            <ThemeButton mode="dark" current={mode} setMode={setMode} icon={icons.moon} label={t('theme.dark')} />
            <ThemeButton
                mode="system"
                current={mode}
                setMode={setMode}
                icon={icons.computer}
                label={t('theme.system')}
            />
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

export function LanguageSwitcher({ onSelect }: { onSelect?: () => void }) {
    const t = usePanelT();
    const { preference, switching, setPreference } = useI18n();
    const options: { value: LocalePreference; label: string; aria: string }[] = [
        { value: 'auto', label: t('locale.auto'), aria: t('locale.auto_aria') },
        { value: 'en', label: t('locale.en'), aria: t('locale.en_aria') },
        { value: 'zh-CN', label: t('locale.zh_cn'), aria: t('locale.zh_cn_aria') },
    ];

    return (
        <div className="fi-locale-switcher" role="group" aria-label={t('locale.group')}>
            {options.map((opt) => {
                const active = preference === opt.value;
                return (
                    <button
                        key={opt.value}
                        type="button"
                        disabled={switching}
                        className={`fi-locale-switcher-btn${active ? ' fi-active' : ''}`}
                        aria-label={opt.aria}
                        aria-checked={active}
                        role="menuitemradio"
                        onClick={() => {
                            if (active) {
                                onSelect?.();
                                return;
                            }
                            setPreference(opt.value, onSelect);
                        }}
                    >
                        {opt.label}
                    </button>
                );
            })}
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
    const t = usePanelT();
    const [open, setOpen] = useState(false);
    const menu = useRef<HTMLDivElement>(null);
    const name = panel.user?.name ?? panel.brand;
    const email = panel.user?.email;

    useEffect(() => {
        if (!open) {
            return;
        }
        function close(event: MouseEvent) {
            if (!menu.current?.contains(event.target as Node)) {
                setOpen(false);
            }
        }
        function onKey(event: KeyboardEvent) {
            if (event.key === 'Escape') {
                setOpen(false);
            }
        }
        document.addEventListener('mousedown', close);
        document.addEventListener('keydown', onKey);
        return () => {
            document.removeEventListener('mousedown', close);
            document.removeEventListener('keydown', onKey);
        };
    }, [open]);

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
                <span className="fi-user-menu-trigger-text truncate">{name}</span>
                <Icon d={icons.chevronUpSolid} className="fi-size-md shrink-0" filled />
            </button>
            {open ? (
                <div className="fi-dropdown-panel fi-user-menu-panel-up" role="menu">
                    <div className="fi-dropdown-header">
                        <Icon d={icons.userSolid} filled />
                        <div className="grid min-w-0">
                            <span className="truncate font-medium">{name}</span>
                            {email ? (
                                <span className="truncate text-xs font-normal text-gray-500 dark:text-gray-400">
                                    {email}
                                </span>
                            ) : null}
                        </div>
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
                    <div className="fi-dropdown-list" role="group">
                        <LanguageSwitcher onSelect={() => setOpen(false)} />
                    </div>
                    <div className="fi-dropdown-list">
                        <Link
                            href={panelURL(panel.path, 'user_settings')}
                            className="fi-dropdown-list-item"
                            onClick={() => setOpen(false)}
                        >
                            <Icon d={icons.cog} />
                            <span className="fi-dropdown-list-item-label">{t('user_menu.settings')}</span>
                        </Link>
                        <Form action={panel.logout} method="post">
                            {({ processing }) => (
                                <button type="submit" disabled={processing} className="fi-dropdown-list-item">
                                    <Icon d={icons.logout} />
                                    <span className="fi-dropdown-list-item-label">
                                        {processing ? t('user_menu.signing_out') : t('user_menu.sign_out')}
                                    </span>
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
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><rect width="64" height="64" rx="32" fill="#2563eb"/><text x="32" y="40" text-anchor="middle" fill="#fff" font-family="Albert Sans,sans-serif" font-weight="600" font-size="24">${initials}</text></svg>`;
    return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

const THEME_CHANGE_EVENT = 'filament:theme:change';

export function useTheme() {
    const [mode, setModeState] = useState<ThemeMode>('system');

    useLayoutEffect(() => {
        const readStored = () => {
            const stored = window.localStorage.getItem('filament:theme:mode');
            if (stored === 'light' || stored === 'dark' || stored === 'system') {
                setModeState(stored);
                return;
            }
            const legacy = window.localStorage.getItem('theme');
            if (legacy === 'light' || legacy === 'dark') {
                setModeState(legacy);
            }
        };
        readStored();

        const handleSync = (event: Event) => {
            const detail = (event as CustomEvent<ThemeMode>).detail;
            if (detail === 'light' || detail === 'dark' || detail === 'system') {
                setModeState(detail);
            }
        };
        window.addEventListener(THEME_CHANGE_EVENT, handleSync);
        return () => window.removeEventListener(THEME_CHANGE_EVENT, handleSync);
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
        };
    }, [mode]);

    function setMode(next: ThemeMode) {
        setModeState(next);
        window.localStorage.setItem('filament:theme:mode', next);
        window.dispatchEvent(new CustomEvent<ThemeMode>(THEME_CHANGE_EVENT, { detail: next }));
    }

    return { mode, setMode };
}

export function Section({
    title,
    description,
    icon,
    actions,
    flush = false,
    children,
}: {
    title?: string;
    description?: string;
    icon?: string;
    actions?: ReactNode;
    flush?: boolean;
    children: ReactNode;
}) {
    const hasHeader = Boolean(title || description || actions);

    return (
        <section
            className={`fi-section${hasHeader ? ' fi-section-has-header' : ''}${flush ? ' fi-section-flush' : ''}`}
        >
            {hasHeader ? (
                <header className="fi-section-header">
                    {icon ? <Icon d={iconFor(icon)} className="fi-size-lg text-gray-400 dark:text-gray-500" /> : null}
                    <div className="fi-section-header-text-ctn">
                        {title ? <h3 className="fi-section-header-heading">{title}</h3> : null}
                        {description ? <p className="fi-section-header-description">{description}</p> : null}
                    </div>
                    {actions ? <div className="fi-section-header-after-ctn">{actions}</div> : null}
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
    subheading,
    badge,
    actions,
    widgets,
    children,
}: {
    title: string;
    subheading?: ReactNode;
    badge?: ReactNode;
    actions?: ReactNode;
    widgets?: ReactNode;
    children: ReactNode;
}) {
    return (
        <div className="fi-page">
            <div className="fi-page-header-main-ctn">
                <header className="fi-header">
                    <div>
                        <div className="fi-header-heading-row">
                            <h1 className="fi-header-heading">{title}</h1>
                            {badge}
                        </div>
                        {subheading ? <p className="fi-header-subheading">{subheading}</p> : null}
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
    const min = Math.min(...values);
    const max = Math.max(...values);
    const span = max - min || 1;
    const points = values.map((value, index) => {
        const x = (index / (values.length - 1)) * 100;
        const y = 28 - ((value - min) / span) * 24;
        return `${x.toFixed(2)},${y.toFixed(2)}`;
    });
    const area = `0,30 ${points.join(' ')} 100,30`;

    return (
        <div className={`fi-wi-stats-overview-stat-chart${color ? ` fi-color fi-color-${color}` : ''}`}>
            <svg viewBox="0 0 100 30" preserveAspectRatio="none" className="h-full w-full" aria-hidden>
                <polygon points={area} fill="currentColor" fillOpacity={0.12} />
                <polyline
                    points={points.join(' ')}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth={2}
                    vectorEffect="non-scaling-stroke"
                />
            </svg>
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
    icon,
    color = 'primary',
    body,
    onClose,
    children,
}: {
    title: string;
    description?: string;
    icon?: string;
    color?: 'danger' | 'primary' | 'warning';
    body?: ReactNode;
    onClose: () => void;
    children: ReactNode;
}) {
    const t = usePanelT();
    const headingId = useId();

    useEffect(() => {
        function handleKey(event: KeyboardEvent) {
            if (event.key === 'Escape') {
                onClose();
            }
        }
        const previousOverflow = document.body.style.overflow;
        document.body.style.overflow = 'hidden';
        document.addEventListener('keydown', handleKey);
        return () => {
            document.body.style.overflow = previousOverflow;
            document.removeEventListener('keydown', handleKey);
        };
    }, [onClose]);

    const hasContent = Boolean(body);

    return (
        <div className="fi-modal fi-align-start" role="dialog" aria-modal="true" aria-labelledby={headingId}>
            <div className="fi-modal-close-overlay" aria-hidden="true" onClick={onClose} />
            <div className="fi-modal-window-ctn">
                <div
                    className={`fi-modal-window fi-width-md fi-modal-window-has-close-btn fi-modal-window-has-footer${hasContent ? ' fi-modal-window-has-content' : ''}${icon ? ' fi-modal-window-has-icon' : ''}`}
                >
                    <button
                        type="button"
                        className="fi-icon-btn fi-modal-close-btn"
                        aria-label={t('modal.close')}
                        onClick={onClose}
                    >
                        <Icon d={icons.x} className="fi-size-md" />
                    </button>
                    <div className="fi-modal-header">
                        {icon ? (
                            <div className="fi-modal-icon-ctn" style={{ marginBottom: 0 }}>
                                <div className={`fi-modal-icon-bg fi-color fi-color-${color}`}>
                                    <Icon d={iconFor(icon)} className="fi-size-lg" />
                                </div>
                            </div>
                        ) : null}
                        <div className="min-w-0 flex-1">
                            <h2 id={headingId} className="fi-modal-heading">
                                {title}
                            </h2>
                            {description ? <p className="fi-modal-description">{description}</p> : null}
                        </div>
                    </div>
                    {hasContent ? <div className="fi-modal-content">{body}</div> : null}
                    <div className="fi-modal-footer fi-align-end">
                        <div className="fi-modal-footer-actions">{children}</div>
                    </div>
                </div>
            </div>
        </div>
    );
}
