import type { FormEvent } from 'react';
import { useState } from 'react';
import { useForm } from '@inertiajs/react';

import { Icon, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    Button,
    Callout,
    CopyButton,
    DescriptionList,
    DescriptionRow,
    Field,
    Modal,
    Page,
    Section,
    SelectField,
    Shell,
    TextArea,
    TextInput,
    Toggle,
    buttonClass,
} from '../../../../panel/resources/js/ui';
import { PersonalLoginPanel } from '../../components/PersonalLoginPanel';
import { RemoteLoginPanel } from '../../components/RemoteLoginPanel';
import type { AccountContext, ExecutorNodeSummary } from '../../components/panelHelpers';
import { AccountConnectionBadge, AccountKindBadge } from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface Props {
    panel: PanelShell;
    account: AccountContext;
    executor_nodes?: ExecutorNodeSummary[];
    personal_auth_configured: boolean;
    x_oauth_configured?: boolean;
    instagram_oauth_configured?: boolean;
}

export default function AccountSettings({
    panel,
    account,
    executor_nodes: executorNodes = [],
    personal_auth_configured: personalAuthConfigured,
    x_oauth_configured: xOAuthConfigured = false,
    instagram_oauth_configured: igOAuthConfigured = false,
}: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const [replacing, setReplacing] = useState(false);
    const [editingWeChat, setEditingWeChat] = useState(false);
    const [editingX, setEditingX] = useState(false);
    const [editingInstagram, setEditingInstagram] = useState(false);
    const [deleting, setDeleting] = useState(false);
    const [confirmingActiveWrite, setConfirmingActiveWrite] = useState(false);

    const webhookForm = useForm({});
    const refreshForm = useForm({});
    const tokenForm = useForm({ token: '' });
    const wechatForm = useForm({
        display_name: account.display_name || '',
        account_type: account.account_type || 'service_account',
        verified: Boolean(account.verified),
        app_secret: '',
        webhook_token: account.webhook_token || '',
        encoding_aes_key: '',
        clear_aes_key: false,
    });
    const xForm = useForm({
        display_name: account.display_name || '',
        api_tier: account.api_tier || 'free',
        access_token: '',
        refresh_token: '',
    });
    const igForm = useForm({
        display_name: account.display_name || '',
        account_type: account.account_type || 'business',
        webhook_token: account.webhook_token || '',
        access_token: '',
    });
    const writeForm = useForm({ write_enabled: !account.write_enabled });
    const remoteForm = useForm({
        display_name: account.display_name || '',
        executor_node_id: account.executor_node_id ? String(account.executor_node_id) : '0',
        cookies: '',
    });
    const cooldownForm = useForm({ clear_cooldown: true });
    const deleteForm = useForm({});

    function closeTokenModal() {
        if (tokenForm.processing) {
            return;
        }
        setReplacing(false);
        tokenForm.setDefaults('token', '');
        tokenForm.setData('token', '');
        tokenForm.clearErrors();
    }

    function submitToken(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        tokenForm.post(`${prefix}/accounts/${account.id}/token`, {
            preserveScroll: true,
            only: ['account', 'panel'],
            onSuccess: (page) => {
                const notice = page.flash?.notification as { status?: string } | undefined;
                if (notice?.status !== 'danger') {
                    setReplacing(false);
                    tokenForm.setDefaults('token', '');
                    tokenForm.setData('token', '');
                }
            },
        });
    }

    function submitWeChatCreds(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        wechatForm.post(`${prefix}/accounts/${account.id}/wechat-oa`, {
            preserveScroll: true,
            only: ['account', 'panel'],
            onSuccess: (page) => {
                const notice = page.flash?.notification as { status?: string } | undefined;
                if (notice?.status !== 'danger') {
                    setEditingWeChat(false);
                    wechatForm.setData('app_secret', '');
                    wechatForm.setData('encoding_aes_key', '');
                    wechatForm.setData('clear_aes_key', false);
                }
            },
        });
    }

    function submitXSettings(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        xForm.post(`${prefix}/accounts/${account.id}/x`, {
            preserveScroll: true,
            only: ['account', 'panel'],
            onSuccess: (page) => {
                const notice = page.flash?.notification as { status?: string } | undefined;
                if (notice?.status !== 'danger') {
                    setEditingX(false);
                    xForm.setData('access_token', '');
                    xForm.setData('refresh_token', '');
                }
            },
        });
    }

    function submitInstagramSettings(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        igForm.post(`${prefix}/accounts/${account.id}/instagram`, {
            preserveScroll: true,
            only: ['account', 'panel'],
            onSuccess: (page) => {
                const notice = page.flash?.notification as { status?: string } | undefined;
                if (notice?.status !== 'danger') {
                    setEditingInstagram(false);
                    igForm.setData('access_token', '');
                }
            },
        });
    }

    function refreshOAuthToken() {
        refreshForm.post(`${prefix}/accounts/${account.id}/token/refresh`, {
            preserveScroll: true,
            only: ['account', 'panel'],
        });
    }

    function syncWebhook() {
        webhookForm.post(`${prefix}/accounts/${account.id}/webhook`, {
            preserveScroll: true,
            only: ['account', 'panel'],
        });
    }

    function submitRemoteSettings(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        const nodeId = Number(remoteForm.data.executor_node_id) || 0;
        remoteForm.transform((d) => ({
            display_name: d.display_name,
            executor_node_id: nodeId,
            cookies: d.cookies,
        }));
        remoteForm.post(`${prefix}/accounts/${account.id}/remote`, {
            preserveScroll: true,
            only: ['account', 'panel'],
            onSuccess: () => {
                remoteForm.setData('cookies', '');
            },
        });
    }

    function clearCooldown() {
        cooldownForm.post(`${prefix}/accounts/${account.id}/remote`, {
            preserveScroll: true,
            only: ['account', 'panel'],
        });
    }

    function setWriteEnabled(next: boolean) {
        writeForm.transform(() => ({ write_enabled: next }));
        writeForm.post(`${prefix}/accounts/${account.id}/write-enabled`, {
            preserveScroll: true,
            only: ['account', 'panel'],
            onFinish: () => setConfirmingActiveWrite(false),
        });
    }

    function closeDeleteModal() {
        if (deleteForm.processing) {
            return;
        }
        setDeleting(false);
    }

    function confirmDelete() {
        deleteForm.post(`${prefix}/accounts/${account.id}/delete`, {
            onError: () => setDeleting(false),
        });
    }

    const webhookActionLabel = account.webhook_outdated
        ? t('settings.webhook_upgrade')
        : account.status === 'ok'
          ? t('settings.webhook_reregister')
          : account.status === 'failed'
            ? t('settings.webhook_retry')
            : t('settings.webhook_register');

    const isWeChat = account.platform === 'wechat_oa';
    const isX = account.platform === 'x';
    const isInstagram = account.platform === 'instagram';
    const isRemoteRPA =
        account.platform === 'xiaohongshu' || account.platform === 'douyin' || account.platform === 'wechat_channels';

    return (
        <Shell>
            <Page title={t('settings.title')} subheading={account.label}>
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {isWeChat ? (
                        <>
                            <Section
                                icon="globe"
                                title={t('settings.wechat_webhook_title')}
                                description={t('settings.wechat_webhook_desc')}
                            >
                                <div className="grid gap-4">
                                    {account.status_error ? (
                                        <Callout
                                            color="danger"
                                            title={t('overview.connection_issue')}
                                            description={account.status_error}
                                        />
                                    ) : null}
                                    <DescriptionList>
                                        <DescriptionRow label={t('settings.row_status')}>
                                            <AccountConnectionBadge kind={account.kind} status={account.status} />
                                        </DescriptionRow>
                                        {account.webhook_url ? (
                                            <DescriptionRow label={t('settings.row_endpoint')}>
                                                <span className="fi-mono break-all text-end">
                                                    {account.webhook_url}
                                                </span>
                                                <CopyButton
                                                    value={account.webhook_url}
                                                    label={t('overview.copy_webhook_url')}
                                                />
                                            </DescriptionRow>
                                        ) : null}
                                        {account.webhook_token ? (
                                            <DescriptionRow label={t('settings.wechat_token_label')}>
                                                <span className="fi-mono break-all text-end">
                                                    {account.webhook_token}
                                                </span>
                                                <CopyButton
                                                    value={account.webhook_token}
                                                    label={t('settings.wechat_copy_token')}
                                                />
                                            </DescriptionRow>
                                        ) : null}
                                        <DescriptionRow label={t('settings.wechat_encryption_label')}>
                                            <Badge color={account.has_encoding_aes_key ? 'success' : 'gray'}>
                                                {account.has_encoding_aes_key
                                                    ? t('settings.wechat_safe_mode')
                                                    : t('settings.wechat_plaintext_mode')}
                                            </Badge>
                                        </DescriptionRow>
                                    </DescriptionList>
                                </div>
                            </Section>

                            <Section
                                icon="key"
                                title={t('settings.wechat_creds_title')}
                                description={t('settings.wechat_creds_desc')}
                                actions={
                                    <Button
                                        color="gray"
                                        size="sm"
                                        type="button"
                                        icon="key"
                                        onClick={() => setEditingWeChat(true)}
                                    >
                                        {t('settings.wechat_edit_creds')}
                                    </Button>
                                }
                            >
                                <DescriptionList>
                                    <DescriptionRow label={t('accounts.wechat_app_id')}>
                                        <span className="fi-mono">{account.external_id}</span>
                                    </DescriptionRow>
                                    <DescriptionRow label={t('overview.row_account_type')}>
                                        <AccountKindBadge
                                            kind={account.account_type || account.kind}
                                            writeEnabled={account.write_enabled}
                                        />
                                    </DescriptionRow>
                                    <DescriptionRow label={t('overview.row_verification')}>
                                        <Badge color={account.verified ? 'success' : 'warning'}>
                                            {account.verified ? t('badge.verified') : t('badge.unverified')}
                                        </Badge>
                                    </DescriptionRow>
                                    <DescriptionRow label={t('settings.row_credential')}>
                                        <Badge color="success" icon="shieldCheck">
                                            {t('settings.configured')}
                                        </Badge>
                                        <span className="text-xs font-normal text-gray-500 dark:text-gray-400">
                                            {t('settings.encrypted_in_db')}
                                        </span>
                                    </DescriptionRow>
                                </DescriptionList>
                            </Section>

                            <Section
                                icon="shieldCheck"
                                title={t('settings.guardrail_title_generic')}
                                description={t('settings.guardrail_desc_generic')}
                                actions={
                                    account.write_enabled ? (
                                        <Button
                                            color="gray"
                                            size="sm"
                                            type="button"
                                            icon="shieldCheck"
                                            loading={writeForm.processing}
                                            onClick={() => setWriteEnabled(false)}
                                        >
                                            {t('settings.switch_readonly')}
                                        </Button>
                                    ) : (
                                        <Button
                                            color="primary"
                                            size="sm"
                                            type="button"
                                            icon="check"
                                            loading={writeForm.processing}
                                            onClick={() => setWriteEnabled(true)}
                                        >
                                            {t('settings.enable_active_write')}
                                        </Button>
                                    )
                                }
                            >
                                <DescriptionList>
                                    <DescriptionRow label={t('settings.row_write_mode')}>
                                        <Badge color={account.write_enabled ? 'success' : 'warning'}>
                                            {account.write_enabled
                                                ? t('badge.active_write')
                                                : t('badge.read_only_safe_mode')}
                                        </Badge>
                                    </DescriptionRow>
                                </DescriptionList>
                            </Section>
                        </>
                    ) : isX ? (
                        <>
                            <Section
                                icon="paperAirplane"
                                title={t('settings.x_title')}
                                description={t('settings.x_desc')}
                                actions={
                                    <div className="flex flex-wrap items-center gap-2">
                                        {account.has_refresh_token ? (
                                            <Button
                                                color="gray"
                                                size="sm"
                                                type="button"
                                                icon="refresh"
                                                loading={refreshForm.processing}
                                                onClick={refreshOAuthToken}
                                            >
                                                {refreshForm.processing
                                                    ? t('settings.oauth_refreshing')
                                                    : t('settings.oauth_refresh_btn')}
                                            </Button>
                                        ) : null}
                                        {xOAuthConfigured ? (
                                            <a
                                                href={`${prefix}/oauth/x/start?account_id=${account.id}&api_tier=${encodeURIComponent(account.api_tier || 'free')}`}
                                                className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                            >
                                                <Icon d={icons.key} className="fi-size-sm" />
                                                {t('settings.oauth_reconnect_btn')}
                                            </a>
                                        ) : null}
                                        <Button
                                            color="primary"
                                            size="sm"
                                            type="button"
                                            icon="pencil"
                                            onClick={() => setEditingX(true)}
                                        >
                                            {t('settings.x_edit_btn')}
                                        </Button>
                                    </div>
                                }
                            >
                                <div className="grid gap-4">
                                    {account.status_error ? (
                                        <Callout
                                            color="danger"
                                            title={t('overview.connection_issue')}
                                            description={account.status_error}
                                        />
                                    ) : account.token_expiring_soon ? (
                                        <Callout
                                            color="warning"
                                            title={t('settings.token_expiring_warn_title')}
                                            description={t('settings.token_expiring_warn_desc')}
                                        />
                                    ) : null}
                                    <DescriptionList>
                                        <DescriptionRow label={t('settings.row_status')}>
                                            <AccountConnectionBadge kind={account.kind} status={account.status} />
                                        </DescriptionRow>
                                        <DescriptionRow label={t('overview.row_api_tier')}>
                                            <Badge
                                                color={
                                                    account.api_tier === 'pro'
                                                        ? 'primary'
                                                        : account.api_tier === 'basic'
                                                          ? 'success'
                                                          : 'gray'
                                                }
                                            >
                                                {(account.api_tier || 'free').toUpperCase()}
                                            </Badge>
                                        </DescriptionRow>
                                        {account.token_expires_at ? (
                                            <DescriptionRow label={t('settings.token_expires_label')}>
                                                <span className="fi-mono">{account.token_expires_at}</span>
                                            </DescriptionRow>
                                        ) : null}
                                        <DescriptionRow label={t('settings.row_credential')}>
                                            <Badge color="success" icon="shieldCheck">
                                                {t('settings.configured')}
                                            </Badge>
                                            <span className="text-xs font-normal text-gray-500 dark:text-gray-400">
                                                {t('settings.encrypted_in_db')}
                                            </span>
                                        </DescriptionRow>
                                    </DescriptionList>
                                </div>
                            </Section>

                            <Section
                                icon="shieldCheck"
                                title={t('settings.guardrail_title_generic')}
                                description={t('settings.guardrail_desc_generic')}
                                actions={
                                    account.write_enabled ? (
                                        <Button
                                            color="gray"
                                            size="sm"
                                            type="button"
                                            icon="shieldCheck"
                                            loading={writeForm.processing}
                                            onClick={() => setWriteEnabled(false)}
                                        >
                                            {t('settings.switch_readonly')}
                                        </Button>
                                    ) : (
                                        <Button
                                            color="primary"
                                            size="sm"
                                            type="button"
                                            icon="check"
                                            loading={writeForm.processing}
                                            onClick={() => setWriteEnabled(true)}
                                        >
                                            {t('settings.enable_active_write')}
                                        </Button>
                                    )
                                }
                            >
                                <DescriptionList>
                                    <DescriptionRow label={t('settings.row_write_mode')}>
                                        <Badge color={account.write_enabled ? 'success' : 'warning'}>
                                            {account.write_enabled
                                                ? t('badge.active_write')
                                                : t('badge.read_only_safe_mode')}
                                        </Badge>
                                    </DescriptionRow>
                                </DescriptionList>
                            </Section>
                        </>
                    ) : isInstagram ? (
                        <>
                            <Section
                                icon="photo"
                                title={t('settings.ig_title')}
                                description={t('settings.ig_desc')}
                                actions={
                                    <div className="flex flex-wrap items-center gap-2">
                                        {igOAuthConfigured ? (
                                            <>
                                                <Button
                                                    color="gray"
                                                    size="sm"
                                                    type="button"
                                                    icon="refresh"
                                                    loading={refreshForm.processing}
                                                    onClick={refreshOAuthToken}
                                                >
                                                    {refreshForm.processing
                                                        ? t('settings.oauth_refreshing')
                                                        : t('settings.oauth_refresh_btn')}
                                                </Button>
                                                <a
                                                    href={`${prefix}/oauth/instagram/start?account_id=${account.id}&account_type=${encodeURIComponent(account.account_type || 'business')}`}
                                                    className={buttonClass.gray.replace('fi-size-md', 'fi-size-sm')}
                                                >
                                                    <Icon d={icons.key} className="fi-size-sm" />
                                                    {t('settings.oauth_reconnect_btn')}
                                                </a>
                                            </>
                                        ) : null}
                                        <Button
                                            color="primary"
                                            size="sm"
                                            type="button"
                                            icon="pencil"
                                            onClick={() => setEditingInstagram(true)}
                                        >
                                            {t('settings.ig_edit_btn')}
                                        </Button>
                                    </div>
                                }
                            >
                                <div className="grid gap-4">
                                    {account.status_error ? (
                                        <Callout
                                            color="danger"
                                            title={t('overview.connection_issue')}
                                            description={account.status_error}
                                        />
                                    ) : account.token_expiring_soon ? (
                                        <Callout
                                            color="warning"
                                            title={t('settings.token_expiring_warn_title')}
                                            description={t('settings.token_expiring_warn_desc')}
                                        />
                                    ) : null}
                                    <DescriptionList>
                                        <DescriptionRow label={t('settings.row_status')}>
                                            <AccountConnectionBadge kind={account.kind} status={account.status} />
                                        </DescriptionRow>
                                        <DescriptionRow label={t('overview.row_account_type')}>
                                            <AccountKindBadge
                                                kind={account.account_type || account.kind}
                                                writeEnabled={account.write_enabled}
                                            />
                                        </DescriptionRow>
                                        {account.instagram_page_name ? (
                                            <DescriptionRow label={t('overview.row_ig_page')}>
                                                {account.instagram_page_name}
                                            </DescriptionRow>
                                        ) : null}
                                        {account.token_expires_at ? (
                                            <DescriptionRow label={t('settings.token_expires_label')}>
                                                <span className="fi-mono">{account.token_expires_at}</span>
                                            </DescriptionRow>
                                        ) : null}
                                        {account.webhook_url ? (
                                            <DescriptionRow label={t('settings.row_endpoint')}>
                                                <span className="fi-mono break-all text-end">
                                                    {account.webhook_url}
                                                </span>
                                                <CopyButton
                                                    value={account.webhook_url}
                                                    label={t('overview.copy_webhook_url')}
                                                />
                                            </DescriptionRow>
                                        ) : null}
                                        {account.webhook_token ? (
                                            <DescriptionRow label={t('settings.wechat_token_label')}>
                                                <span className="fi-mono break-all text-end">
                                                    {account.webhook_token}
                                                </span>
                                                <CopyButton
                                                    value={account.webhook_token}
                                                    label={t('settings.wechat_copy_token')}
                                                />
                                            </DescriptionRow>
                                        ) : null}
                                    </DescriptionList>
                                </div>
                            </Section>

                            <Section
                                icon="shieldCheck"
                                title={t('settings.guardrail_title_generic')}
                                description={t('settings.guardrail_desc_generic')}
                                actions={
                                    account.write_enabled ? (
                                        <Button
                                            color="gray"
                                            size="sm"
                                            type="button"
                                            icon="shieldCheck"
                                            loading={writeForm.processing}
                                            onClick={() => setWriteEnabled(false)}
                                        >
                                            {t('settings.switch_readonly')}
                                        </Button>
                                    ) : (
                                        <Button
                                            color="primary"
                                            size="sm"
                                            type="button"
                                            icon="check"
                                            loading={writeForm.processing}
                                            onClick={() => setWriteEnabled(true)}
                                        >
                                            {t('settings.enable_active_write')}
                                        </Button>
                                    )
                                }
                            >
                                <DescriptionList>
                                    <DescriptionRow label={t('settings.row_write_mode')}>
                                        <Badge color={account.write_enabled ? 'success' : 'warning'}>
                                            {account.write_enabled
                                                ? t('badge.active_write')
                                                : t('badge.read_only_safe_mode')}
                                        </Badge>
                                    </DescriptionRow>
                                </DescriptionList>
                            </Section>
                        </>
                    ) : account.kind === 'bot' ? (
                        <>
                            <Section
                                icon="globe"
                                title={t('settings.webhook_title')}
                                description={t('settings.webhook_description')}
                                actions={
                                    <Button
                                        color={
                                            account.status === 'failed'
                                                ? 'danger'
                                                : account.webhook_outdated
                                                  ? 'primary'
                                                  : 'gray'
                                        }
                                        size="sm"
                                        type="button"
                                        icon="refresh"
                                        loading={webhookForm.processing}
                                        onClick={syncWebhook}
                                    >
                                        {webhookForm.processing
                                            ? t('settings.webhook_registering')
                                            : webhookActionLabel}
                                    </Button>
                                }
                            >
                                <div className="grid gap-4">
                                    {account.status_error ? (
                                        <Callout
                                            color="danger"
                                            title={t('settings.webhook_failed_title')}
                                            description={account.status_error}
                                        />
                                    ) : account.webhook_outdated ? (
                                        <Callout
                                            color="warning"
                                            title={t('settings.webhook_upgrade_title')}
                                            description={t('settings.webhook_upgrade_description')}
                                        />
                                    ) : null}
                                    <DescriptionList>
                                        <DescriptionRow label={t('settings.row_status')}>
                                            <AccountConnectionBadge kind={account.kind} status={account.status} />
                                        </DescriptionRow>
                                        <DescriptionRow label={t('settings.row_privacy')}>
                                            <Badge color={account.can_read_all_group_messages ? 'success' : 'warning'}>
                                                {account.can_read_all_group_messages
                                                    ? t('settings.privacy_disabled')
                                                    : t('settings.privacy_enabled')}
                                            </Badge>
                                        </DescriptionRow>
                                        {account.webhook_url ? (
                                            <DescriptionRow label={t('settings.row_endpoint')}>
                                                <span className="fi-mono break-all text-end">
                                                    {account.webhook_url}
                                                </span>
                                                <CopyButton
                                                    value={account.webhook_url}
                                                    label={t('overview.copy_webhook_url')}
                                                />
                                            </DescriptionRow>
                                        ) : null}
                                    </DescriptionList>
                                </div>
                            </Section>

                            <Section
                                icon="key"
                                title={t('settings.token_title')}
                                description={t('settings.token_description')}
                                actions={
                                    <Button
                                        color="gray"
                                        size="sm"
                                        type="button"
                                        icon="key"
                                        onClick={() => setReplacing(true)}
                                    >
                                        {t('settings.replace_token')}
                                    </Button>
                                }
                            >
                                <DescriptionList>
                                    <DescriptionRow label={t('settings.row_credential')}>
                                        <Badge color="success" icon="shieldCheck">
                                            {t('settings.configured')}
                                        </Badge>
                                        <span className="text-xs font-normal text-gray-500 dark:text-gray-400">
                                            {t('settings.encrypted_in_db')}
                                        </span>
                                    </DescriptionRow>
                                </DescriptionList>
                            </Section>
                        </>
                    ) : (
                        <>
                            <Section
                                icon="shieldCheck"
                                title={
                                    isRemoteRPA ? t('settings.guardrail_title_generic') : t('settings.guardrail_title')
                                }
                                description={
                                    isRemoteRPA ? t('settings.rpa_guardrail_desc') : t('settings.guardrail_description')
                                }
                                actions={
                                    account.write_enabled ? (
                                        <Button
                                            color="gray"
                                            size="sm"
                                            type="button"
                                            icon="shieldCheck"
                                            className="shrink-0 whitespace-nowrap"
                                            loading={writeForm.processing}
                                            onClick={() => setWriteEnabled(false)}
                                        >
                                            {t('settings.switch_readonly')}
                                        </Button>
                                    ) : (
                                        <Button
                                            color="danger"
                                            outlined
                                            size="sm"
                                            type="button"
                                            icon="exclamationTriangle"
                                            className="shrink-0 whitespace-nowrap"
                                            loading={writeForm.processing}
                                            onClick={() => setConfirmingActiveWrite(true)}
                                        >
                                            {t('settings.enable_active_write')}
                                        </Button>
                                    )
                                }
                            >
                                <div className="grid gap-4">
                                    <Callout
                                        color={account.write_enabled ? 'warning' : 'info'}
                                        title={
                                            account.write_enabled
                                                ? t('settings.active_write_callout_title')
                                                : t('settings.readonly_callout_title')
                                        }
                                        description={
                                            account.write_enabled
                                                ? isRemoteRPA
                                                    ? t('settings.rpa_active_write_callout_desc')
                                                    : t('settings.active_write_callout_desc')
                                                : isRemoteRPA
                                                  ? t('settings.rpa_readonly_callout_desc')
                                                  : t('settings.readonly_callout_desc')
                                        }
                                    />
                                    <DescriptionList>
                                        <DescriptionRow label={t('settings.row_write_mode')}>
                                            <Badge color={account.write_enabled ? 'warning' : 'success'}>
                                                {account.write_enabled
                                                    ? t('badge.active_write')
                                                    : t('badge.read_only_safe_mode')}
                                            </Badge>
                                        </DescriptionRow>
                                        <DescriptionRow label={t('settings.row_session_status')}>
                                            <AccountConnectionBadge kind={account.kind} status={account.status} />
                                        </DescriptionRow>
                                        {account.phone_hint ? (
                                            <DescriptionRow label={t('overview.row_phone')}>
                                                {account.phone_hint}
                                            </DescriptionRow>
                                        ) : null}
                                        {account.last_dialogs_sync_at ? (
                                            <DescriptionRow label={t('overview.row_last_sync')}>
                                                {t('common.utc_time', {
                                                    time: account.last_dialogs_sync_at.slice(0, 16).replace('T', ' '),
                                                })}
                                            </DescriptionRow>
                                        ) : null}
                                    </DescriptionList>
                                </div>
                            </Section>

                            {isRemoteRPA ? (
                                <>
                                    <Section
                                        icon="computer"
                                        title={t('settings.rpa_node_title')}
                                        description={t('settings.rpa_node_desc')}
                                        actions={
                                            account.risk_cooldown_until ? (
                                                <Button
                                                    type="button"
                                                    size="sm"
                                                    color="primary"
                                                    icon="clock"
                                                    loading={cooldownForm.processing}
                                                    onClick={clearCooldown}
                                                >
                                                    {t('settings.rpa_clear_cooldown')}
                                                </Button>
                                            ) : undefined
                                        }
                                    >
                                        <form onSubmit={submitRemoteSettings} className="grid max-w-2xl gap-4">
                                            {account.status_error ? (
                                                <Callout
                                                    color="danger"
                                                    title={t('settings.session_attention_title')}
                                                    description={account.status_error}
                                                />
                                            ) : null}
                                            <div className="grid grid-cols-1 items-start gap-4 sm:grid-cols-2">
                                                <Field label={t('rpa.field_display_name')} htmlFor="edit-rpa-name">
                                                    <TextInput
                                                        id="edit-rpa-name"
                                                        value={remoteForm.data.display_name}
                                                        onChange={(e) =>
                                                            remoteForm.setData('display_name', e.target.value)
                                                        }
                                                    />
                                                </Field>
                                                <Field label={t('rpa.field_node')} htmlFor="edit-rpa-node">
                                                    <SelectField
                                                        id="edit-rpa-node"
                                                        searchable={false}
                                                        value={remoteForm.data.executor_node_id}
                                                        onChange={(val) =>
                                                            remoteForm.setData(
                                                                'executor_node_id',
                                                                Array.isArray(val) ? (val[0] ?? '0') : val,
                                                            )
                                                        }
                                                        options={[
                                                            { value: '0', label: t('settings.rpa_unbound') },
                                                            ...executorNodes.map((n) => ({
                                                                value: String(n.id),
                                                                label: `${n.name} (${n.live ? t('executors.status_online') : t('executors.status_offline')})`,
                                                            })),
                                                        ]}
                                                    />
                                                </Field>
                                            </div>
                                            <Field
                                                label={t('rpa.field_cookies')}
                                                htmlFor="edit-rpa-cookies"
                                                hint={t('settings.rpa_cookies_hint')}
                                            >
                                                <TextArea
                                                    id="edit-rpa-cookies"
                                                    rows={3}
                                                    value={remoteForm.data.cookies}
                                                    onChange={(e) => remoteForm.setData('cookies', e.target.value)}
                                                    placeholder='{"cookies":[...]}'
                                                />
                                            </Field>
                                            <div>
                                                <Button type="submit" icon="check" loading={remoteForm.processing}>
                                                    {t('common.save_changes')}
                                                </Button>
                                            </div>
                                        </form>
                                    </Section>

                                    <Section
                                        icon="key"
                                        title={t('settings.rpa_qr_title')}
                                        description={t('settings.rpa_qr_desc')}
                                    >
                                        <RemoteLoginPanel
                                            nodes={executorNodes}
                                            prefix={prefix}
                                            panelPath={panel.path}
                                            fixedPlatform={account.platform}
                                            fixedNodeId={account.executor_node_id}
                                            reconnectAccountId={account.id}
                                            qrOnly
                                        />
                                    </Section>
                                </>
                            ) : (
                                <Section
                                    icon="key"
                                    title={t('settings.mtproto_title')}
                                    description={t('settings.mtproto_description')}
                                >
                                    <div className="grid gap-4">
                                        {account.status_error ? (
                                            <Callout
                                                color="danger"
                                                title={t('settings.session_attention_title')}
                                                description={account.status_error}
                                            />
                                        ) : null}
                                        <PersonalLoginPanel
                                            configured={personalAuthConfigured}
                                            prefix={prefix}
                                            panelPath={panel.path}
                                        />
                                    </div>
                                </Section>
                            )}
                        </>
                    )}

                    <Section
                        icon="trash"
                        title={t('settings.danger_title')}
                        description={t('settings.danger_description')}
                        actions={
                            <Button
                                color="danger"
                                size="sm"
                                type="button"
                                icon="trash"
                                onClick={() => setDeleting(true)}
                            >
                                {t('settings.delete_account')}
                            </Button>
                        }
                    >
                        <p className="text-sm text-gray-600 dark:text-gray-400">
                            {account.kind === 'bot'
                                ? t('settings.danger_body_bot', { label: account.label })
                                : t('settings.danger_body_personal', { label: account.label })}
                        </p>
                    </Section>
                </div>

                {replacing ? (
                    <Modal
                        icon="key"
                        color="warning"
                        title={t('settings.replace_modal_title', { label: account.label })}
                        description={t('settings.replace_modal_desc')}
                        onClose={closeTokenModal}
                        body={
                            <form id="replace-token-form" onSubmit={submitToken}>
                                <Field
                                    label={t('settings.new_token_label')}
                                    htmlFor="replace-bot-token"
                                    required
                                    hint={t('settings.new_token_hint')}
                                    error={tokenForm.errors.token}
                                >
                                    <TextInput
                                        id="replace-bot-token"
                                        name="token"
                                        type="password"
                                        revealable
                                        required
                                        autoFocus
                                        autoComplete="off"
                                        placeholder="123456789:AA…"
                                        value={tokenForm.data.token}
                                        onChange={(event) => tokenForm.setData('token', event.target.value)}
                                        invalid={Boolean(tokenForm.errors.token)}
                                    />
                                </Field>
                            </form>
                        }
                    >
                        <Button color="gray" type="button" disabled={tokenForm.processing} onClick={closeTokenModal}>
                            {t('common.cancel')}
                        </Button>
                        <Button type="submit" form="replace-token-form" loading={tokenForm.processing}>
                            {tokenForm.processing ? t('settings.updating') : t('settings.update_token')}
                        </Button>
                    </Modal>
                ) : null}

                {confirmingActiveWrite ? (
                    <Modal
                        icon="exclamationTriangle"
                        color="warning"
                        title={t('settings.active_write_modal_title', { label: account.label })}
                        description={t('settings.active_write_modal_desc')}
                        onClose={() => {
                            if (!writeForm.processing) {
                                setConfirmingActiveWrite(false);
                            }
                        }}
                    >
                        <Button
                            color="gray"
                            type="button"
                            disabled={writeForm.processing}
                            onClick={() => setConfirmingActiveWrite(false)}
                        >
                            {t('settings.keep_readonly')}
                        </Button>
                        <Button
                            color="danger"
                            type="button"
                            loading={writeForm.processing}
                            onClick={() => setWriteEnabled(true)}
                        >
                            {writeForm.processing ? t('overview.enabling') : t('settings.confirm_enable_write')}
                        </Button>
                    </Modal>
                ) : null}

                {editingWeChat ? (
                    <Modal
                        icon="key"
                        color="primary"
                        title={t('settings.wechat_modal_title')}
                        description={t('settings.wechat_modal_desc')}
                        onClose={() => {
                            if (!wechatForm.processing) {
                                setEditingWeChat(false);
                            }
                        }}
                        body={
                            <form id="update-wechat-form" onSubmit={submitWeChatCreds} className="grid gap-3.5">
                                <Field label={t('accounts.wechat_name')} htmlFor="edit-wechat-name">
                                    <TextInput
                                        id="edit-wechat-name"
                                        value={wechatForm.data.display_name}
                                        onChange={(e) => wechatForm.setData('display_name', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('accounts.wechat_account_type')} htmlFor="edit-wechat-type">
                                    <SelectField
                                        id="edit-wechat-type"
                                        searchable={false}
                                        value={wechatForm.data.account_type}
                                        onChange={(val) =>
                                            wechatForm.setData(
                                                'account_type',
                                                Array.isArray(val) ? (val[0] ?? '') : val,
                                            )
                                        }
                                        options={[
                                            { value: 'service_account', label: t('accounts.wechat_type_service') },
                                            { value: 'subscription', label: t('accounts.wechat_type_subscription') },
                                        ]}
                                    />
                                </Field>
                                <Field label={t('accounts.wechat_app_secret')} htmlFor="edit-wechat-secret">
                                    <TextInput
                                        id="edit-wechat-secret"
                                        type="password"
                                        revealable
                                        autoComplete="off"
                                        placeholder={t('settings.wechat_new_secret_placeholder')}
                                        value={wechatForm.data.app_secret}
                                        onChange={(e) => wechatForm.setData('app_secret', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('settings.wechat_token_label')} htmlFor="edit-wechat-token">
                                    <TextInput
                                        id="edit-wechat-token"
                                        autoComplete="off"
                                        value={wechatForm.data.webhook_token}
                                        onChange={(e) => wechatForm.setData('webhook_token', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('accounts.wechat_aes_key')} htmlFor="edit-wechat-aes">
                                    <TextInput
                                        id="edit-wechat-aes"
                                        type="password"
                                        revealable
                                        autoComplete="off"
                                        value={wechatForm.data.encoding_aes_key}
                                        onChange={(e) => wechatForm.setData('encoding_aes_key', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('accounts.wechat_verified')}>
                                    <Toggle
                                        checked={wechatForm.data.verified}
                                        onChange={(checked) => wechatForm.setData('verified', checked)}
                                        label={t('accounts.wechat_verified')}
                                    />
                                </Field>
                                {account.has_encoding_aes_key ? (
                                    <Field label={t('settings.wechat_clear_aes')}>
                                        <Toggle
                                            checked={wechatForm.data.clear_aes_key}
                                            onChange={(checked) => wechatForm.setData('clear_aes_key', checked)}
                                            label={t('settings.wechat_clear_aes')}
                                        />
                                    </Field>
                                ) : null}
                            </form>
                        }
                    >
                        <Button
                            color="gray"
                            type="button"
                            disabled={wechatForm.processing}
                            onClick={() => setEditingWeChat(false)}
                        >
                            {t('common.cancel')}
                        </Button>
                        <Button type="submit" form="update-wechat-form" loading={wechatForm.processing}>
                            {wechatForm.processing ? t('settings.updating') : t('settings.wechat_save_creds')}
                        </Button>
                    </Modal>
                ) : null}

                {editingX ? (
                    <Modal
                        icon="paperAirplane"
                        color="primary"
                        title={t('settings.x_modal_title')}
                        description={t('settings.x_desc')}
                        onClose={() => {
                            if (!xForm.processing) {
                                setEditingX(false);
                            }
                        }}
                        body={
                            <form id="update-x-form" onSubmit={submitXSettings} className="grid gap-4">
                                <Field label={t('overview.row_display_name')} htmlFor="edit-x-name">
                                    <TextInput
                                        id="edit-x-name"
                                        value={xForm.data.display_name}
                                        onChange={(e) => xForm.setData('display_name', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('accounts.x_api_tier')} htmlFor="edit-x-tier">
                                    <SelectField
                                        id="edit-x-tier"
                                        searchable={false}
                                        value={xForm.data.api_tier}
                                        onChange={(val) =>
                                            xForm.setData('api_tier', Array.isArray(val) ? (val[0] ?? 'free') : val)
                                        }
                                        options={[
                                            { value: 'free', label: t('accounts.x_tier_free') },
                                            { value: 'basic', label: t('accounts.x_tier_basic') },
                                            { value: 'pro', label: t('accounts.x_tier_pro') },
                                        ]}
                                    />
                                </Field>
                                <Field label={t('settings.optional_new_token')} htmlFor="edit-x-token">
                                    <TextInput
                                        id="edit-x-token"
                                        type="password"
                                        revealable
                                        autoComplete="off"
                                        value={xForm.data.access_token}
                                        onChange={(e) => xForm.setData('access_token', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('settings.optional_new_refresh')} htmlFor="edit-x-refresh">
                                    <TextInput
                                        id="edit-x-refresh"
                                        type="password"
                                        revealable
                                        autoComplete="off"
                                        value={xForm.data.refresh_token}
                                        onChange={(e) => xForm.setData('refresh_token', e.target.value)}
                                    />
                                </Field>
                            </form>
                        }
                    >
                        <Button
                            color="gray"
                            type="button"
                            disabled={xForm.processing}
                            onClick={() => setEditingX(false)}
                        >
                            {t('common.cancel')}
                        </Button>
                        <Button type="submit" form="update-x-form" loading={xForm.processing}>
                            {xForm.processing ? t('settings.updating') : t('settings.x_save_btn')}
                        </Button>
                    </Modal>
                ) : null}

                {editingInstagram ? (
                    <Modal
                        icon="photo"
                        color="primary"
                        title={t('settings.ig_modal_title')}
                        description={t('settings.ig_desc')}
                        onClose={() => {
                            if (!igForm.processing) {
                                setEditingInstagram(false);
                            }
                        }}
                        body={
                            <form id="update-ig-form" onSubmit={submitInstagramSettings} className="grid gap-4">
                                <Field label={t('overview.row_display_name')} htmlFor="edit-ig-name">
                                    <TextInput
                                        id="edit-ig-name"
                                        value={igForm.data.display_name}
                                        onChange={(e) => igForm.setData('display_name', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('accounts.ig_account_type')} htmlFor="edit-ig-type">
                                    <SelectField
                                        id="edit-ig-type"
                                        searchable={false}
                                        value={igForm.data.account_type}
                                        onChange={(val) =>
                                            igForm.setData(
                                                'account_type',
                                                Array.isArray(val) ? (val[0] ?? 'business') : val,
                                            )
                                        }
                                        options={[
                                            { value: 'business', label: t('accounts.ig_type_business') },
                                            { value: 'creator', label: t('accounts.ig_type_creator') },
                                        ]}
                                    />
                                </Field>
                                <Field label={t('settings.wechat_token_label')} htmlFor="edit-ig-webhook-token">
                                    <TextInput
                                        id="edit-ig-webhook-token"
                                        autoComplete="off"
                                        value={igForm.data.webhook_token}
                                        onChange={(e) => igForm.setData('webhook_token', e.target.value)}
                                    />
                                </Field>
                                <Field label={t('settings.optional_new_token')} htmlFor="edit-ig-token">
                                    <TextInput
                                        id="edit-ig-token"
                                        type="password"
                                        revealable
                                        autoComplete="off"
                                        value={igForm.data.access_token}
                                        onChange={(e) => igForm.setData('access_token', e.target.value)}
                                    />
                                </Field>
                            </form>
                        }
                    >
                        <Button
                            color="gray"
                            type="button"
                            disabled={igForm.processing}
                            onClick={() => setEditingInstagram(false)}
                        >
                            {t('common.cancel')}
                        </Button>
                        <Button type="submit" form="update-ig-form" loading={igForm.processing}>
                            {igForm.processing ? t('settings.updating') : t('settings.ig_save_btn')}
                        </Button>
                    </Modal>
                ) : null}

                {deleting ? (
                    <Modal
                        icon="trash"
                        color="danger"
                        title={t('settings.delete_modal_title', { label: account.label })}
                        description={t('settings.delete_modal_desc')}
                        onClose={closeDeleteModal}
                    >
                        <Button color="gray" type="button" disabled={deleteForm.processing} onClick={closeDeleteModal}>
                            {t('common.cancel')}
                        </Button>
                        <Button
                            color="danger"
                            type="button"
                            icon="trash"
                            loading={deleteForm.processing}
                            onClick={confirmDelete}
                        >
                            {deleteForm.processing ? t('settings.deleting') : t('settings.delete_account')}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
