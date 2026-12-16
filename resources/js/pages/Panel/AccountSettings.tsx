import type { FormEvent } from 'react';
import { useState } from 'react';
import { useForm } from '@inertiajs/react';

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
    Shell,
    TextInput,
} from '../../../../panel/resources/js/ui';
import { PersonalLoginPanel } from '../../components/PersonalLoginPanel';
import type { AccountContext } from '../../components/panelHelpers';
import { AccountConnectionBadge } from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface Props {
    panel: PanelShell;
    account: AccountContext;
    personal_auth_configured: boolean;
}

export default function AccountSettings({ panel, account, personal_auth_configured: personalAuthConfigured }: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const [replacing, setReplacing] = useState(false);
    const [deleting, setDeleting] = useState(false);
    const [confirmingActiveWrite, setConfirmingActiveWrite] = useState(false);

    const webhookForm = useForm({});
    const tokenForm = useForm({ token: '' });
    const writeForm = useForm({ write_enabled: !account.write_enabled });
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

    function syncWebhook() {
        webhookForm.post(`${prefix}/accounts/${account.id}/webhook`, {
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

    return (
        <Shell>
            <Page title={t('settings.title')} subheading={account.label}>
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {account.kind === 'bot' ? (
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
                                title={t('settings.guardrail_title')}
                                description={t('settings.guardrail_description')}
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
                                                ? t('settings.active_write_callout_desc')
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
