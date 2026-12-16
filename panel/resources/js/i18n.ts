import { router, usePage } from '@inertiajs/react';
import { useEffect, useState } from 'react';

import type { I18nProps, Locale, LocalePreference } from './types';

const DEFAULT_I18N: I18nProps = {
    locale: 'en',
    preference: 'auto',
    detected: 'en',
    fallback: 'en',
    endpoint: '/preferences/locale',
};

export function normalizeLocale(raw?: string): Locale {
    if (raw === 'zh-CN' || raw === 'zh') {
        return 'zh-CN';
    }
    return 'en';
}

export function formatMessage(template: string, params?: Record<string, string | number>): string {
    if (!params) {
        return template;
    }
    return template.replace(/\{(\w+)\}/g, (match, key: string) => (key in params ? String(params[key]) : match));
}

function extractHeadTitle(head: unknown): string | null {
    if (!Array.isArray(head) || typeof document === 'undefined') {
        return null;
    }
    for (const tag of head) {
        if (typeof tag === 'string' && tag.startsWith('<title')) {
            const template = document.createElement('template');
            template.innerHTML = tag;
            const titleEl = template.content.querySelector('title');
            if (titleEl?.textContent) {
                return titleEl.textContent;
            }
        }
    }
    return null;
}

export function useI18n() {
    const page = usePage<{ i18n?: Partial<I18nProps>; head?: unknown }>();
    const raw = page.props.i18n;
    const locale = normalizeLocale(raw?.locale);
    const detected = normalizeLocale(raw?.detected);
    const fallback = normalizeLocale(raw?.fallback);
    const preference: LocalePreference =
        raw?.preference === 'en' || raw?.preference === 'zh-CN' || raw?.preference === 'auto' ? raw.preference : 'auto';
    const endpoint = raw?.endpoint || DEFAULT_I18N.endpoint;
    const serverTitle = extractHeadTitle(page.props.head);

    const [switching, setSwitching] = useState(false);

    useEffect(() => {
        if (typeof document === 'undefined') {
            return;
        }
        document.documentElement.lang = locale;
        if (serverTitle && document.title !== serverTitle) {
            document.title = serverTitle;
        }
    }, [locale, serverTitle]);

    function setPreference(next: LocalePreference, onFinish?: () => void) {
        if (switching) {
            return;
        }
        setSwitching(true);
        router.post(
            endpoint,
            { locale: next },
            {
                preserveScroll: true,
                onFinish: () => {
                    setSwitching(false);
                    onFinish?.();
                },
            },
        );
    }

    return {
        locale,
        preference,
        detected,
        fallback,
        endpoint,
        switching,
        setPreference,
    };
}

export function createTranslator<T extends Record<string, string>>(dictionaries: Record<Locale, T>) {
    return function useT() {
        const { locale } = useI18n();
        const active = dictionaries[locale] ?? dictionaries.en;
        return (key: keyof T & string, params?: Record<string, string | number>): string => {
            const template = active[key] ?? dictionaries.en[key] ?? key;
            return formatMessage(template, params);
        };
    };
}

