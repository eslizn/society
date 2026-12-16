import type { FormEvent, KeyboardEvent } from 'react';
import { useState } from 'react';
import { Link, router } from '@inertiajs/react';

import { Icon, iconFor, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    Button,
    Callout,
    EmptyState,
    Field,
    Page,
    Section,
    Shell,
    TextArea,
    TextInput,
    Toggle,
    buttonClass,
    panelURL,
} from '../../../../panel/resources/js/ui';
import type {
    AccountContext,
    FormSchema,
    SchemaCondition,
    SchemaField,
    SchemaOption,
    SupportReport,
} from '../../components/panelHelpers';
import { ChatTypeBadge, RoleBadge, SupportLevelBadge } from '../../components/panelHelpers';
import { useI18n, useT } from '../../i18n';

interface TargetRef {
    id: number;
    telegram_chat_id: string;
    chat_type: string;
    label: string;
    managed: boolean;
    role: string;
}

interface PluginTargetSummary {
    target_id: number;
    telegram_chat_id: string;
    chat_type: string;
    label: string;
    managed: boolean;
    role: string;
    mode: string;
    enabled: boolean;
    support: SupportReport;
    href: string;
}

interface PluginPageMeta {
    key: string;
    label: string;
    description: string;
    icon: string;
    scopes: string[];
    supports_account: boolean;
    support: SupportReport;
    mode: string;
    enabled: boolean;
    updated_at: string;
}

interface Props {
    panel: PanelShell;
    account: AccountContext;
    target: TargetRef | null;
    plugin: PluginPageMeta;
    schema: FormSchema;
    values: Record<string, unknown>;
    targets: PluginTargetSummary[];
}

function scalarToString(value: unknown): string {
    if (value === null || value === undefined) {
        return '';
    }
    if (typeof value === 'string') {
        return value;
    }
    if (typeof value === 'number' || typeof value === 'boolean') {
        return String(value);
    }
    return JSON.stringify(value);
}

function valuesEqual(a: unknown, b: unknown): boolean {
    if (a === b) {
        return true;
    }
    if (typeof a === 'number' && typeof b === 'number') {
        return a === b;
    }
    if (typeof a === 'boolean' && typeof b === 'boolean') {
        return a === b;
    }
    return scalarToString(a) === scalarToString(b);
}

function isFieldVisible(condition: SchemaCondition | undefined, scopeValues: Record<string, unknown>): boolean {
    if (!condition) {
        return true;
    }
    const current = scopeValues[condition.field];
    if (condition.in && condition.in.length > 0) {
        return condition.in.some((item) => valuesEqual(current, item));
    }
    return valuesEqual(current, condition.equals);
}

function defaultForField(field: SchemaField): unknown {
    if (field.default !== undefined && field.default !== null) {
        return JSON.parse(JSON.stringify(field.default)) as unknown;
    }
    switch (field.type) {
        case 'toggle':
            return false;
        case 'number':
            return field.min ?? 0;
        case 'multi_select':
        case 'checkbox_cards':
        case 'tags':
            return [];
        case 'repeater':
            return [];
        default:
            return '';
    }
}

function buildEmptyRepeaterItem(itemFields: SchemaField[] = []): Record<string, unknown> {
    const out: Record<string, unknown> = {};
    for (const field of itemFields) {
        out[field.key] = defaultForField(field);
    }
    return out;
}

function asStringArray(value: unknown): string[] {
    if (!Array.isArray(value)) {
        return [];
    }
    return value.map((item) => String(item));
}

function asRepeaterItems(value: unknown): Record<string, unknown>[] {
    if (!Array.isArray(value)) {
        return [];
    }
    return value.map((item) =>
        item && typeof item === 'object' && !Array.isArray(item) ? (item as Record<string, unknown>) : {},
    );
}

function DisabledReasonNote({ reason }: { reason?: string }) {
    if (!reason) {
        return null;
    }
    return (
        <p className="mt-1.5 inline-flex items-start gap-1.5 text-xs text-amber-700 dark:text-amber-400">
            <Icon d={icons.exclamationTriangle} className="fi-size-sm mt-0.5 shrink-0" />
            <span>{reason}</span>
        </p>
    );
}

