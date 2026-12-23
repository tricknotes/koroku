import { module, test } from 'qunit';
import { click, currentURL, settled, visit } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import {
  installFakes,
  makeBackups,
  makeKorokuStart,
  makeSystem,
  type Fakes,
} from 'koroku-console/tests/helpers/fakes';
import type {
  BackupRun,
  ContainerResources,
  DockerUsageItem,
  SystemInfo,
} from 'koroku-console/utils/types';

const GB = 1024 ** 3;

function dockerUsage(reclaimable = true): { items: DockerUsageItem[] } {
  return {
    items: [
      {
        type: 'containers',
        total_bytes: 1048576,
        reclaimable_bytes: 0,
        count: 6,
      },
      {
        type: 'images',
        total_bytes: 5 * GB,
        reclaimable_bytes: reclaimable ? GB : 0,
        count: 12,
      },
      {
        type: 'volumes',
        total_bytes: 2 * GB,
        reclaimable_bytes: 0,
        count: 4,
      },
      {
        type: 'build_cache',
        total_bytes: reclaimable ? 3 * GB : 0,
        reclaimable_bytes: reclaimable ? 3 * GB : 0,
        count: reclaimable ? 58 : 0,
      },
    ],
  };
}

const MB = 1024 ** 2;

function containerResources(): ContainerResources {
  return {
    cpu_count: 2,
    memory_total_bytes: 4 * GB,
    groups: [
      {
        app: 'shop',
        memory_bytes: 920 * MB,
        memory_limit_bytes: 1.5 * GB,
        cpu_percent: 12.34,
        containers: [
          {
            name: 'koroku-shop-web-1',
            project: 'koroku-shop',
            service: 'web',
            memory_bytes: 480 * MB,
            memory_limit_bytes: 512 * MB,
            cpu_percent: 12,
          },
          {
            name: 'koroku-shop-db-1',
            project: 'koroku-shop',
            service: 'db',
            memory_bytes: 440 * MB,
            memory_limit_bytes: GB,
            cpu_percent: 0.34,
          },
        ],
      },
      {
        app: null,
        memory_bytes: 20 * MB,
        memory_limit_bytes: null,
        cpu_percent: 0.01,
        containers: [
          {
            name: 'registry',
            project: '',
            service: '',
            memory_bytes: 20 * MB,
            memory_limit_bytes: null,
            cpu_percent: 0.01,
          },
        ],
      },
    ],
  };
}

function run(overrides: Partial<BackupRun> = {}): BackupRun {
  return {
    id: 12,
    trigger: 'scheduled',
    status: 'succeeded',
    started_at: '2026-11-17T18:00:00Z',
    finished_at: '2026-11-17T18:00:40Z',
    error: '',
    ...overrides,
  };
}

