import { ApiError } from './errors';
import type { App, AppLink, LinkState } from './types';
import type { StatusKind } from './status';

const STATES: Record<LinkState, { kind: StatusKind; label: string }> = {
  connected: { kind: 'running', label: '接続中' },
  target_stopped: { kind: 'stopped', label: '相手が停止中' },
  caller_stopped: { kind: 'stopped', label: '呼ぶ側が停止中' },
  disconnected: { kind: 'failed', label: '未接続' },
  unknown: { kind: 'pending', label: '確認できません' },
};

export function linkState(link: AppLink): { kind: StatusKind; label: string } {
  return STATES[link.state] ?? STATES.unknown;
}

const LINK_NAME = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

export const LINK_NAME_PROBLEM =
  '英小文字・数字・ハイフンで、63 文字までにしてください（先頭と末尾は英小文字か数字）。';

export function validLinkName(name: string): boolean {
  return LINK_NAME.test(name);
}

/**
 * The services koroku knows to hold a database: the ones it dumps from and
 * recovers. A linked service is open to the app at the other end, so
 * choosing one of them deserves a warning (ARCHITECTURE 6.4).
 */
export function databaseServices(app: App): Set<string> {
  return new Set(
    [app.dump_hook_service, app.load_hook_service, app.pitr_service].filter(
      (name): name is string => Boolean(name),
    ),
  );
}

/** Why the running releases cannot be linked, one line per finding. */
export function linkRefusals(error: unknown, name: string): string[] {
  if (!(error instanceof ApiError) || error.code !== 'link_refused') return [];
  const { app, violations } = error.details;
  const slug = typeof app === 'string' ? app : '';
  if (!Array.isArray(violations)) return [];
  return (violations as { rule: string; service: string }[]).map((v) => {
    if (v.rule === 'link_service') {
      return `${slug} のサービス ${v.service} は、Compose の container_name・hostname・network_mode のどれかを使っているため、つなげません。`;
    }
    if (v.service === name) {
      return `${slug} に ${name} という名前のサービスがあるため、この名前は使えません。別の名前にしてください。`;
    }
    return `${name} は、${slug} のサービス ${v.service} の別名か、${slug} がほかのリンクで使っている名前と重なります。別の名前にしてください。`;
  });
}
