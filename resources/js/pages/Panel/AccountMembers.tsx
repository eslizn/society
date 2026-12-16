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
import { useT } from '../../i18n';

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
    const t = useT();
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
                title={t('members.title')}
                subheading={account.label}
                badge={
                    <Badge color="gray">
                        {members.length === 1
                            ? t('members.badge_one', { count: members.length })
                            : t('members.badge_other', { count: members.length })}
                    </Badge>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    <Section icon="userPlus" title={t('members.add_title')} description={t('members.add_description')}>
                        <form onSubmit={submitAdd} className="max-w-xl">
                            <Field
                                label={t('members.field_label')}
                                htmlFor="telegram-user-id"
                                required
                                hint={t('members.field_hint')}
                                error={addForm.errors.telegram_user_id}
                            >
                                <div className="flex flex-wrap items-center gap-2">
                                    <div className="min-w-56 flex-1">
                                        <TextInput
                                            id="telegram-user-id"
                                            name="telegram_user_id"
                                            inputMode="numeric"
                                            required
                                            placeholder={t('members.field_placeholder')}
                                            value={addForm.data.telegram_user_id}
                                            onChange={(event) =>
                                                addForm.setData('telegram_user_id', event.target.value)
                                            }
                                            invalid={Boolean(addForm.errors.telegram_user_id)}
                                        />
                                    </div>
                                    <Button type="submit" loading={addForm.processing} icon="plus">
                                        {addForm.processing ? t('members.authorizing') : t('members.authorize_user')}
                                    </Button>
                                </div>
                            </Field>
                        </form>
                    </Section>

                    <Section
                        icon="users"
                        title={t('members.list_title')}
                        description={t('members.list_description', { label: account.label })}
                        flush
                    >
                        {members.length === 0 ? (
                            <EmptyState
                                icon="users"
                                heading={t('members.empty_heading')}
                                description={t('members.empty_description')}
                            />
                        ) : (
                            <div className="fi-ta-content">
                                <table className="fi-ta-table">
                                    <thead>
                                        <tr>
                                            <th className="fi-ta-header-cell">{t('members.col_user_id')}</th>
                                            <th className="fi-ta-header-cell">{t('members.col_authorized_on')}</th>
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
                                                                    label={t('members.copy_user_id', {
                                                                        id: member.telegram_user_id,
                                                                    })}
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
                                                            {t('common.remove')}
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
                        title={t('members.remove_modal_title')}
                        description={t('members.remove_modal_description', { id: removing, label: account.label })}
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
                            {t('common.cancel')}
                        </Button>
                        <Button color="danger" type="button" loading={removeForm.processing} onClick={confirmRemove}>
                            {removeForm.processing ? t('members.removing') : t('members.remove_user')}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
