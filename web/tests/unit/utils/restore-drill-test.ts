import { module, test } from 'qunit';
import {
  checkLabel,
  drillIntervalLabel,
  drillStatusKind,
  drillStatusLabel,
  drillStepLabel,
  drillTriggerLabel,
  formatMs,
  latestFinishedDrill,
  reasonText,
  runningDrill,
  suggestsLoadHook,
} from 'koroku-console/utils/restore-drill';
import type {
  RestoreDrill,
  RestoreDrillTarget,
} from 'koroku-console/utils/types';

function drill(id: number, status: RestoreDrill['status']): RestoreDrill {
  return {
    id,
    trigger: 'scheduled',
    scope: 'all',
    status,
    error: '',
    started_at: '2026-11-17T19:00:00Z',
    finished_at: status === 'running' ? null : '2026-11-17T19:01:00Z',
    actor: null,
    targets: [],
  };
}

function target(
  overrides: Partial<RestoreDrillTarget> = {},
): RestoreDrillTarget {
  return {
    kind: 'volume',
    target: 'uploads',
    snapshot_id: '4bba301e',
    snapshot_time: '2026-11-17T18:00:12Z',
    status: 'succeeded',
    check: 'restored',
    reason: '',
    message: '',
    bytes: 1024,
    files: 3,
    duration_ms: 1500,
    ...overrides,
  };
}

module('Unit | Utility | restore-drill', function () {
  test('intervals are named, and an unknown one is spelled out', function (assert) {
    assert.strictEqual(drillIntervalLabel(0), 'しない');
    assert.strictEqual(drillIntervalLabel(1), '毎日');
    assert.strictEqual(drillIntervalLabel(7), '7 日ごと');
    assert.strictEqual(drillIntervalLabel(3), '3 日ごと');
  });

  test('a drill speaks in the five states', function (assert) {
    assert.strictEqual(drillStatusKind(drill(1, 'running')), 'deploying');
    assert.strictEqual(drillStatusKind(drill(1, 'succeeded')), 'running');
    assert.strictEqual(drillStatusKind(drill(1, 'warning')), 'pending');
    assert.strictEqual(drillStatusKind(drill(1, 'failed')), 'failed');
    assert.strictEqual(drillStatusLabel(drill(1, 'warning')), '警告あり');
  });

  test('a drill of one picked snapshot is told apart', function (assert) {
    assert.strictEqual(drillTriggerLabel(drill(1, 'succeeded')), '定期');
    assert.strictEqual(
      drillTriggerLabel({ trigger: 'manual', scope: 'all' }),
      '手動',
    );
    assert.strictEqual(
      drillTriggerLabel({ trigger: 'manual', scope: 'snapshot' }),
      '手動・1 つだけ',
    );
  });

  test('how far a target was checked', function (assert) {
    assert.strictEqual(checkLabel(target()), '書き出して検証');
    assert.strictEqual(
      checkLabel(target({ check: 'loaded' })),
      '流し込みまで確認',
    );
    assert.strictEqual(checkLabel(target({ check: 'read' })), '読み出しのみ');
    assert.strictEqual(checkLabel(target({ check: '' })), '戻していません');
  });

  test('each reason is explained in Japanese', function (assert) {
    assert.strictEqual(reasonText(target()), '', 'nothing to say');
    assert.true(reasonText(target({ reason: 'stale' })).includes('48 時間'));
    assert.true(
      reasonText(target({ kind: 'dump', reason: 'stale' })).includes(
        'ダンプの間隔の 2 倍',
      ),
    );
    for (const reason of [
      'no_snapshot',
      'disk',
      'memory',
      'no_load_hook',
      'not_deployed',
      'unsupported',
      'error',
    ] as const) {
      assert.notStrictEqual(reasonText(target({ reason })), '', reason);
    }
    assert.true(
      reasonText(target({ kind: 'dump', reason: 'disk' })).includes(
        '読み出すだけ',
      ),
      'a dump that was not loaded for lack of disk space was still read',
    );
    assert.true(suggestsLoadHook(target({ reason: 'no_load_hook' })));
    assert.false(suggestsLoadHook(target({ reason: 'memory' })));
  });

  test('the latest finished and the running drill', function (assert) {
    const drills = [
      drill(3, 'running'),
      drill(2, 'failed'),
      drill(1, 'succeeded'),
    ];
    assert.strictEqual(latestFinishedDrill(drills)?.id, 2);
    assert.strictEqual(runningDrill(drills)?.id, 3);
    assert.strictEqual(latestFinishedDrill([]), null);
    assert.strictEqual(runningDrill(drills.slice(1)), null);
  });

  test('durations and the log', function (assert) {
    assert.strictEqual(formatMs(0), '');
    assert.strictEqual(formatMs(400), '1 秒');
    assert.strictEqual(formatMs(13400), '13 秒');
    assert.strictEqual(formatMs(71200), '1 分 11 秒');
    assert.strictEqual(drillStepLabel('volume'), 'volume の書き出し');
    assert.strictEqual(drillStepLabel('other'), 'other');
  });
});
