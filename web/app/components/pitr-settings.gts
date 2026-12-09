import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import type Owner from '@ember/owner';
import focusSection from 'koroku-console/modifiers/focus-section';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import { inputValue, preventDefault } from 'koroku-console/utils/dom';
import { fieldErrors } from 'koroku-console/utils/errors';
import { can } from 'koroku-console/utils/roles';
import type { App } from 'koroku-console/utils/types';
import Button from './button';
import ConfirmDialog from './confirm-dialog';
import ErrorMessage from './error-message';
import FormField from './form-field';
import Icon from './icon';
import RoleNote from './role-note';

interface Signature {
  Args: {
    model: AppContext;
    /** Led here by a link (`?section=pitr`): in view and focused. */
    focus: boolean;
  };
}

/**
 * The PostgreSQL service whose WAL is archived for point-in-time recovery
 * (ARCHITECTURE 10.9), on the backup settings page. A production app asks
 * first: its database restarts.
 */
export default class PitrSettings extends Component<Signature> {
  @service declare api: ApiService;

  @tracked serviceName: string;
  @tracked confirming = false;
  @tracked saving = false;
  @tracked saved = false;
  @tracked saveError: unknown = null;
  @tracked errors: Record<string, string> = {};

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.serviceName = this.app.pitr_service ?? '';
  }

  get slug(): string {
    return this.args.model.slug;
  }

  get app(): App {
    return this.args.model.app;
  }

  /** A backend that knows point-in-time recovery reports the field. */
  get available(): boolean {
    return this.app.pitr_service !== undefined;
  }

  get readOnly(): boolean {
    return !can(this.app, 'manage');
  }

  get saved_service(): string {
    return this.app.pitr_service ?? '';
  }

  get changed(): boolean {
    return this.serviceName.trim() !== this.saved_service;
  }

  get turningOff(): boolean {
    return this.serviceName.trim() === '' && this.saved_service !== '';
  }

  setService = (event: Event) => {
    this.serviceName = inputValue(event);
    this.saved = false;
  };

  requestSave = () => {
    this.saveError = null;
    if (!this.changed) {
      this.saved = true;
      return;
    }
    if (this.args.model.isProduction) {
      this.confirming = true;
      return;
    }
    void this.save();
  };

  cancel = () => {
    this.confirming = false;
  };

  save = async () => {
    this.saving = true;
    this.errors = {};
    try {
      const app = await this.api.updateApp(this.slug, {
        pitr_service: this.serviceName.trim(),
      });
      this.args.model.set(app);
      this.serviceName = app.pitr_service ?? '';
      this.saved = true;
    } catch (error) {
      this.saveError = error;
      this.errors = fieldErrors(error);
    } finally {
      this.saving = false;
      this.confirming = false;
    }
  };

  <template>
    {{#if this.available}}
      <section
        class="pane"
        id="settings-pitr"
        tabindex="-1"
        aria-labelledby="pitr-settings-title"
        data-settings-section="pitr"
        data-test-pitr-settings
        {{focusSection @focus}}
      >
        <div class="pane-header">
          <h2
            class="pane-title"
            id="pitr-settings-title"
          >時点指定の復旧（PostgreSQL）</h2>
        </div>
        <p class="pane-description">
          PostgreSQL の WAL を退避して、DB を過去 7
          日のうちの指定した時刻に戻せるようにします。データディレクトリは named
          volume に置き、PostgreSQL 14
          以上が要ります。戻す操作はバックアップタブで行います。
        </p>
        {{#if this.readOnly}}
          <RoleNote @needed="manage" @what="時点指定の復旧の設定" />
        {{/if}}
        <form
          class="pitr-settings"
          novalidate
          data-test-pitr-form
          {{on "submit" (preventDefault this.requestSave)}}
        >
          <fieldset class="role-fieldset" disabled={{this.readOnly}}>
            <FormField
              @label="PostgreSQL のサービス"
              @hint="Compose ファイルのサービス名です。空にすると使いません。設定は次のデプロイから効きます。"
              @error={{this.errors.pitr_service}}
              data-test-field-group="pitr_service"
              as |field|
            >
              <input
                id={{field.id}}
                type="text"
                spellcheck="false"
                autocomplete="off"
                placeholder="db"
                value={{this.serviceName}}
                aria-describedby={{field.describedBy}}
                aria-invalid={{field.invalid}}
                data-test-field="pitr_service"
                {{on "input" this.setService}}
              />
            </FormField>
            <div aria-live="polite">
              <ErrorMessage @error={{this.saveError}} />
            </div>
            <div class="form-footer">
              <Button
                @type="submit"
                @variant="primary"
                @busy={{this.saving}}
                @busyLabel="保存中…"
                data-test-pitr-save
              >保存</Button>
              <p class="form-status" aria-live="polite">
                {{#if this.saved}}
                  <span class="form-saved" data-test-pitr-saved>
                    <Icon @name="check" />
                    保存しました。
                  </span>
                {{/if}}
              </p>
            </div>
          </fieldset>
        </form>
      </section>

      {{#if this.confirming}}
        <ConfirmDialog
          @title={{if
            this.turningOff
            "時点指定の復旧をやめますか？"
            "時点指定の復旧を使いますか？"
          }}
          @confirmLabel={{if this.turningOff "やめる" "使う"}}
          @busy={{this.saving}}
          @onConfirm={{this.save}}
          @onCancel={{this.cancel}}
        >
          {{#if this.turningOff}}
            <p>
              本番アプリ
              <strong>{{this.slug}}</strong>
              の
              <strong>{{this.saved_service}}</strong>
              の WAL の退避をやめます。設定を戻すため、DB をすぐに 1
              回再起動し、数秒止まります。退避済みのバックアップは、期限まで残ります。
            </p>
          {{else}}
            <p>
              本番アプリ
              <strong>{{this.slug}}</strong>
              の
              <strong>{{this.serviceName}}</strong>
              の WAL を退避します。次のデプロイの後に、DB の設定を書いて 1
              回再起動するので、DB が数秒止まります。
            </p>
          {{/if}}
        </ConfirmDialog>
      {{/if}}
    {{/if}}
  </template>
}
