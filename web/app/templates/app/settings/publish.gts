import Component from '@glimmer/component';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { array, fn } from '@ember/helper';
import type Owner from '@ember/owner';
import { pageTitle } from 'ember-page-title';
import Banner from 'koroku-console/components/banner';
import Button from 'koroku-console/components/button';
import AppLinks from 'koroku-console/components/app-links';
import DomainList from 'koroku-console/components/domain-list';
import ErrorPagePanel from 'koroku-console/components/error-page-panel';
import ErrorMessage from 'koroku-console/components/error-message';
import FormField from 'koroku-console/components/form-field';
import Icon from 'koroku-console/components/icon';
import RoleNote from 'koroku-console/components/role-note';
import SettingsConfirm from 'koroku-console/components/settings-confirm';
import UnsavedSettingsGuard from 'koroku-console/components/unsaved-settings-guard';
import focusSection from 'koroku-console/modifiers/focus-section';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import { preventDefault, setChecked, setValue } from 'koroku-console/utils/dom';
import ErrorPageEditor from 'koroku-console/utils/error-page-editor';
import { can } from 'koroku-console/utils/roles';
import type SectionController from 'koroku-console/utils/section-controller';
import SettingsEditor, {
  PUBLISH_SETTINGS_FIELDS,
} from 'koroku-console/utils/settings-editor';
import {
  ExemptRow,
  MAX_EXEMPT_PATHS,
  exemptPathProblem,
} from 'koroku-console/utils/settings-form';
import type { App } from 'koroku-console/utils/types';

const KNOWN_FIELDS = new Set<string>(PUBLISH_SETTINGS_FIELDS);

interface Signature {
  Args: { model: AppContext; controller: SectionController };
}

/**
 * How the app is published (ARCHITECTURE 9.1): the service and port that
 * take the requests, the domains (saved on their own, at once; 8.1), the
 * access protection (8.3) and the error page (saved on its own; 8.5).
 */
export default class AppSettingsPublishTemplate extends Component<Signature> {
  @service declare api: ApiService;