function OptionLimitationsNote({ options }: { options?: SchemaOption[] }) {
    const blocked = (options ?? []).filter((opt) => opt.disabled && opt.disabled_reason);
    if (blocked.length === 0) {
        return null;
    }
    return (
        <ul className="mt-1.5 grid gap-1 text-xs text-gray-500 dark:text-gray-400">
            {blocked.map((opt) => (
                <li key={opt.value} className="inline-flex items-start gap-1.5">
                    <Icon
                        d={icons.informationCircle}
                        className="fi-size-sm mt-0.5 shrink-0 text-amber-600 dark:text-amber-400"
                    />
                    <span>
                        <strong className="font-medium text-gray-700 dark:text-gray-300">{opt.label}:</strong>{' '}
                        {opt.disabled_reason}
                    </span>
                </li>
            ))}
        </ul>
    );
}

function TagsInput({
    id,
    value,
    onChange,
    placeholder,
    disabled,
}: {
    id: string;
    value: string[];
    onChange: (next: string[]) => void;
    placeholder?: string;
    disabled: boolean;
}) {
    const t = useT();
    const [draft, setDraft] = useState('');

    function addTag() {
        const trimmed = draft.trim();
        if (!trimmed) {
            return;
        }
        if (!value.includes(trimmed)) {
            onChange([...value, trimmed]);
        }
        setDraft('');
    }

    function handleKeyDown(event: KeyboardEvent<HTMLInputElement>) {
        if (event.key === 'Enter' || event.key === ',') {
            event.preventDefault();
            addTag();
        }
    }

    function removeTag(tag: string) {
        onChange(value.filter((item) => item !== tag));
    }

    return (
        <div className="grid gap-2">
            {value.length > 0 ? (
                <div className="flex flex-wrap gap-1.5">
                    {value.map((tag) => (
                        <span
                            key={tag}
                            className="inline-flex items-center gap-1 rounded-md border border-gray-200 bg-gray-50 px-2 py-0.5 text-xs font-medium text-gray-800 dark:border-white/10 dark:bg-white/5 dark:text-gray-200"
                        >
                            <span>{tag}</span>
                            {!disabled ? (
                                <button
                                    type="button"
                                    aria-label={t('plugin.remove_tag', { tag })}
                                    onClick={() => removeTag(tag)}
                                    className="text-gray-400 hover:text-red-600 dark:hover:text-red-400"
                                >
                                    <Icon d={icons.x} className="fi-size-sm" />
                                </button>
                            ) : null}
                        </span>
                    ))}
                </div>
            ) : null}
            <div className="flex items-center gap-2">
                <div className="min-w-0 flex-1">
                    <TextInput
                        id={id}
                        value={draft}
                        disabled={disabled}
                        placeholder={placeholder || t('plugin.tag_placeholder')}
                        onChange={(event) => setDraft(event.target.value)}
                        onKeyDown={handleKeyDown}
                    />
                </div>
                <Button color="gray" size="sm" type="button" disabled={disabled || !draft.trim()} onClick={addTag}>
                    {t('common.add')}
                </Button>
            </div>
        </div>
    );
}

