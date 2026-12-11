import { Link, useForm } from '@inertiajs/react';
import { useEffect, useRef, useState, type FormEvent } from 'react';

import { Icon, icons } from '../../icons';
import type { Field, FormNode, PanelShell, ResourceDesc, Row } from '../../types';
import {
    Button,
    DateInput,
    Field as FormField,
    Page,
    SelectField,
    Shell,
    TextArea,
    TextInput,
    Toggle,
    buttonClass,
    panelURL,
} from '../../ui';

type RepeaterRow = Record<string, string>;
type FormValue = string | boolean | RepeaterRow[];

interface Props {
    panel: PanelShell;
    resource: ResourceDesc;
    record?: Row | null;
}

export default function ResourceForm({ panel, resource, record }: Props) {
    const editing = record?.id != null;
    const href = panelURL(panel.path, resource.key);
    const form = useForm<Record<string, FormValue>>(initial(resource.fields, record));

    function submit(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        if (editing) {
            form.put(`${href}/${String(record?.id)}`);
            return;
        }
        form.post(href);
    }

    const body = resource.layout?.length ? (
        <div
            className="fi-grid lg:fi-grid-cols"
            style={{
                ['--cols-default' as string]: 'repeat(1, minmax(0, 1fr))',
                ['--cols-lg' as string]: 'repeat(3, minmax(0, 1fr))',
                gap: 'calc(var(--spacing) * 6)',
            }}
        >
            {resource.layout.map((node, index) => (
                <LayoutBlock key={`${node.kind}-${node.label ?? index}`} node={node} editing={editing} form={form} />
            ))}
        </div>
    ) : (
        <section className="fi-section">
            <div className="fi-section-content-ctn">
                <div className="fi-section-content" style={{ display: 'grid', gap: 'calc(var(--spacing) * 6)' }}>
                    {resource.fields.map((field) => (
                        <Input key={field.name} field={field} form={form} editing={editing} />
                    ))}
                </div>
            </div>
        </section>
    );

    return (
        <Shell>
            <Page title={editing ? `Edit ${resource.singular}` : `Create ${resource.singular}`}>
                <form onSubmit={submit} className="grid gap-6">
                    {body}
                    <div className="fi-ac fi-align-start" style={{ display: 'flex', gap: 'calc(var(--spacing) * 3)' }}>
                        <Button type="submit" disabled={form.processing}>
                            {form.processing ? 'Saving…' : editing ? 'Save changes' : 'Create'}
                        </Button>
                        <Link href={href} className={buttonClass.gray}>
                            Cancel
                        </Link>
                    </div>
                </form>
            </Page>
        </Shell>
    );
}

function LayoutBlock({
    node,
    editing,
    form,
}: {
    node: FormNode;
    editing: boolean;
    form: ReturnType<typeof useForm<Record<string, FormValue>>>;
}) {
    if (node.show === 'edit' && !editing) {
        return null;
    }
    if (node.show === 'create' && editing) {
        return null;
    }
    if (node.kind === 'tabs') {
        return <Tabs node={node} form={form} editing={editing} />;
    }

    return <SectionNode node={node} form={form} editing={editing} />;
}

function SectionNode({
    node,
    form,
    editing,
}: {
    node: FormNode;
    form: ReturnType<typeof useForm<Record<string, FormValue>>>;
    editing: boolean;
}) {
    const [open, setOpen] = useState(true);
    const columns = node.columns ?? 1;
    const span = node.span ?? (node.kind === 'tabs' ? 3 : 3);

    return (
        <section className="fi-section" style={{ gridColumn: `span ${span} / span ${span}` }}>
            {node.label ? (
                <header className="fi-section-header">
                    <div className="fi-section-header-text-ctn">
                        <h3 className="fi-section-header-heading">{node.label}</h3>
                    </div>
                    {node.collapsible ? (
                        <button
                            type="button"
                            className="fi-icon-btn"
                            aria-expanded={open}
                            onClick={() => setOpen((value) => !value)}
                        >
                            <Icon d={open ? icons.chevronUp : icons.chevronDown} />
                        </button>
                    ) : null}
                </header>
            ) : null}
            {open ? (
                <div className="fi-section-content-ctn">
                    <div
                        className="fi-section-content fi-grid"
                        style={{
                            ['--cols-default' as string]: 'repeat(1, minmax(0, 1fr))',
                            ['--cols-md' as string]: `repeat(${columns}, minmax(0, 1fr))`,
                            gap: 'calc(var(--spacing) * 6)',
                        }}
                    >
                        {(node.fields ?? []).map((field) => (
                            <div
                                key={field.name}
                                style={
                                    field.span
                                        ? {
                                              gridColumn: `span ${Math.min(field.span, columns)} / span ${Math.min(field.span, columns)}`,
                                          }
                                        : undefined
                                }
                            >
                                <Input field={field} form={form} editing={editing} />
                            </div>
                        ))}
                    </div>
                </div>
            ) : null}
        </section>
    );
}

