import { useState } from 'react';
import { Form } from '@inertiajs/react';

import type { PanelShell } from '../../../../panel/resources/js/types';
import { Button, Field, Modal, Page, Section, Shell, TextInput } from '../../../../panel/resources/js/ui';

interface Bot {
    id: number;
    username: string;
}

interface Member {
    telegram_user_id: string;
    joined_at: string;
}

interface Props {
    panel: PanelShell;
    bot: Bot;
    members: Member[];
}

export default function BotMembers({ panel, bot, members }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;
    const [removing, setRemoving] = useState<string | null>(null);

    return (
        <Shell>
            <Page title="Members">
                <div className="grid gap-6">
                    <Section
                        title="Authorized users"
                        description={`Only these Telegram users can use @${bot.username} in private chats.`}
                    >
                        {members.length === 0 ? (
                            <p className="text-sm text-gray-500 dark:text-gray-400">
                                No users authorized yet. Add a Telegram user ID below.
                            </p>
                        ) : (
                            <ul>
                                {members.map((member) => (
                                    <li
                                        key={member.telegram_user_id}
                                        className="flex flex-wrap items-center justify-between gap-3 border-b py-3 last:border-0 dark:border-gray-700"
                                    >
                                        <span className="grid gap-1">
                                            <span className="font-medium">{member.telegram_user_id}</span>
                                            <span className="text-sm text-gray-500 dark:text-gray-400">
                                                Joined {member.joined_at}
                                            </span>
                                        </span>
                                        <Button
                                            color="danger"
                                            type="button"
                                            onClick={() => setRemoving(member.telegram_user_id)}
                                        >
                                            Remove
                                        </Button>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Section>

                    <Section
                        title="Authorize a user"
                        description="The numeric Telegram user ID of the person to allow."
                    >
                        <Form
                            action={`${prefix}/bots/${bot.id}/members`}
                            method="post"
                            resetOnSuccess
                            options={{ preserveScroll: true, only: ['members', 'bot'] }}
                        >
                            {({ processing, errors }) => (
                                <div className="flex flex-wrap items-end gap-2">
                                    <Field label="Telegram user ID" required error={errors.telegram_user_id}>
                                        <TextInput
                                            name="telegram_user_id"
                                            inputMode="numeric"
                                            required
                                            placeholder="e.g. 123456789"
                                        />
                                    </Field>
                                    <Button type="submit" disabled={processing}>
                                        Authorize user
                                    </Button>
                                </div>
                            )}
                        </Form>
                    </Section>
                </div>

                {removing ? (
                    <Modal
                        title="Remove authorized user"
                        description={`${removing} will no longer be able to use this bot, and their pending replies will be cancelled.`}
                        onClose={() => setRemoving(null)}
                    >
                        <Form
                            action={`${prefix}/bots/${bot.id}/members/remove`}
                            method="post"
                            options={{ preserveScroll: true, only: ['members', 'bot'] }}
                        >
                            {({ processing }) => (
                                <>
                                    <input type="hidden" name="telegram_user_id" value={removing} />
                                    <Button color="gray" type="button" onClick={() => setRemoving(null)}>
                                        Cancel
                                    </Button>
                                    <Button color="danger" type="submit" disabled={processing}>
                                        Remove user
                                    </Button>
                                </>
                            )}
                        </Form>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
