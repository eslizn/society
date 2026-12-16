import { createTranslator, useI18n } from '../../../panel/resources/js/i18n';
import type { Locale } from '../../../panel/resources/js/types';
import type { AppMessages } from './en';
import { en } from './en';
import { zhCN } from './zh-CN';

export { useI18n };

export const useT = createTranslator<AppMessages>({
    en,
    'zh-CN': zhCN,
});

export function localeDisplayName(locale: Locale): string {
    return locale === 'zh-CN' ? '简体中文' : 'English';
}
