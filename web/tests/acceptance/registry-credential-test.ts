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
import {
  logInAgain,
  REAUTH_CONFIRM,
  STALE_SESSION,
} from 'koroku-console/tests/helpers/reauth';
import type {
  App,
  RegistryCredential,
  RegistryCredentialInput,
} from 'koroku-console/utils/types';

const PATH = '/api/apps/blog/registry-credential';
const NONE: RegistryCredential = {
  configured: false,
  registry: 'ghcr.io',
  username: '',
  updated_at: null,
};
const SET: RegistryCredential = {
  configured: true,
  registry: 'ghcr.io',
  username: 'octo-bot',
  updated_at: '2026-11-16T03:00:00Z',
};

module('Acceptance | registry credential', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;
  let app: App;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    const deployment = makeDeployment();
    app = makeApp({
      current_deployment: deployment,
      latest_deployment: deployment,
    });
    fakes.api
      .on('GET', '/api/apps', { apps: [] })
      .on('GET', '/api/apps/blog', () => app);
  });

  test('without a credential it says what can still be pulled', async function (assert) {
    fakes.api.on('GET', PATH, NONE);
    await visit('/apps/blog/settings');

    assert.dom('[data-test-registry]').includesText('コンテナレジストリの認証');
    assert.dom('[data-test-registry-empty]').includesText('設定していません');
    assert.dom('[data-test-registry-edit]').hasText('設定する…');
    assert.dom('[data-test-registry-remove]').doesNotExist();
    assert.dom('[data-test-registry-form]').doesNotExist();
  });

  test('a credential is shown without its token', async function (assert) {
    fakes.api.on('GET', PATH, SET);
    await visit('/apps/blog/settings');

    assert.dom('[data-test-registry-host]').hasText('ghcr.io');
    assert.dom('[data-test-registry-username]').hasText('octo-bot');
    assert.dom('[data-test-registry-token]').includesText('設定済み');
    assert.dom('[data-test-registry-updated] time').exists();
    assert.dom('[data-test-registry-edit]').hasText('変更…');
    assert.dom('[data-test-registry-remove]').exists();
  });

  test('a new credential is saved with the default registry', async function (assert) {
    let saved: RegistryCredential = NONE;
    fakes.api
      .on('GET', PATH, () => saved)
      .on('PUT', PATH, (call: FakeCall) => {
        const body = call.body as RegistryCredentialInput;
        saved = {
          configured: true,
          registry: body.registry,
          username: body.username,
          updated_at: '2026-11-18T03:00:00Z',
        };
        return saved;
      });
    await visit('/apps/blog/settings');

    await click('[data-test-registry-edit]');
    assert.dom('[data-test-registry-field="registry"]').hasValue('ghcr.io');
    assert
      .dom('[data-test-registry-field="token"]')
      .hasAttribute('type', 'password');
    assert
      .dom('[data-test-registry-advice]')
      .includesText('read:packages')
      .includesText('読み取り専用のボットアカウント');

    await fillIn('[data-test-registry-field="username"]', ' octo-bot ');
    await fillIn('[data-test-registry-field="token"]', 'ghp_example');
    await click('[data-test-registry-save]');

    assert.deepEqual(
      fakes.api.callsTo('PUT', PATH).map((c) => c.body),
      [{ registry: 'ghcr.io', username: 'octo-bot', token: 'ghp_example' }],
    );
    assert.dom('[data-test-registry-form]').doesNotExist();
    assert.dom('[data-test-registry-saved]').exists();
    assert.dom('[data-test-registry-username]').hasText('octo-bot');
    assert.dom('[data-test-registry]').doesNotIncludeText('ghp_example');
  });

  test('changing keeps the token when the field is left empty', async function (assert) {
    fakes.api.on('GET', PATH, SET).on('PUT', PATH, () => ({
      ...SET,
      updated_at: '2026-11-18T03:00:00Z',
    }));
    await visit('/apps/blog/settings');

    await click('[data-test-registry-edit]');
    assert.dom('[data-test-registry-field="username"]').hasValue('octo-bot');
    assert.dom('[data-test-registry-field="token"]').hasValue('');
    assert.dom('[data-test-field-group="token"]').includesText('空のまま');
    assert
      .dom('[data-test-registry-field="token"]')
      .doesNotHaveAttribute('required')
      .hasAttribute('placeholder', '（変更しない）');
    // The same registry, spelled differently.
    await fillIn('[data-test-registry-field="registry"]', ' GHCR.io ');
    await click('[data-test-registry-save]');

    assert.deepEqual(
      fakes.api.callsTo('PUT', PATH).map((c) => c.body),
      [{ registry: 'GHCR.io', username: 'octo-bot', token: '' }],
    );
    assert.dom('[data-test-registry-saved]').exists();
  });

  test('another registry or user name needs the token again', async function (assert) {
    fakes.api.on('GET', PATH, SET).on('PUT', PATH, (call: FakeCall) => {
      const body = call.body as RegistryCredentialInput;
      return { ...SET, registry: body.registry, username: body.username };
    });
    await visit('/apps/blog/settings');

    await click('[data-test-registry-edit]');
    await fillIn(
      '[data-test-registry-field="registry"]',
      'registry.example.com',
    );
    assert
      .dom('[data-test-field-group="token"]')
      .includesText('トークンも入力します')
      .doesNotIncludeText('空のまま');
    assert
      .dom('[data-test-registry-field="token"]')
      .hasAttribute('required')
      .doesNotHaveAttribute('placeholder');
    await click('[data-test-registry-save]');

    assert.deepEqual(fakes.api.callsTo('PUT', PATH), [], 'nothing is sent');
    assert
      .dom('[data-test-field-group="token"] [data-test-field-error]')
      .hasText('トークンを入力してください。');
    assert.dom('[data-test-registry-form]').exists('the form stays open');

    // Back at the saved registry, the saved token is enough again.
    await fillIn('[data-test-registry-field="registry"]', 'ghcr.io');
    assert
      .dom('[data-test-field-group="token"] [data-test-field-error]')
      .doesNotExist();
    assert.dom('[data-test-field-group="token"]').includesText('空のまま');

    await fillIn('[data-test-registry-field="username"]', 'other-bot');
    assert
      .dom('[data-test-field-group="token"]')
      .includesText('トークンも入力します');
    await fillIn('[data-test-registry-field="token"]', 'ghp_other');
    await click('[data-test-registry-save]');

    assert.deepEqual(
      fakes.api.callsTo('PUT', PATH).map((c) => c.body),
      [{ registry: 'ghcr.io', username: 'other-bot', token: 'ghp_other' }],
    );
    assert.dom('[data-test-registry-username]').hasText('other-bot');
  });

  test('a token the server asks for is explained next to the field', async function (assert) {
    // The saved credential changed elsewhere after this screen read it.
    fakes.api.on('GET', PATH, SET).fail('PUT', PATH, 422, 'validation_failed', {
      token: 'enter the token again to change the registry or the username',
    });
    await visit('/apps/blog/settings');

    await click('[data-test-registry-edit]');
    await click('[data-test-registry-save]');

    assert
      .dom('[data-test-field-group="token"] [data-test-field-error]')
      .includesText('トークンを入力してください');
  });

  test('refused fields are explained next to them', async function (assert) {
    fakes.api
      .on('GET', PATH, NONE)
      .fail('PUT', PATH, 422, 'validation_failed', {
        registry: 'enter the registry host',
      });
    await visit('/apps/blog/settings');

    await click('[data-test-registry-edit]');
    await fillIn('[data-test-registry-field="registry"]', 'https://ghcr.io');
    await click('[data-test-registry-save]');

    assert
      .dom('[data-test-field-group="registry"] [data-test-field-error]')
      .includesText('https:// やパスは付けません');
    assert.dom('[data-test-registry-form]').exists('the form stays open');
  });

  test('removing asks first', async function (assert) {
    fakes.api.on('GET', PATH, SET).on('DELETE', PATH, NONE);
    await visit('/apps/blog/settings');

    await click('[data-test-registry-remove]');
    assert.dom('[data-test-dialog]').includesText('private');
    assert.deepEqual(fakes.api.callsTo('DELETE', PATH), []);

    await click('[data-test-dialog-confirm]');
    assert.strictEqual(fakes.api.callsTo('DELETE', PATH).length, 1);
    assert.dom('[data-test-registry-empty]').exists();
  });

  test('a stale login is renewed in a window, and the save goes through with the form kept', async function (assert) {
    let fresh = false;
    fakes.api
      .on('GET', '/api/session', STALE_SESSION)
      .on('GET', PATH, NONE)
      .on('PUT', PATH, (call: FakeCall) => {
        if (!fresh) {
          fresh = true;
          throw apiError(403, 'reauth_required');
        }
        const body = call.body as RegistryCredentialInput;
        return {
          configured: true,
          registry: body.registry,
          username: body.username,
          updated_at: '2026-11-18T03:00:00Z',
        };
      });
    await visit('/apps/blog/settings');

    await click('[data-test-registry-edit]');
    await fillIn('[data-test-registry-field="username"]', 'octo-bot');
    await fillIn('[data-test-registry-field="token"]', 'ghp_example');
    await click('[data-test-registry-save]');

    assert.dom('[data-test-reauth-dialog="ask"]').exists();
    assert.dom('[data-test-registry-field="token"]').hasValue('ghp_example');

    await logInAgain(fakes);

    const bodies = fakes.api.callsTo('PUT', PATH).map((c) => c.body);
    assert.strictEqual(bodies.length, 2);
    assert.deepEqual(bodies[1], {
      registry: 'ghcr.io',
      username: 'octo-bot',
      token: 'ghp_example',
    });
    assert.dom('[data-test-reauth-dialog]').doesNotExist();
    assert.dom('[data-test-registry-saved]').exists();
    assert.deepEqual(fakes.browser.assigned, []);
  });

  test('giving up on the re-login leaves the form and says why it was not saved', async function (assert) {
    fakes.api
      .on('GET', '/api/session', STALE_SESSION)
      .on('GET', PATH, NONE)
      .on('PUT', PATH, () => {
        throw apiError(403, 'reauth_required');
      });
    await visit('/apps/blog/settings');

    await click('[data-test-registry-edit]');
    await fillIn('[data-test-registry-field="username"]', 'octo-bot');
    await fillIn('[data-test-registry-field="token"]', 'ghp_example');
    await click('[data-test-registry-save]');
    await click(REAUTH_CONFIRM);
    assert.dom('[data-test-reauth-dialog="waiting"]').exists();

    await click(
      '[data-test-dialog]:has([data-test-reauth-dialog]) [data-test-dialog-cancel]',
    );
    assert.dom('[data-test-reauth-dialog]').doesNotExist();
    assert.strictEqual(fakes.api.callsTo('PUT', PATH).length, 1);
    assert.dom('[data-test-registry-form]').exists();
    assert.dom('[data-test-registry-field="token"]').hasValue('ghp_example');
    assert.dom('[data-test-registry-error]').includesText('再ログイン');
  });

  test('below manage it can be seen but not changed', async function (assert) {
    app = { ...app, role: 'deploy' };
    fakes.api.on('GET', PATH, SET);
    await visit('/apps/blog/settings');

    assert.dom('[data-test-registry-username]').hasText('octo-bot');
    assert.dom('[data-test-registry-edit]').doesNotExist();
    assert.dom('[data-test-registry-remove]').doesNotExist();
  });
});
