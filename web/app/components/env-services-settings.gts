import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { on } from '@ember/modifier';
import { fn } from '@ember/helper';
import Button from 'koroku-console/components/button';
import ErrorMessage from 'koroku-console/components/error-message';
import FormField from 'koroku-console/components/form-field';
import Icon from 'koroku-console/components/icon';
import RoleNote from 'koroku-console/components/role-note';
import focusSection from 'koroku-console/modifiers/focus-section';
import {
  inputChecked,
  inputValue,
  preventDefault,
} from 'koroku-console/utils/dom';
import { envServiceChoices } from 'koroku-console/utils/env-services';
import type { EnvServiceChoice } from 'koroku-console/utils/env-services';
import type Loadable from 'koroku-console/utils/loadable';
import { can } from 'koroku-console/utils/roles';
import type SettingsEditor from 'koroku-console/utils/settings-editor';
import { ENV_SERVICES_FIELDS } from 'koroku-console/utils/settings-editor';
import type { ServiceStatus } from 'koroku-console/utils/types';

const KNOWN_FIELDS = new Set<string>(ENV_SERVICES_FIELDS);

const VAR_EXAMPLE = '${DB_PASSWORD}';

interface Signature {
  Element: HTMLElement;
  Args: {
    editor: SettingsEditor;
    /** The app's services; it may not have run yet, or fail to answer. */
    services: Loadable<ServiceStatus[]>;
    /** Led here by a link (`?section=env-services`). */
    focus: boolean;
  };
}

/**
 * Which services receive the app's variables (ARCHITECTURE 6): all of them,
 * less the ones unchecked here. Applies from the next deployment.
 */
export default class EnvServicesSettings extends Component<Signature> {
  /** Names typed in, kept on the list while the form is open. */
  @tracked added: string[] = [];
  @tracked name = '';

  get editor(): SettingsEditor {
    return this.args.editor;
  }

  get readOnly(): boolean {
    return !can(this.editor.app, 'manage');
  }

  get choices(): EnvServiceChoice[] {
    return envServiceChoices({
      running: this.args.services.value?.map((s) => s.name) ?? null,
      excluded: this.editor.form.envExcludedServices,
      also: [...(this.editor.app.env_excluded_services ?? []), ...this.added],
    });
  }

  get otherErrors(): string[] {
    return this.editor.otherErrors(KNOWN_FIELDS);
  }

  toggle = (name: string, event: Event) => {
    this.editor.form.setReceivesEnv(name, inputChecked(event));
    this.editor.touch();
  };

  setName = (event: Event) => {
    this.name = inputValue(event);
  };

  excludeTyped = () => {
    const name = this.name.trim();
    if (!name) return;
    if (!this.added.includes(name)) this.added = [...this.added, name];
    this.editor.form.setReceivesEnv(name, false);
    this.name = '';
    this.editor.touch();
  };

  /** Enter in the name field adds the name instead of saving the form. */
  excludeOnEnter = (event: KeyboardEvent) => {
    if (event.key !== 'Enter' || event.isComposing) return;
    event.preventDefault();
    this.excludeTyped();
  };

  save = async () => {
    if (await this.editor.save()) this.added = [];
  };