function DynamicField({
    field,
    idPrefix,
    value,
    onChange,
    formLocked,
}: {
    field: SchemaField;
    idPrefix: string;
    value: unknown;
    onChange: (next: unknown) => void;
    formLocked: boolean;
}) {
    const t = useT();
    const { locale } = useI18n();
    const id = `${idPrefix}-${field.key}`;
    const disabled = Boolean(field.disabled) || formLocked;
    const options = field.options ?? [];

    switch (field.type) {
        case 'toggle': {
            const checked = Boolean(value);
            return (
                <Field label={field.label} htmlFor={id} required={field.required}>
                    <div className="flex items-start gap-3">
                        <Toggle checked={checked} disabled={disabled} label={field.label} onChange={onChange} />
                        <div className="grid gap-0.5">
                            <span className="text-sm font-medium text-gray-900 dark:text-white">
                                {checked ? t('common.enabled') : t('common.disabled')}
                            </span>
                            {field.description ? (
                                <span className="text-xs text-gray-500 dark:text-gray-400">{field.description}</span>
                            ) : null}
                            <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                        </div>
                    </div>
                </Field>
            );
        }

        case 'text':
            return (
                <Field label={field.label} htmlFor={id} required={field.required} hint={field.description}>
                    <TextInput
                        id={id}
                        value={scalarToString(value)}
                        disabled={disabled}
                        required={field.required && !disabled}
                        placeholder={field.placeholder}
                        onChange={(event) => onChange(event.target.value)}
                    />
                    <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                </Field>
            );

        case 'textarea':
            return (
                <Field label={field.label} htmlFor={id} required={field.required} hint={field.description}>
                    <TextArea
                        id={id}
                        rows={3}
                        value={scalarToString(value)}
                        disabled={disabled}
                        required={field.required && !disabled}
                        placeholder={field.placeholder}
                        onChange={(event) => onChange(event.target.value)}
                    />
                    <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                </Field>
            );

        case 'number':
            return (
                <Field label={field.label} htmlFor={id} required={field.required} hint={field.description}>
                    <TextInput
                        id={id}
                        type="number"
                        min={field.min}
                        max={field.max}
                        value={value === '' || value === null || value === undefined ? '' : scalarToString(value)}
                        disabled={disabled}
                        required={field.required && !disabled}
                        placeholder={field.placeholder}
                        onChange={(event) => {
                            const raw = event.target.value;
                            onChange(raw === '' ? '' : Number.parseInt(raw, 10));
                        }}
                    />
                    <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                </Field>
            );

        case 'select':
        case 'target_picker':
        case 'account_picker': {
            const current = scalarToString(value);
            const selectedOption = options.find((opt) => opt.value === current);
            return (
                <Field label={field.label} htmlFor={id} required={field.required} hint={field.description}>
                    <div className="fi-input-wrp">
                        <div className="fi-input-wrp-content-ctn">
                            <select
                                id={id}
                                value={current}
                                disabled={disabled}
                                required={field.required && !disabled}
                                onChange={(event) => onChange(event.target.value)}
                                className="fi-select-input w-full bg-transparent px-3 py-1.5 text-sm text-gray-950 focus:outline-none disabled:cursor-not-allowed disabled:opacity-60 dark:text-white"
                            >
                                {!field.required || !current ? (
                                    <option value="">{field.placeholder || t('common.select_option')}</option>
                                ) : null}
                                {options.map((opt) => (
                                    <option key={opt.value} value={opt.value} disabled={opt.disabled}>
                                        {opt.label}
                                        {opt.disabled ? t('common.unavailable_suffix') : ''}
                                    </option>
                                ))}
                            </select>
                        </div>
                    </div>
                    {selectedOption?.description ? (
                        <p className="mt-1 text-xs text-gray-500 dark:text-gray-400">{selectedOption.description}</p>
                    ) : null}
                    <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                    <OptionLimitationsNote options={options} />
                </Field>
            );
        }

        case 'checkbox_cards':
        case 'multi_select': {
            const selected = asStringArray(value);
            const selectableValues = options.filter((opt) => !opt.disabled).map((opt) => opt.value);
            const allSelected =
                selectableValues.length > 0 && selectableValues.every((item) => selected.includes(item));

            function toggleOption(optionValue: string, checked: boolean) {
                const next = checked
                    ? selected.includes(optionValue)
                        ? selected
                        : [...selected, optionValue]
                    : selected.filter((item) => item !== optionValue);
                onChange(next);
            }

            return (
                <div className="fi-fo-field">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="fi-fo-field-label-content">
                            {field.label}
                            {field.required ? <sup className="fi-fo-field-label-required-mark">*</sup> : null}
                        </span>
                        {!disabled && selectableValues.length > 1 ? (
                            <button
                                type="button"
                                className="fi-link fi-size-sm fi-color fi-color-primary fi-text-color-600 dark:fi-text-color-400"
                                onClick={() => onChange(allSelected ? [] : [...selectableValues])}
                            >
                                <span className="fi-link-label">
                                    {allSelected ? t('common.clear_all') : t('common.select_all')}
                                </span>
                            </button>
                        ) : null}
                    </div>
                    {field.description ? <p className="fi-fo-field-wrp-helper-text">{field.description}</p> : null}
                    <div className="fi-kind-grid">
                        {options.map((opt) => {
                            const checked = selected.includes(opt.value);
                            const optDisabled = disabled || Boolean(opt.disabled);
                            return (
                                <label
                                    key={opt.value}
                                    className={`fi-kind-card${checked ? ' fi-kind-card-selected' : ''}${
                                        optDisabled ? ' cursor-not-allowed opacity-60' : ''
                                    }`}
                                >
                                    <input
                                        type="checkbox"
                                        className="fi-checkbox-input mt-0.5 shrink-0"
                                        checked={checked}
                                        disabled={optDisabled}
                                        onChange={(event) => toggleOption(opt.value, event.target.checked)}
                                    />
                                    <span className="grid min-w-0 gap-0.5">
                                        <span className="inline-flex items-center gap-1.5 text-sm font-medium text-gray-950 dark:text-white">
                                            {opt.icon ? (
                                                <Icon
                                                    d={iconFor(opt.icon)}
                                                    className="fi-size-sm shrink-0 text-gray-400 dark:text-gray-500"
                                                />
                                            ) : null}
                                            {opt.label}
                                        </span>
                                        {opt.description ? (
                                            <span className="text-xs text-gray-500 dark:text-gray-400">
                                                {opt.description}
                                            </span>
                                        ) : null}
                                        {opt.disabled && opt.disabled_reason ? (
                                            <span className="text-xs text-amber-700 dark:text-amber-400">
                                                {opt.disabled_reason}
                                            </span>
                                        ) : null}
                                    </span>
                                </label>
                            );
                        })}
                    </div>
                    <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                </div>
            );
        }

        case 'tags':
            return (
                <Field label={field.label} htmlFor={id} required={field.required} hint={field.description}>
                    <TagsInput
                        id={id}
                        value={asStringArray(value)}
                        onChange={onChange}
                        placeholder={field.placeholder}
                        disabled={disabled}
                    />
                    <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                </Field>
            );

        case 'repeater': {
            const items = asRepeaterItems(value);
            const itemFields = field.item_fields ?? [];
            const rawItemLabel = (field.item_label || t('plugin.repeater_default_item')).trim();
            const isZh = locale === 'zh-CN';
            const cardLabel = isZh
                ? rawItemLabel.replace(/^添加\s*/, '') || t('plugin.repeater_default_item')
                : rawItemLabel.replace(/^add\s+/i, '').replace(/^./, (c) => c.toUpperCase());
            const addLabel = isZh
                ? rawItemLabel.startsWith('添加')
                    ? rawItemLabel
                    : `添加${rawItemLabel}`
                : /^add\s+/i.test(rawItemLabel)
                  ? rawItemLabel
                  : `Add ${rawItemLabel.toLowerCase()}`;
            const atLimit = field.max_items !== undefined && items.length >= field.max_items;

            function updateItem(index: number, key: string, nextVal: unknown) {
                const next = items.map((item, idx) => (idx === index ? { ...item, [key]: nextVal } : item));
                onChange(next);
            }

            function addItem() {
                if (disabled || atLimit) {
                    return;
                }
                onChange([...items, buildEmptyRepeaterItem(itemFields)]);
            }

            function removeItem(index: number) {
                if (disabled) {
                    return;
                }
                onChange(items.filter((_, idx) => idx !== index));
            }

            return (
                <div className="fi-fo-field grid gap-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                        <div>
                            <span className="fi-fo-field-label-content">
                                {field.label}
                                {field.required ? <sup className="fi-fo-field-label-required-mark">*</sup> : null}
                            </span>
                            {field.description ? (
                                <p className="fi-fo-field-wrp-helper-text">{field.description}</p>
                            ) : null}
                        </div>
                        <Badge color="gray">
                            {items.length}
                            {field.max_items ? ` / ${field.max_items}` : ''}
                        </Badge>
                    </div>

                    {items.length === 0 ? (
                        <div className="rounded-xl border border-dashed border-gray-300 px-4 py-6 text-center text-sm text-gray-500 dark:border-white/15 dark:text-gray-400">
                            {t('plugin.repeater_empty', { label: isZh ? cardLabel : cardLabel.toLowerCase() })}
                        </div>
                    ) : (
                        <div className="grid gap-4">
                            {items.map((item, index) => (
                                <div
                                    key={`${field.key}-${index}`}
                                    className="rounded-xl border border-gray-200 bg-gray-50/60 p-4 dark:border-white/10 dark:bg-white/[0.02]"
                                >
                                    <div className="mb-4 flex items-center justify-between gap-2 border-b border-gray-200 pb-2.5 dark:border-white/10">
                                        <span className="text-sm font-semibold text-gray-900 dark:text-white">
                                            {cardLabel} #{index + 1}
                                        </span>
                                        <Button
                                            color="danger"
                                            outlined
                                            size="sm"
                                            type="button"
                                            icon="trash"
                                            disabled={disabled}
                                            onClick={() => removeItem(index)}
                                        >
                                            {t('common.remove')}
                                        </Button>
                                    </div>
                                    <div className="grid gap-4">
                                        {itemFields.map((subField) => {
                                            if (!isFieldVisible(subField.visible_when, item)) {
                                                return null;
                                            }
                                            return (
                                                <DynamicField
                                                    key={subField.key}
                                                    field={subField}
                                                    idPrefix={`${id}-${index}`}
                                                    value={item[subField.key]}
                                                    onChange={(nextVal) => updateItem(index, subField.key, nextVal)}
                                                    formLocked={disabled}
                                                />
                                            );
                                        })}
                                    </div>
                                </div>
                            ))}
                        </div>
                    )}

                    <div>
                        <Button
                            color="gray"
                            size="sm"
                            type="button"
                            icon="plus"
                            disabled={disabled || atLimit}
                            onClick={addItem}
                        >
                            {addLabel}
                        </Button>
                    </div>
                    <DisabledReasonNote reason={field.disabled ? field.disabled_reason : undefined} />
                </div>
            );
        }

        default:
            return null;
    }
}

