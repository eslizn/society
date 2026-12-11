import { LoginCard } from '../ui';
import type { PanelShell } from '../types';

export default function Login({ panel }: { panel: PanelShell }) {
    return <LoginCard panel={panel} />;
}