const panelEn = {
    'input.show_value': 'Show value',
    'input.hide_value': 'Hide value',
    'select.placeholder': 'Select an option',
    'select.remove_item': 'Remove {label}',
    'select.clear': 'Clear selection',
    'select.search_placeholder': 'Start typing to search',
    'select.search_aria': 'Search',
    'select.loading': 'Loading...',
    'select.no_matches': 'No options match your search.',
    'select.no_options': 'No options available.',
    'state.enabled': 'Enabled',
    'state.disabled': 'Disabled',
    'status.ok': 'OK',
    'status.connected': 'Connected',
    'status.ready': 'Ready',
    'status.connecting': 'Connecting',
    'status.pending': 'Pending',
    'status.failed': 'Failed',
    'status.reauth_required': 'Re-auth required',
    'status.disconnected': 'Disconnected',
    'status.removed': 'Removed',
    'status.unknown': 'Unknown',
    'copy.copy': 'Copy',
    'copy.copied': 'Copied',
    'login.title': 'Sign in',
    'login.subtitle': 'Manage your IM & social accounts, content publishing, and plugins.',
    'login.email': 'Email address',
    'login.password': 'Password',
    'login.remember': 'Remember me',
    'login.signing_in': 'Signing in…',
    'login.submit': 'Sign in',
    'notification.dismiss': 'Dismiss notification',
    'switcher.placeholder': 'Switch account…',
    'switcher.aria': 'Accounts',
    'switcher.personal': 'Personal',
    'switcher.read_only': 'Read-only',
    'switcher.bot': 'Bot',
    'switcher.wechat_oa': 'WeChat OA',
    'switcher.service': 'Service',
    'switcher.subscription': 'Subscription',
    'switcher.x': 'X',
    'switcher.instagram': 'Instagram',
    'switcher.xiaohongshu': 'Xiaohongshu',
    'switcher.douyin': 'Douyin',
    'switcher.wechat_channels': 'WeChat Channels',
    'switcher.rpa': 'RPA',
    'switcher.business': 'Business',
    'switcher.creator': 'Creator',
    'switcher.all_accounts': 'All accounts',
    'switcher.register_bot': 'Connect account',
    'shell.open_sidebar': 'Open sidebar',
    'shell.navigation': 'Navigation',
    'search.placeholder': 'Search accounts',
    'search.aria': 'Global search',
    'search.clear': 'Clear search',
    'search.searching': 'Searching…',
    'search.empty': 'No accounts matching “{term}”.',
    'theme.group': 'Theme',
    'theme.light': 'Light mode',
    'theme.dark': 'Dark mode',
    'theme.system': 'System theme',
    'locale.group': 'Language',
    'locale.auto': 'Auto',
    'locale.auto_aria': 'Automatic language (follow browser, fallback to English)',
    'locale.en': 'EN',
    'locale.en_aria': 'English',
    'locale.zh_cn': '中文',
    'locale.zh_cn_aria': 'Simplified Chinese',
    'user_menu.settings': 'User settings',
    'user_menu.signing_out': 'Signing out…',
    'user_menu.sign_out': 'Sign out',
    'modal.close': 'Close dialog',
    'dashboard.title': 'Welcome',
    'dashboard.subheading': 'Overview of your hosted IM & social accounts, managed targets, and plugin activity.',
    'dashboard.register_bot': 'Connect account',
    'dashboard.empty_heading': 'No accounts connected yet',
    'dashboard.empty_description':
        'Connect Telegram, WeChat, X, Instagram, or RPA accounts (Xiaohongshu, Douyin, Channels) to manage targets, content publishing, and plugins.',
    'dashboard.empty_action': 'Connect your first account',
    'dashboard.accounts_title': 'Your accounts',
    'dashboard.accounts_description': 'Jump directly into any account workspace.',
    'dashboard.view_all': 'View all',
    'dashboard.col_account': 'Account',
    'dashboard.col_type': 'Type',
    'dashboard.col_state': 'State',
    'dashboard.col_connection': 'Connection',
    'dashboard.account_fallback': 'Account #{id}',
    'dashboard.open': 'Open',
} as const;

type PanelMessages = Record<keyof typeof panelEn, string>;

