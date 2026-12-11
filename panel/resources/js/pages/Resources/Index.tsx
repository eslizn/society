import { Link, router } from '@inertiajs/react';
import { Fragment, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

import { Icon, icons } from '../../icons';
import type { Column, Filter, ListQuery, PanelShell, Paginator, ResourceDesc, Row, Stat } from '../../types';
import { Button, DateInput, Modal, Page, Shell, StatsGrid, buttonClass, panelURL } from '../../ui';

function FilterControl({
    filter,
    value,
    onChange,
}: {
    filter: Filter;
    value: string;
    onChange: (value: string) => void;
}) {
    return (
        <div className="fi-grid-col">
            <div className="fi-fo-field">
                <div className="fi-fo-field-label-col">
                    <div className="fi-fo-field-label-ctn">
                        <label className="fi-fo-field-label">
                            <span className="fi-fo-field-label-content">{filter.label}</span>
                        </label>
                    </div>
                </div>
                <div className="fi-fo-field-content-col">
                    {filter.type === 'date' ? (
                        <DateInput value={value} onChange={(event) => onChange(event.target.value)} />
                    ) : (
                        <div className="fi-fo-select fi-fo-select-native fi-input-wrp">
                            <div className="fi-input-wrp-content-ctn">
                                <select
                                    className="fi-select-input"
                                    value={value}
                                    onChange={(event) => onChange(event.target.value)}
                                >
                                    <option value="">Select an option</option>
                                    {(filter.options ?? []).map((option) => (
                                        <option key={option.value} value={option.value}>
                                            {option.label}
                                        </option>
                                    ))}
                                </select>
                            </div>
                        </div>
                    )}
                </div>
            </div>
        </div>
    );
}

function IconMenu({
    label,
    icon,
    open,
    onOpenChange,
    align,
    className,
    children,
}: {
    label: string;
    icon: string;
    open: boolean;
    onOpenChange: (open: boolean) => void;
    align: 'start' | 'end';
    className?: string;
    children: ReactNode;
}) {
    const button = useRef<HTMLButtonElement>(null);
    const panel = useRef<HTMLDivElement>(null);
    const [style, setStyle] = useState<CSSProperties>({});

    useEffect(() => {
        if (!open) {
            return;
        }
        const place = () => {
            const rect = button.current?.getBoundingClientRect();
            if (!rect) {
                return;
            }
            setStyle({
                top: rect.bottom + 8,
                ...(align === 'start'
                    ? { left: rect.left, right: 'auto' }
                    : { right: window.innerWidth - rect.right, left: 'auto' }),
            });
        };
        place();
        const close = (event: MouseEvent) => {
            const target = event.target;
            if (!(target instanceof Node)) {
                return;
            }
            if (button.current?.contains(target) || panel.current?.contains(target)) {
                return;
            }
            onOpenChange(false);
        };
        window.addEventListener('resize', place);
        window.addEventListener('scroll', place, true);
        document.addEventListener('mousedown', close);
        return () => {
            window.removeEventListener('resize', place);
            window.removeEventListener('scroll', place, true);
            document.removeEventListener('mousedown', close);
        };
    }, [align, onOpenChange, open]);

    return (
        <div className={`fi-dropdown${className ? ` ${className}` : ''}`}>
            <div className="fi-dropdown-trigger">
                <button
                    ref={button}
                    type="button"
                    className="fi-icon-btn"
                    aria-label={label}
                    aria-expanded={open}
                    onClick={() => onOpenChange(!open)}
                >
                    <Icon d={icon} className="fi-size-md" />
                </button>
            </div>
            {open
                ? createPortal(
                      <div ref={panel} className="fi-dropdown-panel fi-width-xs fi-ta-panel-menu" style={style}>
                          {children}
                      </div>,
                      document.querySelector('.fi-ta-ctn') ?? document.body,
                  )
                : null}
        </div>
    );
}

interface Props {
    panel: PanelShell;
    resource: ResourceDesc;
    records: Paginator<Row>;
    query: ListQuery;
    stats?: Stat[];
}

export default function Index({ panel, resource, records, query, stats = [] }: Props) {
    const href = panelURL(panel.path, resource.key);
    const [search, setSearch] = useState(query.search);
    const [filters, setFilters] = useState(query.filters ?? {});
    const [draft, setDraft] = useState(query.filters ?? {});
    const [filtersOpen, setFiltersOpen] = useState(false);
    const [columnsOpen, setColumnsOpen] = useState(false);
    const [groupOpen, setGroupOpen] = useState(false);
    const [hiddenColumns, setHiddenColumns] = useState<string[]>(
        resource.columns.filter((column) => column.hidden).map((column) => column.name),
    );
    const [menu, setMenu] = useState<string | null>(null);
    const [deleting, setDeleting] = useState<Row | null>(null);

    useEffect(() => {
        setSearch(query.search);
        setFilters(query.filters ?? {});
        setDraft(query.filters ?? {});
    }, [query.search, query.filters]);

    useEffect(() => {
        if (search === query.search) {
            return;
        }
        const timer = window.setTimeout(() => {
            router.get(
                href,
                { search, sort: query.sort, direction: query.direction, ...filters },
                {
                    preserveScroll: true,
                    preserveState: true,
                },
            );
        }, 400);
        return () => window.clearTimeout(timer);
    }, [search, query.search, query.sort, query.direction, href, filters]);

    const visibleColumns = resource.columns.filter((column) => !hiddenColumns.includes(column.name));
    const groupable = resource.columns.filter((column) => column.groupable);

    function visit(next: Record<string, string | undefined>) {
        router.get(
            href,
            { search, sort: query.sort, direction: query.direction, group: query.group ?? '', ...filters, ...next },
            { preserveScroll: true, preserveState: true },
        );
    }

    function sort(column: string) {
        router.get(
            href,
            {
                search: query.search,
                sort: column,
                direction: query.sort === column && query.direction === 'asc' ? 'desc' : 'asc',
            },
            { preserveScroll: true, preserveState: true },
        );
    }

    return (
        <Shell>
            <Page
                title={resource.label}
                actions={
                    <Link href={`${href}/create`} className={buttonClass.primary}>
                        <Icon d={icons.plus} />
                        New {resource.singular.toLowerCase()}
                    </Link>
                }
                widgets={<StatsGrid stats={stats} />}
            >
                <div className="fi-ta-ctn">
                    <div className="fi-ta-header-toolbar">
                        <div className="fi-ta-actions fi-align-start">
                            {groupable.length ? (
                                <div className="fi-ta-grouping-settings">
                                    <IconMenu
                                        label="Group"
                                        icon={icons.stack}
                                        className="sm:fi-hidden"
                                        open={groupOpen}
                                        align="start"
                                        onOpenChange={(next) => {
                                            setGroupOpen(next);
                                            if (next) {
                                                setFiltersOpen(false);
                                                setColumnsOpen(false);
                                            }
                                        }}
                                    >
                                        <div className="fi-ta-grouping-settings-fields">
                                            <label>
                                                <span>Group by</span>
                                                <div className="fi-input-wrp fi-fo-select-native">
                                                    <div className="fi-input-wrp-content-ctn">
                                                        <select
                                                            className="fi-select-input"
                                                            value={query.group ?? ''}
                                                            onChange={(event) =>
                                                                visit({
                                                                    group: event.target.value,
                                                                    sort: event.target.value || query.sort,
                                                                    direction: 'asc',
                                                                })
                                                            }
                                                        >
                                                            <option value="">-</option>
                                                            {groupable.map((column) => (
                                                                <option key={column.name} value={column.name}>
                                                                    {column.label}
                                                                </option>
                                                            ))}
                                                        </select>
                                                    </div>
                                                </div>
                                            </label>
                                            {query.group ? (
                                                <label>
                                                    <span>Group direction</span>
                                                    <div className="fi-input-wrp fi-fo-select-native">
                                                        <div className="fi-input-wrp-content-ctn">
                                                            <select
                                                                className="fi-select-input"
                                                                value={query.direction || 'asc'}
                                                                onChange={(event) =>
                                                                    visit({
                                                                        group: query.group,
                                                                        sort: query.group,
                                                                        direction: event.target.value,
                                                                    })
                                                                }
                                                            >
                                                                <option value="asc">Ascending</option>
                                                                <option value="desc">Descending</option>
                                                            </select>
                                                        </div>
                                                    </div>
                                                </label>
                                            ) : null}
                                        </div>
                                    </IconMenu>
                                    <div className="fi-ta-grouping-settings-fields">
                                        <label>
                                            <div className="fi-input-wrp fi-fo-select-native">
                                                <div className="fi-input-wrp-prefix fi-input-wrp-prefix-has-content fi-input-wrp-prefix-has-label">
                                                    <span className="fi-input-wrp-label">Group by</span>
                                                </div>
                                                <div className="fi-input-wrp-content-ctn">
                                                    <select
                                                        className="fi-select-input"
                                                        aria-label="Group by"
                                                        value={query.group ?? ''}
                                                        onChange={(event) =>
                                                            visit({
                                                                group: event.target.value,
                                                                sort: event.target.value || query.sort,
                                                                direction: 'asc',
                                                            })
                                                        }
                                                    >
                                                        <option value="">-</option>
                                                        {groupable.map((column) => (
                                                            <option key={column.name} value={column.name}>
                                                                {column.label}
                                                            </option>
                                                        ))}
                                                    </select>
                                                </div>
                                            </div>
                                        </label>
                                        {query.group ? (
                                            <label>
                                                <span className="fi-sr-only">Group direction</span>
                                                <div className="fi-input-wrp fi-fo-select-native">
                                                    <div className="fi-input-wrp-content-ctn">
                                                        <select
                                                            className="fi-select-input"
                                                            aria-label="Group direction"
                                                            value={query.direction || 'asc'}
                                                            onChange={(event) =>
                                                                visit({
                                                                    group: query.group,
                                                                    sort: query.group,
                                                                    direction: event.target.value,
                                                                })
                                                            }
                                                        >
                                                            <option value="asc">Ascending</option>
                                                            <option value="desc">Descending</option>
                                                        </select>
                                                    </div>
                                                </div>
                                            </label>
                                        ) : null}
                                    </div>
                                </div>
                            ) : null}
                        </div>
                        <div>
                            <div className="fi-ta-search-field">
                                <label className="fi-sr-only" htmlFor={`${resource.key}-search`}>
                                    Search
                                </label>
                                <div className="fi-input-wrp">
                                    <div className="fi-input-wrp-prefix fi-input-wrp-prefix-has-content fi-inline">
                                        <Icon d={icons.search} />
                                    </div>
                                    <div className="fi-input-wrp-content-ctn">
                                        <input
                                            id={`${resource.key}-search`}
                                            value={search}
                                            onChange={(event) => setSearch(event.target.value)}
                                            placeholder="Search"
                                            className="fi-input"
                                        />
                                    </div>
                                </div>
                            </div>
                            {resource.filters?.length ? (
                                <IconMenu
                                    label="Filter"
                                    icon={icons.funnel}
                                    className="fi-ta-filters-dropdown"
                                    open={filtersOpen}
                                    align="end"
                                    onOpenChange={(next) => {
                                        setFiltersOpen(next);
                                        if (next) {
                                            setGroupOpen(false);
                                            setColumnsOpen(false);
                                        }
                                    }}
                                >
                                    <div className="fi-ta-filters">
                                        <div className="fi-ta-filters-header">
                                            <h3 className="fi-ta-filters-heading">Filters</h3>
                                            <div>
                                                <button
                                                    type="button"
                                                    className="fi-link fi-size-md fi-color fi-color-danger fi-text-color-600 dark:fi-text-color-300"
                                                    onClick={() => {
                                                        const next: Record<string, string> = {};
                                                        for (const filter of resource.filters ?? []) {
                                                            next[filter.name] = '';
                                                        }
                                                        setDraft(next);
                                                        setFilters(next);
                                                        visit(next);
                                                    }}
                                                >
                                                    <span className="fi-link-label">Reset</span>
                                                </button>
                                            </div>
                                        </div>
                                        <div
                                            className="fi-grid fi-sc-has-gap"
                                            style={{ ['--cols-default' as string]: 'repeat(1, minmax(0, 1fr))' }}
                                        >
                                            {resource.filters.map((filter) => (
                                                <FilterControl
                                                    key={filter.name}
                                                    filter={filter}
                                                    value={draft[filter.name] ?? ''}
                                                    onChange={(value) =>
                                                        setDraft((current) => ({ ...current, [filter.name]: value }))
                                                    }
                                                />
                                            ))}
                                        </div>
                                        <div className="fi-ta-filters-actions-ctn">
                                            <button
                                                type="button"
                                                className={buttonClass.primary}
                                                onClick={() => {
                                                    setFilters(draft);
                                                    visit(draft);
                                                }}
                                            >
                                                Apply filters
                                            </button>
                                        </div>
                                    </div>
                                </IconMenu>
                            ) : null}
                            {resource.columns.some((column) => column.toggleable) ? (
                                <IconMenu
                                    label="Columns"
                                    icon={icons.viewColumns}
                                    className="fi-ta-col-manager-dropdown"
                                    open={columnsOpen}
                                    align="end"
                                    onOpenChange={(next) => {
                                        setColumnsOpen(next);
                                        if (next) {
                                            setGroupOpen(false);
                                            setFiltersOpen(false);
                                        }
                                    }}
                                >
                                    <div className="fi-ta-col-manager">
                                        <div className="fi-ta-col-manager-header">
                                            <h3 className="fi-ta-col-manager-heading">Columns</h3>
                                            <button
                                                type="button"
                                                className="fi-link fi-color-danger"
                                                onClick={() =>
                                                    setHiddenColumns(
                                                        resource.columns
                                                            .filter((column) => column.hidden)
                                                            .map((column) => column.name),
                                                    )
                                                }
                                            >
                                                Reset
                                            </button>
                                        </div>
                                        <div className="fi-ta-col-manager-items">
                                            {resource.columns
                                                .filter((column) => column.toggleable)
                                                .map((column) => (
                                                    <div key={column.name} className="fi-ta-col-manager-item">
                                                        <label className="fi-ta-col-manager-label">
                                                            <input
                                                                type="checkbox"
                                                                className="fi-checkbox-input fi-valid"
                                                                checked={!hiddenColumns.includes(column.name)}
                                                                onChange={() =>
                                                                    setHiddenColumns((current) =>
                                                                        current.includes(column.name)
                                                                            ? current.filter(
                                                                                  (name) => name !== column.name,
                                                                              )
                                                                            : [...current, column.name],
                                                                    )
                                                                }
                                                            />
                                                            <span>{column.label}</span>
                                                        </label>
                                                    </div>
                                                ))}
                                        </div>
                                    </div>
                                </IconMenu>
                            ) : null}
                        </div>
                    </div>
                    <div className="fi-ta-content-ctn">
                        <div className="fi-ta-content">
                            <table className="fi-ta-table">
                                <thead>
                                    <tr>
                                        {visibleColumns.map((column) => {
                                            const sorted = query.sort === column.name;
                                            const ascending = sorted && query.direction !== 'desc';
                                            return (
                                                <th
                                                    key={column.name}
                                                    className={`fi-ta-header-cell${sorted ? ' fi-ta-header-cell-sorted' : ''}`}
                                                    aria-sort={
                                                        column.sortable
                                                            ? sorted
                                                                ? ascending
                                                                    ? 'ascending'
                                                                    : 'descending'
                                                                : 'none'
                                                            : undefined
                                                    }
                                                >
                                                    {column.sortable ? (
                                                        <button
                                                            type="button"
                                                            onClick={() => sort(column.name)}
                                                            className="fi-ta-header-cell-sort-btn"
                                                        >
                                                            {column.label}
                                                            <Icon
                                                                filled
                                                                d={
                                                                    ascending && sorted
                                                                        ? icons.chevronUpSolid
                                                                        : icons.chevronDownSolid
                                                                }
                                                            />
                                                        </button>
                                                    ) : (
                                                        column.label
                                                    )}
                                                </th>
                                            );
                                        })}
                                        <th className="fi-ta-header-cell" />
                                    </tr>
                                </thead>
                                <tbody>
                                    {records.data.length === 0 ? (
                                        <tr className="fi-ta-row">
                                            <td colSpan={visibleColumns.length + 1} className="fi-ta-cell">
                                                <div className="fi-ta-empty-state">
                                                    <div className="fi-ta-empty-state-content">
                                                        <div className="fi-ta-empty-state-icon-bg">
                                                            <Icon d={icons.folder} className="fi-size-lg" />
                                                        </div>
                                                        <h2 className="fi-ta-empty-state-heading">
                                                            No {resource.label.toLowerCase()}
                                                        </h2>
                                                        <p className="fi-ta-empty-state-description">
                                                            Create a {resource.singular.toLowerCase()} to get started.
                                                        </p>
                                                    </div>
                                                </div>
                                            </td>
                                        </tr>
                                    ) : (
                                        records.data.map((row, index) => {
                                            const group = query.group ?? '';
                                            const previous = records.data[index - 1];
                                            const groupValue = group ? cellText(row[group]) : '';
                                            const showGroup =
                                                group !== '' && (!previous || cellText(previous[group]) !== groupValue);
                                            return (
                                                <Fragment key={String(row.id)}>
                                                    {showGroup ? (
                                                        <tr
                                                            key={`${groupValue}-group`}
                                                            className="fi-ta-row fi-ta-group-header-row"
                                                        >
                                                            <td
                                                                colSpan={visibleColumns.length + 1}
                                                                className="fi-ta-group-header-cell"
                                                            >
                                                                <div className="fi-ta-group-header">
                                                                    <div>
                                                                        <h2 className="fi-ta-group-heading">
                                                                            {groupHeading(
                                                                                resource.columns.find(
                                                                                    (column) => column.name === group,
                                                                                ),
                                                                                groupValue,
                                                                            )}
                                                                        </h2>
                                                                    </div>
                                                                </div>
                                                            </td>
                                                        </tr>
                                                    ) : null}
                                                    <tr key={String(row.id)} className="fi-ta-row fi-clickable">
                                                        {visibleColumns.map((column) => (
                                                            <td key={column.name} className="fi-ta-cell">
                                                                <div className="fi-ta-col">
                                                                    <div className="fi-ta-text">
                                                                        <span className="fi-ta-text-item">
                                                                            <Cell
                                                                                column={column}
                                                                                value={row[column.name]}
                                                                            />
                                                                        </span>
                                                                    </div>
                                                                </div>
                                                            </td>
                                                        ))}
                                                        <td className="fi-ta-cell">
                                                            <div
                                                                className="fi-dropdown"
                                                                style={{ position: 'relative' }}
                                                            >
                                                                <button
                                                                    type="button"
                                                                    className="fi-icon-btn fi-size-md"
                                                                    aria-label={`Actions for ${resource.singular}`}
                                                                    aria-expanded={menu === String(row.id)}
                                                                    onClick={() =>
                                                                        setMenu((current) =>
                                                                            current === String(row.id)
                                                                                ? null
                                                                                : String(row.id),
                                                                        )
                                                                    }
                                                                >
                                                                    <Icon d={icons.ellipsis} filled />
                                                                </button>
                                                                {menu === String(row.id) ? (
                                                                    <div
                                                                        className="fi-dropdown-panel"
                                                                        style={{
                                                                            position: 'absolute',
                                                                            insetInlineEnd: 0,
                                                                            zIndex: 20,
                                                                        }}
                                                                    >
                                                                        <div className="fi-dropdown-list">
                                                                            <Link
                                                                                href={`${href}/${String(row.id)}/edit`}
                                                                                className="fi-dropdown-list-item"
                                                                            >
                                                                                <Icon d={icons.pencil} />
                                                                                <span className="fi-dropdown-list-item-label">
                                                                                    Edit
                                                                                </span>
                                                                            </Link>
                                                                            <button
                                                                                type="button"
                                                                                className="fi-dropdown-list-item"
                                                                                onClick={() => {
                                                                                    setMenu(null);
                                                                                    setDeleting(row);
                                                                                }}
                                                                            >
                                                                                <Icon d={icons.trash} />
                                                                                <span className="fi-dropdown-list-item-label">
                                                                                    Delete
                                                                                </span>
                                                                            </button>
                                                                        </div>
                                                                    </div>
                                                                ) : null}
                                                            </div>
                                                        </td>
                                                    </tr>
                                                </Fragment>
                                            );
                                        })
                                    )}
                                </tbody>
                            </table>
                        </div>
                    </div>
                    <div className="fi-pagination fi-simple">
                        {records.prev_page_url ? (
                            <Link href={records.prev_page_url} className="fi-btn fi-size-sm fi-pagination-previous-btn">
                                <Icon d={icons.chevronLeft} className="fi-size-sm" />
                                Previous
                            </Link>
                        ) : (
                            <span className="fi-btn fi-size-sm fi-pagination-previous-btn fi-disabled">
                                <Icon d={icons.chevronLeft} className="fi-size-sm" />
                                Previous
                            </span>
                        )}
                        <span className="fi-pagination-overview">
                            {records.from && records.to
                                ? `Showing ${String(records.from)} to ${String(records.to)} of ${String(records.total)} results`
                                : null}
                        </span>
                        {records.next_page_url ? (
                            <Link href={records.next_page_url} className="fi-btn fi-size-sm fi-pagination-next-btn">
                                Next
                                <Icon d={icons.chevronRight} className="fi-size-sm" />
                            </Link>
                        ) : (
                            <span className="fi-btn fi-size-sm fi-pagination-next-btn fi-disabled">
                                Next
                                <Icon d={icons.chevronRight} className="fi-size-sm" />
                            </span>
                        )}
                    </div>
                </div>
            </Page>
            {deleting ? (
                <Modal
                    title={`Delete ${resource.singular.toLowerCase()}`}
                    description="Are you sure you would like to do this?"
                    onClose={() => setDeleting(null)}
                >
                    <Button color="gray" type="button" onClick={() => setDeleting(null)}>
                        Cancel
                    </Button>
                    <Button
                        color="danger"
                        type="button"
                        onClick={() => {
                            router.delete(`${href}/${String(deleting.id)}`);
                            setDeleting(null);
                        }}
                    >
                        Confirm
                    </Button>
                </Modal>
            ) : null}
        </Shell>
    );
}

function groupHeading(column: Column | undefined, value: string) {
    let text = value || 'Empty';
    if (column?.type === 'date' && value) {
        const date = new Date(value);
        if (!Number.isNaN(date.getTime())) {
            text = date.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
        }
    } else if (value) {
        text = value.charAt(0).toUpperCase() + value.slice(1).replaceAll('_', ' ');
    }
    return column ? `${column.label}: ${text}` : text;
}

function cellText(value: unknown) {
    if (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean') {
        return String(value);
    }

    return '';
}

function Cell({ column, value }: { column: Column; value: unknown }) {
    const text = typeof value === 'string' || typeof value === 'number' ? String(value) : '';
    if (column.type === 'icon' || typeof value === 'boolean') {
        const on = value === true || value === 1 || text === '1' || text === 'true';
        return <Icon d={on ? icons.check : icons.x} className={on ? 'fi-size-md fi-color-success' : 'fi-size-md'} />;
    }
    if (value == null || text === '') {
        return <span className="fi-ta-placeholder">—</span>;
    }
    if (column.type === 'money') {
        const amount = typeof value === 'number' ? value : Number(text);
        return (
            <span>
                {Number.isFinite(amount)
                    ? `$${amount.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`
                    : text}
            </span>
        );
    }
    if (column.type === 'badge') {
        return (
            <span className={badgeClass(text)}>
                {text.charAt(0).toUpperCase() + text.slice(1).replaceAll('_', ' ')}
            </span>
        );
    }
    if (column.type === 'date') {
        return <span>{text.replace('T', ' ').slice(0, 16)}</span>;
    }

    return <span>{text}</span>;
}

function badgeClass(value: string): string {
    const color = badgeColor(value);
    if (color === 'gray') {
        return 'fi-badge';
    }

    return `fi-badge fi-color fi-color-${color} fi-text-color-600 dark:fi-text-color-400`;
}

function badgeColor(value: string): string {
    switch (value) {
        case 'published':
        case 'delivered':
        case 'approved':
        case 'done':
        case 'completed':
        case 'active':
        case 'reimbursed':
            return 'success';
        case 'pending':
        case 'processing':
        case 'draft':
        case 'planning':
        case 'in_progress':
        case 'medium':
        case 'on_hold':
            return 'warning';
        case 'cancelled':
        case 'canceled':
        case 'rejected':
        case 'high':
            return 'danger';
        case 'shipped':
        case 'new':
        case 'low':
            return 'info';
        default:
            return 'gray';
    }
}
