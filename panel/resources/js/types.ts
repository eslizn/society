export type Locale = 'en' | 'zh-CN';
export type LocalePreference = 'auto' | Locale;

export interface I18nProps {
    locale: Locale;
    preference: LocalePreference;
    detected: Locale;
    fallback: Locale;
    endpoint: string;
}

export interface Account {
    name: string;
    email: string;
}

export interface NavItem {
    key: string;
    label: string;
    href: string;
    icon: string;
    badge?: string;
    exact?: boolean;
}

export interface Stat {
    label: string;
    value: string;
    hint: string;
    chart?: number[];
    color?: string;
    icon?: string;
}

export interface NavGroup {
    group: string;
    items: NavItem[];
}

export interface AccountOption {
    id: number;
    platform?: string;
    kind: string;
    username: string;
    display_name?: string;
    enabled: boolean;
    write_enabled: boolean;
    status?: string;
}

export interface Notification {
    status: string;
    title: string;
    body?: string;
}

export interface PanelShell {
    brand: string;
    path: string;
    user: Account | null;
    navigation: NavGroup[];
    logout: string;
    accounts?: AccountOption[];
    current_account_id?: number;
}

export interface Option {
    value: string;
    label: string;
}

export interface Field {
    name: string;
    label: string;
    type: 'text' | 'textarea' | 'select' | 'toggle' | 'date' | 'remote' | 'buttons' | 'checks' | 'rich' | 'repeater';
    required?: boolean;
    options?: Option[];
    source?: string;
    help?: string;
    prefix?: string;
    span?: number;
    slugInto?: string;
    item?: Field[];
}

export interface FormNode {
    kind: 'section' | 'tabs' | 'tab';
    label?: string;
    icon?: string;
    columns?: number;
    span?: number;
    collapsible?: boolean;
    show?: 'create' | 'edit';
    nodes?: FormNode[];
    fields?: Field[];
}

export interface Filter {
    name: string;
    label: string;
    type: 'select' | 'date';
    options?: Option[];
}

export interface Column {
    name: string;
    label: string;
    type: 'text' | 'date' | 'badge' | 'money' | 'icon';
    sortable?: boolean;
    toggleable?: boolean;
    hidden?: boolean;
    groupable?: boolean;
    alignEnd?: boolean;
    defaultSort?: boolean;
}

export interface ResourceDesc {
    key: string;
    label: string;
    singular: string;
    fields: Field[];
    columns: Column[];
    filters?: Filter[];
    layout?: FormNode[];
}

export interface Paginator<T> {
    data: T[];
    current_page: number;
    last_page: number;
    from: number | null;
    to: number | null;
    total: number;
    prev_page_url: string | null;
    next_page_url: string | null;
}

export interface ListQuery {
    search: string;
    sort: string;
    direction: string;
    filters?: Record<string, string>;
    group?: string;
}

export type Row = Record<string, unknown>;