function Tabs({
    node,
    form,
    editing,
}: {
    node: FormNode;
    form: ReturnType<typeof useForm<Record<string, FormValue>>>;
    editing: boolean;
}) {
    const tabs = node.nodes ?? [];
    const [current, setCurrent] = useState(0);
    const tab = tabs[current];

    return (
        <div className="fi-tabs" style={{ gridColumn: '1 / -1' }}>
            <div
                className="fi-tabs-nav"
                style={{ display: 'flex', gap: 'calc(var(--spacing) * 2)', marginBottom: 'calc(var(--spacing) * 4)' }}
            >
                {tabs.map((item, index) => (
                    <button
                        key={item.label}
                        type="button"
                        className={`fi-tabs-item${index === current ? ' fi-active' : ''}`}
                        aria-selected={index === current}
                        onClick={() => setCurrent(index)}
                    >
                        {item.icon ? <Icon d={icons[item.icon as keyof typeof icons] ?? icons.document} /> : null}
                        <span className="fi-tabs-item-label">{item.label}</span>
                    </button>
                ))}
            </div>
            {tab ? <SectionNode node={{ ...tab, kind: 'section', label: '' }} form={form} editing={editing} /> : null}
        </div>
    );
}

function initial(fields: Field[], record?: Row | null): Record<string, FormValue> {
    const data: Record<string, FormValue> = {};
    for (const field of fields) {
        const value = record?.[field.name];
        if (field.type === 'repeater') {
            data[field.name] = Array.isArray(value) ? (value as RepeaterRow[]) : [{}];
            continue;
        }
        if (field.type === 'toggle') {
            data[field.name] = Boolean(value);
            continue;
        }
        if (typeof value === 'string') {
            data[field.name] = value;
            continue;
        }
        if (typeof value === 'number') {
            data[field.name] = String(value);
            continue;
        }
        data[field.name] = field.type === 'select' || field.type === 'buttons' ? (field.options?.[0]?.value ?? '') : '';
    }

    return data;
}

function Input({
    field,
    form,
    editing,
}: {
    field: Field;
    form: ReturnType<typeof useForm<Record<string, FormValue>>>;
    editing: boolean;
}) {
    const error = form.errors[field.name];
    const value = form.data[field.name];
    const invalid = Boolean(error);

    function setText(next: string) {
        form.setData(field.name, next);
        if (!editing && field.slugInto && !form.data[field.slugInto]) {
            form.setData(field.slugInto, slug(next));
        }
    }

    if (field.type === 'repeater') {
        return (
            <Repeater
                field={field}
                rows={Array.isArray(value) ? value : []}
                onChange={(rows) => form.setData(field.name, rows)}
            />
        );
    }

    let control = null;
    if (field.type === 'toggle') {
        control = (
            <div className="fi-fo-field">
                <div className="fi-fo-field-label">
                    <Toggle
                        checked={value === true}
                        label={field.label}
                        onChange={(checked) => form.setData(field.name, checked)}
                    />
                    <span className="fi-fo-field-label-content">{field.label}</span>
                </div>
            </div>
        );
    } else if (field.type === 'buttons') {
        control = (
            <div className="fi-fo-toggle-buttons" role="radiogroup" aria-label={field.label}>
                {(field.options ?? []).map((option) => (
                    <button
                        key={option.value}
                        type="button"
                        role="radio"
                        aria-checked={value === option.value}
                        className={`fi-btn fi-fo-toggle-buttons-input${value === option.value ? ' fi-active fi-color fi-color-primary' : ''}`}
                        onClick={() => form.setData(field.name, option.value)}
                    >
                        {option.label}
                    </button>
                ))}
            </div>
        );
    } else if (field.type === 'checks') {
        const chosen = new Set(typeof value === 'string' && value ? value.split(',') : []);
        control = (
            <div
                className="fi-fo-checkbox-list-options"
                style={{ display: 'flex', flexWrap: 'wrap', gap: 'calc(var(--spacing) * 3)' }}
            >
                {(field.options ?? []).map((option) => (
                    <label key={option.value} className="fi-fo-checkbox-list-option">
                        <input
                            type="checkbox"
                            className="fi-checkbox-input"
                            checked={chosen.has(option.value)}
                            onChange={() => {
                                if (chosen.has(option.value)) {
                                    chosen.delete(option.value);
                                } else {
                                    chosen.add(option.value);
                                }
                                form.setData(field.name, [...chosen].join(','));
                            }}
                        />
                        <span className="fi-fo-checkbox-list-option-label">{option.label}</span>
                    </label>
                ))}
            </div>
        );
    } else if (field.type === 'rich') {
        control = (
            <RichText
                value={typeof value === 'string' ? value : ''}
                onChange={(next) => form.setData(field.name, next)}
            />
        );
    } else if (field.type === 'textarea') {
        control = (
            <TextArea
                id={field.name}
                rows={6}
                invalid={invalid}
                value={typeof value === 'string' ? value : ''}
                onChange={(event) => form.setData(field.name, event.target.value)}
            />
        );
    } else if (field.type === 'select' || field.type === 'remote') {
        control = (
            <SelectField
                id={field.name}
                invalid={invalid}
                multiple={field.type === 'remote' && field.name.endsWith('categories')}
                value={typeof value === 'string' ? value : ''}
                options={field.options ?? []}
                source={field.source}
                onChange={(next) => form.setData(field.name, typeof next === 'string' ? next : next.join(','))}
            />
        );
    } else if (field.type === 'date') {
        control = (
            <DateInput
                id={field.name}
                invalid={invalid}
                value={typeof value === 'string' ? value.slice(0, 10) : ''}
                onChange={(event) => form.setData(field.name, event.target.value)}
            />
        );
    } else {
        control = (
            <TextInput
                id={field.name}
                prefix={field.prefix}
                invalid={invalid}
                value={typeof value === 'string' ? value : ''}
                onChange={(event) => setText(event.target.value)}
                onBlur={() => {
                    if (!editing && field.slugInto) {
                        form.setData(field.slugInto, slug(typeof value === 'string' ? value : ''));
                    }
                }}
            />
        );
    }

    if (field.type === 'toggle') {
        return (
            <>
                {control}
                <Help text={field.help} />
                {error ? <p className="fi-fo-field-wrp-error-message">{error}</p> : null}
            </>
        );
    }

    return (
        <FormField label={field.label} htmlFor={field.name} required={field.required} error={error}>
            {control}
            <Help text={field.help} />
        </FormField>
    );
}

