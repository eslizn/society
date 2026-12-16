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
    WebhookBadge,
} from '../../../../panel/resources/js/ui';

interface Bot {
    id: number;
    username: string;
    webhook_status: string;
    webhook_error: string | null;
    webhook_url: string;
}

interface Props {
    panel: PanelShell;
    bot: Bot;
}

export default function BotSettings({ panel, bot }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const [replacing, setReplacing] = useState(false);
    const [deleting, setDeleting] = useState(false);

    const webhookForm = useForm({});
    const tokenForm = useForm({ token: '' });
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
        tokenForm.post(`${prefix}/bots/${bot.id}/token`, {
            preserveScroll: true,
            only: ['bot', 'panel'],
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
        webhookForm.post(`${prefix}/bots/${bot.id}/webhook`, {
            preserveScroll: true,
            only: ['bot'],
        });
    }

    function closeDeleteModal() {
        if (deleteForm.processing) {
            return;
        }
        setDeleting(false);
    }

    function confirmDelete() {
        deleteForm.post(`${prefix}/bots/${bot.id}/delete`, {
            onError: () => setDeleting(false),
        });
    }

    const webhookActionLabel =
        bot.webhook_status === 'ok'
            ? 'Re-register webhook'
            : bot.webhook_status === 'failed'
              ? 'Retry webhook'
              : 'Register webhook';

    return (
        <Shell>
            <Page title="Settings" subheading={`@${bot.username}`}>
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    <Section
                        icon="globe"
                        title="Webhook"
                        description="Where Telegram delivers updates for this bot."
                        actions={
                            <Button
                                color={bot.webhook_status === 'failed' ? 'danger' : 'gray'}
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
                            {bot.webhook_error ? (
                                <Callout
                                    color="danger"
                                    title="Last webhook registration failed"
                                    description={bot.webhook_error}
                                />
                            ) : null}
                            <DescriptionList>
                                <DescriptionRow label="Status">
                                    <WebhookBadge status={bot.webhook_status} />
                                </DescriptionRow>
                                <DescriptionRow label="Endpoint URL">
                                    <span className="fi-mono break-all text-end">{bot.webhook_url}</span>
                                    <CopyButton value={bot.webhook_url} label="Copy webhook URL" />
                                </DescriptionRow>
                            </DescriptionList>
                        </div>
                    </Section>

                    <Section
                        icon="key"
                        title="Bot token"
                        description="Stored encrypted at rest. Replace it only with a token issued by @BotFather for this same bot."
                        actions={
                            <Button color="gray" size="sm" type="button" icon="key" onClick={() => setReplacing(true)}>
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

                    <Section
                        icon="trash"
                        title="Danger zone"
                        description="Permanently unregister this bot from the console."
                        actions={
                            <Button
                                color="danger"
                                size="sm"
                                type="button"
                                icon="trash"
                                onClick={() => setDeleting(true)}
                            >
                                Delete bot
                            </Button>
                        }
                    >
                        <p className="text-sm text-gray-600 dark:text-gray-400">
                            Deleting <span className="font-medium text-gray-950 dark:text-white">@{bot.username}</span>{' '}
                            removes its Telegram webhook, authorized users, module settings, and any queued deliveries.
                            You can register the bot again later with its token.
                        </p>
                    </Section>
                </div>

                {replacing ? (
                    <Modal
                        icon="key"
                        color="warning"
                        title={`Replace token for @${bot.username}`}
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

                {deleting ? (
                    <Modal
                        icon="trash"
                        color="danger"
                        title={`Delete @${bot.username}?`}
                        description="This removes the bot, its authorized users, module settings, and queued updates, and attempts to clear its Telegram webhook."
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
                            {deleteForm.processing ? 'Deleting…' : 'Delete bot'}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
