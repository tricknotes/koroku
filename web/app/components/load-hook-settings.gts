import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import type Owner from '@ember/owner';
import focusSection from 'koroku-console/modifiers/focus-section';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import {
  CopySettingsForm,
  findPreset,
  HOOK_PRESETS,
} from 'koroku-console/utils/db-copy';
import { inputValue, preventDefault, setValue } from 'koroku-console/utils/dom';
import { fieldErrors } from 'koroku-console/utils/errors';
import { can } from 'koroku-console/utils/roles';
import type { App } from 'koroku-console/utils/types';
import Button from './button';
import ErrorMessage from './error-message';
import FormField from './form-field';
import Icon from './icon';
import RoleNote from './role-note';

interface Signature {
  Args: {
    model: AppContext;
    /** The section a link led to (`?section=`), or ''. */
    section: string;
  };
}

/**
 * How a dump goes into the app's database (ARCHITECTURE 10.6, 10.8): the
 * load hook, used both to restore the app's own dumps and to copy another
 * app's data in, and the command run after a copy (staging apps only:
 * production apps are never copied into).
 */
export default class LoadHookSettings extends Component<Signature> {
  @service declare api: ApiService;

  @tracked form: CopySettingsForm;
  @tracked saving = false;
  @tracked saved = false;
  @tracked saveError: unknown = null;
  @tracked errors: Record<string, string> = {};

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.form = new CopySettingsForm(this.app);
  }

  get slug(): string {
    return this.args.model.slug;
  }

  get app(): App {
    return this.args.model.app;
  }

  get readOnly(): boolean {
    return !can(this.app, 'manage');
  }

  get isProduction(): boolean {
    return this.args.model.isProduction;
  }

  focuses = (id: string): boolean => this.args.section === id;

  applyPreset = (event: Event) => {
    const preset = findPreset(inputValue(event));
    if (preset) this.form.applyPreset(preset);
    (event.target as HTMLSelectElement).value = '';
    this.saved = false;
  };

  touch = () => {
    this.saved = false;
  };

  save = async () => {
    this.saved = false;
    this.saveError = null;
    this.errors = this.form.validate();
    if (Object.keys(this.errors).length > 0) return;
    const patch = this.form.patch(this.app);
    if (Object.keys(patch).length === 0) {
      this.saved = true;
      return;
    }
    this.saving = true;
    try {
      const app = await this.api.updateApp(this.slug, patch);
      this.args.model.set(app);
      this.form = new CopySettingsForm(app);
      this.saved = true;
    } catch (error) {
      this.saveError = error;
      this.errors = fieldErrors(error);
    } finally {
      this.saving = false;
    }
  };

  <template>
    {{#if this.form.available}}
      <section
        class="pane"
        aria-labelledby="load-hook-settings-title"
        data-test-load-hook-settings
      >
        <div class="pane-header">
          <h2 class="pane-title" id="load-hook-settings-title">DB への流し込み</h2>
        </div>
        {{#if this.readOnly}}
          <RoleNote @needed="manage" @what="流し込みの設定の変更" />
        {{/if}}
        <form
          novalidate
          aria-labelledby="load-hook-settings-title"
          data-test-copy-settings
          {{on "submit" (preventDefault this.save)}}
          {{on "input" this.touch}}
        >
          <fieldset class="role-fieldset" disabled={{this.readOnly}}>
            <div
              class="form-group"
              id="settings-load-hook"
              tabindex="-1"
              data-settings-section="load-hook"
              {{focusSection (this.focuses "load-hook")}}
            >
              <div>
                <h3 class="form-group-title">ロードフック</h3>
                <p class="form-group-description">
                  指定したサービスのコンテナでコマンドを実行し、標準入力からダンプを読ませます。ダンプから戻すときと、本番のデータをコピーするときに使います。ダンプフックと同じ種類の
                  DB にしてください。
                </p>
              </div>
              <div class="form-group-body">
                <FormField @label="種類から入力" as |field|>
                  <select
                    id={{field.id}}
                    data-test-load-preset
                    {{on "change" this.applyPreset}}
                  >
                    <option value="">選択すると下の欄を埋めます</option>
                    {{#each HOOK_PRESETS key="id" as |preset|}}
                      <option value={{preset.id}}>{{preset.label}}</option>
                    {{/each}}
                  </select>
                </FormField>
                <div class="form-grid">
                  <FormField
                    @label="サービス"
                    @error={{this.errors.load_hook_service}}
                    data-test-field-group="load_hook_service"
                    as |field|
                  >
                    <input
                      id={{field.id}}
                      type="text"
                      spellcheck="false"
                      autocomplete="off"
                      placeholder="db"
                      value={{this.form.loadHookService}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-field="load_hook_service"
                      {{on "input" (setValue this.form "loadHookService")}}
                    />
                  </FormField>
                  <FormField
                    class="field-wide"
                    @label="コマンド"
                    @error={{this.errors.load_hook_command}}
                    data-test-field-group="load_hook_command"
                    as |field|
                  >
                    <input
                      id={{field.id}}
                      type="text"
                      class="mono"
                      spellcheck="false"
                      autocomplete="off"
                      placeholder="pg_restore --clean --if-exists --no-owner -d app"
                      value={{this.form.loadHookCommand}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-field="load_hook_command"
                      {{on "input" (setValue this.form "loadHookCommand")}}
                    />
                  </FormField>
                </div>
              </div>
            </div>

            {{#unless this.isProduction}}
              <div
                class="form-group"
                id="settings-post-load"
                tabindex="-1"
                data-settings-section="post-load"
                {{focusSection (this.focuses "post-load")}}
              >
                <div>
                  <h3 class="form-group-title">コピー後のコマンド</h3>
                  <p class="form-group-description">
                    流し込んだあと、止めたサービスを起動する前に実行します。個人情報を消すのに使います。止めたサービスでは
                    1
                    回限りのコンテナで実行します。使わないときは両方を空にします。
                  </p>
                </div>
                <div class="form-group-body">
                  <div class="form-grid">
                    <FormField
                      @label="サービス"
                      @error={{this.errors.post_load_service}}
                      data-test-field-group="post_load_service"
                      as |field|
                    >
                      <input
                        id={{field.id}}
                        type="text"
                        spellcheck="false"
                        autocomplete="off"
                        placeholder="web"
                        value={{this.form.postLoadService}}
                        aria-describedby={{field.describedBy}}
                        aria-invalid={{field.invalid}}
                        data-test-field="post_load_service"
                        {{on "input" (setValue this.form "postLoadService")}}
                      />
                    </FormField>
                    <FormField
                      class="field-wide"
                      @label="コマンド"
                      @error={{this.errors.post_load_command}}
                      data-test-field-group="post_load_command"
                      as |field|
                    >
                      <input
                        id={{field.id}}
                        type="text"
                        class="mono"
                        spellcheck="false"
                        autocomplete="off"
                        placeholder="bin/rails db:anonymize"
                        value={{this.form.postLoadCommand}}
                        aria-describedby={{field.describedBy}}
                        aria-invalid={{field.invalid}}
                        data-test-field="post_load_command"
                        {{on "input" (setValue this.form "postLoadCommand")}}
                      />
                    </FormField>
                  </div>
                </div>
              </div>

            {{/unless}}

            <div aria-live="polite">
              <ErrorMessage @error={{this.saveError}} />
            </div>
            <div class="form-footer">
              <Button
                @type="submit"
                @variant="primary"
                @busy={{this.saving}}
                @busyLabel="保存中…"
                data-test-copy-settings-save
              >保存</Button>
              <p class="form-status" aria-live="polite">
                {{#if this.saved}}
                  <span class="form-saved" data-test-copy-settings-saved>
                    <Icon @name="check" />
                    保存しました。
                  </span>
                {{/if}}
              </p>
            </div>
          </fieldset>
        </form>
      </section>
    {{/if}}
  </template>
}
