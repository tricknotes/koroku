import { module, test } from 'qunit';
import { find, visit } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import { serveConsole } from 'koroku-console/tests/helpers/console';
import { installFakes } from 'koroku-console/tests/helpers/fakes';

// index.html shows a top bar of its own until the console's code has run
// (the test page has none, so the test puts one there).
module('Acceptance | page shell', function (hooks) {
  setupApplicationTest(hooks);

  hooks.afterEach(function () {
    document.getElementById('page-shell')?.remove();
  });

  test('the shell of the page goes away when the console draws its top bar', async function (assert) {
    serveConsole(installFakes(this.owner));
    const shell = document.createElement('div');
    shell.id = 'page-shell';
    document.body.append(shell);

    await visit('/');

    assert.strictEqual(document.getElementById('page-shell'), null);
    assert.ok(find('[data-test-wordmark]'));
  });
});
