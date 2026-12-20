import { module, test } from 'qunit';
import { click, currentURL, select, settled, visit } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import { accessibilityProblems } from 'koroku-console/tests/helpers/a11y';
import {
  installFakes,
  makeApp,
  makeAppBackupStatus,
  makeBackups,
  makeDeployment,
  makeSystem,
  type FakeCall,
  type Fakes,
} from 'koroku-console/tests/helpers/fakes';
import type {
  App,
  RestoreDrill,
  RestoreDrills,
  RestoreDrillTarget,
  Snapshot,
} from 'koroku-console/utils/types';

const VOLUME: Snapshot = {
  id: '4bba301e',
  time: '2026-11-17T18:00:12Z',
  kind: 'volume',
  target: 'uploads',
  size_bytes: 214748364,
};

const DUMP: Snapshot = {
  id: '77aa00ff',
  time: '2026-11-17T18:00:30Z',
  kind: 'dump',
  target: 'db',
  size_bytes: null,
};

function volumeTarget(
  overrides: Partial<RestoreDrillTarget> = {},
): RestoreDrillTarget {
  return {
    kind: 'volume',
    target: 'uploads',
    snapshot_id: VOLUME.id,
    snapshot_time: VOLUME.time,
    status: 'succeeded',
    check: 'restored',
    reason: '',
    message: '',
    bytes: 210 * 1024 ** 2,
    files: 1834,
    duration_ms: 13400,
    ...overrides,
  };
}

function dumpTarget(
  overrides: Partial<RestoreDrillTarget> = {},
): RestoreDrillTarget {
  return {
    kind: 'dump',
    target: 'db',
    snapshot_id: DUMP.id,
    snapshot_time: DUMP.time,
    status: 'succeeded',
    check: 'loaded',
    reason: '',
    message: '',
    bytes: 18 * 1024 ** 2,
    files: 0,
    duration_ms: 31200,
    ...overrides,
  };
}

function makeDrill(overrides: Partial<RestoreDrill> = {}): RestoreDrill {
  return {
    id: 7,
    trigger: 'scheduled',
    scope: 'all',
    status: 'succeeded',
    error: '',
    started_at: '2026-11-17T19:00:00Z',
    finished_at: '2026-11-17T19:00:50Z',
    actor: null,
    targets: [volumeTarget(), dumpTarget()],
    ...overrides,
  };
}

const LOG = [
  '==> 2026-11-18T01:00:00Z check Restore drill of blog',
  'Nothing of blog is touched: snapshots are restored into a scratch directory and an isolated project.',
  '==> 2026-11-18T01:00:01Z volume Volume uploads',
  'Restored and verified 1834 files, 210.0 MiB.',
  '==> 2026-11-18T01:00:15Z dump Dump of db',
  'Loaded 18.0 MiB with the load hook.',
  '==> 2026-11-18T01:00:47Z done Restore drill succeeded',
];

