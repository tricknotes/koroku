import Component from '@glimmer/component';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { array, eq } from '@ember/helper';
import type Owner from '@ember/owner';
import Button from 'koroku-console/components/button';
import ComposeEditor from 'koroku-console/components/compose-editor';
import EnvServicesSettings from 'koroku-console/components/env-services-settings';
import EnvSourceSettings from 'koroku-console/components/env-source-settings';
import ErrorMessage from 'koroku-console/components/error-message';
import FormField from 'koroku-console/components/form-field';
import Icon from 'koroku-console/components/icon';
import RoleNote from 'koroku-console/components/role-note';
import RegistryCredential from 'koroku-console/components/registry-credential';
import SettingsConfirm from 'koroku-console/components/settings-confirm';
import UnsavedSettingsGuard from 'koroku-console/components/unsaved-settings-guard';
import focusSection from 'koroku-console/modifiers/focus-section';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import { inputValue, preventDefault, setValue } from 'koroku-console/utils/dom';
import { can } from 'koroku-console/utils/roles';
import Loadable from 'koroku-console/utils/loadable';
import type SectionController from 'koroku-console/utils/section-controller';
import SettingsEditor, {
  ENV_SERVICES_FIELDS,
  ENV_SOURCE_FIELDS,
  GENERAL_SETTINGS_FIELDS,
} from 'koroku-console/utils/settings-editor';
import type {
  App,
  ComposeSource,
  Environment,
  ServiceStatus,
} from 'koroku-console/utils/types';

const KNOWN_FIELDS = new Set<string>(GENERAL_SETTINGS_FIELDS);

function isChecked(current: Environment, value: Environment): boolean {
  return current === value;
}

/** Where the repository can be looked at, when that is a web address. */
function repositoryUrl(app: App): string | null {
  if (app.repo_full_name) return `https://github.com/${app.repo_full_name}`;
  return /^https?:\/\//.test(app.repo_url) ? app.repo_url : null;
}

function repositoryName(app: App): string {
  return app.repo_full_name || app.repo_url;
}

interface Signature {
  Args: { model: AppContext; controller: SectionController };
}

/**
 * The general settings (ARCHITECTURE 9.1): what is deployed (the source and
 * its Compose file), the environment, which services receive the variables,
 * where the requirements check reads from, and the container registry
 * credential. The source and the
 * environment are saved together; the others on their own.
 */
export default class AppSettingsGeneralTemplate extends Component<Signature> {
  @service declare api: ApiService;

  editor: SettingsEditor;
  envSourceEditor: SettingsEditor;
  envServicesEditor: SettingsEditor;