const panelZhCN: PanelMessages = {
    'input.show_value': '显示内容',
    'input.hide_value': '隐藏内容',
    'select.placeholder': '请选择',
    'select.remove_item': '移除 {label}',
    'select.clear': '清空选择',
    'select.search_placeholder': '输入关键字搜索',
    'select.search_aria': '搜索',
    'select.loading': '加载中…',
    'select.no_matches': '没有匹配的选项。',
    'select.no_options': '暂无可选项。',
    'state.enabled': '已启用',
    'state.disabled': '已停用',
    'status.ok': '正常',
    'status.connected': '已连接',
    'status.ready': '就绪',
    'status.connecting': '连接中',
    'status.pending': '待同步',
    'status.failed': '失败',
    'status.reauth_required': '需重新授权',
    'status.disconnected': '已断开',
    'status.removed': '已移除',
    'status.unknown': '未知',
    'copy.copy': '复制',
    'copy.copied': '已复制',
    'login.title': '登录',
    'login.subtitle': '管理你的 IM 与社媒托管账号、内容分发与插件。',
    'login.email': '邮箱地址',
    'login.password': '密码',
    'login.remember': '记住登录状态',
    'login.signing_in': '登录中…',
    'login.submit': '登录',
    'notification.dismiss': '关闭通知',
    'switcher.placeholder': '切换账号…',
    'switcher.aria': '账号列表',
    'switcher.personal': '个人账号',
    'switcher.read_only': '只读',
    'switcher.bot': '机器人',
    'switcher.wechat_oa': '微信公众号',
    'switcher.service': '服务号',
    'switcher.subscription': '订阅号',
    'switcher.x': 'X',
    'switcher.instagram': 'Instagram',
    'switcher.xiaohongshu': '小红书',
    'switcher.douyin': '抖音',
    'switcher.wechat_channels': '微信视频号',
    'switcher.rpa': 'RPA',
    'switcher.business': '商业号',
    'switcher.creator': '创作者号',
    'switcher.all_accounts': '全部账号',
    'switcher.register_bot': '接入账号',
    'shell.open_sidebar': '打开侧边栏',
    'shell.navigation': '主导航',
    'search.placeholder': '搜索账号',
    'search.aria': '全局搜索',
    'search.clear': '清空搜索',
    'search.searching': '搜索中…',
    'search.empty': '未找到匹配“{term}”的账号。',
    'theme.group': '主题外观',
    'theme.light': '浅色模式',
    'theme.dark': '深色模式',
    'theme.system': '跟随系统',
    'locale.group': '界面语言',
    'locale.auto': '自动',
    'locale.auto_aria': '自动适配语言（跟随浏览器，回退为英文）',
    'locale.en': 'EN',
    'locale.en_aria': 'English',
    'locale.zh_cn': '中文',
    'locale.zh_cn_aria': '简体中文',
    'user_menu.settings': '用户设置',
    'user_menu.signing_out': '退出中…',
    'user_menu.sign_out': '退出登录',
    'modal.close': '关闭弹窗',
    'dashboard.title': '欢迎',
    'dashboard.subheading': '查看你的 IM 与社媒托管账号、目标会话与插件运行概览。',
    'dashboard.register_bot': '接入账号',
    'dashboard.empty_heading': '尚未接入任何账号',
    'dashboard.empty_description':
        '接入 Telegram、微信公众号、X、Instagram 或 RPA（小红书/抖音/视频号）账号，即可统一管理目标会话、内容分发与插件。',
    'dashboard.empty_action': '接入第一个账号',
    'dashboard.accounts_title': '我的账号',
    'dashboard.accounts_description': '点击任意账号直接进入其工作区。',
    'dashboard.view_all': '查看全部',
    'dashboard.col_account': '账号',
    'dashboard.col_type': '类型',
    'dashboard.col_state': '状态',
    'dashboard.col_connection': '连接状态',
    'dashboard.account_fallback': '账号 #{id}',
    'dashboard.open': '进入',
};

export const usePanelT = createTranslator<PanelMessages>({
    en: panelEn,
    'zh-CN': panelZhCN,
});

const fieldErrorZhCN: Record<string, string> = {
    'These credentials do not match our records.': '邮箱或密码不正确。',
    'The email field is required.': '请填写邮箱地址。',
    'The email field must be a valid email address.': '请输入有效的邮箱地址。',
    'The password field is required.': '请填写密码。',
    'The token field is required.': '请填写 Bot Token。',
    'The telegram_user_id field is required.': '请填写 Telegram 用户 ID。',
    'The chat_ref field is required.': '请填写会话 ID 或 @username。',
    'The plugin_key field is required.': '缺少插件标识。',
};

export function translateFieldError(locale: Locale, message?: string): string | undefined {
    if (!message || locale !== 'zh-CN') {
        return message;
    }
    return fieldErrorZhCN[message] ?? message;
}
