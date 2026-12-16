import type { FormEvent } from 'react';
import { useEffect, useState } from 'react';

import type { LocalePreference, PanelShell } from '../../../../panel/resources/js/types';
import {
    Badge,
    Button,
    DescriptionList,
    DescriptionRow,
    Page,
    Section,
    Shell,
    useTheme,
} from '../../../../panel/resources/js/ui';
import type { ThemeMode } from '../../../../panel/resources/js/ui';
import { localeDisplayName, useI18n, useT } from '../../i18n';

interface UserProfile {
    name: string;
    email: string;
    locale: LocalePreference;
}

interface Props {
    panel: PanelShell;
    profile: UserProfile;
}

export default function UserSettings({ profile }: Props) {
    const t = useT();
    const { locale, preference, detected, switching, setPreference } = useI18n();
    const { mode, setMode } = useTheme();
    const [selected, setSelected] = useState<LocalePreference>(preference);

    useEffect(() => {
        setSelected(preference);
    }, [preference]);

    const isDirty = selected !== preference;

    function submitLanguage(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        setPreference(selected);
    }

    const languageOptions: { value: LocalePreference; title: string; description: string; badge?: string }[] = [
        {
            value: 'auto',
            title: t('user_settings.lang_auto_title'),
            description: t('user_settings.lang_auto_desc'),
            badge: t('user_settings.lang_auto_detected', { language: localeDisplayName(detected) }),
        },
        {
            value: 'en',
            title: t('user_settings.lang_en_title'),
            description: t('user_settings.lang_en_desc'),
        },
        {
            value: 'zh-CN',
            title: t('user_settings.lang_zh_title'),
            description: t('user_settings.lang_zh_desc'),
        },
    ];

    const themeOptions: { value: ThemeMode; title: string; description: string }[] = [
        {
            value: 'light',
            title: t('user_settings.theme_light_title'),
            description: t('user_settings.theme_light_desc'),
        },
        {
            value: 'dark',
            title: t('user_settings.theme_dark_title'),
            description: t('user_settings.theme_dark_desc'),
        },
        {
            value: 'system',
            title: t('user_settings.theme_system_title'),
            description: t('user_settings.theme_system_desc'),
        },
    ];

    return (
        <Shell>
            <Page
                title={t('user_settings.title')}
                subheading={t('user_settings.subheading')}
                badge={
                    <Badge color="primary">
                        {t('user_settings.current_active', { language: localeDisplayName(locale) })}
                    </Badge>
                }
            >
                <div className="grid min-w-0 grid-cols-1 gap-6">
                    <Section
                        icon="user"
                        title={t('user_settings.profile_title')}
                        description={t('user_settings.profile_desc')}
                    >
                        <DescriptionList>
                            <DescriptionRow label={t('user_settings.name')}>{profile.name}</DescriptionRow>
                            <DescriptionRow label={t('user_settings.email')}>{profile.email}</DescriptionRow>
                        </DescriptionList>
                    </Section>

                    <Section
                        icon="globe"
                        title={t('user_settings.language_title')}
                        description={t('user_settings.language_desc')}
                    >
                        <form onSubmit={submitLanguage} className="grid gap-5">
                            <div className="grid gap-3 md:grid-cols-3">
                                {languageOptions.map((option) => {
                                    const active = selected === option.value;
                                    return (
                                        <label
                                            key={option.value}
                                            className={`fi-kind-card cursor-pointer${active ? ' fi-kind-card-selected' : ''}`}
                                        >
                                            <input
                                                type="radio"
                                                name="locale"
                                                value={option.value}
                                                checked={active}
                                                disabled={switching}
                                                onChange={() => setSelected(option.value)}
                                                className="mt-0.5 shrink-0"
                                            />
                                            <span className="grid min-w-0 gap-1">
                                                <span className="text-sm font-medium text-gray-950 dark:text-white">
                                                    {option.title}
                                                </span>
                                                <span className="text-xs text-gray-500 dark:text-gray-400">
                                                    {option.description}
                                                </span>
                                                {option.badge ? (
                                                    <span className="mt-1">
                                                        <Badge color="info">{option.badge}</Badge>
                                                    </span>
                                                ) : null}
                                            </span>
                                        </label>
                                    );
                                })}
                            </div>
                            <div className="flex flex-wrap items-center gap-3">
                                <Button type="submit" icon="check" loading={switching} disabled={!isDirty}>
                                    {switching ? t('common.saving') : t('user_settings.save_language')}
                                </Button>
                                {isDirty ? (
                                    <>
                                        <Button
                                            color="gray"
                                            type="button"
                                            disabled={switching}
                                            onClick={() => setSelected(preference)}
                                        >
                                            {t('common.reset')}
                                        </Button>
                                        <Badge color="warning">{t('common.unsaved_changes')}</Badge>
                                    </>
                                ) : null}
                            </div>
                        </form>
                    </Section>

                    <Section
                        icon="sun"
                        title={t('user_settings.appearance_title')}
                        description={t('user_settings.appearance_desc')}
                    >
                        <div className="grid gap-3 md:grid-cols-3">
                            {themeOptions.map((option) => {
                                const active = mode === option.value;
                                return (
                                    <label
                                        key={option.value}
                                        className={`fi-kind-card cursor-pointer${active ? ' fi-kind-card-selected' : ''}`}
                                    >
                                        <input
                                            type="radio"
                                            name="theme_mode"
                                            value={option.value}
                                            checked={active}
                                            onChange={() => setMode(option.value)}
                                            className="mt-0.5 shrink-0"
                                        />
                                        <span className="grid min-w-0 gap-0.5">
                                            <span className="text-sm font-medium text-gray-950 dark:text-white">
                                                {option.title}
                                            </span>
                                            <span className="text-xs text-gray-500 dark:text-gray-400">
                                                {option.description}
                                            </span>
                                        </span>
                                    </label>
                                );
                            })}
                        </div>
                    </Section>
                </div>
            </Page>
        </Shell>
    );
}
