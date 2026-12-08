import { module, test } from 'qunit';
import { click, currentURL, fillIn, visit } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import {
  installFakes,
  makeApp,
  makeBackups,
  makeDeployment,
  makeSystem,
  type FakeCall,
  type Fakes,
} from 'koroku-console/tests/helpers/fakes';
import type { App, SystemInfo } from 'koroku-console/utils/types';

const GB = 1024 ** 3;
const MB = 1024 ** 2;

// Production memory protection (ARCHITECTURE 6.2).
module('Acceptance | memory reservation', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
  });

  module('system screen', function (hooks) {
    let system: SystemInfo;

    hooks.beforeEach(function () {
      system = makeSystem({
        memory: { total_bytes: 4 * GB, available_bytes: 2 * GB },
        memory_reservation: {
          total_bytes: 1.5 * GB,
          margin_bytes: GB,
          warning: false,
          apps: [
            {
              slug: 'shop',
              environment: 'production',
              total_bytes: GB,
              services: { web: 256 * MB, db: 768 * MB },
            },
            {
              slug: 'docs',
              environment: 'staging',
              total_bytes: 512 * MB,
              services: { web: 512 * MB },
            },
          ],
        },
      });
      fakes.api
        .on('GET', '/api/system', () => system)
        .on('GET', '/api/system/docker', { items: [] })
        .on('GET', '/api/system/containers', {
          cpu_count: 2,
          memory_total_bytes: 4 * GB,
          groups: [],
        })
        .on('GET', '/api/backups', makeBackups());
    });

    test('it totals the reservations against host memory', async function (assert) {
      await visit('/system');

      assert
        .dom('[data-test-reservation-total]')
        .includesText('予約の合計')
        .includesText('1.5 GB / 4.0 GB')
        .includesText('あと 1.5 GB まで');
      assert
        .dom('[data-test-reservation-total] [role="meter"]')
        .hasAttribute('aria-valuenow', '37.5');
      assert
        .dom('[data-test-reservation-app="shop"]')
        .includesText('db 768.0 MB、web 256.0 MB')
        .includesText('1.0 GB');
      assert
        .dom(
          '[data-test-reservation-app="docs"] [data-test-reservation-switched]',
        )
        .includesText('次のデプロイで外れます');
      assert.dom('[data-test-reservation-warning]').doesNotExist();
      assert.dom('[data-test-reservation-flag]').doesNotExist();
    });

    test('an app link covers its own row, not the page', async function (assert) {
      await visit('/system');

      // The link is stretched over its row with a positioned ::after. Without
      // a positioned row it covered the whole page, header included, so the
      // header's アプリ opened this app's settings.
      const nav = document.querySelector('[data-test-nav="apps"]')!;
      const box = nav.getBoundingClientRect();
      const hit = document.elementFromPoint(
        box.left + box.width / 2,
        box.top + box.height / 2,
      );
      assert.ok(nav.contains(hit), 'the header link is on top at its place');

      const row = document.querySelector('[data-test-reservation-app="shop"]')!;
      assert.strictEqual(
        getComputedStyle(row).position,
        'relative',
        'the row contains the stretched link',
      );
    });

    test('saved settings show what the next deployment reserves', async function (assert) {
      system = makeSystem({
        memory: { total_bytes: 4 * GB, available_bytes: 2 * GB },
        memory_reservation: {
          total_bytes: 1.25 * GB,
          next_total_bytes: 0.75 * GB,
          margin_bytes: GB,
          warning: false,
          apps: [
            {
              slug: 'shop',
              environment: 'production',
              total_bytes: GB,
              services: { web: 256 * MB, db: 768 * MB },
              next_total_bytes: 512 * MB,
              next_services: { web: 256 * MB, db: 256 * MB },
            },
            {
              slug: 'blog',
              environment: 'production',
              total_bytes: 256 * MB,
              services: { web: 256 * MB },
              next_total_bytes: 256 * MB,
              next_services: { web: 256 * MB },
            },
          ],
        },
      });

      await visit('/system');

      assert
        .dom('[data-test-reservation-next-total]')
        .hasText('すべてデプロイすると 768.0 MB');
      assert
        .dom('[data-test-reservation-app="shop"] [data-test-reservation-next]')
        .hasText(
          '設定を変更済み。次のデプロイから 512.0 MB（db 256.0 MB、web 256.0 MB）',
        );
      assert
        .dom('[data-test-reservation-app="blog"] [data-test-reservation-next]')
        .doesNotExist();
      assert
        .dom('[data-test-reservation-note]')
        .includesText('次のデプロイから反映');
    });

    test('reservations that leave no margin warn', async function (assert) {
      system = makeSystem({
        memory: { total_bytes: 4 * GB, available_bytes: GB },
        memory_reservation: {
          total_bytes: 3.5 * GB,
          margin_bytes: GB,
          warning: true,
          apps: [],
        },
      });

      await visit('/system');

      assert
        .dom('[data-test-reservation-warning]')
        .includesText('予約がホストのメモリに対して多すぎます')
        .includesText('3.5 GB')
        .includesText('1.0 GB');
      assert.dom('[data-test-reservation-flag]').hasText('余白不足');
    });

    test('a member gets no summary, and the section stays away', async function (assert) {
      system = makeSystem({ memory_reservation: null });

      await visit('/system');

      assert.dom('[data-test-resource="memory"]').exists();
      assert.dom('[data-test-reservation]').doesNotExist();
    });
  });

  module('limits and reservations', function (hooks) {
    let app: App;

    hooks.beforeEach(function () {
      const deployment = makeDeployment();
      app = makeApp({
        environment: 'production',
        current_deployment: deployment,
        latest_deployment: deployment,
        service_memory_reservations: { worker: '0' },
      });
      fakes.api
        .on('GET', '/api/apps', { apps: [] })
        .on('GET', '/api/apps/blog', () => app)
        .on('PATCH', '/api/apps/blog', (call: FakeCall) => {
          app = { ...app, ...(call.body as Partial<App>) };
          return app;
        });
    });

    const PATCHES = () =>
      fakes.api.callsTo('PATCH', '/api/apps/blog').map((call) => call.body);

    test('the resources tab saves the app-wide and per-service values one at a time', async function (assert) {
      await visit('/apps/blog/settings/resources?section=memory');

      assert.dom('#memory').isFocused('a link to the section focuses it');
      assert
        .dom(
          '[data-test-memory-setting="limit"] [data-test-memory-setting-value]',
        )
        .hasText('基盤の既定値');
      assert
        .dom(
          '[data-test-memory-setting="reservation"] [data-test-memory-setting-value]',
        )
        .hasText('各サービスの上限の半分');
      assert
        .dom(
          '[data-test-memory-setting="reservation:worker"] [data-test-memory-setting-value]',
        )
        .hasText('0（予約しない）');
      assert.dom('[data-test-memory-reservation-staging]').doesNotExist();

      // The app-wide reservation.
      await click('[data-test-memory-setting-edit="reservation"]');
      assert
        .dom('[data-test-dialog]')
        .includesText('全サービス共通のメモリの予約');
      assert
        .dom('[data-test-memory-setting-notice]')
        .includesText('次のデプロイから');
      await fillIn('[data-test-memory-value-input]', ' 192M ');
      await click('[data-test-dialog-confirm]');
      assert.deepEqual(PATCHES(), [{ memory_reservation: '192m' }]);
      assert.dom('[data-test-dialog]').doesNotExist();
      assert
        .dom(
          '[data-test-memory-setting="reservation"] [data-test-memory-setting-value]',
        )
        .hasText('192m');

      // A per-service reservation is added; the others stay.
      await click('[data-test-memory-setting-add="reservation"]');
      await fillIn('[data-test-memory-service-input]', 'db');
      await fillIn('[data-test-memory-value-input]', '512m');
      await click('[data-test-dialog-confirm]');
      assert.deepEqual(PATCHES()[1], {
        service_memory_reservations: { worker: '0', db: '512m' },
      });

      // The app-wide limit, and back to the default.
      await click('[data-test-memory-setting-edit="limit"]');
      await fillIn('[data-test-memory-value-input]', '1g');
      await click('[data-test-dialog-confirm]');
      assert.deepEqual(PATCHES()[2], { memory_limit: '1g' });
      await click('[data-test-memory-setting-edit="limit"]');
      assert.dom('[data-test-memory-value-input]').hasValue('1g');
      assert.dom('[data-test-dialog-alt]').hasText('既定に戻す');
      await click('[data-test-dialog-alt]');
      assert.deepEqual(PATCHES()[3], { memory_limit: '' });

      // A per-service limit, then removed.
      await click('[data-test-memory-setting-add="limit"]');
      await fillIn('[data-test-memory-service-input]', 'web');
      await fillIn('[data-test-memory-value-input]', '768m');
      await click('[data-test-dialog-confirm]');
      assert.deepEqual(PATCHES()[4], {
        service_memory_limits: { web: '768m' },
      });
      await click('[data-test-memory-setting-edit="limit:web"]');
      assert.dom('[data-test-dialog-alt]').hasText('外す');
      await click('[data-test-dialog-alt]');
      assert.deepEqual(PATCHES()[5], { service_memory_limits: {} });
    });

    test('a bad value is caught before sending', async function (assert) {
      await visit('/apps/blog/settings/resources');

      await click('[data-test-memory-setting-edit="reservation"]');
      await fillIn('[data-test-memory-value-input]', 'たくさん');
      await click('[data-test-dialog-confirm]');
      assert
        .dom('[data-test-field-group="memory-value"] [data-test-field-error]')
        .includesText('0（予約しない）');
      assert.dom('[data-test-dialog]').exists('the dialog stays open');

      await click('[data-test-dialog-cancel]');
      await click('[data-test-memory-setting-add="limit"]');
      await fillIn('[data-test-memory-value-input]', '1g');
      await click('[data-test-dialog-confirm]');
      assert
        .dom('[data-test-dialog]')
        .includesText('サービス名を入力してください', 'a service is named');
      assert.deepEqual(PATCHES(), []);
    });

    test('a refused value keeps the dialog with the reason', async function (assert) {
      fakes.api.fail('PATCH', '/api/apps/blog', 422, 'validation_failed', {
        memory_reservation: '上限を超えています。',
      });
      await visit('/apps/blog/settings/resources');

      await click('[data-test-memory-setting-edit="reservation"]');
      await fillIn('[data-test-memory-value-input]', '4g');
      await click('[data-test-dialog-confirm]');
      assert
        .dom('[data-test-field-group="memory-value"] [data-test-field-error]')
        .hasText('上限を超えています。');
    });

    test('a staging app is told it reserves nothing', async function (assert) {
      app = { ...app, environment: 'staging' };

      await visit('/apps/blog/settings/resources');
      assert
        .dom('[data-test-memory-reservation-staging]')
        .includesText('ステージングのアプリには付きません');

      app = { ...app, service_memory_reservations: null };
      await visit('/');
      await visit('/apps/blog/settings/resources');
      assert
        .dom('[data-test-memory-reservations]')
        .doesNotExist('nothing set, nothing to show');
      assert.dom('[data-test-memory-limits]').exists();
    });

    test('the resources tab only shows the values and leads to the settings', async function (assert) {
      app = {
        ...app,
        memory_limit: '512m',
        service_memory_limits: { db: '1g' },
      };
      await visit('/apps/blog/resources');

      assert.dom('[data-test-memory-setting-edit]').doesNotExist();
      assert
        .dom('[data-test-memory-summary-limit]')
        .hasText('512m（全サービス共通）、db 1g');
      assert
        .dom('[data-test-memory-summary-reservation]')
        .hasText(
          '各サービスの上限の半分（全サービス共通）、worker 0（予約しない）',
        );

      await click('[data-test-resources-settings] [data-test-settings-link]');
      assert.strictEqual(
        currentURL(),
        '/apps/blog/settings/resources?section=memory',
      );
      assert.dom('#memory').isFocused();
    });
  });

  test('the resources tab shows what each service reserves', async function (assert) {
    const deployment = makeDeployment();
    fakes.api
      .on('GET', '/api/apps', { apps: [] })
      .on(
        'GET',
        '/api/apps/blog',
        makeApp({
          environment: 'production',
          current_deployment: deployment,
          latest_deployment: deployment,
        }),
      )
      .on('GET', '/api/apps/blog/services', {
        services: [
          {
            name: 'web',
            state: 'running',
            status: 'Up',
            health: '',
            memory_bytes: 200 * MB,
            memory_limit_bytes: 512 * MB,
            cpu_percent: 1,
            memory_reservation_bytes: 256 * MB,
          },
          {
            name: 'worker',
            state: 'running',
            status: 'Up',
            health: '',
            memory_bytes: 100 * MB,
            memory_limit_bytes: 512 * MB,
            cpu_percent: 1,
            memory_reservation_bytes: null,
          },
        ],
      })
      .on('GET', '/api/apps/blog/memory', { range: '24h', services: [] });

    await visit('/apps/blog/resources');

    assert
      .dom(
        '[data-test-resource-service="web"] [data-test-resource-reservation]',
      )
      .hasText('256.0 MB');
    assert
      .dom(
        '[data-test-resource-service="worker"] [data-test-resource-reservation]',
      )
      .hasText('なし');
  });
});
