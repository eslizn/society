import { useState } from 'react';
import { Form } from '@inertiajs/react';

import type { PanelShell } from '../../../../panel/resources/js/types';
import { Button, Field, Page, Section, Shell, Toggle } from '../../../../panel/resources/js/ui';

interface Bot {
    id: number;
    username: string;
}

interface BotModule {
    key: string;
    label: string;
    description: string;
    enabled: boolean;
    kinds: string[];
    silent: boolean;
    updated_at: string;
}

interface Props {
    panel: PanelShell;
    bot: Bot;
    module: BotModule;
    media_kinds: string[];
}

function ModuleForm({
    bot,
    module,
    mediaKinds,
    prefix,
}: {
    bot: Bot;
    module: BotModule;
    mediaKinds: string[];
    prefix: string;
}) {
    const [enabled, setEnabled] = useState(module.enabled);
    const [silent, setSilent] = useState(module.silent);
    const [kinds, setKinds] = useState<string[]>(module.kinds);

    const toggleKind = (kind: string, checked: boolean) => {
        setKinds((current) => (checked ? [...current, kind] : current.filter((item) => item !== kind)));
    };

    return (
        <Form
            action={`${prefix}/bots/${bot.id}/modules`}
            method="post"
            options={{ preserveScroll: true, only: ['module', 'bot'] }}
        >
            {({ processing }) => (
                <div className="grid gap-4">
                    <input type="hidden" name="module_key" value={module.key} />
                    <input type="hidden" name="enabled" value={String(enabled)} />
                    <input type="hidden" name="silent" value={String(silent)} />
                    <Field label="Module state">
                        <Toggle checked={enabled} onChange={setEnabled} label="Enabled" />
                    </Field>
                    <Field label="Attachment types">
                        <div className="flex flex-wrap gap-3">
                            {mediaKinds.map((kind) => (
                                <label key={kind} className="flex items-center gap-1">
                                    <input
                                        type="checkbox"
                                        name="kinds[]"
                                        value={kind}
                                        checked={kinds.includes(kind)}
                                        onChange={(event) => toggleKind(kind, event.target.checked)}
                                    />
                                    {kind}
                                </label>
                            ))}
                        </div>
                    </Field>
                    <Field label="Silent replies">
                        <span className="flex items-center gap-2">
                            <Toggle checked={silent} onChange={setSilent} label="Silent" />
                            <span className="text-sm text-gray-500 dark:text-gray-400">
                                Send replies without a notification sound.
                            </span>
                        </span>
                    </Field>
                    <div>
                        <Button type="submit" disabled={processing}>
                            Save module
                        </Button>
                    </div>
                </div>
            )}
        </Form>
    );
}

export default function ModuleFileReply({ panel, bot, module, media_kinds: mediaKinds }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;

    return (
        <Shell>
            <Page title={module.label}>
                <Section description={module.description}>
                    <ModuleForm
                        key={`${bot.id}-${module.key}-${module.updated_at}`}
                        bot={bot}
                        module={module}
                        mediaKinds={mediaKinds}
                        prefix={prefix}
                    />
                </Section>
            </Page>
        </Shell>
    );
}
