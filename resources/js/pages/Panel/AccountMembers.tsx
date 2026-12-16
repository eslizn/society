import type { FormEvent } from 'react';
import { useState } from 'react';
import { useForm } from '@inertiajs/react';

import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    Button,
    CopyButton,
    EmptyState,
    Field,
    Modal,
    Page,
    Section,
    Shell,
    TextInput,
} from '../../../../panel/resources/js/ui';
import type { AccountContext } from '../../components/panelHelpers';

interface Member {
    telegram_user_id: string;
    joined_at: string;
}

interface Props {
    panel: PanelShell;
    account: AccountContext;
    members: Member[];
}

export default function AccountMembers({ panel, account, members }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const [removing, setRemoving] = useState<string | null>(null);

    const addForm = useForm({ telegram_user_id: '' });
    const removeForm = useForm({ telegram_user_id: '' });

    function submitAdd(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        addForm.post(`${prefix}/accounts/${account.id}/members`, {
            preserveScroll: true,
            only: ['members', 'account'],
            onSuccess: (page) => {
                const notice = page.flash?.notification as { status?: string } | undefined;
                if (notice?.status !== 'danger') {
                    addForm.setDefaults('telegram_user_id', '');
                    addForm.setData('telegram_user_id', '');
                }
            },
        });
    }

    function confirmRemove() {
        if (!removing) {
            return;
        }
        const target = removing;
        removeForm.transform(() => ({ telegram_user_id: target }));
        removeForm.post(`${prefix}/accounts/${account.id}/members/remove`, {
            preserveScroll: true,
            only: ['members', 'account'],
            onFinish: () => setRemoving(null),
        });
    }

    return (
        <Shell>
            <Page
                title="Members"
                subheading={account.label}
                badge={
                    <Badge color="gray">
                        {members.length} authorized user{members.length === 1 ? '' : 's'}
                    </Badge>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    <Section
                        icon="userPlus"
                        title="Authorize a user"
                        description="Allow a Telegram user to interact with this bot in private chats (and trigger group plugins when configured for authorized members)."
                    >
                        <form onSubmit={submitAdd} className="max-w-xl">
                            <Field
                                label="Telegram user ID"
                                htmlFor="telegram-user-id"
                                required
                                hint="Enter a positive numeric Telegram user ID (for example from @userinfobot)."
                                error={addForm.errors.telegram_user_id}
                            >
                                <div className="flex flex-wrap items-center gap-2">
                                    <div className="min-w-56 flex-1">
                                        <TextInput
                                            id="telegram-user-id"
                                            name="telegram_user_id"
                                            inputMode="numeric"
                                            required
                                            placeholder="e.g. 123456789"
                                            value={addForm.data.telegram_user_id}
                                            onChange={(event) =>
                                                addForm.setData('telegram_user_id', event.target.value)
                                            }
                                            invalid={Boolean(addForm.errors.telegram_user_id)}
                                        />
                                    </div>
                                    <Button type="submit" loading={addForm.processing} icon="plus">
                                        {addForm.processing ? 'Authorizing…' : 'Authorize user'}
                                    </Button>
                                </div>
                            </Field>
                        </form>
                    </Section>

                    <Section
                        icon="users"
                        title="Authorized users"
                        description={`Only these Telegram users can use ${account.label} in private chats.`}
                        flush
                    >
                        {members.length === 0 ? (
                            <EmptyState
                                icon="users"
                                heading="No authorized users yet"
                                description="Add a numeric Telegram user ID above to grant someone access to this bot."
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">Telegram user ID</th>
                                            <th className="fi-ta-header-cell">Authorized on</th>
                                            <th className="fi-ta-header-cell" />
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {members.map((member) => (
                                            <tr key={member.telegram_user_id} className="fi-ta-row">
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text">
                                                            <div className="inline-flex items-center gap-2">
                                                                <span className="fi-mono font-medium">
                                                                    {member.telegram_user_id}
                                                                </span>
                                                                <CopyButton
                                                                    value={member.telegram_user_id}
                                                                    label={`Copy user ID ${member.telegram_user_id}`}
                                                                />
                                                            </div>
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-col">
                                                        <div className="fi-ta-text">
                                                            <span className="fi-ta-text-item text-sm text-gray-500 dark:text-gray-400">
                                                                {member.joined_at}
                                                            </span>
                                                        </div>
                                                    </div>
                                                </td>
                                                <td className="fi-ta-cell">
                                                    <div className="fi-ta-actions fi-align-end">
                                                        <Button
                                                            color="danger"
                                                            outlined
                                                            size="sm"
                                                            type="button"
                                                            icon="trash"
                                                            onClick={() => setRemoving(member.telegram_user_id)}
                                                        >
                                                            Remove
                                                        </Button>
                                                    </div>
                                                </td>
                                            </tr>
                                        ))}
                                    </tbody>
                                </table>
                            </div>
                        )}
                    </Section>
                </div>

                {removing ? (
                    <Modal
                        icon="exclamationTriangle"
                        color="danger"
                        title="Remove authorized user?"
                        description={`User ${removing} will no longer be able to use ${account.label}, and any pending replies will be cancelled.`}
                        onClose={() => {
                            if (!removeForm.processing) {
                                setRemoving(null);
                            }
                        }}
                    >
                        <Button
                            color="gray"
                            type="button"
                            disabled={removeForm.processing}
                            onClick={() => setRemoving(null)}
                        >
                            Cancel
                        </Button>
                        <Button color="danger" type="button" loading={removeForm.processing} onClick={confirmRemove}>
                            {removeForm.processing ? 'Removing…' : 'Remove user'}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
