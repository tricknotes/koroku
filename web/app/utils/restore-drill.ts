// Restore drills (ARCHITECTURE 10.12): the words the backups tab, the
// settings and the app list use for them.

import type { StatusKind } from './status';
import type {
  RestoreDrill,
  RestoreDrillCheck,
  RestoreDrillReason,
  RestoreDrillStatus,
  RestoreDrillTarget,
} from './types';

/** The intervals of scheduled drills to choose from; 0 turns them off. */
export const DRILL_INTERVALS: { days: number; label: string }[] = [
  { days: 0, label: 'しない' },
  { days: 1, label: '毎日' },
  { days: 7, label: '7 日ごと' },
  { days: 14, label: '14 日ごと' },
  { days: 30, label: '30 日ごと' },
];

/**
 * What the backend uses when the app does not say: no scheduled drills
 * (ARCHITECTURE 10.12).
 */
export const DEFAULT_DRILL_DAYS = 0;

/** `7 日ごと`, `しない`; an interval not offered is spelled out. */
export function drillIntervalLabel(days: number): string {
  return (
    DRILL_INTERVALS.find((choice) => choice.days === days)?.label ??
    `${days} 日ごと`
  );
}

const STATUS: Record<
  RestoreDrillStatus,
  { kind: StatusKind; label: string; quiet: boolean }
> = {
  running: { kind: 'deploying', label: '実行中', quiet: false },
  succeeded: { kind: 'running', label: '戻せました', quiet: true },
  warning: { kind: 'pending', label: '警告あり', quiet: false },
  failed: { kind: 'failed', label: '失敗', quiet: false },
};

export function drillStatusKind(
  item: Pick<RestoreDrill, 'status'> | Pick<RestoreDrillTarget, 'status'>,
): StatusKind {
  return STATUS[item.status]?.kind ?? 'stopped';
}

export function drillStatusLabel(
  item: Pick<RestoreDrill, 'status'> | Pick<RestoreDrillTarget, 'status'>,
): string {
  return STATUS[item.status]?.label ?? item.status;
}

export function drillStatusQuiet(
  item: Pick<RestoreDrill, 'status'> | Pick<RestoreDrillTarget, 'status'>,
): boolean {
  return STATUS[item.status]?.quiet ?? false;
}

const TARGET_STATUS: Record<RestoreDrillTarget['status'], string> = {
  succeeded: '成功',
  warning: '警告',
  failed: '失敗',
};

/** The word for one target's outcome, shorter than the drill's. */
export function targetStatusLabel(target: RestoreDrillTarget): string {
  return TARGET_STATUS[target.status] ?? target.status;
}

const CHECKS: Record<RestoreDrillCheck, string> = {
  restored: '書き出して検証',
  loaded: '流し込みまで確認',
  read: '読み出しのみ',
  '': '戻していません',
};

/** How far a target was proven restorable. */
export function checkLabel(target: Pick<RestoreDrillTarget, 'check'>): string {
  return CHECKS[target.check] ?? target.check;
}

const KINDS: Record<RestoreDrillTarget['kind'], string> = {
  volume: 'volume',
  dump: 'ダンプ',
};

export function drillKindLabel(
  target: Pick<RestoreDrillTarget, 'kind'>,
): string {
  return KINDS[target.kind] ?? target.kind;
}

const REASONS: Record<Exclude<RestoreDrillReason, ''>, string> = {
  no_snapshot:
    'この対象のスナップショットが 1 つもありません。バックアップの対象と、直近のバックアップの結果を確かめてください。',
  stale: '',
  disk: 'データディスクの空きが足りなくなるため、書き出しませんでした。ほかのアプリと共有するディスクを訓練で埋めないためです。',
  memory:
    'ホストの空きメモリが足りないため、隔離した環境を起動せず、ダンプを読み出すだけにしました。',
  no_load_hook:
    'ロードフックがないため、ダンプを読み出すだけにしました。ロードフックを設定すると、流し込めることまで確かめます。',
  not_deployed:
    'いまのリリースがなく、サービスを起動できないため、ダンプを読み出すだけにしました。',
  unsupported:
    'ロードフックのサービスが secrets か configs を使っていて、隔離した環境では起動できないため、ダンプを読み出すだけにしました。',
  error: '戻せませんでした。',
};

/**
 * Why a target did not simply succeed, or was only read, in Japanese; ''
 * when there is nothing to say.
 */
export function reasonText(
  target: Pick<RestoreDrillTarget, 'kind' | 'reason'>,
): string {
  if (!target.reason) return '';
  if (target.reason === 'stale') {
    return target.kind === 'volume'
      ? '戻せましたが、最新のスナップショットが 48 時間より古いものでした。バックアップが取れているか確かめてください。'
      : '戻せましたが、最新のダンプがダンプの間隔の 2 倍より古いものでした。ダンプが取れているか確かめてください。';
  }
  if (target.reason === 'disk' && target.kind === 'dump') {
    return 'データディスクの空きが足りなくなるため、流し込まずに、ダンプを読み出すだけにしました。ほかのアプリと共有するディスクを訓練で埋めないためです。';
  }
  return REASONS[target.reason] ?? '';
}

/** Whether to offer setting a load hook to prove the dump loads. */
export function suggestsLoadHook(
  target: Pick<RestoreDrillTarget, 'reason'>,
): boolean {
  return target.reason === 'no_load_hook';
}

/** `5 秒`, `1 分 20 秒` from milliseconds; '' when not measured. */
export function formatMs(ms: number | null | undefined): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '';
  const seconds = Math.max(1, Math.round(ms / 1000));
  if (seconds < 60) return `${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`;
  return `${Math.floor(minutes / 60)} 時間 ${minutes % 60} 分`;
}

const TRIGGERS: Record<RestoreDrill['trigger'], string> = {
  scheduled: '定期',
  manual: '手動',
};

/** `定期`, `手動`, `手動・1 つだけ` (a drill of one picked snapshot). */
export function drillTriggerLabel(
  drill: Pick<RestoreDrill, 'trigger' | 'scope'>,
): string {
  const trigger = TRIGGERS[drill.trigger] ?? drill.trigger;
  return drill.scope === 'snapshot' ? `${trigger}・1 つだけ` : trigger;
}

/** The newest drill that has ended; `drills` are newest first. */
export function latestFinishedDrill(
  drills: RestoreDrill[],
): RestoreDrill | null {
  return drills.find((drill) => drill.status !== 'running') ?? null;
}

export function runningDrill(drills: RestoreDrill[]): RestoreDrill | null {
  return drills.find((drill) => drill.status === 'running') ?? null;
}

const LOG_STEPS: Record<string, string> = {
  check: '確認',
  volume: 'volume の書き出し',
  dump: 'ダンプ',
  done: '完了',
};

/** Japanese name of a step of a drill log. */
export function drillStepLabel(key: string): string {
  return LOG_STEPS[key] ?? key;
}
