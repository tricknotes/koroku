import type { KorokuStart, PreviousEnd } from './types';
import type { StatusKind } from './status';

const LABELS: Record<PreviousEnd, string> = {
  first: '初めての起動',
  stopped: '正常に停止',
  watchdog: '応答なし（watchdog）',
  crashed: '異常終了',
  oom: 'メモリ不足',
  timeout: '時間切れ',
  host_down: 'ホストの停止',
  restored: '別のホストから復旧',
  unknown: '記録なし',
};

const NOTES: Partial<Record<PreviousEnd, string>> = {
  watchdog:
    'HTTP に応答しないか、常駐の処理が止まっていたため、systemd が止めて起動し直しました。止めた時点のスタックが journal に残っています。',
  crashed:
    '異常終了しました。journalctl -u koroku で直前のログを確かめてください。',
  oom: 'メモリ不足で、カーネルに止められました。',
  timeout: '起動か停止が時間内に終わらず、systemd が止めました。',
  host_down:
    'ホストごと突然止まりました（電源断やカーネルの異常など）。アプリも止まっていました。',
};

/** What the previous process's end is called on screen. */
export function previousEndLabel(end: PreviousEnd): string {
  return LABELS[end] ?? end;
}

/** What happened and where to look, for an end that was not on purpose. */
export function previousEndNote(end: PreviousEnd): string {
  return NOTES[end] ?? '';
}

/** The state shown for the previous end: red when it was not on purpose. */
export function previousEndStatus(start: KorokuStart): StatusKind {
  if (start.unexpected) return 'failed';
  return start.previous_end === 'unknown' ? 'stopped' : 'running';
}

/** What systemd reported, as it reported it; empty without a record. */
export function systemdResult(start: KorokuStart): string {
  if (!start.result) return '';
  return [
    `SERVICE_RESULT=${start.result}`,
    start.exit_code && `EXIT_CODE=${start.exit_code}`,
    start.exit_status && `EXIT_STATUS=${start.exit_status}`,
  ]
    .filter(Boolean)
    .join(' ');
}