module('Acceptance | system', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;
  let system: SystemInfo;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    system = makeSystem({
      swap: { total_bytes: 2 * GB, used_bytes: 0.5 * GB },
      log_archive: {
        configured: true,
        last_success_at: '2026-11-18T03:10:05Z',
        last_error: '',
        next_run_at: '2026-11-18T07:10:00Z',
      },
    });
    fakes.api
      .on('GET', '/api/system', () => system)
      .on('GET', '/api/system/docker', dockerUsage())
      .on('GET', '/api/system/containers', containerResources())
      .on('GET', '/api/backups', makeBackups({ runs: [run()] }));
  });

  module('tabs', function () {
    test('three tabs, each with its own URL and its own requests', async function (assert) {
      fakes.api
        .on('GET', '/api/members', { members: [] })
        .on('GET', '/api/apps', { apps: [] });
      const heavy = () =>
        fakes.api.calls
          .map((call) => call.path)
          .filter(
            (path) =>
              path === '/api/system/containers' ||
              path === '/api/system/docker',
          );

      await visit('/system/jobs');
      assert.dom('[data-test-system-tab="jobs"]').hasAria('current', 'page');
      assert.dom('[data-test-job="backup"]').exists();
      assert.dom('[data-test-resource]').doesNotExist();
      assert.deepEqual(heavy(), [], 'no container or disk figures asked for');

      await click('[data-test-system-tab="admin"]');
      assert.strictEqual(currentURL(), '/system/admin');
      assert.dom('[data-test-members-section]').exists('members live here');
      assert.dom('[data-test-koroku-version]').exists();
      assert.deepEqual(heavy(), []);

      await click('[data-test-system-tab="index"]');
      assert.strictEqual(currentURL(), '/system');
      assert.dom('[data-test-resource="disk"]').exists();
      assert.dom('[data-test-docker]').exists();
      assert.dom('[data-test-job]').doesNotExist();
      assert.deepEqual(heavy().sort(), [
        '/api/system/containers',
        '/api/system/docker',
      ]);
    });

    test('the warnings of the app list land on the right tab', async function (assert) {
      system = makeSystem({
        disk: {
          total_bytes: 40 * GB,
          used_bytes: 36 * GB,
          used_percent: 90,
        },
      });
      fakes.api
        .on('GET', '/api/apps', { apps: [] })
        .on('GET', '/api/backups', makeBackups({ warning: true }));
      await visit('/');

      const links = [
        ...document.querySelectorAll('[data-test-attention] a'),
      ].map((link) => link.getAttribute('href'));
      assert.true(links.includes('/system'), links.join(' '));
      assert.true(links.includes('/system/jobs'), links.join(' '));
    });
  });

  module('resources', function () {
    test('disk, memory and swap are plain numbers with a meter', async function (assert) {
      await visit('/system');

      assert
        .dom('[data-test-resource="disk"]')
        .includesText('21.5%')
        .includesText('8.6 GB / 40.0 GB')
        .includesText('上限 85%');
      assert
        .dom('[data-test-resource="disk"] [role="meter"]')
        .hasAttribute('aria-valuenow', '21.5')
        .hasAttribute('aria-valuetext', '21.5%')
        .hasAttribute('aria-label', 'ディスクの使用率');
      assert
        .dom('[data-test-resource="disk"] .meter-bar-mark')
        .exists('the deploy limit is marked on the bar');
      assert
        .dom('[data-test-resource="memory"]')
        .includesText('50%')
        .includesText('2.0 GB / 4.0 GB')
        .includesText('空き 2.0 GB');
      assert
        .dom('[data-test-resource="swap"]')
        .includesText('25%')
        .includesText('512.0 MB / 2.0 GB');
      assert.dom('[data-test-resource-flag]').doesNotExist('quiet when fine');
      assert.dom('[data-test-disk-warning]').doesNotExist();

      await visit('/system/admin');
      assert.dom('[data-test-koroku-version]').hasText('v0.1.0');
      assert.dom('[data-test-docker-version]').hasText('29.8.0');
    });

    test('a disk above the deploy limit stands out', async function (assert) {
      system = makeSystem({
        disk: { total_bytes: 100, used_bytes: 90, used_percent: 90 },
        disk_limit_percent: 80,
      });

      await visit('/system');

      assert
        .dom('[data-test-disk-warning]')
        .includesText('ディスク使用率が上限を超えています')
        .includesText('80%')
        .includesText('デプロイを受け付けません');
      assert
        .dom('[data-test-resource="disk"]')
        .hasAttribute('data-tone', 'danger');
      assert
        .dom('[data-test-resource="disk"] [data-test-resource-flag]')
        .hasText('上限超過', 'said in words, not by colour alone');
    });

    test('memory that is nearly used up is flagged', async function (assert) {
      system = makeSystem({
        memory: { total_bytes: 4 * GB, available_bytes: 0.2 * GB },
      });

      await visit('/system');

      assert
        .dom('[data-test-resource="memory"] [data-test-resource-flag]')
        .hasText('残りわずか');
      assert
        .dom('[data-test-resource="memory"]')
        .hasAttribute('data-tone', 'warn');
    });

    test('values the host did not report degrade gracefully', async function (assert) {
      system = {
        version: 'v0.1.0',
        base_domain: 'dev.example.com',
        disk: null,
        memory: null,
        docker_version: '',
      };

      await visit('/system');

      assert.dom('[data-test-resource="disk"]').includesText('取得できません');
      assert
        .dom('[data-test-resource="memory"]')
        .includesText('取得できません');
      assert
        .dom('[data-test-resource="swap"]')
        .doesNotExist('an older backend does not report swap');

      await visit('/system/admin');
      assert.dom('[data-test-docker-version]').hasText('取得できません');

      await visit('/system/jobs');
      assert.dom('[data-test-job="log-archive"]').doesNotExist();
      assert.dom('[data-test-job="caddy"]').doesNotExist();
    });

    test('a host without swap says so', async function (assert) {
      system = makeSystem({ swap: null });

      await visit('/system');

      assert.dom('[data-test-resource="swap"]').includesText('ありません');
    });

    test('a failing host status offers a retry', async function (assert) {
      fakes.api.fail('GET', '/api/system', 500, 'internal');

      await visit('/system');

      assert
        .dom('[data-test-error]')
        .includesText('ホストの状態を取得できませんでした');
      assert.dom('[data-test-docker]').exists('the rest still renders');

      fakes.api.on('GET', '/api/system', makeSystem());
      await click('[data-test-error] button');

      assert.dom('[data-test-resource="disk"]').exists();
      assert.dom('[data-test-error]').doesNotExist();
    });
  });

  module('containers', function () {
    test('memory and CPU are broken down by app, with the rest apart', async function (assert) {
      await visit('/system');

      assert.dom('[data-test-container-group]').exists({ count: 2 });
      const shop = '[data-test-container-group="shop"]';
      assert
        .dom(`${shop} [data-test-container-app]`)
        .hasText('shop')
        .hasAttribute('href', '/apps/shop/resources');
      assert.dom(`${shop} [data-test-container-memory]`).hasText('920.0 MB');
      assert
        .dom(`${shop} [data-test-container-limit]`)
        .includesText('上限 1.5 GB（60%）');
      assert
        .dom(`${shop} [data-test-container-near-limit]`)
        .hasText('上限間近: web', 'web uses 94% of its own limit');
      assert
        .dom(`${shop} [data-test-container-breakdown]`)
        .hasText('web 480.0 MB、db 440.0 MB');
      assert
        .dom(`${shop} [data-test-container-cpu]`)
        .hasText('12.3%', 'per core, as Docker shows it');
      assert
        .dom(`${shop} .usage-cpu [role="meter"]`)
        .hasAttribute('aria-valuenow', '6.2', 'the meter is full at 200%');
      assert
        .dom(`${shop} [role="meter"]`)
        .exists({ count: 2 })
        .hasAttribute('aria-valuenow', '22.5', 'memory as a share of the host');

      const other = '[data-test-container-group="その他"]';
      assert.dom(`${other} [data-test-container-app]`).doesNotExist();
      assert.dom(other).includesText('その他');
      assert.dom(`${other} [data-test-container-limit]`).hasText('上限なし');
      assert
        .dom(`${other} [data-test-container-breakdown]`)
        .hasText('registry 20.0 MB');
      assert.dom(`${other} [data-test-container-near-limit]`).doesNotExist();

      assert
        .dom('[data-test-containers-total]')
        .includesText('メモリ 940.0 MB（ホストの 22.9%）')
        .includesText('CPU 12.4%')
        .includesText('2 コアで最大 200%');
    });

    test('no running container says so', async function (assert) {
      fakes.api.on('GET', '/api/system/containers', {
        cpu_count: 2,
        memory_total_bytes: 4 * GB,
        groups: [],
      });

      await visit('/system');

      assert
        .dom('[data-test-containers-empty]')
        .hasText('稼働中のコンテナはありません。');
      assert.dom('[data-test-containers]').doesNotExist();
    });

    test('a failing breakdown offers a retry and leaves the rest', async function (assert) {
      fakes.api.fail('GET', '/api/system/containers', 500, 'internal');

      await visit('/system');

      assert
        .dom('[data-test-error]')
        .includesText('コンテナのメモリと CPU を取得できませんでした');
      assert.dom('[data-test-resource="disk"]').exists();
      assert.dom('[data-test-docker]').exists();

      fakes.api.on('GET', '/api/system/containers', containerResources());
      await click('[data-test-error] button');

      assert.dom('[data-test-container-group]').exists({ count: 2 });
    });
  });

  module('Docker and prune', function () {
    test('the disk usage is broken down by kind', async function (assert) {
      await visit('/system');

      assert.dom('[data-test-docker-item]').exists({ count: 4 });
      assert
        .dom('[data-test-docker-item="images"]')
        .includesText('イメージ')
        .includesText('12')
        .includesText('5.0 GB')
        .includesText('1.0 GB');
      assert
        .dom('[data-test-docker-item="build_cache"]')
        .includesText('ビルドキャッシュ')
        .includesText('3.0 GB');
      assert
        .dom('[data-test-docker-item="volumes"] .docker-reclaimable')
        .includesText('—', 'volumes are never pruned');
      assert.dom('[data-test-docker-item="volumes"]').includesText('volume');
      assert
        .dom('[data-test-docker-item="containers"]')
        .includesText('コンテナ')
        .includesText('1.0 MB');
      assert.dom('[data-test-docker-total]').includesText('合計 10.0 GB');
    });

    test('pruning asks first, then refreshes the numbers', async function (assert) {
      let pruned = false;
      fakes.api
        .on('GET', '/api/system/docker', () => dockerUsage(!pruned))
        .on('POST', '/api/system/prune', () => {
          pruned = true;
          return {
            output: 'Total reclaimed space: 4.0GB',
            reclaimed_bytes: 4 * GB,
          };
        });

      await visit('/system');
      await click('[data-test-prune-open]');

      assert
        .dom('[data-test-dialog]')
        .includesText('不要なデータを削除しますか');
      assert.dom('[data-test-prune-images]').isChecked();
      assert.dom('[data-test-prune-builder]').isChecked();
      assert.deepEqual(fakes.api.callsTo('POST', '/api/system/prune'), []);

      await click('[data-test-prune-builder]');
      await click('[data-test-dialog-confirm]');

      assert.deepEqual(
        fakes.api.callsTo('POST', '/api/system/prune')[0]?.body,
        { images: true, builder: false },
      );
      assert.dom('[data-test-dialog]').doesNotExist();
      assert
        .dom('[data-test-pruned]')
        .hasText(
          '不要なデータを削除しました。Docker の報告では 4.0 GB 空きました。',
        );
      assert
        .dom('[data-test-prune-output]')
        .hasText('Total reclaimed space: 4.0GB');
      assert
        .dom('[data-test-docker-item="build_cache"]')
        .includesText('0 B', 'the usage was read again');
      assert.strictEqual(
        fakes.api.callsTo('GET', '/api/system').length,
        2,
        'and so was the disk',
      );
    });

    test('a canceled prune does nothing; an empty choice is refused', async function (assert) {
      fakes.api.on('POST', '/api/system/prune', { output: '' });

      await visit('/system');
      await click('[data-test-prune-open]');
      await click('[data-test-dialog-cancel]');

      assert.dom('[data-test-dialog]').doesNotExist();

      await click('[data-test-prune-open]');
      await click('[data-test-prune-images]');
      await click('[data-test-prune-builder]');
      await click('[data-test-dialog-confirm]');

      assert.dom('[data-test-prune-nothing]').exists();
      assert.dom('[data-test-dialog]').exists();
      assert.deepEqual(fakes.api.callsTo('POST', '/api/system/prune'), []);
    });

    test('a failed prune shows what the command printed', async function (assert) {
      fakes.api.fail('POST', '/api/system/prune', 500, 'prune_failed', {
        output: 'Cannot connect to the Docker daemon',
      });

      await visit('/system');
      await click('[data-test-prune-open]');
      await click('[data-test-dialog-confirm]');

      assert.dom('[data-test-error]').hasText('prune に失敗しました。');
      assert
        .dom('[data-test-prune-output]')
        .hasText('Cannot connect to the Docker daemon');
      assert.dom('[data-test-pruned]').doesNotExist();
    });

    test('a backend without prune or disk usage says so', async function (assert) {
      fakes.api.fail('GET', '/api/system/docker', 404, 'not_found');

      await visit('/system');

      assert
        .dom('[data-test-unavailable="unavailable"]')
        .exists({ count: 1 }, 'the usage is a placeholder');

      await click('[data-test-prune-open]');
      await click('[data-test-dialog-confirm]');

      assert.dom('[data-test-prune-unavailable]').exists();
      assert.dom('[data-test-error]').doesNotExist();
    });

    test('a failing disk usage offers a retry', async function (assert) {
      fakes.api.fail('GET', '/api/system/docker', 500, 'internal');

      await visit('/system');

      assert
        .dom('[data-test-error]')
        .includesText('Docker のディスク使用量を取得できませんでした');
      assert.dom('[data-test-resource="disk"]').exists();
    });
  });

  module('GitHub App', function () {
    const app = {
      slug: 'koroku-octo',
      html_url: 'https://github.com/apps/koroku-octo',
      settings_url: 'https://github.com/settings/apps/koroku-octo',
      install_url: 'https://github.com/apps/koroku-octo/installations/new',
    };

    test('it lists the installations and how to add another org', async function (assert) {
      fakes.api.on('GET', '/api/system/github', {
        configured: true,
        app,
        installations: [
          {
            account: 'octo',
            account_id: 1001,
            repository_selection: 'selected',
            used: true,
            login_only: false,
          },
          {
            account: 'my-org',
            account_id: 2002,
            repository_selection: 'all',
            used: false,
            login_only: false,
          },
        ],
        installation_account_ids: [],
        installation_accounts: [],
      });
      await visit('/system/admin');

      assert.dom('[data-test-github-app-link]').hasText('koroku-octo');
      assert
        .dom('[data-test-github-installation="octo"]')
        .includesText('使う')
        .includesText('選んだリポジトリ');
      assert
        .dom(
          '[data-test-github-installation="octo"] [data-test-github-account-id]',
        )
        .hasText('1001');
      assert
        .dom('[data-test-github-installation="my-org"]')
        .includesText('使わない');
      assert.dom('[data-test-github-login-only]').doesNotExist();
      assert
        .dom('[data-test-github-settings]')
        .hasAttribute(
          'href',
          'https://github.com/settings/apps/koroku-octo/advanced',
        );
      assert
        .dom('[data-test-github-install]')
        .hasAttribute('href', app.install_url);
      assert
        .dom('[data-test-github-config]')
        .hasText(
          'installation_account_ids = [2002]',
          'the ID of an unused installation is suggested',
        );
      assert.dom('[data-test-github-remove-logins]').doesNotExist();

      await click(
        '[data-test-github-installation="my-org"] .github-account-id [data-test-copy]',
      );
      await click('.github-guide-config [data-test-copy]');
      assert.deepEqual(
        fakes.browser.copied,
        ['2002', 'installation_account_ids = [2002]'],
        'the ID and the line can be copied',
      );
    });

    test('configured IDs are kept in the suggested line', async function (assert) {
      fakes.api.on('GET', '/api/system/github', {
        configured: true,
        app,
        installations: [],
        installation_account_ids: [3003],
        installation_accounts: [],
      });
      await visit('/system/admin');
      assert.dom('[data-test-github-no-installation]').exists();
      assert
        .dom('[data-test-github-config]')
        .hasText('installation_account_ids = [3003]');
    });

    test('an account used through its login is told to be listed by ID', async function (assert) {
      fakes.api.on('GET', '/api/system/github', {
        configured: true,
        app,
        installations: [
          {
            account: 'my-org',
            account_id: 2002,
            repository_selection: 'all',
            used: true,
            login_only: true,
          },
          {
            account: 'other-org',
            account_id: 3003,
            repository_selection: 'all',
            used: true,
            login_only: false,
          },
        ],
        installation_account_ids: [3003],
        installation_accounts: ['my-org'],
      });
      await visit('/system/admin');
      assert
        .dom(
          '[data-test-github-installation="my-org"] [data-test-github-login-only]',
        )
        .exists();
      assert
        .dom(
          '[data-test-github-installation="other-org"] [data-test-github-login-only]',
        )
        .doesNotExist();
      assert
        .dom('[data-test-github-config]')
        .hasText(
          'installation_account_ids = [3003, 2002]',
          'the configured IDs, then the account matched by login',
        );
      assert
        .dom('[data-test-github-remove-logins]')
        .includesText('installation_accounts');
    });

    test('with nothing to list, the line is a pattern and cannot be copied', async function (assert) {
      fakes.api.on('GET', '/api/system/github', {
        configured: true,
        app,
        installations: [],
        installation_account_ids: [],
        installation_accounts: [],
      });
      await visit('/system/admin');
      assert
        .dom('[data-test-github-config]')
        .hasText('installation_account_ids = [<アカウントの ID>]');
      assert.dom('.github-guide-config [data-test-copy]').doesNotExist();
    });

    test('without an App it says so', async function (assert) {
      fakes.api.on('GET', '/api/system/github', {
        configured: false,
        app: null,
        installations: [],
        installation_account_ids: [],
        installation_accounts: [],
      });
      await visit('/system/admin');
      assert.dom('[data-test-github-unconfigured]').exists();
      assert.dom('[data-test-github-guide]').doesNotExist();
    });

    test('a server without the endpoint shows no panel', async function (assert) {
      await visit('/system/admin');
      assert.dom('[data-test-github-app]').doesNotExist();
    });
  });

  module('background jobs', function () {
    test('backup, log archive and Caddy report last and next run', async function (assert) {
      await visit('/system/jobs');

      assert.dom('[data-test-backup-state]').hasText('正常');
      assert
        .dom('[data-test-backup-last-success] time')
        .hasAttribute('datetime', '2026-11-17T18:00:40Z');
      assert
        .dom('[data-test-backup-next-run] time')
        .hasAttribute('datetime', '2026-11-18T18:00:00Z')
        .hasAttribute('title', '2026/11/19 03:00 JST');
      assert.dom('[data-test-backup-error]').doesNotExist();

      assert.dom('[data-test-archive-state]').hasText('正常');
      assert
        .dom(
          '[data-test-job="log-archive"] time[datetime="2026-11-18T03:10:05Z"]',
        )
        .exists();
      assert
        .dom('[data-test-archive-next-run] time')
        .hasAttribute('datetime', '2026-11-18T07:10:00Z');

      assert.dom('[data-test-caddy-state]').hasText('正常');
      assert
        .dom('[data-test-job="caddy"] time[datetime="2026-11-18T03:00:02Z"]')
        .exists();
      assert.dom('[data-test-job] [data-status="failed"]').doesNotExist();
    });

    test('failures of the jobs stand out with their reason', async function (assert) {
      system = makeSystem({
        log_archive: {
          configured: true,
          last_success_at: '2026-11-17T03:10:05Z',
          last_error: 'put logs/blog/web/2026/11/18/00.log.gz: access denied',
          next_run_at: '2026-11-18T07:10:00Z',
        },
        caddy: {
          enabled: true,
          last_loaded_at: '2026-11-18T03:00:02Z',
          last_error: 'load caddy config: connection refused',
        },
      });
      fakes.api.on(
        'GET',
        '/api/backups',
        makeBackups({
          warning: true,
          runs: [
            run({ id: 14, status: 'failed', error: 'repository is locked' }),
            run({ id: 13, trigger: 'pre_deploy' }),
          ],
        }),
      );

      await visit('/system/jobs');

      assert.dom('[data-test-backup-state]').hasText('直近の実行が失敗');
      assert
        .dom('[data-test-backup-error]')
        .includesText('repository is locked');
      assert.dom('[data-test-archive-state]').hasText('直近の実行が失敗');
      assert.dom('[data-test-archive-error]').includesText('access denied');
      assert.dom('[data-test-caddy-state]').hasText('直近の処理が失敗');
      assert.dom('[data-test-caddy-error]').includesText('connection refused');
      assert.dom('[data-test-job] [data-status="failed"]').exists({ count: 3 });

      assert
        .dom('[data-test-backup-run-row="14"]')
        .includesText('失敗')
        .includesText('定期')
        .includesText('repository is locked');
      assert
        .dom('[data-test-backup-run-row="13"]')
        .includesText('成功')
        .includesText('デプロイ前')
        .includesText('40 秒');
    });

    test('a stale backup is a warning', async function (assert) {
      fakes.api.on(
        'GET',
        '/api/backups',
        makeBackups({ warning: true, runs: [run()] }),
      );

      await visit('/system/jobs');

      assert.dom('[data-test-backup-state]').hasText('24 時間以上成功なし');
      assert
        .dom('[data-test-backup-state] [data-status]')
        .hasAttribute('data-status', 'pending');
    });

    test('a manual backup shows as running until it ends', async function (assert) {
      let running = false;
      fakes.api
        .on('GET', '/api/backups', () =>
          makeBackups({
            running,
            runs: running ? [run({ id: 13, status: 'running' })] : [run()],
          }),
        )
        .on('POST', '/api/backups', () => {
          running = true;
          return run({ id: 13, trigger: 'manual', status: 'running' });
        });

      await visit('/system/jobs');
      await click('[data-test-backup-run]');

      assert.strictEqual(fakes.api.callsTo('POST', '/api/backups').length, 1);
      assert.dom('[data-test-backup-state]').hasText('実行中');
      assert.dom('[data-test-backup-run]').isDisabled().hasText('実行中…');
      assert.dom('[data-test-backup-run-row="13"]').includesText('実行中');

      running = false;
      await fakes.poller.tick();
      await settled();

      assert.dom('[data-test-backup-state]').hasText('正常');
      assert.dom('[data-test-backup-run]').isNotDisabled();
    });

    test('a refused backup says why', async function (assert) {
      fakes.api.fail('POST', '/api/backups', 409, 'busy');

      await visit('/system/jobs');
      await click('[data-test-backup-run]');

      assert.dom('[data-test-error]').includesText('ほかの処理が実行中です');
    });

    test('what is not configured says so plainly', async function (assert) {
      system = makeSystem({
        log_archive: {
          configured: false,
          last_success_at: null,
          last_error: '',
        },
        caddy: { enabled: false, last_loaded_at: null, last_error: '' },
      });
      fakes.api.on(
        'GET',
        '/api/backups',
        makeBackups({
          configured: false,
          last_success_at: null,
          next_run_at: null,
          runs: [],
        }),
      );

      await visit('/system/jobs');

      assert.dom('[data-test-backup-state]').hasText('未設定');
      assert
        .dom('[data-test-backup-unconfigured]')
        .includesText('[storage]')
        .includesText('/etc/koroku/restic.key');
      assert.dom('[data-test-backup-run]').doesNotExist();
      assert.dom('[data-test-backup-runs]').doesNotExist();
      assert.dom('[data-test-archive-state]').hasText('未設定');
      assert.dom('[data-test-job="log-archive"]').includesText('14 日分');
      assert.dom('[data-test-caddy-state]').hasText('無効');
      assert.dom('[data-test-job] [data-status="failed"]').doesNotExist();
    });

    test('a backup status that cannot be read keeps the rest', async function (assert) {
      fakes.api.fail('GET', '/api/backups', 500, 'internal');

      await visit('/system/jobs');

      assert.dom('[data-test-backup-load-error]').exists();
      assert.dom('[data-test-archive-state]').hasText('正常');

      fakes.api.on('GET', '/api/backups', makeBackups({ runs: [] }));
      await click('[data-test-job="backup"] button');

      assert.dom('[data-test-backup-state]').hasText('正常');
      assert.dom('[data-test-no-runs]').exists();
    });

    test('a backend without backups says so', async function (assert) {
      fakes.api.fail('GET', '/api/backups', 404, 'not_found');

      await visit('/system/jobs');

      assert.dom('[data-test-backup-unavailable]').exists();
      assert.dom('[data-test-backup-run]').doesNotExist();
    });

    test('a refresh that fails keeps the last figures and says so', async function (assert) {
      let down = false;
      fakes.api.on('GET', '/api/system', () => {
        if (down) throw new Error('offline');
        return system;
      });

      await visit('/system');
      down = true;
      await fakes.poller.tick();
      await settled();

      assert.dom('[data-test-stale]').exists();
      assert.dom('[data-test-resource="disk"]').includesText('21.5%');
    });
  });

  module('koroku starts', function () {
    test('the admin tab lists the starts and explains the unexpected ends', async function (assert) {
      system = makeSystem({
        starts: [
          makeKorokuStart({
            started_at: '2026-11-18T02:00:00Z',
            previous_end: 'watchdog',
            unexpected: true,
            result: 'watchdog',
            exit_code: 'dumped',
            exit_status: 'ABRT',
          }),
          makeKorokuStart({
            started_at: '2026-11-15T02:00:00Z',
            host_rebooted: true,
          }),
          makeKorokuStart({
            started_at: '2026-11-01T02:00:00Z',
            previous_end: 'first',
            result: '',
            exit_code: '',
            exit_status: '',
            stopped_at: null,
          }),
        ],
      });

      await visit('/system/admin');

      assert
        .dom('[data-test-koroku-starts] [data-test-koroku-start]')
        .exists({ count: 3 });
      assert
        .dom('[data-test-koroku-start="watchdog"]')
        .includesText('応答なし（watchdog）')
        .hasAttribute('data-unexpected', 'true');
      assert
        .dom(
          '[data-test-koroku-start="watchdog"] [data-test-koroku-start-note]',
        )
        .includesText('journal')
        .includesText(
          'SERVICE_RESULT=watchdog EXIT_CODE=dumped EXIT_STATUS=ABRT',
        );
      assert
        .dom('[data-test-koroku-start="watchdog"] [data-status]')
        .hasAttribute('data-status', 'failed');
      assert
        .dom('[data-test-koroku-start="stopped"]')
        .includesText('正常に停止')
        .doesNotHaveAttribute('data-unexpected');
      assert
        .dom('[data-test-koroku-start="stopped"] [data-test-host-rebooted]')
        .exists();
      assert
        .dom('[data-test-koroku-start="stopped"] [data-test-koroku-start-note]')
        .doesNotExist();
      assert
        .dom('[data-test-koroku-start="first"]')
        .includesText('初めての起動');
    });

    test('an older backend or a member shows no list', async function (assert) {
      await visit('/system/admin');
      assert.dom('[data-test-koroku-starts]').doesNotExist();
      assert.dom('[data-test-koroku-version]').exists();
    });

    test('the app list warns about an unexpected restart and links to the list', async function (assert) {
      const start = makeKorokuStart({
        previous_end: 'host_down',
        unexpected: true,
        host_rebooted: true,
        result: '',
        exit_code: '',
        exit_status: '',
        stopped_at: null,
      });
      system = makeSystem({ starts: [start], unexpected_restart: start });
      fakes.api.on('GET', '/api/apps', { apps: [] });

      await visit('/');

      assert
        .dom('[data-test-attention-item="restart"]')
        .includesText(
          'koroku が予期せず止まり、起動し直しました。前回の終わり方: ホストの停止。',
        )
        .includesText('起動:');
      await click('[data-test-attention-item="restart"] a');
      assert.strictEqual(currentURL(), '/system/admin');
      assert.dom('[data-test-koroku-start="host_down"]').exists();
    });
  });
});
