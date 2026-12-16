import type { FormEvent } from 'react';
import { useMemo, useRef, useState } from 'react';
import { router, useForm } from '@inertiajs/react';

import { Icon, iconFor, icons } from '../../../../panel/resources/js/icons';
import type { PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    Button,
    EmptyState,
    Field,
    Modal,
    Page,
    Section,
    SelectField,
    Shell,
    TextArea,
    TextInput,
} from '../../../../panel/resources/js/ui';
import type { SupportReport } from '../../components/panelHelpers';
import {
    ContentStatusBadge,
    PlatformBadge,
    PublicationStatusBadge,
    SupportLevelBadge,
} from '../../components/panelHelpers';
import { useT } from '../../i18n';

interface MediaAssetView {
    id: number;
    original_name: string;
    mime_type: string;
    media_kind: string;
    size_bytes: number;
    sha256: string;
    file_url: string;
    created_at: string;
}

interface ContentPublicationView {
    id: number;
    account_id: number;
    account_label: string;
    platform: string;
    platform_label: string;
    target_id: number | null;
    target_label: string;
    publish_mode: string;
    status: string;
    remote_post_id?: string;
    remote_url?: string;
    error_message?: string | null;
    scheduled_at?: string;
    published_at?: string;
}

interface ContentItemView {
    id: number;
    title: string;
    summary: string;
    body_markdown: string;
    tags: string[];
    cover_asset_id: number | null;
    cover_url?: string;
    media_asset_ids: number[];
    status: string;
    publications: ContentPublicationView[];
    created_at: string;
    updated_at: string;
}

interface PublishDestination {
    account_id: number;
    target_id: number | null;
    platform: string;
    platform_label: string;
    account_label: string;
    target_label: string;
    target_kind: string;
    enabled: boolean;
    write_enabled: boolean;
    can_draft: boolean;
    can_publish: boolean;
    requires_media?: boolean;
    spec_hint?: string;
    default_mode: string;
    plugin_enabled: boolean;
    support: SupportReport;
}

interface Props {
    panel: PanelShell;
    items: ContentItemView[];
    media: MediaAssetView[];
    destinations: PublishDestination[];
    max_upload_mb: number;
}

type HubTab = 'drafts' | 'media';

function destinationKey(dest: Pick<PublishDestination, 'account_id' | 'target_id'>): string {
    return `${dest.account_id}:${dest.target_id ?? 0}`;
}

