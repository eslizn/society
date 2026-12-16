import type { FormEvent } from 'react';
import { useForm } from '@inertiajs/react';

import { Icon, iconFor } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import { Badge, Button, Callout, Field, Page, Section, Shell, Toggle } from '../../../../panel/resources/js/ui';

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

const kindMeta: Record<string, { label: string; description: string; icon: string }> = {
    document: { label: 'Documents', description: 'PDFs, archives, and general files', icon: 'document' },
    photo: { label: 'Photos', description: 'Compressed Telegram images', icon: 'photo' },
    video: { label: 'Videos', description: 'Video clips and recordings', icon: 'film' },
    audio: { label: 'Audio', description: 'Music tracks and audio files', icon: 'musicalNote' },
};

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
    const form = useForm({
        module_key: module.key,
        enabled: module.enabled,
        kinds: module.kinds,
        silent: module.silent,
    });

    const allSelected = mediaKinds.length > 0 && mediaKinds.every((kind) => form.data.kinds.includes(kind));

    function toggleKind(kind: string, checked: boolean) {
        const next = checked
            ? form.data.kinds.includes(kind)
                ? form.data.kinds
                : [...form.data.kinds, kind]
            : form.data.kinds.filter((item) => item !== kind);
        form.setData('kinds', next);
    }

    function submit(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        form.post(`${prefix}/bots/${bot.id}/modules`, {
            preserveScroll: true,
            only: ['module', 'bot'],
        });
    }

    return (
        <form onSubmit={submit} className="grid gap-6">
            <Field label="Module state">
                <div className="flex items-start gap-3">
                    <Toggle
                        checked={form.data.enabled}
                        onChange={(checked) => form.setData('enabled', checked)}
                        label="Enable module"
                    />
                    <div className="grid gap-0.5">
                        <span className="text-sm font-medium text-gray-900 dark:text-white">
                            {form.data.enabled ? 'Enabled' : 'Disabled'}
                        </span>
                        <span className="text-xs text-gray-500 dark:text-gray-400">
                            When disabled, new attachments are ignored and pending replies for this module are
                            cancelled.
                        </span>
                    </div>
                </div>
            </Field>

            <div className="fi-fo-field">
                <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="fi-fo-field-label-content">Attachment types</span>
                    <button
                        type="button"
                        className="fi-link fi-size-sm fi-color fi-color-primary fi-text-color-600 dark:fi-text-color-400"
                        onClick={() => form.setData('kinds', allSelected ? [] : [...mediaKinds])}
                    >
                        <span className="fi-link-label">{allSelected ? 'Clear all' : 'Select all'}</span>
                    </button>
                </div>
                <div className="fi-kind-grid">
                    {mediaKinds.map((kind) => {
                        const checked = form.data.kinds.includes(kind);
                        const meta = kindMeta[kind] ?? {
                            label: kind.charAt(0).toUpperCase() + kind.slice(1),
                            description: `Echo ${kind} attachments`,
                            icon: 'paperClip',
                        };
                        return (
                            <label key={kind} className={`fi-kind-card${checked ? ' fi-kind-card-selected' : ''}`}>
                                <input
                                    type="checkbox"
                                    className="fi-checkbox-input mt-0.5 shrink-0"
                                    checked={checked}
                                    onChange={(event) => toggleKind(kind, event.target.checked)}
                                />
                                <span className="grid min-w-0 gap-0.5">
                                    <span className="inline-flex items-center gap-1.5 text-sm font-medium text-gray-950 dark:text-white">
                                        <Icon
                                            d={iconFor(meta.icon)}
                                            className="fi-size-sm shrink-0 text-gray-400 dark:text-gray-500"
                                        />
                                        {meta.label}
                                    </span>
                                    <span className="text-xs text-gray-500 dark:text-gray-400">{meta.description}</span>
                                </span>
                            </label>
                        );
                    })}
                </div>
            </div>

            {form.data.enabled && form.data.kinds.length === 0 ? (
                <Callout
                    color="warning"
                    title="No attachment types selected"
                    description="The module is enabled, but no files will be echoed until you select at least one attachment type."
                />
            ) : null}

            <Field label="Silent replies">
                <div className="flex items-start gap-3">
                    <Toggle
                        checked={form.data.silent}
                        onChange={(checked) => form.setData('silent', checked)}
                        label="Silent replies"
                    />
                    <div className="grid gap-0.5">
                        <span className="text-sm font-medium text-gray-900 dark:text-white">
                            {form.data.silent ? 'Silent delivery' : 'Normal notification'}
                        </span>
                        <span className="text-xs text-gray-500 dark:text-gray-400">
                            Send echoed files without triggering a notification sound on the recipient’s device.
                        </span>
                    </div>
                </div>
            </Field>

            <div className="flex flex-wrap items-center gap-3 border-t border-gray-200 pt-5 dark:border-white/10">
                <Button type="submit" loading={form.processing} icon="check">
                    {form.processing ? 'Saving…' : 'Save changes'}
                </Button>
                {form.isDirty ? (
                    <>
                        <Button color="gray" type="button" disabled={form.processing} onClick={() => form.reset()}>
                            Reset
                        </Button>
                        <Badge color="warning">Unsaved changes</Badge>
                    </>
                ) : null}
            </div>
        </form>
    );
}

export default function ModuleFileReply({ panel, bot, module, media_kinds: mediaKinds }: Props) {
    const prefix = panel.path === '/' ? '' : panel.path;

    return (
        <Shell>
            <Page
                title={module.label}
                subheading={`@${bot.username}`}
                badge={
                    <Badge color={module.enabled ? 'success' : 'gray'} dot>
                        {module.enabled ? 'Enabled' : 'Disabled'}
                    </Badge>
                }
            >
                <Section icon="paperClip" title="Configuration" description={module.description}>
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
