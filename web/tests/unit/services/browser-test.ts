import { module, test } from 'qunit';
import { setupTest } from 'koroku-console/tests/helpers';
import type BrowserService from 'koroku-console/services/browser';

const SELECTOR = 'meta[name="koroku-session"]';

/** Puts the markup koroku writes into the head, parsed as a page would be. */
function writeMeta(content: string): void {
  document.head.insertAdjacentHTML(
    'beforeend',
    `<meta name="koroku-session" content="${content}">`,
  );
}

module('Unit | Service | browser', function (hooks) {
  setupTest(hooks);

  let browser: BrowserService;

  hooks.beforeEach(function () {
    browser = this.owner.lookup('service:browser');
  });

  hooks.afterEach(function () {
    document.querySelector(SELECTOR)?.remove();
  });

  test('reads the session from the page once', function (assert) {
    // As Go's html.EscapeString leaves it.
    writeMeta(
      '{&#34;authenticated&#34;:true,&#34;user&#34;:{&#34;id&#34;:42,&#34;login&#34;:&#34;octo&#34;,&#34;avatar_url&#34;:&#34;https://example.com/a?b=1&amp;c=2&#34;,&#34;owner&#34;:true},&#34;reauth_until&#34;:&#34;2026-11-18T04:00:00Z&#34;}',
    );

    assert.deepEqual(browser.takeEmbeddedSession(), {
      authenticated: true,
      user: {
        id: 42,
        login: 'octo',
        avatar_url: 'https://example.com/a?b=1&c=2',
        owner: true,
      },
      reauth_until: '2026-11-18T04:00:00Z',
    });
    assert.strictEqual(browser.takeEmbeddedSession(), null);
    assert.strictEqual(document.querySelector(SELECTOR), null);
  });

  test('a page without a session, or with something else there, gives none', function (assert) {
    assert.strictEqual(browser.takeEmbeddedSession(), null);

    writeMeta('not json');
    assert.strictEqual(browser.takeEmbeddedSession(), null);

    writeMeta('{&#34;user&#34;:{}}');
    assert.strictEqual(browser.takeEmbeddedSession(), null);
  });
});
