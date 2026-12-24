import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { fn, uniqueId } from '@ember/helper';
import type Owner from '@ember/owner';
import AsyncView from './async-view';
import Banner from './banner';
import Button from './button';
import ConfirmDialog from './confirm-dialog';
import ErrorMessage from './error-message';
import FormField from './form-field';
import RelativeTime from './relative-time';
import RowList from './row-list';
import showModal from 'koroku-console/modifiers/show-modal';
import type ApiService from 'koroku-console/services/api';
import type BrowserService from 'koroku-console/services/browser';
import type SessionService from 'koroku-console/services/session';
import { errorMessage, fieldErrors } from 'koroku-console/utils/errors';
import { inputValue } from 'koroku-console/utils/dom';
import Loadable from 'koroku-console/utils/loadable';
import type { Passkey } from 'koroku-console/utils/types';

/**
 * The user's passkeys, which take the place of logging in to GitHub again
 * before a dangerous operation (ARCHITECTURE 10.13): list, register, delete.
 */
export default class Passkeys extends Component {
  @service declare api: ApiService;
  @service declare browser: BrowserService;
  @service declare session: SessionService;

  passkeys = new Loadable<Passkey[]>(() => this.api.listPasskeys());

  @tracked registering = false;
  @tracked name = '';
  @tracked saving = false;
  @tracked formError: unknown = null;

  @tracked deleting: Passkey | null = null;
  @tracked deleteBusy = false;
  @tracked actionError: unknown = null;

  constructor(owner: Owner, args: object) {
    super(owner, args);
    void this.passkeys.load();
  }

  get nameError(): string | null {
    return fieldErrors(this.formError)['name']
      ? '名前を 1〜100 文字で入力してください。'
      : null;
  }

  /** An error that is not about the name. */
  get formMessage(): string | null {
    if (!this.formError || this.nameError) return null;
    return errorMessage(this.formError);
  }

  get onlyOne(): boolean {
    return this.passkeys.value?.length === 1;
  }

  openRegister = () => {
    this.actionError = null;
    this.formError = null;
    this.name = '';
    this.registering = true;
  };

  setName = (event: Event) => {
    this.name = inputValue(event);
  };

  submit = async (event: Event) => {
    event.preventDefault();
    if (this.saving) return;
    this.saving = true;
    this.formError = null;
    try {
      const options = await this.api.passkeyCreationOptions();
      const registration = await this.browser.createPasskey(options);
      await this.api.createPasskey(this.name.trim(), registration);
      this.registering = false;
      await this.reload();
    } catch (error) {
      this.formError = error;
    } finally {
      this.saving = false;
    }
  };

  closeRegister = () => {
    if (!this.saving) this.registering = false;
  };

  onDialogCancel = (event: Event) => {
    event.preventDefault();
    this.closeRegister();
  };

  requestDelete = (passkey: Passkey) => {
    this.actionError = null;
    this.deleting = passkey;
  };

  cancelDelete = () => {
    this.deleting = null;
  };

  delete = async () => {
    const passkey = this.deleting;
    if (!passkey) return;
    this.deleteBusy = true;
    try {
      await this.api.deletePasskey(passkey.id);
      await this.reload();
    } catch (error) {
      this.actionError = error;
    } finally {
      this.deleteBusy = false;
      this.deleting = null;
    }
  };

  /** The first and the last passkey change how the user confirms. */
  private async reload(): Promise<void> {
    await Promise.all([
      this.passkeys.load({ quiet: true }),
      this.session.refresh(),
    ]);
  }

  <template>
    <section class="pane" aria-labelledby="passkeys-title" id="passkeys">
      <div class="pane-header">
        <h2 class="pane-title" id="passkeys-title">パスキー</h2>
        <Button data-test-passkey-register {{on "click" this.openRegister}}>
          パスキーを登録…
        </Button>
      </div>
      <p class="security-note">
        登録すると、危険な操作の前の確認が GitHub
        での再ログインからパスキーに替わります。GitHub
        のログイン状態を盗まれても、登録した端末がなければ危険な操作はできません。管理画面へのログインは
        GitHub のままです。
      </p>

