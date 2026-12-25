import { module, test } from 'qunit';
import { click, fillIn, visit } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import {
  apiError,
  installFakes,
  makeApp,
  makeDeployment,
  type FakeCall,
  type Fakes,
} from 'koroku-console/tests/helpers/fakes';
import type { App, AppLink, AppLinks } from 'koroku-console/utils/types';

const PATH = '/api/apps/blog/links';
const URL = '/apps/blog/settings/publish';
const LOGS: AppLink = {
  id: 1,
  name: 'logs',
  app: { slug: 'monitor', environment: 'production' },
  services: ['web', 'worker'],
  url: 'http://logs:5080',
  state: 'connected',
  created_at: '2026-12-20T03:00:00Z',
};
const NONE: AppLinks = { calls: [], called_by: [] };

module('Acceptance | app links', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;
  let app: App;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    const deployment = makeDeployment();
    app = makeApp({
      environment: 'staging',
      web_service: 'web',
      dump_hook_service: 'db',
      current_deployment: deployment,
      latest_deployment: deployment,
    });
    fakes.api
      .on('GET', '/api/apps', () => ({
        apps: [
          app,
          makeApp({
            slug: 'monitor',
            environment: 'production',
            web_port: 5080,
          }),
          makeApp({ slug: 'dozy', idle_sleep: true }),
        ],
      }))
      .on('GET', '/api/apps/blog', () => app)
      .on('GET', '/api/apps/blog/services', {
        services: ['db', 'web', 'worker'].map((name) => ({
          name,
          state: 'running',
          status: '',
          health: '',
        })),
      })
      .on('GET', '/api/apps/blog/domains', { domains: [] });
  });

  test('both directions are listed', async function (assert) {
    fakes.api.on('GET', PATH, {
      calls: [LOGS],
      called_by: [
        {
          ...LOGS,
          id: 2,
          name: 'blog',
          app: { slug: 'shop', environment: 'staging' },
          services: ['jobs'],
          url: undefined,
          state: 'caller_stopped',
        },
      ],
    });
    await visit(URL);
    assert.dom('[data-test-link="logs"]').includesText('http://logs:5080');
    assert.dom('[data-test-link="logs"]').includesText('web、worker');
    assert
      .dom('[data-test-link="logs"] [data-test-link-app]')
      .hasText('monitor');
    assert
      .dom('[data-test-link="logs"] [data-test-link-state]')
      .hasText('接続中');
    // Only a link across environments shows the other one.
    assert.dom('[data-test-link="logs"] .badge').hasText('本番');
    assert.dom('[data-test-link-from="2"]').includesText('shop');
    assert.dom('[data-test-link-from="2"]').includesText('jobs');
    assert.dom('[data-test-link-from="2"]').includesText('呼ぶ側が停止中');
    assert.dom('[data-test-link-from="2"] .badge').doesNotExist();
  });

  test('a link is added for the chosen services', async function (assert) {
    fakes.api
      .on('GET', PATH, NONE)
      .on('POST', PATH, { calls: [LOGS], called_by: [] });
    await visit(URL);
    assert.dom('[data-test-no-links]').exists();
    await click('[data-test-link-add]');
    assert.dom('[data-test-link-service="web"]').isChecked();
    assert.dom('[data-test-link-service="worker"]').isNotChecked();
    // An app cannot call itself, nor one that would not wake.
    assert.dom('[data-test-link-target] option[value="blog"]').doesNotExist();
    assert.dom('[data-test-link-target] option[value="dozy"]').isDisabled();

    // Nothing is sent while something is missing.
    await fillIn('[data-test-link-name]', 'Logs!');
    await click('[data-test-link-save]');
    assert.dom('[data-test-link-form]').includesText('アプリを選んで');
    assert.dom('[data-test-link-form]').includesText('英小文字');
    assert.strictEqual(fakes.api.callsTo('POST', PATH).length, 0);

    await fillIn('[data-test-link-target]', 'monitor');
    await fillIn('[data-test-link-name]', 'logs');
    assert.dom('[data-test-link-preview]').includesText('http://logs:5080');
    assert.dom('[data-test-link-environments]').includesText('本番');
    await click('[data-test-link-service="worker"]');
    await click('[data-test-link-save]');
    assert.deepEqual(
      fakes.api.callsTo('POST', PATH).map((c: FakeCall) => c.body),
      [{ name: 'logs', app: 'monitor', services: ['web', 'worker'] }],
    );
    assert.dom('[data-test-link-form]').doesNotExist();
    assert.dom('[data-test-link="logs"]').exists();
    assert.dom('[data-test-link-notice]').includesText('monitor');
  });

  test('choosing the database warns', async function (assert) {
    fakes.api.on('GET', PATH, NONE);
    await visit(URL);
    await click('[data-test-link-add]');
    assert.dom('[data-test-link-database]').doesNotExist();
    await click('[data-test-link-service="db"]');
    assert.dom('[data-test-link-database]').includesText('db');
  });

  test('what the running releases refuse is explained', async function (assert) {
    fakes.api.on('GET', PATH, NONE).on('POST', PATH, () => {
      throw apiError(422, 'link_refused', {
        app: 'monitor',
        violations: [
          { rule: 'link_service', service: 'web', message: 'x' },
          { rule: 'link_name', service: 'db', message: 'y' },
        ],
      });
    });
    await visit(URL);
    await click('[data-test-link-add]');
    await fillIn('[data-test-link-target]', 'monitor');
    await fillIn('[data-test-link-name]', 'logs');
    await click('[data-test-link-save]');
    assert.dom('[data-test-link-refusals] li').exists({ count: 2 });
    assert.dom('[data-test-link-refusals]').includesText('container_name');
    assert.dom('[data-test-link-refusals]').includesText('別の名前');
    // What was typed stays.
    assert.dom('[data-test-link-name]').hasValue('logs');
  });

  test('a link is deleted after a confirmation', async function (assert) {
    fakes.api
      .on('GET', PATH, { calls: [LOGS], called_by: [] })
      .on('DELETE', `${PATH}/1`, NONE);
    await visit(URL);
    await click('[data-test-link-delete]');
    assert.dom('[data-test-dialog]').includesText('http://logs:5080');
    assert.strictEqual(fakes.api.callsTo('DELETE', `${PATH}/1`).length, 0);
    await click('[data-test-dialog-confirm]');
    assert.strictEqual(fakes.api.callsTo('DELETE', `${PATH}/1`).length, 1);
    assert.dom('[data-test-no-links]').exists();
  });

  test('a member looks, and does not see apps without a role', async function (assert) {
    app = { ...app, role: 'manage' };
    fakes.api.on('GET', PATH, {
      calls: [{ ...LOGS, app: null }],
      called_by: [{ ...LOGS, id: 2, app: null, services: [] }],
    });
    await visit(URL);
    assert.dom('[data-test-link-hidden]').exists({ count: 2 });
    assert.dom('[data-test-link-add]').doesNotExist();
    assert.dom('[data-test-link-delete]').doesNotExist();
    assert
      .dom('[data-test-app-links] [data-test-role-note="owner"]')
      .includesText('オーナーだけ');
  });

  test('deleting an app names the apps that call it', async function (assert) {
    fakes.api.on('GET', PATH, {
      calls: [],
      called_by: [
        { ...LOGS, app: { slug: 'shop', environment: 'staging' } },
        { ...LOGS, id: 3, app: { slug: 'shop', environment: 'staging' } },
      ],
    });
    await visit('/apps/blog/settings/danger');
    await click('[data-test-delete]');
    assert.dom('[data-test-delete-callers]').includesText('shop');
    assert.dom('[data-test-delete-callers]').doesNotIncludeText('shop、shop');
  });
});
