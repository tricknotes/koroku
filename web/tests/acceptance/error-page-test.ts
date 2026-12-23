import { module, test } from 'qunit';
import { click, currentURL, fillIn, visit } from '@ember/test-helpers';
import { setupApplicationTest } from 'koroku-console/tests/helpers';
import {
  apiError,
  installFakes,
  makeApp,
  makeDeployment,
  type FakeCall,
  type Fakes,
} from 'koroku-console/tests/helpers/fakes';
import type { App, ErrorPage } from 'koroku-console/utils/types';

const PATH = '/api/apps/blog/error-page';
const URL = '/apps/blog/settings/publish';
const NONE: ErrorPage = {
  available: true,
  configured: false,
  html: '',
  updated_at: null,
};
const SET: ErrorPage = {
  available: true,
  configured: true,
  html: '<h1>Back soon</h1>',
  updated_at: '2026-12-20T03:00:00Z',
};
const HTML = '[data-test-error-page-html]';
const PREVIEW = '[data-test-error-page-preview]';
const SAVE = '[data-test-error-page-save]';

module('Acceptance | error page', function (hooks) {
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
      .on('GET', '/api/apps/blog', () => app)
      .on('GET', '/api/apps/blog/domains', { domains: [] });
  });

  test('a first page starts from a template and is saved', async function (assert) {
    fakes.api.on('GET', PATH, NONE).on('PUT', PATH, (call: FakeCall) => ({
      ...SET,
      html: (call.body as { html: string }).html,
    }));
    await visit(URL);
    assert.dom('[data-test-error-page-empty]').includesText('既定のページ');
    assert.dom(PREVIEW).doesNotExist();
    assert.dom('[data-test-error-page-remove]').doesNotExist();

    await click('[data-test-error-page-edit]');
    assert.dom(HTML).hasValue(/<!doctype html>/);
    await fillIn(HTML, '<h1>ただいま準備中</h1>');
    // What is typed shows before it is saved, and nothing in it can run.
    assert.dom(PREVIEW).hasAttribute('srcdoc', '<h1>ただいま準備中</h1>');
    assert.dom(PREVIEW).hasAttribute('sandbox', '');
    assert.strictEqual(fakes.api.callsTo('PUT', PATH).length, 0);

    await click(SAVE);
    assert.deepEqual(
      fakes.api.callsTo('PUT', PATH).map((c) => c.body),
      [{ html: '<h1>ただいま準備中</h1>' }],
    );
    assert.dom('[data-test-error-page-saved]').includesText('すぐに反映');
    assert.dom('[data-test-error-page-form]').doesNotExist();
    assert.dom(PREVIEW).hasAttribute('srcdoc', '<h1>ただいま準備中</h1>');
  });

  test('an empty and a too long page are not sent', async function (assert) {
    fakes.api.on('GET', PATH, SET);
    await visit(URL);
    await click('[data-test-error-page-edit]');
    assert.dom(HTML).hasValue(SET.html);

    await fillIn(HTML, '  \n');
    await click(SAVE);
    assert
      .dom('[data-test-error-page] [data-test-field-error]')
      .includesText('HTML を入力');
    // The limit counts bytes: these are 3 each.
    await fillIn(HTML, 'あ'.repeat(22000));
    await click(SAVE);
    assert
      .dom('[data-test-error-page] [data-test-field-error]')
      .includesText('64 KB まで');
    assert.strictEqual(fakes.api.callsTo('PUT', PATH).length, 0);
  });

  test('a page that is saved but not published says so', async function (assert) {
    fakes.api.on('GET', PATH, SET).on('PUT', PATH, () => {
      throw apiError(500, 'error_page_not_published');
    });
    await visit(URL);
    await click('[data-test-error-page-edit]');
    await fillIn(HTML, '<h1>x</h1>');
    await click(SAVE);
    assert
      .dom('[data-test-error-page-error]')
      .includesText('変更は保存しましたが')
      .includesText('まだ反映されていません');
    assert.dom(HTML).hasValue('<h1>x</h1>');
  });

  test('going back to the default asks first', async function (assert) {
    fakes.api.on('GET', PATH, SET).on('DELETE', PATH, NONE);
    await visit(URL);
    await click('[data-test-error-page-remove]');
    assert.dom('[data-test-dialog]').includesText('HTML は消えます');
    assert.strictEqual(fakes.api.callsTo('DELETE', PATH).length, 0);
    await click('[data-test-dialog-confirm]');
    assert.strictEqual(fakes.api.callsTo('DELETE', PATH).length, 1);
    assert.dom('[data-test-error-page-removed]').exists();
    assert.dom('[data-test-error-page-empty]').exists();
  });

  test('leaving with an unsaved page asks first and can save it', async function (assert) {
    fakes.api.on('GET', PATH, SET).on('PUT', PATH, SET);
    await visit(URL);
    await click('[data-test-error-page-edit]');
    await fillIn(HTML, '<h1>new</h1>');
    await click('[data-test-tab="logs"]');
    assert.dom('[data-test-unsaved-dialog]').exists();
    assert.strictEqual(currentURL(), URL);
    await click('[data-test-dialog-confirm]');
    assert.strictEqual(fakes.api.callsTo('PUT', PATH).length, 1);
    assert.notStrictEqual(currentURL(), URL);
  });

  test('a member below manage sees the page but cannot change it', async function (assert) {
    app = makeApp({ role: 'deploy' });
    fakes.api.on('GET', PATH, SET);
    await visit(URL);
    assert.dom(PREVIEW).exists();
    assert.dom('[data-test-error-page-edit]').doesNotExist();
    assert.dom('[data-test-error-page-remove]').doesNotExist();
  });

  test('a host without a directory for the pages says so', async function (assert) {
    fakes.api.on('GET', PATH, { ...NONE, available: false });
    await visit(URL);
    assert
      .dom('[data-test-error-page-unavailable]')
      .includesText('error_pages_dir');
    assert.dom('[data-test-error-page-edit]').doesNotExist();
  });
});