  editor: SettingsEditor;
  errorPage: ErrorPageEditor;

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.editor = new SettingsEditor(
      this.api,
      args.model,
      PUBLISH_SETTINGS_FIELDS,
    );
    this.errorPage = new ErrorPageEditor(this.api, args.model.app.slug);
  }

  /** The section a link led to: brought into view and focused. */
  focuses = (id: string): boolean => this.args.controller.section === id;

  get app(): App {
    return this.args.model.app;
  }

  get readOnly(): boolean {
    return !can(this.app, 'manage');
  }

  get otherErrors(): string[] {
    return this.editor.otherErrors(KNOWN_FIELDS);
  }

  /** Staging apps get `noindex` from the proxy even when they are public. */
  get publicStaging(): boolean {
    return (
      !this.editor.form.accessProtection && this.app.environment === 'staging'
    );
  }

  addExemptPath = () => {
    const form = this.editor.form;
    form.exemptPaths = [...form.exemptPaths, new ExemptRow()];
  };

  /** Marks the rows behind a reported problem, not every row. */
  exemptRowInvalid = (row: ExemptRow): boolean => {
    if (!this.editor.errors['protection_exempt_paths']) return false;
    const path = row.path.trim();
    return (
      path !== '' &&
      (exemptPathProblem(path) !== null ||
        this.editor.form.exemptList.length > MAX_EXEMPT_PATHS)
    );
  };

  removeExemptPath = (row: ExemptRow) => {
    const form = this.editor.form;
    form.exemptPaths = form.exemptPaths.filter((r) => r !== row);
    this.editor.touch();
  };

  save = async () => {
    await this.editor.save();
  };

  <template>
    {{pageTitle "公開"}}
    <div class="settings-page" data-test-settings-publish>
      {{#if this.readOnly}}
        <RoleNote @needed="manage" @what="設定の変更" />
      {{/if}}
      <div class="settings-sections" data-test-settings-form>
        <div
          class="form-group"
          id="settings-publish"
          tabindex="-1"
          data-settings-section="publish"
          {{focusSection (this.focuses "publish")}}
        >
          <div>
            <h2 class="form-group-title" id="settings-publish-title">公開</h2>
            <p class="form-group-description">
              外からのリクエストを受けるサービスとホスト名です。
            </p>
          </div>
          <div class="form-group-body">
            <form
              novalidate
              aria-label="公開"
              {{on "submit" (preventDefault this.save)}}
              {{on "input" this.editor.touch}}
            >
              <fieldset class="role-fieldset" disabled={{this.readOnly}}>
                <div class="form-grid">
                  <FormField
                    @label="公開するサービス"
                    @error={{this.editor.errors.web_service}}
                    data-test-field-group="web_service"
                    as |field|
                  >
                    <input
                      id={{field.id}}
                      type="text"
                      spellcheck="false"
                      autocomplete="off"
                      value={{this.editor.form.webService}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-field="web_service"
                      {{on "input" (setValue this.editor.form "webService")}}
                    />
                  </FormField>

                  <FormField
                    @label="コンテナ側のポート"
                    @error={{this.editor.errors.web_port}}
                    data-test-field-group="web_port"
                    as |field|
                  >
                    <input
                      id={{field.id}}
                      type="number"
                      class="mono"
                      inputmode="numeric"
                      min="1"
                      max="65535"
                      value={{this.editor.form.webPort}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-field="web_port"
                      {{on "input" (setValue this.editor.form "webPort")}}
                    />
                  </FormField>

                  <FormField
                    @label="ヘルスチェックのパス"
                    @error={{this.editor.errors.healthcheck_path}}
                    data-test-field-group="healthcheck_path"
                    as |field|
                  >
                    <input
                      id={{field.id}}
                      type="text"
                      class="mono"
                      spellcheck="false"
                      autocomplete="off"
                      value={{this.editor.form.healthcheckPath}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-field="healthcheck_path"
                      {{on
                        "input"
                        (setValue this.editor.form "healthcheckPath")
                      }}
                    />
                  </FormField>
                </div>

                <dl class="readout">
                  <dt>ホスト側のポート</dt>
                  <dd>
                    <span
                      class="mono"
                      data-test-host-port
                    >127.0.0.1:{{this.app.host_port}}</span>
                    <span class="readout-note">（自動で割り当て済み）</span>
                  </dd>
                </dl>
              </fieldset>
            </form>
            <DomainList @context={{@model}} @focus={{this.focuses "domains"}} />
          </div>
        </div>

        <form
          novalidate
          aria-label="アクセスの保護"
          {{on "submit" (preventDefault this.save)}}
          {{on "input" this.editor.touch}}
        >
          <fieldset class="role-fieldset" disabled={{this.readOnly}}>
            <div
              class="form-group"
              data-test-protection-group
              id="settings-protection"
              tabindex="-1"
              data-settings-section="protection"
              {{focusSection (this.focuses "protection")}}
            >
              <div>
                <h2
                  class="form-group-title"
                  id="settings-protection-title"
                >アクセスの保護</h2>
                <p class="form-group-description">
                  アプリを開けるのを、管理画面にログインしている人だけにします。保存するとすぐ反映されます。
                </p>
              </div>
              <div class="form-group-body">
                <label class="option">
                  <input
                    type="checkbox"
                    checked={{this.editor.form.accessProtection}}
                    aria-describedby="settings-protection-hint"
                    data-test-field="access_protection"
                    {{on
                      "change"
                      (setChecked this.editor.form "accessProtection")
                    }}
                  />
                  <span class="option-body">
                    <span
                      class="option-label"
                    >管理画面にログインしている人だけに公開する</span>
                    <span class="option-hint" id="settings-protection-hint">
                      ブラウザー以外（API
                      の呼び出しや監視サービス）は通れません。
                    </span>
                  </span>
                </label>

                {{#if this.editor.form.accessProtection}}
                  <div
                    class="field protection-exempt"
                    role="group"
                    aria-labelledby="settings-exempt-label"
                    aria-describedby="settings-exempt-hint"
                    data-test-field-group="protection_exempt_paths"
                  >
                    <span class="field-label" id="settings-exempt-label">
                      保護を外すパス
                    </span>
                    <p class="field-hint" id="settings-exempt-hint">
                      Webhook などのためのパスです（前方一致。例
                      <code
                      >/webhooks/</code>）。外したパスは、アプリ自身で認証してください。
                    </p>
                    {{#if this.editor.form.exemptPaths.length}}
                      <ul class="exempt-rows">
                        {{#each this.editor.form.exemptPaths key="id" as |row|}}
                          <li class="exempt-row" data-test-exempt-row>
                            <input
                              type="text"
                              class="mono"
                              placeholder="/webhooks/"
                              spellcheck="false"
                              autocomplete="off"
                              aria-label="保護を外すパス"
                              aria-invalid={{if
                                (this.exemptRowInvalid row)
                                "true"
                              }}
                              value={{row.path}}
                              data-test-exempt-path
                              {{on "input" (setValue row "path")}}
                            />
                            <Button
                              @size="small"
                              aria-label="{{if
                                row.path
                                row.path
                                'この行'
                              }} を一覧から外す"
                              data-test-exempt-remove
                              {{on "click" (fn this.removeExemptPath row)}}
                            >外す</Button>
                          </li>
                        {{/each}}
                      </ul>
                    {{/if}}
                    <div>
                      <Button
                        @size="small"
                        data-test-exempt-add
                        {{on "click" this.addExemptPath}}
                      >パスを追加</Button>
                    </div>
                    {{#if this.editor.errors.protection_exempt_paths}}
                      <p class="field-error" data-test-field-error>
                        {{this.editor.errors.protection_exempt_paths}}
                      </p>
                    {{/if}}
                  </div>
                {{else if this.publicStaging}}
                  <Banner class="protection-public" data-test-protection-public>
                    このステージングのアプリは誰でも開けます。検索エンジンに載らないよう、応答には
                    <code>X-Robots-Tag: noindex</code>
                    を付けます。
                  </Banner>
                {{/if}}
              </div>
            </div>
            <div aria-live="polite">
              <ErrorMessage @error={{this.editor.error}} />
              {{#if this.otherErrors.length}}
                <ul class="form-problems" data-test-other-errors>
                  {{#each this.otherErrors as |line|}}
                    <li>{{line}}</li>
                  {{/each}}
                </ul>
              {{/if}}
            </div>

            <div class="form-footer">
              <Button
                @type="submit"
                @variant="primary"
                @busy={{this.editor.saving}}
                @busyLabel="保存中…"
                data-test-settings-save
              >保存</Button>
              <p class="form-status" aria-live="polite">
                {{#if this.editor.saved}}
                  <span class="form-saved" data-test-settings-saved>
                    <Icon @name="check" />
                    保存しました。公開するサービスとポート、ヘルスチェックは次のデプロイから、アクセスの保護はすぐに反映されます。
                  </span>
                {{else if this.editor.nothingToSave}}
                  <span data-test-settings-unchanged>変更はありません。</span>
                {{else}}
                  このページの項目をまとめて保存します。公開するサービスとポート、ヘルスチェックは次のデプロイから、アクセスの保護はすぐに反映されます。
                {{/if}}
              </p>
            </div>
          </fieldset>
        </form>

        <AppLinks
          id="settings-links"
          tabindex="-1"
          data-settings-section="links"
          @context={{@model}}
          {{focusSection (this.focuses "links")}}
        />

        <ErrorPagePanel
          id="settings-error-page"
          tabindex="-1"
          data-settings-section="error-page"
          @editor={{this.errorPage}}
          @canEdit={{can this.app "manage"}}
          {{focusSection (this.focuses "error-page")}}
        />
      </div>
    </div>

    <UnsavedSettingsGuard
      @editors={{array this.editor this.errorPage}}
      @what="設定"
    />
    <SettingsConfirm @editor={{this.editor}} />
  </template>
}