function formatBytes(bytes: number): string {
    if (bytes < 1024) {
        return `${bytes} B`;
    }
    if (bytes < 1024 * 1024) {
        return `${(bytes / 1024).toFixed(1)} KB`;
    }
    return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function mediaIconName(kind: string): string {
    switch (kind) {
        case 'image':
            return 'photo';
        case 'video':
            return 'film';
        case 'audio':
            return 'musicalNote';
        default:
            return 'document';
    }
}

export default function ContentHub({ panel, items, media, destinations, max_upload_mb: maxUploadMB }: Props) {
    const t = useT();
    const prefix = panel.path === '/' ? '' : panel.path;
    const [tab, setTab] = useState<HubTab>('drafts');
    const [editingId, setEditingId] = useState<number | null>(null);
    const [deletingItem, setDeletingItem] = useState<ContentItemView | null>(null);
    const [distributingItem, setDistributingItem] = useState<ContentItemView | null>(null);
    const [selectedDests, setSelectedDests] = useState<Record<string, string>>({});
    const [scheduledAt, setScheduledAt] = useState('');
    const [publishing, setPublishing] = useState(false);
    const fileInputRef = useRef<HTMLInputElement>(null);

    const draftForm = useForm<{
        title: string;
        summary: string;
        body_markdown: string;
        tags: string;
        cover_asset_id: number | null;
        media_asset_ids: number[];
    }>({
        title: '',
        summary: '',
        body_markdown: '',
        tags: '',
        cover_asset_id: null,
        media_asset_ids: [],
    });

    const uploadForm = useForm<{ file: File | null }>({
        file: null,
    });

    const imageAssets = useMemo(() => media.filter((m) => m.media_kind === 'image'), [media]);
    const mediaById = useMemo(() => {
        const map = new Map<number, MediaAssetView>();
        for (const asset of media) {
            map.set(asset.id, asset);
        }
        return map;
    }, [media]);

    const coverOptions = useMemo(() => {
        const opts = [{ value: '', label: t('content.field_cover_none') }];
        for (const img of imageAssets) {
            opts.push({ value: String(img.id), label: `${img.original_name} (#${img.id})` });
        }
        return opts;
    }, [imageAssets, t]);

    const selectedCover = draftForm.data.cover_asset_id ? mediaById.get(draftForm.data.cover_asset_id) : undefined;

    function resetDraftForm() {
        setEditingId(null);
        draftForm.setData({
            title: '',
            summary: '',
            body_markdown: '',
            tags: '',
            cover_asset_id: null,
            media_asset_ids: [],
        });
        draftForm.clearErrors();
    }

    function startEdit(item: ContentItemView) {
        setEditingId(item.id);
        setTab('drafts');
        draftForm.setData({
            title: item.title,
            summary: item.summary,
            body_markdown: item.body_markdown,
            tags: item.tags.join(', '),
            cover_asset_id: item.cover_asset_id,
            media_asset_ids: item.media_asset_ids,
        });
        draftForm.clearErrors();
        window.scrollTo({ top: 0, behavior: 'smooth' });
    }

    function submitDraft(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        const url = editingId ? `${prefix}/content/${editingId}` : `${prefix}/content`;
        draftForm.post(url, {
            preserveScroll: true,
            onSuccess: () => {
                resetDraftForm();
            },
        });
    }

    function toggleMediaAttachment(assetId: number) {
        const current = draftForm.data.media_asset_ids;
        if (current.includes(assetId)) {
            draftForm.setData(
                'media_asset_ids',
                current.filter((id) => id !== assetId),
            );
        } else {
            draftForm.setData('media_asset_ids', [...current, assetId]);
        }
    }

    function openDistributeModal(item: ContentItemView) {
        const initial: Record<string, string> = {};
        for (const dest of destinations) {
            if (dest.enabled && dest.write_enabled && dest.support.level !== 'unsupported' && dest.plugin_enabled) {
                initial[destinationKey(dest)] = dest.default_mode || (dest.can_draft ? 'draft' : 'publish');
            }
        }
        setSelectedDests(initial);
        setScheduledAt('');
        setDistributingItem(item);
    }

    function toggleDestination(dest: PublishDestination) {
        const key = destinationKey(dest);
        setSelectedDests((prev) => {
            const next = { ...prev };
            if (key in next) {
                delete next[key];
            } else {
                next[key] = dest.default_mode || (dest.can_draft ? 'draft' : 'publish');
            }
            return next;
        });
    }

    function setDestinationMode(dest: PublishDestination, mode: string) {
        const key = destinationKey(dest);
        setSelectedDests((prev) => ({ ...prev, [key]: mode }));
    }

    function submitDistribution() {
        if (!distributingItem) {
            return;
        }
        const chosen = destinations
            .filter((d) => destinationKey(d) in selectedDests)
            .map((d) => ({
                account_id: d.account_id,
                target_id: d.target_id,
                publish_mode: selectedDests[destinationKey(d)],
            }));
        if (chosen.length === 0) {
            return;
        }

        setPublishing(true);
        router.post(
            `${prefix}/content/${distributingItem.id}/publish`,
            {
                destinations: chosen,
                scheduled_at: scheduledAt,
            },
            {
                preserveScroll: true,
                onFinish: () => {
                    setPublishing(false);
                    setDistributingItem(null);
                },
            },
        );
    }

    function submitMediaUpload(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        if (!uploadForm.data.file) {
            return;
        }
        uploadForm.post(`${prefix}/media`, {
            forceFormData: true,
            preserveScroll: true,
            onSuccess: () => {
                uploadForm.setData('file', null);
                if (fileInputRef.current) {
                    fileInputRef.current.value = '';
                }
            },
        });
    }

    function removeMediaAsset(assetId: number) {
        router.post(`${prefix}/media/${assetId}/delete`, {}, { preserveScroll: true });
    }

    function confirmDeleteDraft() {
        if (!deletingItem) {
            return;
        }
        const id = deletingItem.id;
        router.post(
            `${prefix}/content/${id}/delete`,
            {},
            {
                preserveScroll: true,
                onFinish: () => {
                    setDeletingItem(null);
                    if (editingId === id) {
                        resetDraftForm();
                    }
                },
            },
        );
    }

    function retryPublication(pubId: number) {
        router.post(`${prefix}/publications/${pubId}/retry`, {}, { preserveScroll: true });
    }

    const selectedDestCount = Object.keys(selectedDests).length;

    return (
        <Shell>
            <Page
                title={t('content.title')}
                subheading={t('content.subheading')}
                badge={
                    <Badge color="info">
                        {t('content.badge_summary', { drafts: items.length, media: media.length })}
                    </Badge>
                }
                actions={
                    <div className="fi-segmented-tabs">
                        <button
                            type="button"
                            onClick={() => setTab('drafts')}
                            className={`fi-segmented-tab${tab === 'drafts' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <Icon d={icons.news} className="fi-size-sm" />
                            <span>{t('content.tab_drafts')}</span>
                            <Badge color={tab === 'drafts' ? 'primary' : 'gray'}>{items.length}</Badge>
                        </button>
                        <button
                            type="button"
                            onClick={() => setTab('media')}
                            className={`fi-segmented-tab${tab === 'media' ? ' fi-segmented-tab-active' : ''}`}
                        >
                            <Icon d={icons.photo} className="fi-size-sm" />
                            <span>{t('content.tab_media')}</span>
                            <Badge color={tab === 'media' ? 'primary' : 'gray'}>{media.length}</Badge>
                        </button>
                    </div>
                }
            >
                {tab === 'drafts' ? (
                    <div className="grid min-w-0 grid-cols-1 gap-6">
                        <Section
                            icon="pencil"
                            title={
                                editingId
                                    ? t('content.composer_edit_title', { id: editingId })
                                    : t('content.composer_new_title')
                            }
                            description={t('content.composer_desc')}
                            actions={
                                editingId ? (
                                    <Button color="gray" size="sm" type="button" onClick={resetDraftForm}>
                                        {t('content.cancel_edit')}
                                    </Button>
                                ) : undefined
                            }
                        >
                            <form onSubmit={submitDraft} className="grid gap-4">
                                <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-2">
                                    <Field
                                        label={t('content.field_title')}
                                        htmlFor="content-title"
                                        required
                                        error={draftForm.errors.title}
                                    >
                                        <TextInput
                                            id="content-title"
                                            value={draftForm.data.title}
                                            onChange={(e) => draftForm.setData('title', e.target.value)}
                                            placeholder={t('content.field_title_placeholder')}
                                            required
                                            invalid={Boolean(draftForm.errors.title)}
                                        />
                                    </Field>
                                    <Field
                                        label={t('content.field_tags')}
                                        htmlFor="content-tags"
                                        hint={t('content.field_tags_hint')}
                                    >
                                        <TextInput
                                            id="content-tags"
                                            value={draftForm.data.tags}
                                            onChange={(e) => draftForm.setData('tags', e.target.value)}
                                            placeholder={t('content.field_tags_placeholder')}
                                        />
                                    </Field>
                                </div>

                                <Field label={t('content.field_summary')} htmlFor="content-summary">
                                    <TextInput
                                        id="content-summary"
                                        value={draftForm.data.summary}
                                        onChange={(e) => draftForm.setData('summary', e.target.value)}
                                        placeholder={t('content.field_summary_placeholder')}
                                    />
                                </Field>

                                <Field
                                    label={t('content.field_body')}
                                    htmlFor="content-body"
                                    hint={t('content.field_body_hint', { chars: draftForm.data.body_markdown.length })}
                                >
                                    <TextArea
                                        id="content-body"
                                        rows={6}
                                        value={draftForm.data.body_markdown}
                                        onChange={(e) => draftForm.setData('body_markdown', e.target.value)}
                                        placeholder={t('content.field_body_placeholder')}
                                    />
                                </Field>

                                <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-2">
                                    <Field
                                        label={t('content.field_cover')}
                                        htmlFor="content-cover"
                                        hint={t('content.field_cover_hint')}
                                    >
                                        <div className="grid gap-2">
                                            <SelectField
                                                id="content-cover"
                                                searchable={false}
                                                options={coverOptions}
                                                value={
                                                    draftForm.data.cover_asset_id
                                                        ? String(draftForm.data.cover_asset_id)
                                                        : ''
                                                }
                                                onChange={(val) => {
                                                    const raw = Array.isArray(val) ? (val[0] ?? '') : val;
                                                    draftForm.setData('cover_asset_id', raw ? Number(raw) : null);
                                                }}
                                            />
                                            {selectedCover ? (
                                                <div className="flex items-center gap-3 rounded-lg border border-gray-200 p-2 dark:border-white/10">
                                                    <img
                                                        src={`${prefix}${selectedCover.file_url}`}
                                                        alt={selectedCover.original_name}
                                                        className="h-12 w-16 rounded object-cover"
                                                    />
                                                    <div className="min-w-0 text-xs">
                                                        <p className="truncate font-medium">
                                                            {selectedCover.original_name}
                                                        </p>
                                                        <p className="text-gray-500 dark:text-gray-400">
                                                            {formatBytes(selectedCover.size_bytes)}
                                                        </p>
                                                    </div>
                                                </div>
                                            ) : null}
                                        </div>
                                    </Field>

                                    <Field label={t('content.field_media')}>
                                        {media.length === 0 ? (
                                            <p className="text-xs text-gray-500 dark:text-gray-400">
                                                {t('content.field_media_empty')}
                                            </p>
                                        ) : (
                                            <div className="flex flex-wrap gap-2">
                                                {media.slice(0, 12).map((asset) => {
                                                    const checked = draftForm.data.media_asset_ids.includes(asset.id);
                                                    return (
                                                        <button
                                                            key={asset.id}
                                                            type="button"
                                                            onClick={() => toggleMediaAttachment(asset.id)}
                                                            className={`fi-plugin-chip${checked ? ' ring-2 ring-primary-500' : ''}`}
                                                        >
                                                            <Icon
                                                                d={iconFor(mediaIconName(asset.media_kind))}
                                                                className="fi-size-sm"
                                                            />
                                                            <span className="max-w-32 truncate">
                                                                {asset.original_name}
                                                            </span>
                                                            {checked ? (
                                                                <Icon d={icons.check} className="fi-size-sm" />
                                                            ) : null}
                                                        </button>
                                                    );
                                                })}
                                            </div>
                                        )}
                                    </Field>
                                </div>

                                <div className="flex flex-wrap items-center gap-2">
                                    <Button type="submit" loading={draftForm.processing} icon="check">
                                        {draftForm.processing
                                            ? t('content.saving')
                                            : editingId
                                              ? t('content.update_draft')
                                              : t('content.save_draft')}
                                    </Button>
                                    {editingId ? (
                                        <Button color="gray" type="button" onClick={resetDraftForm}>
                                            {t('content.cancel_edit')}
                                        </Button>
                                    ) : null}
                                </div>
                            </form>
                        </Section>

                        <Section icon="news" title={t('content.drafts_title')} description={t('content.drafts_desc')}>
                            {items.length === 0 ? (
                                <EmptyState
                                    icon="news"
                                    heading={t('content.drafts_empty_heading')}
                                    description={t('content.drafts_empty_desc')}
                                />
                            ) : (
                                <div className="grid gap-4">
                                    {items.map((item) => (
                                        <div key={item.id} className="fi-content-card">
                                            <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                                                <div className="flex min-w-0 items-start gap-3">
                                                    {item.cover_url ? (
                                                        <img
                                                            src={`${prefix}${item.cover_url}`}
                                                            alt={item.title}
                                                            className="h-16 w-24 shrink-0 rounded-lg object-cover"
                                                        />
                                                    ) : null}
                                                    <div className="min-w-0">
                                                        <div className="flex flex-wrap items-center gap-2">
                                                            <h3 className="text-base font-semibold">{item.title}</h3>
                                                            <ContentStatusBadge status={item.status} />
                                                        </div>
                                                        {item.summary ? (
                                                            <p className="mt-1 text-sm text-gray-500 dark:text-gray-400">
                                                                {item.summary}
                                                            </p>
                                                        ) : null}
                                                        <div className="mt-2 flex flex-wrap items-center gap-1.5 text-xs text-gray-500 dark:text-gray-400">
                                                            <span>
                                                                {t('common.utc_time', { time: item.updated_at })}
                                                            </span>
                                                            {item.tags.map((tag) => (
                                                                <Badge key={tag} color="gray">
                                                                    #{tag}
                                                                </Badge>
                                                            ))}
                                                        </div>
                                                    </div>
                                                </div>

                                                <div className="flex shrink-0 flex-wrap items-center gap-2">
                                                    <Button
                                                        color="primary"
                                                        size="sm"
                                                        type="button"
                                                        icon="paperAirplane"
                                                        onClick={() => openDistributeModal(item)}
                                                    >
                                                        {t('content.action_distribute')}
                                                    </Button>
                                                    <Button
                                                        color="gray"
                                                        size="sm"
                                                        type="button"
                                                        icon="pencil"
                                                        onClick={() => startEdit(item)}
                                                    >
                                                        {t('content.action_edit')}
                                                    </Button>
                                                    <Button
                                                        color="danger"
                                                        outlined
                                                        size="sm"
                                                        type="button"
                                                        icon="trash"
                                                        onClick={() => setDeletingItem(item)}
                                                    >
                                                        {t('content.action_delete')}
                                                    </Button>
                                                </div>
                                            </div>

                                            <div className="grid gap-2">
                                                <div className="text-xs font-medium text-gray-500 dark:text-gray-400">
                                                    {t('content.publications_label')}
                                                </div>
                                                {item.publications.length === 0 ? (
                                                    <p className="text-xs text-gray-500 dark:text-gray-400">
                                                        {t('content.no_publications')}
                                                    </p>
                                                ) : (
                                                    <div className="grid gap-2">
                                                        {item.publications.map((pub) => (
                                                            <div key={pub.id} className="fi-pub-row">
                                                                <div className="flex flex-wrap items-center gap-2">
                                                                    <PlatformBadge
                                                                        platform={pub.platform}
                                                                        label={pub.platform_label}
                                                                    />
                                                                    <span className="text-sm font-medium">
                                                                        {pub.account_label}
                                                                        {pub.target_label
                                                                            ? ` · ${pub.target_label}`
                                                                            : ''}
                                                                    </span>
                                                                    <Badge color="gray">
                                                                        {pub.publish_mode === 'draft'
                                                                            ? t('badge.mode_draft')
                                                                            : t('badge.mode_publish')}
                                                                    </Badge>
                                                                    <PublicationStatusBadge status={pub.status} />
                                                                </div>
                                                                <div className="flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
                                                                    {pub.remote_post_id ? (
                                                                        <span className="fi-mono">
                                                                            {t('content.remote_id', {
                                                                                id: pub.remote_post_id,
                                                                            })}
                                                                        </span>
                                                                    ) : null}
                                                                    {pub.status === 'scheduled' && pub.scheduled_at ? (
                                                                        <span>
                                                                            {t('content.scheduled_for', {
                                                                                time: pub.scheduled_at,
                                                                            })}
                                                                        </span>
                                                                    ) : pub.published_at ? (
                                                                        <span>
                                                                            {t('content.published_at', {
                                                                                time: pub.published_at,
                                                                            })}
                                                                        </span>
                                                                    ) : null}
                                                                    {pub.error_message ? (
                                                                        <span className="text-red-600 dark:text-red-400">
                                                                            {pub.error_message}
                                                                        </span>
                                                                    ) : null}
                                                                    {pub.status === 'failed' ||
                                                                    pub.status === 'cancelled' ? (
                                                                        <Button
                                                                            color="gray"
                                                                            size="sm"
                                                                            type="button"
                                                                            icon="refresh"
                                                                            onClick={() => retryPublication(pub.id)}
                                                                        >
                                                                            {t('content.action_retry')}
                                                                        </Button>
                                                                    ) : null}
                                                                </div>
                                                            </div>
                                                        ))}
                                                    </div>
                                                )}
                                            </div>
                                        </div>
                                    ))}
                                </div>
                            )}
                        </Section>
                    </div>
                ) : (
                    <div className="grid min-w-0 grid-cols-1 gap-6">
                        <Section
                            icon="photo"
                            title={t('content.media_upload_title')}
                            description={t('content.media_upload_desc')}
                        >
                            <form onSubmit={submitMediaUpload} className="grid max-w-xl gap-4">
                                <Field
                                    label={t('content.media_file_label')}
                                    htmlFor="media-upload-file"
                                    required
                                    hint={t('content.media_file_hint', { max: maxUploadMB })}
                                    error={uploadForm.errors.file}
                                >
                                    <input
                                        ref={fileInputRef}
                                        id="media-upload-file"
                                        type="file"
                                        onChange={(e) => uploadForm.setData('file', e.target.files?.[0] ?? null)}
                                        className="block w-full text-sm text-gray-700 file:mr-3 file:rounded-lg file:border-0 file:bg-primary-600 file:px-3.5 file:py-2 file:text-xs file:font-semibold file:text-white hover:file:bg-primary-500 dark:text-gray-200"
                                    />
                                </Field>
                                <div>
                                    <Button
                                        type="submit"
                                        icon="plus"
                                        loading={uploadForm.processing}
                                        disabled={!uploadForm.data.file}
                                    >
                                        {uploadForm.processing
                                            ? t('content.media_uploading')
                                            : t('content.media_upload_btn')}
                                    </Button>
                                </div>
                            </form>
                        </Section>

                        <Section
                            icon="folder"
                            title={t('content.media_library_title', { count: media.length })}
                            description={t('content.media_library_desc')}
                        >
                            {media.length === 0 ? (
                                <EmptyState
                                    icon="photo"
                                    heading={t('content.media_empty_heading')}
                                    description={t('content.media_empty_desc')}
                                />
                            ) : (
                                <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
                                    {media.map((asset) => (
                                        <div key={asset.id} className="fi-media-card">
                                            <div className="fi-media-thumb">
                                                {asset.media_kind === 'image' ? (
                                                    <img src={`${prefix}${asset.file_url}`} alt={asset.original_name} />
                                                ) : (
                                                    <Icon
                                                        d={iconFor(mediaIconName(asset.media_kind))}
                                                        className="h-10 w-10"
                                                    />
                                                )}
                                            </div>
                                            <div className="grid gap-2.5 p-3.5">
                                                <div className="min-w-0">
                                                    <p className="truncate text-sm font-medium">
                                                        {asset.original_name}
                                                    </p>
                                                    <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-gray-500 dark:text-gray-400">
                                                        <Badge color="gray">{asset.media_kind}</Badge>
                                                        <span>{formatBytes(asset.size_bytes)}</span>
                                                        <span>· {asset.created_at}</span>
                                                    </div>
                                                </div>
                                                <div className="flex flex-wrap items-center gap-1.5">
                                                    {asset.media_kind === 'image' ? (
                                                        <Button
                                                            color="gray"
                                                            size="sm"
                                                            type="button"
                                                            onClick={() => {
                                                                draftForm.setData('cover_asset_id', asset.id);
                                                                setTab('drafts');
                                                            }}
                                                        >
                                                            {t('content.media_use_cover')}
                                                        </Button>
                                                    ) : null}
                                                    <Button
                                                        color="gray"
                                                        size="sm"
                                                        type="button"
                                                        onClick={() => {
                                                            if (!draftForm.data.media_asset_ids.includes(asset.id)) {
                                                                draftForm.setData('media_asset_ids', [
                                                                    ...draftForm.data.media_asset_ids,
                                                                    asset.id,
                                                                ]);
                                                            }
                                                            setTab('drafts');
                                                        }}
                                                    >
                                                        {t('content.media_attach')}
                                                    </Button>
                                                    <Button
                                                        color="danger"
                                                        outlined
                                                        size="sm"
                                                        type="button"
                                                        icon="trash"
                                                        onClick={() => removeMediaAsset(asset.id)}
                                                    >
                                                        {t('content.action_delete')}
                                                    </Button>
                                                </div>
                                            </div>
                                        </div>
                                    ))}
                                </div>
                            )}
                        </Section>
                    </div>
                )}

                {distributingItem ? (
                    <Modal
                        icon="paperAirplane"
                        color="primary"
                        title={t('content.distribute_modal_title', { title: distributingItem.title })}
                        description={t('content.distribute_modal_desc')}
                        onClose={() => {
                            if (!publishing) {
                                setDistributingItem(null);
                            }
                        }}
                        body={
                            <div className="grid gap-4">
                                {destinations.length === 0 ? (
                                    <p className="text-sm text-gray-500 dark:text-gray-400">
                                        {t('content.distribute_no_destinations')}
                                    </p>
                                ) : (
                                    <div className="grid max-h-80 gap-2.5 overflow-y-auto pr-1">
                                        {destinations.map((dest) => {
                                            const key = destinationKey(dest);
                                            const checked = key in selectedDests;
                                            const hasDraftMedia =
                                                Boolean(distributingItem.cover_asset_id) ||
                                                distributingItem.media_asset_ids.length > 0;
                                            const missingRequiredMedia = Boolean(dest.requires_media) && !hasDraftMedia;
                                            const unavailable =
                                                !dest.enabled ||
                                                !dest.write_enabled ||
                                                dest.support.level === 'unsupported' ||
                                                missingRequiredMedia;
                                            const mode =
                                                selectedDests[key] ??
                                                dest.default_mode ??
                                                (dest.can_draft ? 'draft' : 'publish');
                                            return (
                                                <div
                                                    key={key}
                                                    className={`fi-dest-row${checked ? ' fi-dest-row-selected' : ''}`}
                                                >
                                                    <label className="flex min-w-0 flex-1 cursor-pointer items-start gap-2.5">
                                                        <input
                                                            type="checkbox"
                                                            className="mt-1 h-4 w-4 rounded border-gray-300"
                                                            checked={checked}
                                                            disabled={unavailable}
                                                            onChange={() => toggleDestination(dest)}
                                                        />
                                                        <div className="min-w-0">
                                                            <div className="flex flex-wrap items-center gap-1.5">
                                                                <PlatformBadge
                                                                    platform={dest.platform}
                                                                    label={dest.platform_label}
                                                                />
                                                                <span className="text-sm font-medium">
                                                                    {dest.account_label}
                                                                </span>
                                                                {dest.target_label ? (
                                                                    <span className="text-xs text-gray-500 dark:text-gray-400">
                                                                        · {dest.target_label}
                                                                    </span>
                                                                ) : null}
                                                            </div>
                                                            <div className="mt-1 flex flex-wrap items-center gap-1.5">
                                                                <SupportLevelBadge level={dest.support.level} />
                                                                {dest.plugin_enabled ? (
                                                                    <Badge color="success" dot>
                                                                        {t('content.dest_plugin_on')}
                                                                    </Badge>
                                                                ) : null}
                                                                {!dest.enabled ? (
                                                                    <Badge color="gray">
                                                                        {t('content.dest_disabled_note')}
                                                                    </Badge>
                                                                ) : !dest.write_enabled ? (
                                                                    <Badge color="warning">
                                                                        {t('content.dest_readonly_note')}
                                                                    </Badge>
                                                                ) : null}
                                                            </div>
                                                            {dest.spec_hint ? (
                                                                <p className="mt-1 text-xs text-gray-500 dark:text-gray-400">
                                                                    {dest.spec_hint}
                                                                </p>
                                                            ) : null}
                                                            {missingRequiredMedia ? (
                                                                <p className="mt-1 text-xs font-medium text-amber-600 dark:text-amber-400">
                                                                    {t('content.dest_media_required_warn', {
                                                                        platform: dest.platform_label || dest.platform,
                                                                    })}
                                                                </p>
                                                            ) : null}
                                                        </div>
                                                    </label>

                                                    {checked && dest.can_draft && dest.can_publish ? (
                                                        <div className="fi-segmented-tabs shrink-0">
                                                            <button
                                                                type="button"
                                                                onClick={() => setDestinationMode(dest, 'draft')}
                                                                className={`fi-segmented-tab${mode === 'draft' ? ' fi-segmented-tab-active' : ''}`}
                                                            >
                                                                {t('badge.mode_draft')}
                                                            </button>
                                                            <button
                                                                type="button"
                                                                onClick={() => setDestinationMode(dest, 'publish')}
                                                                className={`fi-segmented-tab${mode === 'publish' ? ' fi-segmented-tab-active' : ''}`}
                                                            >
                                                                {t('badge.mode_publish')}
                                                            </button>
                                                        </div>
                                                    ) : checked ? (
                                                        <Badge color="gray">
                                                            {mode === 'draft'
                                                                ? t('badge.mode_draft')
                                                                : t('badge.mode_publish')}
                                                        </Badge>
                                                    ) : null}
                                                </div>
                                            );
                                        })}
                                    </div>
                                )}

                                <Field
                                    label={t('content.distribute_schedule_label')}
                                    htmlFor="distribute-schedule-at"
                                    hint={t('content.distribute_schedule_hint')}
                                >
                                    <TextInput
                                        id="distribute-schedule-at"
                                        type="datetime-local"
                                        value={scheduledAt}
                                        onChange={(e) => setScheduledAt(e.target.value)}
                                    />
                                </Field>
                            </div>
                        }
                    >
                        <Button
                            color="gray"
                            type="button"
                            disabled={publishing}
                            onClick={() => setDistributingItem(null)}
                        >
                            {t('common.cancel')}
                        </Button>
                        <Button
                            color="primary"
                            type="button"
                            icon="paperAirplane"
                            loading={publishing}
                            disabled={selectedDestCount === 0}
                            onClick={submitDistribution}
                        >
                            {publishing
                                ? t('content.distribute_submitting')
                                : t('content.distribute_submit', { count: selectedDestCount })}
                        </Button>
                    </Modal>
                ) : null}

                {deletingItem ? (
                    <Modal
                        icon="trash"
                        color="danger"
                        title={t('content.delete_draft_confirm', { title: deletingItem.title })}
                        description={t('content.delete_draft_desc')}
                        onClose={() => setDeletingItem(null)}
                    >
                        <Button color="gray" type="button" onClick={() => setDeletingItem(null)}>
                            {t('common.cancel')}
                        </Button>
                        <Button color="danger" type="button" icon="trash" onClick={confirmDeleteDraft}>
                            {t('content.action_delete')}
                        </Button>
                    </Modal>
                ) : null}
            </Page>
        </Shell>
    );
}
