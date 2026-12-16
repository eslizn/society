import { Link } from '@inertiajs/react';

import { Icon, icons } from '../../../panel/resources/js/icons';
import { useT } from '../i18n';
import type { AppMessageKey } from '../i18n/en';

interface Props {
    error: {
        status: number;
        message: string;
    };
}

const statusKeys: Record<number, AppMessageKey> = {
    403: 'error.403',
    404: 'error.404',
    419: 'error.419',
    429: 'error.429',
    500: 'error.500',
    503: 'error.503',
};

export default function Error({ error }: Props) {
    const t = useT();
    const detailKey = statusKeys[error.status] ?? 'error.default';
    const detail = t(detailKey);

    return (
        <div className="flex min-h-screen items-center justify-center bg-gray-50 px-6 text-gray-900 dark:bg-gray-950 dark:text-gray-100">
            <main className="w-full max-w-md rounded-2xl bg-white p-8 text-center shadow-sm ring-1 ring-gray-950/5 dark:bg-gray-900 dark:ring-white/10">
                <div className="mx-auto mb-4 inline-flex items-center rounded-full bg-gray-100 px-3 py-1 text-xs font-semibold tracking-wide text-gray-700 dark:bg-white/10 dark:text-gray-300">
                    {t('error.badge', { status: error.status })}
                </div>
                <h1 className="text-xl font-semibold tracking-tight text-gray-950 dark:text-white">
                    {error.message || t('error.default_heading')}
                </h1>
                <p className="mt-2 text-sm text-gray-500 dark:text-gray-400">{detail}</p>
                <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
                    <button
                        type="button"
                        onClick={() => window.history.back()}
                        className="inline-flex items-center gap-1.5 rounded-lg bg-white px-3.5 py-2 text-sm font-semibold text-gray-900 shadow-xs ring-1 ring-gray-300 transition hover:bg-gray-50 dark:bg-white/5 dark:text-white dark:ring-white/15 dark:hover:bg-white/10"
                    >
                        <Icon d={icons.arrowLeft} className="h-4 w-4" />
                        {t('error.go_back')}
                    </button>
                    <Link
                        href="/"
                        className="inline-flex items-center gap-1.5 rounded-lg bg-blue-600 px-3.5 py-2 text-sm font-semibold text-white shadow-xs transition hover:bg-blue-500"
                    >
                        <Icon d={icons.home} className="h-4 w-4" />
                        {t('error.dashboard')}
                    </Link>
                </div>
            </main>
        </div>
    );
}
