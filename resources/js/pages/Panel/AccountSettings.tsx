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

interface Props {
    panel: PanelShell;
    account: AccountContext;
    personal_auth_configured: boolean;
}

export default function AccountSettings({ panel, account, personal_auth_configured: personalAuthConfigured }: Props) {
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
        ? 'Upgrade webhook'
        : account.status === 'ok'
          ? 'Re-register webhook'
          : account.status === 'failed'
            ? 'Retry webhook'
            : 'Register webhook';

    return (
        <Shell>
            <Page title="Settings" subheading={account.label}>
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    {account.kind === 'bot' ? (
                        <>
                            <Section
                                icon="globe"
                                title="Webhook"
                                description="Where Telegram delivers updates (messages, channel posts, and membership events) for this bot."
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
                                        {webhookForm.processing ? 'Registering…' : webhookActionLabel}
                                    </Button>
                                }
                            >
                                <div className="grid gap-4">
                                    {account.status_error ? (
                                        <Callout
                                            color="danger"
                                            title="Last webhook registration failed"
                                            description={account.status_error}
                                        />
                                    ) : account.webhook_outdated ? (
                                        <Callout
                                            color="warning"
                                            title="Webhook subscription upgrade available"
                                            description="Click Upgrade webhook to enable channel_post, my_chat_member, and chat_member events for group/channel discovery and plugins."
                                        />
                                    ) : null}
                                    <DescriptionList>
                                        <DescriptionRow label="Status">
                                            <AccountConnectionBadge kind={account.kind} status={account.status} />
                                        </DescriptionRow>
                                        <DescriptionRow label="Group privacy mode">
                                            <Badge color={account.can_read_all_group_messages ? 'success' : 'warning'}>
                                                {account.can_read_all_group_messages
                                                    ? 'Disabled (reads all group messages)'
                                                    : 'Enabled (set /setprivacy in @BotFather for full group reads)'}
                                            </Badge>
                                        </DescriptionRow>
                                        {account.webhook_url ? (
                                            <DescriptionRow label="Endpoint URL">
                                                <span className="fi-mono break-all text-end">
                                                    {account.webhook_url}
                                                </span>
                                                <CopyButton value={account.webhook_url} label="Copy webhook URL" />
                                            </DescriptionRow>
                                        ) : null}
                                    </DescriptionList>
                                </div>
                            </Section>

                            <Section
                                icon="key"
                                title="Bot token"
                                description="Stored encrypted at rest. Replace it only with a token issued by @BotFather for this same bot."
                                actions={
                                    <Button
                                        color="gray"
                                        size="sm"
                                        type="button"
                                        icon="key"
                                        onClick={() => setReplacing(true)}
                                    >
                                        Replace token
                                    </Button>
                                }
                            >
                                <DescriptionList>
                                    <DescriptionRow label="Credential">
                                        <Badge color="success" icon="shieldCheck">
                                            Configured
                                        </Badge>
                                        <span className="text-xs font-normal text-gray-500 dark:text-gray-400">
                                            Encrypted in database
                                        </span>
                                    </DescriptionRow>
                                </DescriptionList>
                            </Section>
                        </>
                    ) : (
                        <>
                            <Section
                                icon="shieldCheck"
                                title="Personal account safety guardrail"
                                description="Personal accounts default to Read-only Safe Mode to protect against Telegram flood limits and anti-spam restrictions."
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
                                            Switch to read-only safe mode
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
                                            Enable active write mode
                                        </Button>
                                    )
                                }
                            >
                                <div className="grid gap-4">
                                    <Callout
                                        color={account.write_enabled ? 'warning' : 'info'}
                                        title={
                                            account.write_enabled
                                                ? 'Active sending is enabled on this personal account'
                                                : 'Read-only Safe Mode is active'
                                        }
                                        description={
                                            account.write_enabled
                                                ? 'Plugins can send messages directly using this personal account (rate-limited to 1 message / 2s and max 15/min). You can switch back to Read-only Safe Mode at any time.'
                                                : 'This account can read channels and groups and relay content via a connected Bot, while direct sending from your personal account is locked.'
                                        }
                                    />
                                    <DescriptionList>
                                        <DescriptionRow label="Write mode">
                                            <Badge color={account.write_enabled ? 'warning' : 'success'}>
                                                {account.write_enabled ? 'Active write' : 'Read-only safe mode'}
                                            </Badge>
                                        </DescriptionRow>
                                        <DescriptionRow label="Session status">
                                            <AccountConnectionBadge kind={account.kind} status={account.status} />
                                        </DescriptionRow>
                                        {account.phone_hint ? (
                                            <DescriptionRow label="Phone">{account.phone_hint}</DescriptionRow>
                                        ) : null}
                                        {account.last_dialogs_sync_at ? (
                                            <DescriptionRow label="Last dialogs sync">
                                                {account.last_dialogs_sync_at.slice(0, 16).replace('T', ' ')} UTC
                                            </DescriptionRow>
                                        ) : null}
                                    </DescriptionList>
                                </div>
                            </Section>

                            <Section
                                icon="key"
                                title="MTProto session"
                                description="Stored encrypted at rest. Re-authenticate below if the session was revoked from Telegram Devices."
                            >
                                <div className="grid gap-4">
                                    {account.status_error ? (
                                        <Callout
                                            color="danger"
                                            title="Session requires attention"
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
                        title="Danger zone"
                        description="Permanently remove this account from the console."
                        actions={
                            <Button
                                color="danger"
                                size="sm"
                                type="button"
                                icon="trash"
                                onClick={() => setDeleting(true)}
                            >
                                Delete account
                            </Button>
                        }
                    >
                        <p className="text-sm text-gray-600 dark:text-gray-400">
                            Deleting <span className="font-medium text-gray-950 dark:text-white">{account.label}</span>{' '}
                            removes its targets, authorized users, plugin configurations, schedules, and any queued
                            deliveries{account.kind === 'bot' ? ', and clears its Telegram webhook' : ''}.
                        </p>
                    </Section>
                </div>

                {replacing ? (
                    <Modal
                        icon="key"
                        color="warning"
                        title={`Replace token for ${account.label}`}
                        description="The new token must belong to this same Telegram bot. Webhook registration will be refreshed immediately."
                        onClose={closeTokenModal}
                        body={
                            <form id="replace-token-form" onSubmit={submitToken}>
                                <Field
                                    label="New bot token"
                                    htmlFor="replace-bot-token"
                                    required
                                    hint="Generate a fresh token via /revoke in @BotFather if the current one was exposed."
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
                            Cancel
                        </Button>
                        <Button type="submit" form="replace-token-form" loading={tokenForm.processing}>
                            {tokenForm.processing ? 'Updating…' : 'Update token'}
                        </Button>
                    </Modal>
                ) : null}

                {confirmingActiveWrite ? (
                    <Modal
                        icon="exclamationTriangle"
                        color="warning"
                        title={`Enable active sending on ${account.label}?`}
                        description="Automated messages sent from a personal Telegram account carry higher spam and flood-wait risk than a Bot account. Keep traffic low and prefer Relay via Bot whenever possible."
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
                            Keep read-only
                        </Button>
                        <Button
                            color="danger"
                            type="button"
                            loading={writeForm.processing}
                            onClick={() => setWriteEnabled(true)}
                        >
                            {writeForm.processing ? 'Enabling…' : 'Enable active write'}
                        </Button>
                    </Modal>
                ) : null}

                {deleting ? (
                    <Modal
                        icon="trash"
                        color="danger"
                        title={`Delete ${account.label}?`}
                        description="This removes the account, its targets, authorized users, plugin bindings, schedules, and queued deliveries."
                        onClose={closeDeleteModal}
                    >
                        <Button color="gray" type="button" disabled={deleteForm.processing} onClick={closeDeleteModal}>
                            Cancel
                        </Button>
                        <Button
                            color="danger"
                            type="button"
                            icon="trash"
                            loading={deleteForm.processing}
                            onClick={confirmDelete}
                        >
                            {deleteForm.processing ? 'Deleting…' : 'Delete account'}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
