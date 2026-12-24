import { module, test } from 'qunit';
import { click, fillIn, visit } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import {
  brokenReferences,
  unnamedControls,
} from 'koroku-console/tests/helpers/a11y';
import {
  apiError,
  installFakes,
  makeApp,
  makeDeployment,
  type Fakes,
} from 'koroku-console/tests/helpers/fakes';
import {
  freshSession,
  REAUTH_CONFIRM,
} from 'koroku-console/tests/helpers/reauth';
import type { Passkey } from 'koroku-console/utils/types';

const LAPTOP: Passkey = {
  id: '5d1e8a90c37b2f46',
  name: 'ノート PC',
  created_at: '2026-11-18T03:00:00Z',
  last_used_at: null,
};
const SPARE: Passkey = { ...LAPTOP, id: 'c2409f7be6135a8d', name: '予備の鍵' };

const CREATION_OPTIONS = {
  challenge: 'Y2hhbGxlbmdl',
  rp_id: 'console.dev.example.com',
  user_handle: 'aGFuZGxl',
  user_name: 'octo',
  algorithms: [-7, -257],
  exclude_credential_ids: [],
  timeout_ms: 300_000,
};
const REQUEST_OPTIONS = {
  challenge: 'Y2hhbGxlbmdl',
  rp_id: 'console.dev.example.com',
  credential_ids: ['Y3JlZA'],
  timeout_ms: 300_000,
};

function passkeySession(reauthUntil: string): object {
  return {
    ...freshSession(),
    reauth_until: reauthUntil,
    reauth_method: 'passkey',
  };
}
const UNCONFIRMED = passkeySession('2026-01-01T00:00:00Z');
const inTenMinutes = () => new Date(Date.now() + 10 * 60 * 1000).toISOString();

const REGISTER_DIALOG = '[data-test-passkey-dialog]';
const REAUTH_CANCEL =
  '[data-test-dialog]:has([data-test-reauth-dialog]) [data-test-dialog-cancel]';

