import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { on } from '@ember/modifier';
import type Owner from '@ember/owner';
import AsyncView from './async-view';
import Banner from './banner';
import Button from './button';
import ConfirmDialog from './confirm-dialog';
import FormField from './form-field';
import Icon from './icon';
import RelativeTime from './relative-time';
import { inputValue, preventDefault } from 'koroku-console/utils/dom';
import type ErrorPageEditor from 'koroku-console/utils/error-page-editor';
import {
  byteLength,
  MAX_ERROR_PAGE_BYTES,
} from 'koroku-console/utils/error-page-editor';
import { formatBytes } from 'koroku-console/utils/format';

interface Signature {
  Element: HTMLElement;
  Args: {
    editor: ErrorPageEditor;
    /** The user may change it (manage or owner). */
    canEdit: boolean;
  };
}

/**
 * The page visitors see while the app is stopped or does not respond
 * (ARCHITECTURE 8.5), with a preview of what is typed. The preview is a
 * sandboxed srcdoc frame: it inherits the CSP of the console, so nothing in
 * the page runs or loads another file here.
 */
export default class ErrorPagePanel extends Component<Signature> {
  @tracked confirmingRemove = false;

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    void args.editor.page.load();
  }

  /** The saved page, or the typed one while editing. */
  get previewed(): string {
    const { editor } = this.args;
    return editor.editing ? editor.html : (editor.page.value?.html ?? '');
  }

  get size(): string {
    return `${formatBytes(byteLength(this.args.editor.html))} / ${formatBytes(MAX_ERROR_PAGE_BYTES)}`;
  }

  get savedSize(): string {
    return formatBytes(byteLength(this.args.editor.page.value?.html ?? ''));
  }

  input = (event: Event) => {
    this.args.editor.input(inputValue(event));
  };

  save = async () => {
    await this.args.editor.save();
  };

  requestRemove = () => {
    this.confirmingRemove = true;
  };

  cancelRemove = () => {
    this.confirmingRemove = false;
  };

  remove = async () => {
    await this.args.editor.remove();
    this.confirmingRemove = false;
  };

  <template>
    <section
      class="pane settings-error-page"
      aria-labelledby="error-page-title"
      data-test-error-page
      ...attributes
    >
      <div class="pane-header">
        <h2 class="pane-title" id="error-page-title">エラーページ</h2>
        {{#if @canEdit}}
          {{#if @editor.page.value.available}}
            {{#unless @editor.editing}}
              <div class="error-page-actions">
                {{#if @editor.page.value.configured}}
                  <Button
                    data-test-error-page-edit
                    {{on "click" @editor.start}}
                  >変更…</Button>
                  <Button
                    class="button-danger-outline"
                    data-test-error-page-remove
                    {{on "click" this.requestRemove}}
                  >既定に戻す…</Button>
                {{else}}
                  <Button
                    data-test-error-page-edit
                    {{on "click" @editor.start}}
                  >設定する…</Button>
                {{/if}}
              </div>
            {{/unless}}
          {{/if}}
        {{/if}}
      </div>
      <p class="pane-description">
        アプリが停止しているとき、応答しないとき、休止から起動できなかったときに、ブラウザーに見せるページです。アプリが自分で返したエラーは、そのまま届きます。
      </p>

      <div class="pane-notices" aria-live="polite">
        {{#if @editor.errorText}}
          <p class="field-error" role="alert" data-test-error-page-error>
            {{@editor.errorText}}
          </p>
        {{/if}}
        {{#if @editor.saved}}
          <p class="form-saved" data-test-error-page-saved>
            <Icon @name="check" />
            保存しました。すぐに反映されます。
          </p>
        {{else if @editor.removed}}
          <p class="form-saved" data-test-error-page-removed>
            <Icon @name="check" />
            既定のページに戻しました。
          </p>
        {{/if}}
      </div>

      <AsyncView
        @data={{@editor.page}}
        @errorTitle="エラーページを取得できませんでした"
      >
        <:default as |page|>
          {{#unless page.available}}
            <Banner @tone="warning" data-test-error-page-unavailable>
              このホストでは使えません。Caddy を使わないか、<code
              >error_pages_dir</code>
              が空の設定になっています。
            </Banner>
          {{/unless}}
          {{#if @editor.editing}}
            <form
              novalidate
              data-test-error-page-form
              {{on "submit" (preventDefault this.save)}}
            >
              <ul class="compose-editor-notes" id="error-page-notes">
                <li>
                  CSS と画像は HTML の中に書きます（<code>&lt;style&gt;</code>
                  と
                  <code>data:</code>
                  の画像）。アプリが止まっている間は、アプリのファイルを読み込めません。
                </li>
                <li>
                  アクセスを保護したアプリでも、停止中のページはログインしていない人に見えます。
                </li>
              </ul>
              <FormField
                @label="HTML"
                @hint={{this.size}}
                @error={{@editor.fieldError}}
                data-test-field-group="error_page_html"
                as |field|
              >
                <textarea
                  id={{field.id}}
                  class="mono compose-editor-text"
                  rows="16"
                  wrap="off"
                  spellcheck="false"
                  autocomplete="off"
                  autocapitalize="off"
                  value={{@editor.html}}
                  aria-describedby="error-page-notes {{field.describedBy}}"
                  aria-invalid={{field.invalid}}
                  data-test-error-page-html
                  {{on "input" this.input}}
                ></textarea>
              </FormField>
              <div class="error-page-actions">
                <Button
                  @disabled={{@editor.saving}}
                  data-test-error-page-cancel
                  {{on "click" @editor.cancel}}
                >キャンセル</Button>
                <Button
                  @type="submit"
                  @variant="primary"
                  @busy={{@editor.saving}}
                  @busyLabel="保存中…"
                  data-test-error-page-save
                >保存</Button>
              </div>
            </form>
          {{else if page.configured}}
            <dl class="readout" data-test-error-page-readout>
              <dt>大きさ</dt>
              <dd>{{this.savedSize}}</dd>
              <dt>更新</dt>
              <dd><RelativeTime @time={{page.updated_at}} /></dd>
            </dl>
          {{else}}
            <p class="error-page-empty" data-test-error-page-empty>
              設定していません。koroku の既定のページを見せます。
            </p>
          {{/if}}
          {{#if this.previewed}}
            <figure class="error-page-preview">
              <figcaption>
                プレビュー<span class="readout-note">
                  （スクリプトは動かさず、外部のファイルは読み込みません）</span>
              </figcaption>
              <iframe
                title="エラーページのプレビュー"
                sandbox=""
                srcdoc={{this.previewed}}
                data-test-error-page-preview
              ></iframe>
            </figure>
          {{/if}}
        </:default>
      </AsyncView>
    </section>

    {{#if this.confirmingRemove}}
      <ConfirmDialog
        @title="エラーページを既定に戻しますか？"
        @confirmLabel="既定に戻す"
        @danger={{true}}
        @busy={{@editor.saving}}
        @onConfirm={{this.remove}}
        @onCancel={{this.cancelRemove}}
      >
        <p>保存してある HTML
          は消えます。また使うなら、先に内容を控えてください。</p>
      </ConfirmDialog>
    {{/if}}
  </template>
}
