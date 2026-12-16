import type { BadgeColor } from '../../../panel/resources/js/ui';
import { Badge, WebhookBadge } from '../../../panel/resources/js/ui';
import { useT } from '../i18n';

export interface CapabilityChip {
    label: string;
    color: string;
}

export interface PlatformCatalogItem {
    key: string;
    label: string;
    description: string;
    icon: string;
    tier: 'official_api' | 'remote_rpa';
    category: string;
    integrated: boolean;
}

export interface ExecutorNodeSummary {
    id: number;
    name: string;
    token_prefix: string;
    platforms: string[];
    region_tag: string;
    max_concurrency: number;
    status: string;
    live: boolean;
    last_heartbeat_at?: string;
    worker_version?: string;
    browser?: string;
    active_jobs?: number;
    host?: string;
    last_error?: string;
    account_count: number;
    pending_tasks: number;
    created_at?: string;
}

export interface AccountSummary {
    id: number;
    platform?: string;
    platform_label?: string;
    kind: string;
    account_type?: string;
    auth_type?: string;
    external_id?: string;
    username: string;
    display_name: string;
    telegram_id: string;
    api_tier?: string;
    token_expiring_soon?: boolean;
    executor_node_id?: number | null;
    executor_node_name?: string;
    risk_cooldown_until?: string;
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
    platform?: string;
    platform_label?: string;
    kind: string;
    account_type?: string;
    auth_type?: string;
    external_id?: string;
    username: string;
    display_name: string;
    label: string;
    telegram_id: string;
    enabled: boolean;
    write_enabled: boolean;
    status: string;
    status_error: string | null;
    verified?: boolean;
    api_tier?: string;
    instagram_page_name?: string;
    token_expires_at?: string;
    token_expiring_soon?: boolean;
    has_refresh_token?: boolean;
    executor_node_id?: number | null;
    executor_node_name?: string;
    executor_node_online?: boolean;
    risk_cooldown_until?: string;
    metrics_synced_at?: string;
    webhook_url?: string;
    webhook_token?: string;
    has_encoding_aes_key?: boolean;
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

export function PlatformBadge({ platform, label }: { platform?: string; label?: string }) {
    const color: BadgeColor =
        platform === 'telegram'
            ? 'info'
            : platform === 'wechat_oa' || platform === 'wechat_channels'
              ? 'success'
              : platform === 'instagram' || platform === 'xiaohongshu'
                ? 'danger'
                : 'gray';
    return <Badge color={color}>{label || platform || 'Telegram'}</Badge>;
}

export function PluginCategoryBadge({ category }: { category?: string }) {
    const t = useT();
    switch (category) {
        case 'im':
            return <Badge color="info">{t('badge.cat_im')}</Badge>;
        case 'relay':
            return <Badge color="primary">{t('badge.cat_relay')}</Badge>;
        case 'publishing':
            return <Badge color="success">{t('badge.cat_publishing')}</Badge>;
        case 'engagement':
            return <Badge color="warning">{t('badge.cat_engagement')}</Badge>;
        case 'analytics':
            return <Badge color="gray">{t('badge.cat_analytics')}</Badge>;
        default:
            return null;
    }
}

export function AccountKindBadge({ kind, writeEnabled }: { kind: string; writeEnabled: boolean }) {
    const t = useT();
    let label = kind;
    let color: BadgeColor = 'primary';
    switch (kind) {
        case 'bot':
            label = t('badge.bot');
            color = 'info';
            break;
        case 'personal':
            label = t('badge.personal');
            color = 'primary';
            break;
        case 'service_account':
            label = t('badge.type_service');
            color = 'success';
            break;
        case 'subscription':
            label = t('badge.type_subscription');
            color = 'info';
            break;
        case 'business':
            label = t('badge.type_business');
            color = 'primary';
            break;
        case 'creator':
            label = t('badge.type_creator');
            color = 'warning';
            break;
        case 'standard':
            label = t('badge.type_standard');
            color = 'gray';
            break;
    }

    return (
        <span className="inline-flex flex-wrap items-center gap-1.5">
            <Badge color={color}>{label}</Badge>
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
    if (status === 'cooldown') {
        return (
            <Badge color="warning" icon="clock">
                {t('badge.cooldown')}
            </Badge>
        );
    }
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
        case 'chat_channel':
            return <Badge color="primary">{t('badge.chat_channel')}</Badge>;
        case 'supergroup':
        case 'chat_supergroup':
            return <Badge color="info">{t('badge.chat_supergroup')}</Badge>;
        case 'group':
        case 'chat_group':
            return <Badge color="info">{t('badge.chat_group')}</Badge>;
        case 'private':
        case 'chat_private':
            return <Badge color="gray">{t('badge.chat_private')}</Badge>;
        case 'social_draft_box':
            return <Badge color="warning">{t('badge.social_draft_box')}</Badge>;
        case 'social_feed':
            return <Badge color="success">{t('badge.social_feed')}</Badge>;
        default:
            return <Badge color="gray">{chatType}</Badge>;
    }
}

export function RoleBadge({ role }: { role: string }) {
    const t = useT();
    switch (role) {
        case 'owner':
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

export function ContentStatusBadge({ status }: { status: string }) {
    const t = useT();
    switch (status) {
        case 'published':
            return (
                <Badge color="success" dot>
                    {t('badge.content_published')}
                </Badge>
            );
        case 'publishing':
            return (
                <Badge color="info" dot>
                    {t('badge.content_publishing')}
                </Badge>
            );
        case 'scheduled':
            return (
                <Badge color="primary" icon="clock">
                    {t('badge.content_scheduled')}
                </Badge>
            );
        case 'partial_failed':
            return (
                <Badge color="warning" dot>
                    {t('badge.content_partial_failed')}
                </Badge>
            );
        case 'failed':
            return (
                <Badge color="danger" dot>
                    {t('badge.content_failed')}
                </Badge>
            );
        default:
            return <Badge color="gray">{t('badge.content_draft')}</Badge>;
    }
}

export function PublicationStatusBadge({ status }: { status: string }) {
    const t = useT();
    switch (status) {
        case 'published':
            return (
                <Badge color="success" icon="checkCircle">
                    {t('badge.pub_published')}
                </Badge>
            );
        case 'draft_saved':
            return (
                <Badge color="success" icon="checkCircle">
                    {t('badge.pub_draft_saved')}
                </Badge>
            );
        case 'scheduled':
            return (
                <Badge color="primary" icon="clock">
                    {t('badge.pub_scheduled')}
                </Badge>
            );
        case 'queued':
            return (
                <Badge color="info" icon="clock">
                    {t('badge.pub_queued')}
                </Badge>
            );
        case 'publishing':
            return (
                <Badge color="info" dot>
                    {t('badge.pub_publishing')}
                </Badge>
            );
        case 'failed':
            return (
                <Badge color="danger" icon="xCircle">
                    {t('badge.pub_failed')}
                </Badge>
            );
        case 'cancelled':
            return <Badge color="gray">{t('badge.pub_cancelled')}</Badge>;
        default:
            return <Badge color="gray">{t('badge.pub_pending')}</Badge>;
    }
}