function Help({ text }: { text?: string }) {
    if (!text) {
        return null;
    }

    return <p className="fi-fo-field-wrp-helper-text">{text}</p>;
}

function RichText({ value, onChange }: { value: string; onChange: (value: string) => void }) {
    const editor = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (editor.current && editor.current.innerHTML !== value && document.activeElement !== editor.current) {
            editor.current.innerHTML = value;
        }
    }, [value]);

    return (
        <div className="fi-fo-rich-editor">
            <div className="fi-fo-rich-editor-toolbar" style={{ display: 'flex', gap: 'calc(var(--spacing) * 1)' }}>
                <RichButton label="Bold" command="bold" />
                <RichButton label="Italic" command="italic" />
                <RichButton label="List" command="insertUnorderedList" />
            </div>
            <div
                ref={editor}
                className="fi-fo-rich-editor-content fi-input"
                contentEditable
                role="textbox"
                aria-multiline
                onBlur={(event) => onChange(event.currentTarget.innerHTML)}
            />
        </div>
    );
}

function RichButton({ label, command }: { label: string; command: string }) {
    return (
        <button
            type="button"
            className="fi-fo-rich-editor-tool fi-btn"
            aria-label={label}
            onMouseDown={(event) => {
                event.preventDefault();
                document.execCommand(command);
            }}
        >
            {label}
        </button>
    );
}

function Repeater({
    field,
    rows,
    onChange,
}: {
    field: Field;
    rows: RepeaterRow[];
    onChange: (rows: RepeaterRow[]) => void;
}) {
    const columns = field.item ?? [];

    function update(index: number, name: string, value: string) {
        onChange(rows.map((row, rowIndex) => (rowIndex === index ? { ...row, [name]: value } : row)));
    }

    return (
        <div className="fi-fo-table-repeater">
            <div className="fi-section-header" style={{ display: 'flex', justifyContent: 'space-between' }}>
                <h3 className="fi-section-header-heading">{field.label}</h3>
            </div>
            <table className="fi-ta-table">
                <thead>
                    <tr>
                        {columns.map((column) => (
                            <th key={column.name} className="fi-ta-header-cell">
                                {column.label}
                            </th>
                        ))}
                        <th className="fi-fo-table-repeater-empty-header-cell" />
                    </tr>
                </thead>
                <tbody>
                    {rows.map((row, index) => (
                        <tr key={index} className="fi-ta-row">
                            {columns.map((column) => (
                                <td key={column.name} className="fi-ta-cell">
                                    {column.type === 'remote' || column.type === 'select' ? (
                                        <SelectField
                                            value={row[column.name] ?? ''}
                                            options={column.options ?? []}
                                            source={column.source}
                                            onChange={(next) =>
                                                update(index, column.name, typeof next === 'string' ? next : '')
                                            }
                                        />
                                    ) : (
                                        <TextInput
                                            value={row[column.name] ?? ''}
                                            onChange={(event) => update(index, column.name, event.target.value)}
                                        />
                                    )}
                                </td>
                            ))}
                            <td className="fi-ta-cell">
                                <button
                                    type="button"
                                    className="fi-icon-btn"
                                    aria-label="Remove item"
                                    onClick={() => onChange(rows.filter((_, rowIndex) => rowIndex !== index))}
                                >
                                    <Icon d={icons.trash} />
                                </button>
                            </td>
                        </tr>
                    ))}
                </tbody>
            </table>
            <button type="button" className="fi-btn fi-fo-repeater-add" onClick={() => onChange([...rows, {}])}>
                <Icon d={icons.plus} />
                Add {field.label.toLowerCase()}
            </button>
        </div>
    );
}

function slug(value: string) {
    return value
        .trim()
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, '-')
        .replace(/^-|-$/g, '');
}