module('Acceptance | restore drills', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;
  let app: App;
  let list: RestoreDrills;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    const deployment = makeDeployment();
    app = makeApp({
      current_deployment: deployment,
      latest_deployment: deployment,
      backup_exclude_volumes: [],
      dump_hook_service: 'db',
      dump_hook_command: 'pg_dump -U postgres app',
      backup_before_deploy: false,
      restore_drill_days: 7,
    });
    list = {
      configured: true,
      days: 7,
      next_at: '2026-11-24T19:00:00Z',
      overdue: false,
      drills: [makeDrill()],
    };
    fakes.api
      .on('GET', '/api/apps', () => ({ apps: [app] }))
      .on('GET', '/api/apps/blog', () => app)
      .on('PATCH', '/api/apps/blog', (call: FakeCall) => {
        app = { ...app, ...(call.body as Partial<App>) };
        return app;
      })
      .on('GET', '/api/backups', makeBackups())
      .on('GET', '/api/apps/blog/backups/status', makeAppBackupStatus())
      .on('GET', '/api/apps/blog/backups', { snapshots: [VOLUME, DUMP] })
      .on('GET', '/api/apps/blog/volumes', { volumes: [] })
      .on('GET', '/api/apps/blog/restore-drills', () => list);
  });

  test('it shows the schedule and what the latest drill proved per target', async function (assert) {
    await visit('/apps/blog/backups');

    assert
      .dom('[data-test-restore-drill]')
      .includesText('本番のデータやコンテナには触れません');
    assert.dom('[data-test-drill-schedule]').hasText('7 日ごと');
    assert
      .dom('[data-test-drill-next] time')
      .hasAttribute('datetime', '2026-11-24T19:00:00Z');
    assert.dom('[data-test-drill-latest]').includesText('戻せました');
    assert.dom('[data-test-backup-summary-drill]').hasText('7 日ごと');

    const volume = '[data-test-drill-target="volume:uploads"]';
    assert.dom(`${volume} [data-test-drill-check]`).hasText('書き出して検証');
    assert.dom(`${volume} [data-test-drill-snapshot]`).includesText('4bba301e');
    assert.dom(`${volume} [data-test-drill-duration]`).hasText('13 秒');
    assert
      .dom(`${volume} [data-test-drill-size]`)
      .hasText('210.0 MB（1,834 ファイル）');
    const dump = '[data-test-drill-target="dump:db"]';
    assert.dom(`${dump} [data-test-drill-check]`).hasText('流し込みまで確認');
    assert.dom(`${dump} [data-test-drill-reason]`).doesNotExist();

    assert.dom('[data-test-drill]').exists({ count: 1 });
    assert.dom('[data-test-drill-overdue]').doesNotExist();
    assert.dom('[data-test-drill-log]').doesNotExist('the log opens on demand');
    assert.deepEqual(accessibilityProblems(), []);

    await click('[data-test-drill-log-toggle]');
    assert.strictEqual(
      fakes.eventSource.last.url,
      '/api/apps/blog/restore-drills/7/log',
    );
    for (const line of LOG) fakes.eventSource.last.emit(line);
    fakes.eventSource.last.end('succeeded');
    await settled();
    assert.dom('[data-test-drill-log]').includesText('volume の書き出し');
  });

  test('warnings and failures are explained, with the detail', async function (assert) {
    list.drills = [
      makeDrill({
        id: 8,
        status: 'failed',
        targets: [
          volumeTarget({
            status: 'warning',
            reason: 'stale',
            message: 'the newest snapshot is 76h0m0s old (more than 48h0m0s)',
          }),
          dumpTarget({
            status: 'failed',
            check: '',
            reason: 'error',
            message: 'pg_restore: error: role "blog" does not exist',
          }),
        ],
      }),
      makeDrill({
        id: 6,
        status: 'failed',
        error: 'interrupted: koroku restarted while the drill was running',
        targets: [],
      }),
    ];
    await visit('/apps/blog/backups');

    assert.dom('[data-test-drill-latest]').includesText('失敗');
    assert.deepEqual(accessibilityProblems(), []);
    const volume = '[data-test-drill-target="volume:uploads"]';
    assert.dom(`${volume} [data-test-drill-target-status]`).hasText('警告');
    assert.dom(`${volume} [data-test-drill-reason]`).includesText('48 時間');
    const dump = '[data-test-drill-target="dump:db"]';
    assert.dom(`${dump} [data-test-drill-check]`).hasText('戻していません');
    assert
      .dom(`${dump} [data-test-drill-reason]`)
      .hasText('戻せませんでした。');
    assert
      .dom(`${dump} [data-test-drill-message]`)
      .hasText('pg_restore: error: role "blog" does not exist');

    // The log marks the step of the target that failed.
    await click('[data-test-drill-log-toggle]');
    for (const line of LOG.slice(0, -1)) fakes.eventSource.last.emit(line);
    fakes.eventSource.last.emit(
      '==> 2026-11-18T01:00:47Z done Restore drill failed',
    );
    fakes.eventSource.last.end('failed');
    await settled();
    assert.dom('[data-test-drill-log] .step-failed').exists({ count: 1 });
    assert.dom('[data-test-drill-log] .step-failed').includesText('Dump of db');

    // An older drill that failed before reaching its targets.
    await click('[data-test-drill="6"] [data-test-drill-open]');
    assert.dom('[data-test-drill-result-title]').hasText('訓練 #6 の結果');
    assert
      .dom('[data-test-drill-error]')
      .includesText('interrupted: koroku restarted');
    assert.dom('[data-test-drill-target]').doesNotExist();
    assert.strictEqual(
      fakes.eventSource.last.url,
      '/api/apps/blog/restore-drills/6/log',
    );
  });

  test('a dump that was only read suggests a load hook', async function (assert) {
    list.drills = [
      makeDrill({
        targets: [
          dumpTarget({
            check: 'read',
            reason: 'no_load_hook',
            message: 'the app has no load hook',
          }),
        ],
      }),
    ];
    await visit('/apps/blog/backups');

    const dump = '[data-test-drill-target="dump:db"]';
    assert.dom(`${dump} [data-test-drill-check]`).hasText('読み出しのみ');
    assert.dom(`${dump} [data-test-drill-reason]`).includesText('ロードフック');
    await click(`${dump} [data-test-drill-load-hook-link]`);
    assert.strictEqual(
      currentURL(),
      '/apps/blog/settings/backups?section=load-hook',
    );
  });

  test('a drill starts now and is followed until it ends', async function (assert) {
    const running = makeDrill({
      id: 9,
      trigger: 'manual',
      status: 'running',
      finished_at: null,
      actor: { id: 1, login: 'octo' },
      targets: [],
    });
    fakes.api.on('POST', '/api/apps/blog/restore-drills', () => {
      list = { ...list, drills: [running, ...list.drills] };
      return running;
    });
    await visit('/apps/blog/backups');

    await click('[data-test-drill-run]');

    const post = fakes.api.callsTo('POST', '/api/apps/blog/restore-drills')[0];
    assert.deepEqual(post?.body, {}, 'every target');
    assert.dom('[data-test-drill-result-title]').hasText('実行中の訓練');
    assert.dom('[data-test-drill-running]').exists();
    assert.dom('[data-test-drill-run]').hasAttribute('aria-busy', 'true');
    assert.dom('[data-test-snapshot-drill]').isDisabled();
    assert.strictEqual(
      fakes.eventSource.last.url,
      '/api/apps/blog/restore-drills/9/log',
      'its log is open',
    );

    list = {
      ...list,
      drills: [
        {
          ...running,
          status: 'succeeded',
          finished_at: '2026-11-18T01:01:00Z',
          targets: [volumeTarget()],
        },
        ...list.drills.slice(1),
      ],
    };
    await fakes.poller.tick();

    assert.dom('[data-test-drill-result-title]').hasText('直近の結果');
    assert.dom('[data-test-drill-target="volume:uploads"]').exists();
    assert.dom('[data-test-drill-run]').doesNotHaveAttribute('aria-busy');
    assert.dom('[data-test-drill="9"]').includesText('手動');
  });

  test('a drill of one snapshot starts from its row', async function (assert) {
    fakes.api.on('POST', '/api/apps/blog/restore-drills', () =>
      makeDrill({ id: 10, status: 'running', finished_at: null, targets: [] }),
    );
    await visit('/apps/blog/backups');

    await click(`[data-test-snapshot="${DUMP.id}"] [data-test-snapshot-drill]`);

    const post = fakes.api.callsTo('POST', '/api/apps/blog/restore-drills')[0];
    assert.deepEqual(post?.body, { snapshot_id: DUMP.id });
    assert.dom('[data-test-drill-started]').includesText('77aa00ff');
  });

  test('a busy repository is reported', async function (assert) {
    fakes.api.fail('POST', '/api/apps/blog/restore-drills', 409, 'busy');
    await visit('/apps/blog/backups');

    await click('[data-test-drill-run]');

    assert
      .dom('[data-test-restore-drill]')
      .includesText('ほかの処理が実行中です');
    assert.dom('[data-test-drill-run]').isNotDisabled();
  });

  test('scheduled drills that fell behind are pointed out', async function (assert) {
    list = { ...list, overdue: true };
    await visit('/apps/blog/backups');
    assert.dom('[data-test-drill-overdue]').includesText('14 日以上');
  });

  test('switched-off scheduled drills are said to be off', async function (assert) {
    list = { ...list, days: 0, next_at: null, overdue: false };
    app = { ...app, restore_drill_days: 0 };
    await visit('/apps/blog/backups');
    assert.dom('[data-test-drill-schedule]').hasText('しない');
    assert.dom('[data-test-drill-next]').hasText('—');
    assert.dom('[data-test-drill-off]').exists();
  });

  test('no drill yet', async function (assert) {
    list.drills = [];
    await visit('/apps/blog/backups');
    assert
      .dom('[data-test-drill-empty]')
      .includesText('訓練はまだしていません');
    assert.dom('[data-test-drill-latest]').hasText('まだありません');
  });

  test('a viewer sees the results but cannot start a drill', async function (assert) {
    app = { ...app, role: 'view' };
    await visit('/apps/blog/backups');

    assert.dom('[data-test-drill-target="volume:uploads"]').exists();
    assert.dom('[data-test-drill-run]').doesNotExist();
    assert.dom('[data-test-snapshot-drill]').doesNotExist();
    assert
      .dom('[data-test-restore-drill] [data-test-role-note="manage"]')
      .exists();
    assert
      .dom('[data-test-restore-drill] [data-test-settings-link]')
      .hasText('設定を見る');
  });

  test('a backend without drills shows nothing of them', async function (assert) {
    delete app.restore_drill_days;
    await visit('/apps/blog/backups');

    assert.dom('[data-test-restore-drill]').doesNotExist();
    assert.dom('[data-test-snapshot-drill]').doesNotExist();
    assert.strictEqual(
      fakes.api.callsTo('GET', '/api/apps/blog/restore-drills').length,
      0,
    );
  });

  test('the interval of scheduled drills is a backup setting', async function (assert) {
    await visit('/apps/blog/settings/backups');

    assert.dom('[data-test-field="restore_drill_days"]').hasValue('7');
    await select('[data-test-field="restore_drill_days"]', '0');
    await click('[data-test-backup-save]');

    const patch = fakes.api.callsTo('PATCH', '/api/apps/blog')[0];
    assert.deepEqual(patch?.body, { restore_drill_days: 0 });
    assert.dom('[data-test-field="restore_drill_days"]').hasValue('0');
  });

  test('the app list points to apps whose drill did not succeed', async function (assert) {
    const ok = makeDeployment();
    fakes.api
      .on('GET', '/api/apps', {
        apps: [
          makeApp({
            slug: 'blog',
            current_deployment: ok,
            latest_deployment: ok,
          }),
          makeApp({
            slug: 'shop',
            current_deployment: ok,
            latest_deployment: ok,
          }),
        ],
      })
      .on('GET', '/api/system', makeSystem())
      .on(
        'GET',
        '/api/backups',
        makeBackups({
          drill_problems: [
            { app: 'shop', status: 'warning' },
            { app: 'blog', status: 'failed' },
          ],
        }),
      );

    await visit('/');

    assert.dom('[data-test-attention]').hasClass('banner-error');
    assert
      .dom('[data-test-attention-item="drill:blog"]')
      .includesText('リストアの訓練に失敗しました');
    assert
      .dom('[data-test-attention-item="drill:shop"]')
      .includesText('リストアの訓練で警告がありました');

    await click('[data-test-attention-item="drill:blog"] a');
    assert.strictEqual(currentURL(), '/apps/blog/backups');
  });
});