      <div class="pane-notices" aria-live="polite">
        <ErrorMessage @error={{this.actionError}} />
        {{#if this.onlyOne}}
          <Banner @tone="warning" data-test-passkey-single>
            パスキーが 1
            つだけです。なくすと、サーバーに入って消すまで危険な操作ができなくなります。別の端末かセキュリティキーも登録しておいてください。
          </Banner>
        {{/if}}
      </div>

      <AsyncView
        @data={{this.passkeys}}
        @errorTitle="パスキーの一覧を取得できませんでした"
      >
        <:default as |passkeys|>
          {{#if passkeys.length}}
            <RowList class="passkey-rows" @label="パスキー" data-test-passkeys>
              <:header>
                <span>名前</span>
                <span>登録</span>
                <span>最終利用</span>
                <span></span>
              </:header>
              <:rows as |Row|>
                {{#each passkeys key="id" as |passkey|}}
                  <Row data-test-passkey={{passkey.id}}>
                    <span class="token-name">{{passkey.name}}</span>
                    <span class="session-time">
                      <span class="cell-label">登録</span>
                      <RelativeTime @time={{passkey.created_at}} />
                    </span>
                    <span class="session-time">
                      <span class="cell-label">最終利用</span>
                      {{#if passkey.last_used_at}}
                        <RelativeTime @time={{passkey.last_used_at}} />
                      {{else}}
                        未使用
                      {{/if}}
                    </span>
                    <span class="session-action">
                      <Button
                        @size="small"
                        aria-label="{{passkey.name}} を削除"
                        data-test-passkey-delete
                        {{on "click" (fn this.requestDelete passkey)}}
                      >削除</Button>
                    </span>
                  </Row>
                {{/each}}
              </:rows>
            </RowList>
          {{else}}
            <p class="security-note" data-test-no-passkeys>
              登録したパスキーはありません。
            </p>
          {{/if}}
        </:default>
      </AsyncView>
    </section>

    {{#if this.registering}}
      {{#let (uniqueId) as |id|}}
        <dialog
          class="dialog"
          aria-labelledby="{{id}}-title"
          data-test-dialog
          data-test-passkey-dialog
          {{showModal}}
          {{on "cancel" this.onDialogCancel}}
        >
          <form {{on "submit" this.submit}}>
            <h2 class="dialog-title" id="{{id}}-title">パスキーを登録</h2>
            <div class="dialog-body">
              <p>
                「登録」を押すと、ブラウザーがパスキーの保存先（この端末、スマートフォン、セキュリティキーなど）を案内します。
              </p>
              <div class="token-fields">
                <FormField
                  @label="名前"
                  @hint="一覧で見分けるためのメモ。例: ノート PC"
                  @error={{this.nameError}}
                  as |field|
                >
                  <input
                    id={{field.id}}
                    type="text"
                    maxlength="100"
                    autocomplete="off"
                    required
                    value={{this.name}}
                    aria-describedby={{field.describedBy}}
                    aria-invalid={{field.invalid}}
                    data-test-passkey-name
                    {{on "input" this.setName}}
                  />
                </FormField>
              </div>
              {{#if this.formMessage}}
                <p class="field-error" role="alert" data-test-passkey-error>
                  {{this.formMessage}}
                </p>
              {{/if}}
            </div>
            <div class="dialog-actions">
              <Button
                @disabled={{this.saving}}
                data-test-dialog-cancel
                {{on "click" this.closeRegister}}
              >キャンセル</Button>
              <Button
                @type="submit"
                @variant="primary"
                @busy={{this.saving}}
                @busyLabel="登録中…"
                data-test-dialog-confirm
              >登録</Button>
            </div>
          </form>
        </dialog>
      {{/let}}
    {{/if}}

    {{#if this.deleting}}
      <ConfirmDialog
        @title="パスキーを削除しますか？"
        @confirmLabel="削除する"
        @danger={{true}}
        @busy={{this.deleteBusy}}
        @onConfirm={{this.delete}}
        @onCancel={{this.cancelDelete}}
      >
        <p><strong>{{this.deleting.name}}</strong>
          では、危険な操作の確認ができなくなります。</p>
        {{#if this.onlyOne}}
          <p data-test-passkey-last>
            最後のパスキーです。削除すると、危険な操作の前の確認は GitHub
            での再ログインに戻ります。
          </p>
        {{/if}}
      </ConfirmDialog>
    {{/if}}
  </template>
}