function PluginBindingForm({
    prefix,
    account,
    target,
    plugin,
    schema,
    initialValues,
    panelPath,
}: {
    prefix: string;
    account: AccountContext;
    target: TargetRef | null;
    plugin: PluginPageMeta;
    schema: FormSchema;
    initialValues: Record<string, unknown>;
    panelPath: string;
}) {
    const t = useT();
    const [mode, setMode] = useState(plugin.mode || 'override');
    const [enabled, setEnabled] = useState(plugin.enabled);
    const [config, setConfig] = useState<Record<string, unknown>>(
        () => JSON.parse(JSON.stringify(initialValues ?? {})) as Record<string, unknown>,
    );
    const [processing, setProcessing] = useState(false);

    const unsupported = plugin.support.level === 'unsupported';
    const isDirty =
        mode !== (plugin.mode || 'override') ||
        enabled !== plugin.enabled ||
        JSON.stringify(config) !== JSON.stringify(initialValues ?? {});

    function resetForm() {
        setMode(plugin.mode || 'override');
        setEnabled(plugin.enabled);
        setConfig(JSON.parse(JSON.stringify(initialValues ?? {})) as Record<string, unknown>);
    }

    function submit(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        setProcessing(true);
        router.post(
            `${prefix}/accounts/${account.id}/plugins`,
            {
                plugin_key: plugin.key,
                target_id: target ? target.id : null,
                mode,
                enabled: mode === 'override' ? enabled : false,
                config: config as never,
            },
            {
                preserveScroll: true,
                only: ['panel', 'account', 'target', 'plugin', 'schema', 'values', 'targets'],
                onFinish: () => setProcessing(false),
            },
        );
    }

    const modeOptions: { value: string; title: string; description: string }[] = [
        {
            value: 'inherit',
            title: t('plugin.mode_inherit_title'),
            description: t('plugin.mode_inherit_desc'),
        },
        {
            value: 'override',
            title: t('plugin.mode_override_title'),
            description: t('plugin.mode_override_desc'),
        },
        {
            value: 'disabled',
            title: t('plugin.mode_disabled_title'),
            description: t('plugin.mode_disabled_desc'),
        },
    ];

    const showSchemaFields = mode === 'override';
    const formLocked = unsupported && !enabled;

    return (
        <form onSubmit={submit} className="grid gap-6">
            {target && plugin.supports_account ? (
                <Section
                    icon="squares2x2"
                    title={t('plugin.binding_mode_title')}
                    description={t('plugin.binding_mode_desc')}
                >
                    <div className="grid gap-3 md:grid-cols-3">
                        {modeOptions.map((opt) => {
                            const selected = mode === opt.value;
                            return (
                                <label
                                    key={opt.value}
                                    className={`fi-kind-card cursor-pointer${selected ? ' fi-kind-card-selected' : ''}`}
                                >
                                    <input
                                        type="radio"
                                        name="binding_mode"
                                        value={opt.value}
                                        checked={selected}
                                        onChange={() => setMode(opt.value)}
                                        className="mt-0.5 shrink-0"
                                    />
                                    <span className="grid min-w-0 gap-0.5">
                                        <span className="text-sm font-medium text-gray-950 dark:text-white">
                                            {opt.title}
                                        </span>
                                        <span className="text-xs text-gray-500 dark:text-gray-400">
                                            {opt.description}
                                        </span>
                                    </span>
                                </label>
                            );
                        })}
                    </div>
                </Section>
            ) : null}

            {mode === 'inherit' && target ? (
                <Callout
                    color="info"
                    title={t('plugin.inheriting_title')}
                    description={t('plugin.inheriting_desc')}
                    actions={
                        <Link
                            href={panelURL(panelPath, `plugin_${plugin.key}?account=${account.id}`)}
                            className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                        >
                            {t('plugin.edit_account_default')}
                        </Link>
                    }
                />
            ) : null}

            {mode === 'disabled' && target ? (
                <Callout
                    color="info"
                    title={t('plugin.disabled_callout_title')}
                    description={t('plugin.disabled_callout_desc')}
                />
            ) : null}

            {showSchemaFields ? (
                <>
                    <Section
                        icon={plugin.icon}
                        title={target ? t('plugin.state_target_title') : t('plugin.state_account_title')}
                        description={plugin.description}
                    >
                        <Field label={t('plugin.state_field_label')}>
                            <div className="flex items-start gap-3">
                                <Toggle
                                    checked={enabled}
                                    disabled={unsupported && !enabled}
                                    label={t('plugin.enable_aria', { label: plugin.label })}
                                    onChange={setEnabled}
                                />
                                <div className="grid gap-0.5">
                                    <span className="text-sm font-medium text-gray-900 dark:text-white">
                                        {enabled ? t('common.enabled') : t('common.disabled')}
                                    </span>
                                    <span className="text-xs text-gray-500 dark:text-gray-400">
                                        {unsupported ? t('plugin.state_locked_hint') : t('plugin.state_disabled_hint')}
                                    </span>
                                </div>
                            </div>
                        </Field>
                    </Section>

                    {(schema.sections ?? []).map((section) => {
                        const visibleFields = (section.fields ?? []).filter((field) =>
                            isFieldVisible(field.visible_when, config),
                        );
                        if (visibleFields.length === 0) {
                            return null;
                        }
                        return (
                            <Section
                                key={section.key}
                                icon={section.icon || plugin.icon}
                                title={section.title}
                                description={section.description}
                            >
                                <div className="grid gap-6">
                                    {visibleFields.map((field) => (
                                        <DynamicField
                                            key={field.key}
                                            field={field}
                                            idPrefix={`cfg-${section.key}`}
                                            value={config[field.key]}
                                            onChange={(nextVal) =>
                                                setConfig((prev) => ({ ...prev, [field.key]: nextVal }))
                                            }
                                            formLocked={formLocked}
                                        />
                                    ))}
                                </div>
                            </Section>
                        );
                    })}
                </>
            ) : null}

            <div className="flex flex-wrap items-center gap-3">
                <Button
                    type="submit"
                    loading={processing}
                    disabled={unsupported && mode === 'override' && enabled}
                    icon="check"
                >
                    {processing ? t('common.saving') : t('common.save_changes')}
                </Button>
                {isDirty ? (
                    <>
                        <Button color="gray" type="button" disabled={processing} onClick={resetForm}>
                            {t('common.reset')}
                        </Button>
                        <Badge color="warning">{t('common.unsaved_changes')}</Badge>
                    </>
                ) : null}
            </div>
        </form>
    );
}

