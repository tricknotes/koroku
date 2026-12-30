import { module, test } from 'qunit';
import {
  click,
  fillIn,
  findAll,
  triggerKeyEvent,
  visit,
} from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import {
  installFakes,
  makeApp,
  makeDeployment,
  type FakeCall,
  type Fakes,
} from 'koroku-console/tests/helpers/fakes';
import type { App } from 'koroku-console/utils/types';

const PAGE = '/apps/blog/settings?section=env-services';

function choice(name: string, selector = ''): string {
  return `[data-test-env-service="${name}"] ${selector}`.trim();
}

const RECEIVES = '[data-test-env-service-receives]';

function names(): (string | null)[] {
  return findAll('[data-test-env-service]').map((item) =>
    item.getAttribute('data-test-env-service'),
  );
}

module('Acceptance | services that receive the variables', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;
  let app: App;

  const patches = () =>
    fakes.api.callsTo('PATCH', '/api/apps/blog').map((call) => call.body);

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    const running = makeDeployment();
    app = makeApp({
      current_deployment: running,
      latest_deployment: running,
      env_excluded_services: [],
    });
    fakes.api
      .on('GET', '/api/apps/blog', () => app)
      .on('GET', '/api/apps/blog/services', {
        services: ['db', 'web'].map((name) => ({
          name,
          state: 'running',
          health: '',
          exit_code: 0,
        })),
      })
      .on('GET', '/api/apps/blog/env', {
        vars: [],
        removed: [],
        compared: true,
        values_hidden: false,
      })
      .on('PATCH', '/api/apps/blog', (call: FakeCall) => {
        app = { ...app, ...(call.body as Partial<App>) };
        return app;
      });
  });

  test('every service receives them until one is unchecked', async function (assert) {
    await visit(PAGE);

    assert.dom('#settings-env-services').isFocused();
    assert.deepEqual(names(), ['db', 'web']);
    assert.dom(choice('db', RECEIVES)).isChecked();
    assert.dom(choice('web', RECEIVES)).isChecked();
    assert
      .dom('[data-test-env-services-notes]')
      .includesText('${DB_PASSWORD}', 'what still reaches the service');

    await click('[data-test-env-services-save]');
    assert.dom('[data-test-env-services-unchanged]').exists();
    assert.deepEqual(patches(), []);

    await click(choice('db', RECEIVES));
    assert
      .dom(choice('db', '[data-test-env-service-hint]'))
      .includesText('渡しません');
    await click('[data-test-env-services-save]');
    assert.deepEqual(patches(), [{ env_excluded_services: ['db'] }]);
    assert
      .dom('[data-test-env-services-saved]')
      .includesText('次のデプロイから反映されます');

    await click(choice('db', RECEIVES));
    await click('[data-test-env-services-save]');
    assert.deepEqual(patches()[1], { env_excluded_services: [] });
  });

  test('a service that is gone stays on the list until it is saved', async function (assert) {
    app = { ...app, env_excluded_services: ['search'] };
    await visit(PAGE);

    assert.deepEqual(names(), ['db', 'search', 'web']);
    assert.dom(choice('search')).includesText('いまはありません');

    await click(choice('search', RECEIVES));
    assert.dom(choice('search')).exists('it can be unchecked again');
    await click('[data-test-env-services-save]');
    assert.deepEqual(patches(), [{ env_excluded_services: [] }]);
    assert.dom(choice('search')).doesNotExist();
  });

  test('a service can be excluded by name before the first deployment', async function (assert) {
    app = { ...app, current_deployment: null, latest_deployment: null };
    fakes.api.on('GET', '/api/apps/blog/services', { services: [] });
    await visit(PAGE);

    assert.dom('[data-test-env-services-none]').exists();
    await fillIn('[data-test-env-service-name]', ' db ');
    await triggerKeyEvent('[data-test-env-service-name]', 'keydown', 'Enter');
    assert.deepEqual(patches(), [], 'Enter adds the name only');
    assert.dom(choice('db', RECEIVES)).isNotChecked();
    assert.dom('[data-test-env-service-name]').hasValue('');

    await click('[data-test-env-services-save]');
    assert.deepEqual(patches(), [{ env_excluded_services: ['db'] }]);
  });

  test('an unreadable service list still shows the setting', async function (assert) {
    app = { ...app, env_excluded_services: ['db'] };
    fakes.api.fail('GET', '/api/apps/blog/services', 500, 'internal');
    await visit(PAGE);

    assert.deepEqual(names(), ['db']);
    assert.dom(choice('db')).doesNotIncludeText('いまはありません');
  });

  test('roles below manage only read it', async function (assert) {
    app = { ...app, role: 'deploy', env_excluded_services: ['db'] };
    await visit(PAGE);

    assert
      .dom(choice('db', RECEIVES))
      .matchesSelector(':disabled')
      .isNotChecked();
    assert.dom('[data-test-env-services-save]').doesNotExist();
    assert.dom('[data-test-env-service-name]').doesNotExist();
  });

  test('the environment tab says who receives the variables', async function (assert) {
    await visit('/apps/blog/env');
    assert
      .dom('[data-test-env-services-line]')
      .includesText('すべてのサービスに渡します');

    app = { ...app, env_excluded_services: ['cache', 'db'] };
    await visit('/apps');
    await visit('/apps/blog/env');
    assert
      .dom('[data-test-env-services-line]')
      .includesText('cache、db 以外のすべてのサービスに渡します');
    assert.dom('[data-test-env-services-link]').hasAttribute('href', PAGE);
  });
});
