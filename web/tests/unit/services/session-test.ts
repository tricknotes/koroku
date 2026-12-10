import { module, test } from 'qunit';
import { setupTest } from 'koroku-console/tests/helpers';
import { installFakes, type Fakes } from 'koroku-console/tests/helpers/fakes';
import type SessionService from 'koroku-console/services/session';

module('Unit | Service | session', function (hooks) {
  setupTest(hooks);

  let fakes: Fakes;
  let session: SessionService;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    session = this.owner.lookup('service:session');
  });

  test('uses the session written into the page without asking the API', async function (assert) {
    fakes.browser.embeddedSession = {
      authenticated: true,
      user: { id: 7, login: 'page', avatar_url: '' },
      reauth_until: '2026-11-18T04:00:00Z',
    };

    await session.load();

    assert.true(session.authenticated);
    assert.strictEqual(session.user?.login, 'page');
    assert.strictEqual(session.reauthUntil, Date.parse('2026-11-18T04:00:00Z'));
    assert.strictEqual(fakes.api.callsTo('GET', '/api/session').length, 0);
  });

  test('asks the API when the page carries no session', async function (assert) {
    await session.load();

    assert.strictEqual(session.user?.login, 'octo');
    assert.strictEqual(fakes.api.callsTo('GET', '/api/session').length, 1);
  });

  test('a refresh asks the API: the page only knows the moment it was loaded', async function (assert) {
    fakes.browser.embeddedSession = { authenticated: false };
    await session.load();
    assert.false(session.authenticated);

    await session.refresh();

    assert.true(session.authenticated);
    assert.strictEqual(fakes.api.callsTo('GET', '/api/session').length, 1);
  });
});