export default function PluginConfig({ panel, account, target, plugin, schema, values, targets }: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const showForm = target !== null || plugin.supports_account;

    const supportReasons = [...(plugin.support.missing ?? []), ...(plugin.support.limitations ?? [])];

    return (
        <Shell>
            <Page
                title={plugin.label}
                subheading={target ? `${account.label} · ${target.label}` : account.label}
                badge={
                    <span className="inline-flex flex-wrap items-center gap-1.5">
                        <SupportLevelBadge level={plugin.support.level} />
                        {target ? <ChatTypeBadge chatType={target.chat_type} /> : null}
                        {target ? <RoleBadge role={target.role} /> : null}
                    </span>
                }
                actions={
                    <div className="flex flex-wrap items-center gap-2">
                        {target ? (
                            <Link
                                href={panelURL(panel.path, `plugin_${plugin.key}?account=${account.id}`)}
                                className={buttonClass.gray}
                            >
                                <Icon d={icons.arrowLeft} className="fi-size-sm" />
                                {t('plugin.all_targets_for', { label: plugin.label })}
                            </Link>
                        ) : null}
                        <Link
                            href={panelURL(panel.path, `account_targets?account=${account.id}`)}
                            className={buttonClass.gray}
                        >
                            <Icon d={icons.megaphone} className="fi-size-sm" />
                            {t('common.targets')}
                        </Link>
                    </div>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {plugin.support.level === 'unsupported' ? (
                        <Callout
                            color="danger"
                            title={t('plugin.unsupported_title')}
                            description={
                                supportReasons.length > 0
                                    ? supportReasons.join(' ')
                                    : plugin.support.summary || t('plugin.unsupported_fallback')
                            }
                        />
                    ) : plugin.support.level === 'partial' ? (
                        <Callout
                            color="warning"
                            title={t('plugin.partial_title')}
                            description={
                                supportReasons.length > 0
                                    ? `${plugin.support.summary ? `${plugin.support.summary} ` : ''}${supportReasons.join(' ')}`
                                    : plugin.support.summary
                            }
                        />
                    ) : null}

                    {target && !target.managed ? (
                        <Callout
                            color="warning"
                            title={t('plugin.target_paused_title')}
                            description={t('plugin.target_paused_desc')}
                            actions={
                                <Link
                                    href={panelURL(panel.path, `account_targets?account=${account.id}`)}
                                    className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                >
                                    {t('plugin.open_targets')}
                                </Link>
                            }
                        />
                    ) : null}

                    {showForm ? (
                        <PluginBindingForm
                            key={`${account.id}-${target?.id ?? 0}-${plugin.key}-${plugin.updated_at}`}
                            prefix={prefix}
                            account={account}
                            target={target}
                            plugin={plugin}
                            schema={schema}
                            initialValues={values}
                            panelPath={panel.path}
                        />
                    ) : null}

                    {target === null ? (
                        <Section
                            icon="megaphone"
                            title={
                                plugin.supports_account
                                    ? t('plugin.target_overrides_title')
                                    : t('plugin.per_target_title')
                            }
                            description={
                                plugin.supports_account
                                    ? t('plugin.target_overrides_desc')
                                    : t('plugin.per_target_desc')
                            }
                            flush
                        >
                            {targets.length === 0 ? (
                                <EmptyState
                                    icon="megaphone"
                                    heading={t('plugin.no_targets_heading')}
                                    description={t('plugin.no_targets_desc')}
                                    action={
                                        <Link
                                            href={panelURL(panel.path, `account_targets?account=${account.id}`)}
                                            className={buttonClass.primary}
                                        >
                                            <Icon d={icons.megaphone} className="fi-size-sm" />
                                            {t('plugin.go_to_targets')}
                                        </Link>
                                    }
                                />
                            ) : (
                                <div className="fi-ta-content">
                                    <table className="fi-ta-table">
                                        <thead>
                                            <tr>
                                                <th className="fi-ta-header-cell">{t('plugin.col_target')}</th>
                                                <th className="fi-ta-header-cell">{t('plugin.col_live_support')}</th>
                                                <th className="fi-ta-header-cell">{t('plugin.col_binding')}</th>
                                                <th className="fi-ta-header-cell">{t('plugin.col_state')}</th>
                                                <th className="fi-ta-header-cell" />
                                            </tr>
                                        </thead>
                                        <tbody>
                                            {targets.map((item) => (
                                                <tr key={item.target_id} className="fi-ta-row">
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-sm">
                                                                <span className="fi-ta-text-item flex flex-wrap items-center gap-1.5 font-medium">
                                                                    <span>{item.label}</span>
                                                                    <ChatTypeBadge chatType={item.chat_type} />
                                                                    <RoleBadge role={item.role} />
                                                                    {!item.managed ? (
                                                                        <Badge color="gray">{t('common.paused')}</Badge>
                                                                    ) : null}
                                                                </span>
                                                                <span className="fi-ta-text-description fi-mono">
                                                                    {item.telegram_chat_id}
                                                                </span>
                                                            </div>
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <div className="fi-ta-text fi-ta-text-has-descriptions fi-wrapped max-w-xs">
                                                                <SupportLevelBadge level={item.support.level} />
                                                                {item.support.summary ? (
                                                                    <span className="fi-ta-text-description">
                                                                        {item.support.summary}
                                                                    </span>
                                                                ) : null}
                                                            </div>
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <div className="fi-ta-text">
                                                                <Badge
                                                                    color={
                                                                        item.mode === 'override'
                                                                            ? 'primary'
                                                                            : item.mode === 'disabled'
                                                                              ? 'danger'
                                                                              : 'gray'
                                                                    }
                                                                >
                                                                    {item.mode === 'override'
                                                                        ? t('badge.binding_override')
                                                                        : item.mode === 'disabled'
                                                                          ? t('badge.binding_disabled')
                                                                          : t('badge.binding_inherit')}
                                                                </Badge>
                                                            </div>
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-col">
                                                            <div className="fi-ta-text">
                                                                <Badge color={item.enabled ? 'success' : 'gray'} dot>
                                                                    {item.enabled
                                                                        ? t('common.active')
                                                                        : t('common.inactive')}
                                                                </Badge>
                                                            </div>
                                                        </div>
                                                    </td>
                                                    <td className="fi-ta-cell">
                                                        <div className="fi-ta-actions fi-align-end">
                                                            <Link
                                                                href={panelURL(panel.path, item.href)}
                                                                className={buttonClass.gray.replace(
                                                                    'fi-size-md',
                                                                    'fi-size-sm',
                                                                )}
                                                            >
                                                                {t('common.configure')}
                                                                <Icon d={icons.chevronRight} className="fi-size-sm" />
                                                            </Link>
                                                        </div>
                                                    </td>
                                                </tr>
                                            ))}
                                        </tbody>
                                    </table>
                                </div>
                            )}
                        </Section>
                    ) : null}
                </div>
            </Page>
        </Shell>
    );
}
