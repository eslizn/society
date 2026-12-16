import type { BadgeColor } from '../../../panel/resources/js/ui';
import { Badge, WebhookBadge } from '../../../panel/resources/js/ui';
import { useT } from '../i18n';

export interface CapabilityChip {
    label: string;
    color: string;
}

export interface AccountSummary {
    id: number;
    kind: 'bot' | 'personal';
    username: string;
    display_name: string;
    telegram_id: string;
    enabled: boolean;
    write_enabled: boolean;
    status: string;
    status_error: string | null;
    member_count: number;
    target_count: number;
    managed_count: number;
}

export interface AccountContext {
    id: number;
    kind: 'bot' | 'personal';
    username: string;
    display_name: string;
    label: string;
    telegram_id: string;
    enabled: boolean;
    write_enabled: boolean;
    status: string;
    status_error: string | null;
    webhook_url?: string;
    webhook_outdated: boolean;
    can_read_all_group_messages: boolean;
    phone_hint?: string;
    last_dialogs_sync_at?: string;
    capabilities: CapabilityChip[];
}

export type SupportLevel = 'full' | 'partial' | 'unsupported';

export interface SupportReport {
    level: SupportLevel;
    summary?: string;
    limitations?: string[];
    missing?: string[];
}

export interface TargetPermissions {
    can_post_messages?: boolean;
    can_edit_messages?: boolean;
    can_delete_messages?: boolean;
    can_restrict_members?: boolean;
    can_pin_messages?: boolean;
    can_send_messages?: boolean;
    can_send_media?: boolean;
    has_protected_content?: boolean;
}

export type SchemaFieldType =
    | 'toggle'
    | 'text'
    | 'textarea'
    | 'number'
    | 'select'
    | 'multi_select'
    | 'checkbox_cards'
    | 'tags'
    | 'target_picker'
    | 'account_picker'
    | 'repeater';

export interface SchemaCondition {
    field: string;
    equals?: unknown;
    in?: unknown[];
}

export interface SchemaOption {
    value: string;
    label: string;
    description?: string;
    icon?: string;
    disabled?: boolean;
    disabled_reason?: string;
}

export interface SchemaField {
    key: string;
    type: SchemaFieldType;
    label: string;
    description?: string;
    placeholder?: string;
    required?: boolean;
    default?: unknown;
    options?: SchemaOption[];
    item_fields?: SchemaField[];
    item_label?: string;
    visible_when?: SchemaCondition;
    disabled?: boolean;
    disabled_reason?: string;
    min?: number;
    max?: number;
    max_items?: number;
}

export interface SchemaSection {
    key: string;
    title: string;
    description?: string;
    icon?: string;
    fields: SchemaField[];
}

export interface FormSchema {
    sections: SchemaSection[];
}

export function badgeColor(color?: string): BadgeColor {
    switch (color) {
        case 'success':
        case 'danger':
        case 'warning':
        case 'info':
        case 'primary':
        case 'gray':
            return color;
        default:
            return 'gray';
    }
}

export function AccountKindBadge({ kind, writeEnabled }: { kind: string; writeEnabled: boolean }) {
    const t = useT();
    return (
        <span className="inline-flex flex-wrap items-center gap-1.5">
            <Badge color={kind === 'bot' ? 'info' : 'primary'}>
                {kind === 'bot' ? t('badge.bot') : t('badge.personal')}
            </Badge>
            {kind === 'personal' ? (
                <Badge color={writeEnabled ? 'success' : 'warning'}>
                    {writeEnabled ? t('badge.active_write') : t('badge.read_only')}
                </Badge>
            ) : null}
        </span>
    );
}

export function AccountConnectionBadge({ kind, status }: { kind: string; status: string }) {
    const t = useT();
    if (kind === 'bot') {
        return <WebhookBadge status={status} />;
    }
    switch (status) {
        case 'connected':
        case 'ok':
            return (
                <Badge color="success" icon="checkCircle">
                    {t('badge.connected')}
                </Badge>
            );
        case 'ready':
            return (
                <Badge color="info" icon="clock">
                    {t('badge.ready')}
                </Badge>
            );
        case 'connecting':
            return (
                <Badge color="warning" icon="clock">
                    {t('badge.connecting')}
                </Badge>
            );
        case 'revoked':
        case 'reauth_required':
        case 'auth_required':
            return (
                <Badge color="danger" icon="exclamationTriangle">
                    {t('badge.reauth_required')}
                </Badge>
            );
        case 'disconnected':
            return <Badge color="gray">{t('badge.disconnected')}</Badge>;
        default:
            return <WebhookBadge status={status} />;
    }
}

export function SupportLevelBadge({ level }: { level: SupportLevel }) {
    const t = useT();
    switch (level) {
        case 'full':
            return (
                <Badge color="success" icon="checkCircle">
                    {t('badge.support_full')}
                </Badge>
            );
        case 'partial':
            return (
                <Badge color="warning" icon="exclamationTriangle">
                    {t('badge.support_partial')}
                </Badge>
            );
        default:
            return (
                <Badge color="danger" icon="xCircle">
                    {t('badge.support_unsupported')}
                </Badge>
            );
    }
}

export function ChatTypeBadge({ chatType }: { chatType: string }) {
    const t = useT();
    switch (chatType) {
        case 'channel':
            return <Badge color="primary">{t('badge.chat_channel')}</Badge>;
        case 'supergroup':
            return <Badge color="info">{t('badge.chat_supergroup')}</Badge>;
        case 'group':
            return <Badge color="info">{t('badge.chat_group')}</Badge>;
        case 'private':
            return <Badge color="gray">{t('badge.chat_private')}</Badge>;
        default:
            return <Badge color="gray">{chatType}</Badge>;
    }
}

export function RoleBadge({ role }: { role: string }) {
    const t = useT();
    switch (role) {
        case 'creator':
            return <Badge color="primary">{t('badge.role_creator')}</Badge>;
        case 'administrator':
            return <Badge color="success">{t('badge.role_admin')}</Badge>;
        case 'member':
            return <Badge color="gray">{t('badge.role_member')}</Badge>;
        case 'restricted':
            return <Badge color="warning">{t('badge.role_restricted')}</Badge>;
        case 'left':
        case 'kicked':
            return <Badge color="danger">{role === 'kicked' ? t('badge.role_removed') : t('badge.role_left')}</Badge>;
        default:
            return <Badge color="gray">{role || t('badge.role_unknown')}</Badge>;
    }
}