module('Acceptance | passkeys', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    fakes.api
      .on('GET', '/api/session', freshSession())
      .on('GET', '/api/apps', { apps: [makeApp()] })
      .on('GET', '/api/tokens', { tokens: [] })
      .on('GET', '/api/sessions', { sessions: [] })
      .on('GET', '/api/login-events', { events: [] })
      .on('GET', '/api/passkeys', { passkeys: [] })
      .on('POST', '/api/passkeys/options', CREATION_OPTIONS)
      .on('POST', '/api/passkeys/confirm/options', REQUEST_OPTIONS)
      .on('POST', '/api/passkeys/confirm', () => ({
        reauth_until: inTenMinutes(),
      }));
  });

  function registered(passkeys: Passkey[], session: object = UNCONFIRMED) {
    fakes.api
      .on('GET', '/api/passkeys', { passkeys })
      .on('GET', '/api/session', session);
  }

  test('a passkey is registered and replaces logging in again', async function (assert) {
    fakes.api.on('POST', '/api/passkeys', () => {
      registered([LAPTOP], passkeySession(inTenMinutes()));
      return LAPTOP;
    });
    await visit('/security');
    assert.dom('[data-test-no-passkeys]').exists();
    assert.dom('[data-test-reauth-state]').includesText('再ログインなしで');

    await click('[data-test-passkey-register]');
    assert.deepEqual(unnamedControls(), []);
    assert.deepEqual(brokenReferences(), []);
    await fillIn('[data-test-passkey-name]', ' ノート PC ');
    await click(`${REGISTER_DIALOG} [data-test-dialog-confirm]`);

    assert.deepEqual(fakes.browser.created, [CREATION_OPTIONS]);
    assert.deepEqual(fakes.api.callsTo('POST', '/api/passkeys')[0]?.body, {
      name: 'ノート PC',
      client_data_json: 'Y2xpZW50',
      authenticator_data: 'YXV0aA',
      public_key: 'a2V5',
      algorithm: -7,
    });
    assert.dom(REGISTER_DIALOG).doesNotExist();
    assert
      .dom(`[data-test-passkey="${LAPTOP.id}"]`)
      .includesText('ノート PC')
      .includesText('未使用');
    assert.dom('[data-test-passkey-single]').exists();
    assert
      .dom('[data-test-reauth-state]')
      .includesText('パスキーでの確認なしで');
  });

  test('a registration the browser or the API refuses is explained in the form', async function (assert) {
    await visit('/security');
    await click('[data-test-passkey-register]');
    await fillIn('[data-test-passkey-name]', 'ノート PC');

    fakes.browser.passkeyFailure = 'cancelled';
    await click(`${REGISTER_DIALOG} [data-test-dialog-confirm]`);
    assert.dom('[data-test-passkey-error]').includesText('取り消したか');
    assert.strictEqual(fakes.api.callsTo('POST', '/api/passkeys').length, 0);

    fakes.api.fail('POST', '/api/passkeys', 422, 'passkey_invalid');
    await click(`${REGISTER_DIALOG} [data-test-dialog-confirm]`);
    assert
      .dom('[data-test-passkey-error]')
      .includesText('パスキーを確かめられませんでした');

    fakes.api.fail('POST', '/api/passkeys', 422, 'validation_failed', {
      name: 'is required',
    });
    await click(`${REGISTER_DIALOG} [data-test-dialog-confirm]`);
    assert.dom('[data-test-passkey-error]').doesNotExist();
    assert.dom('[data-test-passkey-name]').hasAria('invalid', 'true');
    assert.dom('[data-test-passkey-name]').hasValue('ノート PC');
  });

  test('deleting the last passkey says what replaces it', async function (assert) {
    registered([LAPTOP, SPARE], passkeySession(inTenMinutes()));
    fakes.api
      .on('DELETE', `/api/passkeys/${SPARE.id}`, () => {
        registered([LAPTOP], passkeySession(inTenMinutes()));
      })
      .on('DELETE', `/api/passkeys/${LAPTOP.id}`, () => {
        registered([], freshSession());
      });
    await visit('/security');
    assert.dom('[data-test-passkey-single]').doesNotExist();

    const remove = (p: Passkey) =>
      click(`[data-test-passkey="${p.id}"] [data-test-passkey-delete]`);
    await remove(SPARE);
    assert.dom('[data-test-passkey-last]').doesNotExist();
    await click('[data-test-dialog-confirm]');
    await remove(LAPTOP);
    assert.dom('[data-test-passkey-last]').includesText('再ログインに戻ります');
    await click('[data-test-dialog-confirm]');
    assert.dom('[data-test-no-passkeys]').exists();
    assert.dom('[data-test-reauth-state]').includesText('再ログインなしで');
  });

  test('a refused operation asks for a passkey and goes on', async function (assert) {
    registered([LAPTOP]);
    let confirmed = false;
    fakes.api
      .on('POST', '/api/passkeys/confirm', () => {
        confirmed = true;
        return { reauth_until: inTenMinutes() };
      })
      .on('POST', '/api/tokens', () => {
        if (!confirmed) {
          throw apiError(403, 'reauth_required', { method: 'passkey' });
        }
        return { token: { id: 'a', name: 'CI' }, value: 'koroku_ro_x' };
      });
    await visit('/security');
    assert
      .dom('[data-test-reauth-state]')
      .hasText('次に危険な操作をするときはパスキーでの確認が必要です');
    await click('[data-test-token-create]');
    await fillIn('[data-test-token-name-input]', 'CI');
    await click('[data-test-token-dialog] [data-test-dialog-confirm]');
    assert.dom('[data-test-reauth-dialog="passkey"]').exists();
    assert.strictEqual(fakes.browser.asked.length, 0, 'waits for the click');

    await click(REAUTH_CONFIRM);
    assert.deepEqual(fakes.browser.asked, [REQUEST_OPTIONS]);
    assert.deepEqual(
      fakes.api.callsTo('POST', '/api/passkeys/confirm')[0]?.body,
      {
        credential_id: 'Y3JlZA',
        client_data_json: 'Y2xpZW50',
        authenticator_data: 'YXV0aA',
        signature: 'c2ln',
      },
    );
    assert.dom('[data-test-reauth-dialog]').doesNotExist();
    assert.dom('[data-test-token-value]').hasText('koroku_ro_x');
    assert.deepEqual(fakes.browser.opened, [], 'no GitHub login');
  });

  test('a failed confirmation can be repeated or given up', async function (assert) {
    registered([LAPTOP]);
    await visit('/security');
    fakes.browser.passkeyFailure = 'cancelled';
    await click('[data-test-reauth-now]');
    assert.dom('[data-test-dialog]').includesText('パスキーを使えませんでした');

    fakes.browser.passkeyPending = true;
    await click(REAUTH_CONFIRM);
    assert.dom('[data-test-reauth-dialog="passkey-waiting"]').exists();
    assert
      .dom('[data-test-dialog]')
      .doesNotIncludeText('パスキーを使えませんでした');
    await click(REAUTH_CANCEL);
    assert.dom('[data-test-dialog]').doesNotExist();

    fakes.browser.passkeyPending = false;
    await click('[data-test-reauth-now]');
    assert.dom('[data-test-dialog]').doesNotExist();
    assert
      .dom('[data-test-reauth-state]')
      .includesText('分はパスキーでの確認なしで操作できます');
  });

  test('without a passkey left the dialog falls back to GitHub', async function (assert) {
    registered([LAPTOP]);
    await visit('/security');
    fakes.api
      .fail('POST', '/api/passkeys/confirm/options', 409, 'no_passkeys')
      .on('GET', '/api/session', {
        ...freshSession(),
        reauth_until: '2026-01-01T00:00:00Z',
        reauth_method: 'github',
      });
    await click('[data-test-reauth-now]');
    assert.dom('[data-test-reauth-dialog="ask"]').exists();
    await click(REAUTH_CONFIRM);
    assert.strictEqual(fakes.browser.opened.length, 1);
  });

  test('hidden variables are shown after confirming with a passkey', async function (assert) {
    registered([LAPTOP]);
    const env = (hidden: boolean) => ({
      vars: [{ key: 'SECRET', value: hidden ? null : 's3cr3t', pending: null }],
      removed: [],
      compared: false,
      values_hidden: hidden,
    });
    fakes.api
      .on('GET', '/api/apps/blog', makeApp())
      .on('GET', '/api/apps/blog/deployments', {
        deployments: [makeDeployment()],
      })
      .on('GET', '/api/apps/blog/env', env(true))
      .on('POST', '/api/passkeys/confirm', () => {
        fakes.api.on('GET', '/api/apps/blog/env', env(false));
        return { reauth_until: inTenMinutes() };
      });
    await visit('/apps/blog/env');
    assert.dom('[data-test-env-hidden]').includesText('パスキーでの確認');
    await click('[data-test-env-reauth]');
    assert.dom('[data-test-env-hidden]').doesNotExist();
  });

  test('without a login there are no passkeys to manage', async function (assert) {
    fakes.api.on('GET', '/api/session', {
      authenticated: true,
      user: { id: 0, login: 'local', avatar_url: '' },
      reauth_until: null,
      reauth_method: null,
    });
    await visit('/security');
    assert.dom('#passkeys').doesNotExist();
  });
});