  /** The services to choose from for the variables. */
  services = new Loadable<ServiceStatus[]>(() =>
    this.api.listServices(this.args.model.slug),
  );

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.editor = new SettingsEditor(
      this.api,
      args.model,
      GENERAL_SETTINGS_FIELDS,
    );
    this.envSourceEditor = new SettingsEditor(
      this.api,
      args.model,
      ENV_SOURCE_FIELDS,
    );
    this.envServicesEditor = new SettingsEditor(
      this.api,
      args.model,
      ENV_SERVICES_FIELDS,
    );
    void this.services.load();
  }

  /** The section a link led to: brought into view and focused. */
  focuses = (id: string): boolean => this.args.controller.section === id;

  get app(): App {
    return this.args.model.app;
  }

  /** The settings need manage; some of them the owner (ARCHITECTURE 10.7). */
  get readOnly(): boolean {
    return !can(this.app, 'manage');
  }

  get isOwner(): boolean {
    return can(this.app, 'owner');
  }

  get canManage(): boolean {
    return !this.readOnly;
  }

  get otherErrors(): string[] {
    return this.editor.otherErrors(KNOWN_FIELDS);
  }

  setEnvironment = (event: Event) => {
    this.editor.form.environment = inputValue(event) as Environment;
  };

  setComposeSource = (event: Event) => {
    this.editor.form.composeSource = inputValue(event) as ComposeSource;
  };

  setComposeContent = (value: string) => {
    this.editor.form.composeContent = value;
  };

  get composeInline(): boolean {
    return this.editor.form.composeSource === 'inline';
  }

  /** The file is not sent to roles below manage (ARCHITECTURE 6.3). */
  get composeHidden(): boolean {
    return this.app.compose_content_hidden === true;
  }

  save = async () => {
    await this.editor.save();
  };

  <template>
    <div class="settings-page" data-test-settings-general>
      {{#if this.readOnly}}
        <RoleNote @needed="manage" @what="設定の変更" />
      {{/if}}
      <div class="settings-sections" data-test-settings-form>
        <form
          novalidate
          aria-label="ソースと環境"
          {{on "submit" (preventDefault this.save)}}
          {{on "input" this.editor.touch}}
        >
          <fieldset class="role-fieldset" disabled={{this.readOnly}}>
            <div
              class="form-group"
              id="settings-source"
              tabindex="-1"
              data-settings-section="source"
              {{focusSection (this.focuses "source")}}
            >
              <div>
                <h2
                  class="form-group-title"
                  id="settings-source-title"
                >ソース</h2>
                <p class="form-group-description">
                  デプロイするコードと、それを動かす Compose ファイルです。
                </p>
              </div>
              <div class="form-group-body">
                <dl class="readout">
                  <dt>リポジトリ</dt>
                  <dd data-test-repository>
                    {{#if (repositoryUrl this.app)}}
                      <a
                        href={{repositoryUrl this.app}}
                        target="_blank"
                        rel="noopener noreferrer"
                      >{{repositoryName this.app}}</a>
                    {{else}}
                      {{repositoryName this.app}}
                    {{/if}}
                  </dd>
                  <dt>アプリ名</dt>
                  <dd>
                    <span class="mono">{{this.app.slug}}</span>
                    <span class="readout-note">（変更できません）</span>
                  </dd>
                </dl>

                <FormField
                  @label="既定のブランチ"
                  @error={{this.editor.errors.default_branch}}
                  data-test-field-group="default_branch"
                  as |field|
                >
                  <input
                    id={{field.id}}
                    type="text"
                    spellcheck="false"
                    autocomplete="off"
                    value={{this.editor.form.defaultBranch}}
                    aria-describedby={{field.describedBy}}
                    aria-invalid={{field.invalid}}
                    data-test-field="default_branch"
                    {{on "input" (setValue this.editor.form "defaultBranch")}}
                  />
                </FormField>

                <div class="compose-source" data-test-compose-source>
                  {{#unless this.isOwner}}
                    {{#unless this.readOnly}}
                      <RoleNote
                        @needed="owner"
                        @what="Compose の置き場所と内容"
                        data-test-compose-owner-note
                      />
                    {{/unless}}
                  {{/unless}}
                  <fieldset class="option-group">
                    <legend>Compose の置き場所</legend>
                    <label class="option">
                      <input
                        type="radio"
                        name="compose_source"
                        value="repository"
                        checked={{eq
                          this.editor.form.composeSource
                          "repository"
                        }}
                        disabled={{if this.isOwner false true}}
                        data-test-compose-source-option="repository"
                        {{on "change" this.setComposeSource}}
                      />
                      <span class="option-body">
                        <span class="option-label">リポジトリのファイル</span>
                        <span class="option-hint">リポジトリにある Compose
                          ファイルでデプロイします。</span>
                      </span>
                    </label>
                    <label class="option">
                      <input
                        type="radio"
                        name="compose_source"
                        value="inline"
                        checked={{eq this.editor.form.composeSource "inline"}}
                        disabled={{if this.isOwner false true}}
                        data-test-compose-source-option="inline"
                        {{on "change" this.setComposeSource}}
                      />
                      <span class="option-body">
                        <span class="option-label">koroku に書く</span>
                        <span class="option-hint">
                          リポジトリに Compose
                          ファイルがないときや、そのままでは動かせないときに、ここに書いたものでデプロイします。リポジトリの
                          Compose ファイルは使いません。
                        </span>
                      </span>
                    </label>
                  </fieldset>

                  {{#if this.composeInline}}
                    {{#if this.composeHidden}}
                      <p class="role-note" data-test-compose-hidden>
                        Compose の内容は、「管理」以上のロールで表示されます。
                      </p>
                    {{else}}
                      <ComposeEditor
                        @value={{this.editor.form.composeContent}}
                        @error={{this.editor.errors.compose_content}}
                        @readonly={{if this.isOwner false true}}
                        @onInput={{this.setComposeContent}}
                      />
                    {{/if}}
                  {{else}}
                    <FormField
                      @label="Compose ファイルのパス"
                      @hint="空なら compose.yaml などをリポジトリ直下から自動で探します。"
                      @error={{this.editor.errors.compose_path}}
                      data-test-field-group="compose_path"
                      as |field|
                    >
                      <input
                        id={{field.id}}
                        type="text"
                        class="mono"
                        spellcheck="false"
                        autocomplete="off"
                        placeholder="自動検出"
                        value={{this.editor.form.composePath}}
                        aria-describedby={{field.describedBy}}
                        aria-invalid={{field.invalid}}
                        data-test-field="compose_path"
                        {{on "input" (setValue this.editor.form "composePath")}}
                      />
                    </FormField>
                  {{/if}}
                </div>
              </div>
            </div>

            <div
              class="form-group"
              id="settings-environment"
              tabindex="-1"
              data-settings-section="environment"
              {{focusSection (this.focuses "environment")}}
            >
              <div>
                <h2
                  class="form-group-title"
                  id="settings-environment-title"
                >環境</h2>
                <p class="form-group-description">
                  取り違えないための目印です。メモリの優先度は次のデプロイから変わります。
                </p>
              </div>
              <div class="form-group-body">
                {{#unless this.isOwner}}
                  {{#unless this.readOnly}}
                    <RoleNote
                      @needed="owner"
                      @what="環境"
                      data-test-environment-owner-note
                    />
                  {{/unless}}
                {{/unless}}
                <fieldset class="option-group">
                  <legend class="visually-hidden">環境</legend>
                  <label class="option">
                    <input
                      type="radio"
                      name="environment"
                      value="staging"
                      checked={{isChecked
                        this.editor.form.environment
                        "staging"
                      }}
                      disabled={{if this.isOwner false true}}
                      data-test-environment-option="staging"
                      {{on "change" this.setEnvironment}}
                    />
                    <span class="option-body">
                      <span class="option-label">ステージング</span>
                      <span
                        class="option-hint"
                      >確認なしでデプロイします。メモリが足りないと先に止まります。</span>
                    </span>
                  </label>
                  <label class="option">
                    <input
                      type="radio"
                      name="environment"
                      value="production"
                      checked={{isChecked
                        this.editor.form.environment
                        "production"
                      }}
                      disabled={{if this.isOwner false true}}
                      data-test-environment-option="production"
                      {{on "change" this.setEnvironment}}
                    />
                    <span class="option-body">
                      <span class="option-label">本番</span>
                      <span class="option-hint">
                        デプロイの前に確認します。メモリを予約し、最後まで止まりません。
                      </span>
                    </span>
                  </label>
                </fieldset>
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
                    保存しました。Compose
                    と、環境による優先度の変更は、次のデプロイから反映されます。
                  </span>
                {{else if this.editor.nothingToSave}}
                  <span data-test-settings-unchanged>変更はありません。</span>
                {{else}}
                  このページの項目をまとめて保存します。Compose
                  と、環境による優先度の変更は、次のデプロイから反映されます。
                {{/if}}
              </p>
            </div>
          </fieldset>
        </form>
      </div>

      <EnvServicesSettings
        @editor={{this.envServicesEditor}}
        @services={{this.services}}
        @focus={{this.focuses "env-services"}}
      />

      <EnvSourceSettings
        @editor={{this.envSourceEditor}}
        @focus={{this.focuses "env-source"}}
      />

      <RegistryCredential
        id="settings-registry"
        tabindex="-1"
        data-settings-section="registry"
        @slug={{this.app.slug}}
        @canEdit={{this.canManage}}
        {{focusSection (this.focuses "registry")}}
      />
    </div>

    <UnsavedSettingsGuard
      @editors={{array this.editor this.envServicesEditor this.envSourceEditor}}
      @what="設定"
    />
    <SettingsConfirm @editor={{this.editor}} />
  </template>
}
