import { module, test } from 'qunit';
import { click, find, visit, waitUntil } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import { serveConsole } from 'koroku-console/tests/helpers/console';
import { installFakes, type Fakes } from 'koroku-console/tests/helpers/fakes';
import type SessionService from 'koroku-console/services/session';

// A screen that is entered again shows what it showed last and refreshes
// it behind (services/read-cache).
module('Acceptance | read cache', function (hooks) {
  setupApplicationTest(hooks);

  let fakes: Fakes;

  hooks.beforeEach(function () {
    fakes = installFakes(this.owner);
    serveConsole(fakes);
  });

  test('coming back to a tab shows its content before the answer', async function (assert) {
    await visit('/apps/blog');
    assert.dom('[data-test-services]').exists();
    const before = fakes.api.callsTo('GET', '/api/apps/blog/services').length;

    await click('[data-test-tab="deploy"]');
    const held = fakes.api.hold('GET', '/api/apps/blog/services');
    void click('[data-test-tab="index"]');
    await waitUntil(() => find('[data-test-services]'));

    assert.dom('[data-test-services]').exists('shown while the request runs');
    assert.strictEqual(
      fakes.api.callsTo('GET', '/api/apps/blog/services').length,
      before + 1,
      'and it is asked for again',
    );
    held.release({ services: [] });
  });

  test('the first visit of a tab still waits for the answer', async function (assert) {
    const held = fakes.api.hold('GET', '/api/apps/blog/services');
    void visit('/apps/blog');
    await waitUntil(() => find('[data-test-app-title]'));

    assert.dom('[data-test-services]').doesNotExist();
    held.release({ services: [] });
  });

  test('what was read is forgotten when the session ends', async function (assert) {
    await visit('/apps/blog');
    const session: SessionService = this.owner.lookup('service:session');
    const cache = this.owner.lookup('service:read-cache');
    const kept = cache.slot<unknown>(() => 'services:blog');
    assert.notStrictEqual(kept.read(), undefined);

    session.invalidate();

    assert.strictEqual(kept.read(), undefined);
  });
});