  <template>
    <section
      class="pane env-services"
      id="settings-env-services"
      tabindex="-1"
      data-settings-section="env-services"
      aria-labelledby="env-services-title"
      data-test-env-services
      {{focusSection @focus}}
      ...attributes
    >
      <header class="pane-header">
        <h2
          class="pane-title"
          id="env-services-title"
        >環境変数を渡すサービス</h2>
      </header>
      <p class="pane-description">
        環境変数タブの変数は、すべてのサービスに渡します。DB
        のように変数が要らないサービスは、チェックを外すと渡しません。渡さないサービスは、関係のない変数を変えてもデプロイで作り直されません。
      </p>
      {{#if this.readOnly}}
        <RoleNote @needed="manage" @what="渡すサービスの変更" />
      {{/if}}

      <form
        class="env-services-form"
        novalidate
        aria-label="環境変数を渡すサービス"
        data-test-env-services-form
        {{on "submit" (preventDefault this.save)}}
        {{on "input" @editor.touch}}
      >
        <fieldset class="role-fieldset" disabled={{this.readOnly}}>
          {{#if this.choices.length}}
            <fieldset class="option-group">
              <legend class="field-label">変数を渡すサービス</legend>
              {{#each this.choices key="name" as |choice|}}
                <label class="option" data-test-env-service={{choice.name}}>
                  <input
                    type="checkbox"
                    checked={{choice.receives}}
                    data-test-env-service-receives
                    {{on "change" (fn this.toggle choice.name)}}
                  />
                  <span class="option-body">
                    <span class="option-label mono">{{choice.name}}</span>
                    <span class="option-hint" data-test-env-service-hint>
                      {{#if choice.receives}}
                        すべての変数を渡します
                      {{else}}
                        渡しません。Compose に書いた値だけが入ります
                      {{/if}}
                      {{~#if choice.unknown~}}
                        （この名前のサービスは、いまはありません）
                      {{/if}}
                    </span>
                  </span>
                </label>
              {{/each}}
            </fieldset>
          {{else if @services.loading}}
            <p class="muted" data-test-env-services-loading>
              サービスを読み込んでいます…
            </p>
          {{else if @services.error}}
            <p class="muted" data-test-env-services-error>
              サービスの一覧を取得できませんでした。名前を入力して外せます。
            </p>
          {{else}}
            <p class="muted" data-test-env-services-none>
              デプロイすると、サービスがここに並びます。
            </p>
          {{/if}}

          {{#unless this.readOnly}}
            <FormField
              @label="一覧にないサービスを名前で外す"
              @hint="Compose のサービス名です。最初のデプロイの前にも外しておけます。"
              @error={{@editor.errors.env_excluded_services}}
              data-test-field-group="env_excluded_services"
              as |field|
            >
              <div class="inline-add">
                <input
                  id={{field.id}}
                  type="text"
                  class="mono"
                  spellcheck="false"
                  autocapitalize="off"
                  autocomplete="off"
                  placeholder="db"
                  value={{this.name}}
                  aria-describedby={{field.describedBy}}
                  aria-invalid={{field.invalid}}
                  data-test-env-service-name
                  {{on "input" this.setName}}
                  {{on "keydown" this.excludeOnEnter}}
                />
                <Button
                  data-test-env-service-add
                  {{on "click" this.excludeTyped}}
                >渡さない</Button>
              </div>
            </FormField>
          {{/unless}}

          <div class="env-services-notes" data-test-env-services-notes>
            <p class="field-hint">
              渡さないサービスにも、Compose の
              <code>environment</code>
              などに
              <code>{{VAR_EXAMPLE}}</code>
              のように書いた値は届きます。Compose
              に書かず、環境変数タブの変数だけで動いているサービスは、外す前に
              Compose に書き足してください。
            </p>
            <p class="field-hint">
              ダンプフックやタスクのコマンドも、そのサービスのコンテナに届いた変数だけを読めます。
            </p>
          </div>

          <div aria-live="polite">
            <ErrorMessage @error={{@editor.error}} />
            {{#if this.otherErrors.length}}
              <ul class="form-problems" data-test-other-errors>
                {{#each this.otherErrors as |line|}}
                  <li>{{line}}</li>
                {{/each}}
              </ul>
            {{/if}}
          </div>

          {{#unless this.readOnly}}
            <div class="form-footer section-footer">
              <Button
                @type="submit"
                @variant="primary"
                @busy={{@editor.saving}}
                @busyLabel="保存中…"
                data-test-env-services-save
              >保存</Button>
              <p class="form-status" aria-live="polite">
                {{#if @editor.saved}}
                  <span class="form-saved" data-test-env-services-saved>
                    <Icon @name="check" />
                    保存しました。次のデプロイから反映されます。
                  </span>
                {{else if @editor.nothingToSave}}
                  <span
                    data-test-env-services-unchanged
                  >変更はありません。</span>
                {{else}}
                  次のデプロイから反映されます。切り替えたサービスは、そのデプロイで
                  1 度作り直されます。
                {{/if}}
              </p>
            </div>
          {{/unless}}
        </fieldset>
      </form>
    </section>
  </template>
}
