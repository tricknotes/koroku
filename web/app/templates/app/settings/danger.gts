import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import type RouterService from '@ember/routing/router-service';
import { pageTitle } from 'ember-page-title';
import Button from 'koroku-console/components/button';
import ConfirmDialog from 'koroku-console/components/confirm-dialog';
import ErrorMessage from 'koroku-console/components/error-message';
import Icon from 'koroku-console/components/icon';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import { setChecked } from 'koroku-console/utils/dom';
import { canDeleteApp } from 'koroku-console/utils/roles';
import type { App } from 'koroku-console/utils/types';

function joined(slugs: string[]): string {
  return [...new Set(slugs)].join('、');
}

interface Signature {
  Args: { model: AppContext };
}

/**
 * Deleting the app (ARCHITECTURE 9.1): a page of its own, away from the
 * buttons that save settings.
 */
export default class AppSettingsDangerTemplate extends Component<Signature> {
  @service declare api: ApiService;
  @service declare router: RouterService;

  @tracked confirmingDelete = false;
  @tracked deleteVolumes = false;
  @tracked deleting = false;
  @tracked deleteError: unknown = null;

  get app(): App {
    return this.args.model.app;
  }

  get canDelete(): boolean {
    return canDeleteApp(this.app);
  }

  /** The apps that reach this one over a link and lose it. */
  @tracked callers: string[] = [];

  private async loadCallers(): Promise<void> {
    this.callers = [];
    try {
      const { called_by } = await this.api.listLinks(this.app.slug);
      this.callers = called_by.map((l) => l.app?.slug ?? '別のアプリ');
    } catch {
      // The links are a side note here: deleting does not wait for them.
    }
  }

  requestDelete = () => {
    void this.loadCallers();
    this.deleteError = null;
    this.deleteVolumes = false;
    this.confirmingDelete = true;
  };

  cancelDelete = () => {
    this.confirmingDelete = false;
  };

  confirmDelete = async () => {
    this.deleting = true;
    try {
      await this.api.deleteApp(this.app.slug, {
        volumes: this.deleteVolumes || Boolean(this.app.review),
      });
      this.router.transitionTo('index');
    } catch (error) {
      this.deleteError = error;
      this.confirmingDelete = false;
    } finally {
      this.deleting = false;
    }
  };

  <template>
    {{pageTitle "危険な操作"}}
    <div class="settings-page" data-test-settings-danger>
      {{#if this.canDelete}}
        <section
          class="danger-zone"
          id="settings-danger"
          aria-labelledby="danger-title"
          data-test-danger-zone
        >
          <h2 class="danger-zone-title" id="danger-title">
            <Icon @name="warning" />
            危険な操作
          </h2>

          <div class="pane-notices" aria-live="polite">
            <ErrorMessage @error={{this.deleteError}} />
          </div>

          <ul class="action-rows">
            <li class="action-row">
              <div class="action-row-text">
                <p class="action-row-title">アプリを削除</p>
                <p class="action-row-description">
                  コンテナを止め、アプリとその設定、デプロイの履歴を削除します。元に戻せません。
                </p>
              </div>
              <Button
                @variant="danger"
                data-test-delete
                {{on "click" this.requestDelete}}
              >削除…</Button>
            </li>
          </ul>
        </section>
      {{/if}}
      {{#unless this.canDelete}}
        <p class="role-note" data-test-role-note="owner">
          アプリを削除できるのはオーナーだけです。
        </p>
      {{/unless}}
    </div>

    {{#if this.confirmingDelete}}
      <ConfirmDialog
        @title={{if
          @model.isProduction
          "本番アプリを削除しますか？"
          "アプリを削除しますか？"
        }}
        @confirmLabel="削除する"
        @danger={{true}}
        @requireText={{this.app.slug}}
        @busy={{this.deleting}}
        @onConfirm={{this.confirmDelete}}
        @onCancel={{this.cancelDelete}}
      >
        <p>
          {{if @model.isProduction "本番アプリ" "アプリ"}}
          <strong>{{this.app.slug}}</strong>
          を削除します。元に戻せません。
        </p>
        {{#if this.callers.length}}
          <p data-test-delete-callers>
            <strong>{{joined this.callers}}</strong>
            がアプリ間リンクでこのアプリを呼んでいます。削除すると届かなくなります。
          </p>
        {{/if}}
        {{#if this.app.review}}
          <p data-test-delete-review>
            レビューアプリなので、volume
            も削除します（データは親アプリの写しです）。
          </p>
        {{else}}
          <label class="option dialog-option">
            <input
              type="checkbox"
              checked={{this.deleteVolumes}}
              disabled={{this.deleting}}
              data-test-delete-volumes
              {{on "change" (setChecked this "deleteVolumes")}}
            />
            <span class="option-body">
              <span class="option-label">volume も削除する</span>
              <span class="option-hint">
                DB やアップロードファイルなど、アプリのデータが消えます。
              </span>
            </span>
          </label>
          <p aria-live="polite">
            {{#if this.deleteVolumes}}
              <strong data-test-delete-volumes-warning>
                volume も削除します。データは残りません。
              </strong>
            {{else}}
              volume は残します。同じ名前でアプリを作り直すと、残した volume
              がそのまま使われます。
            {{/if}}
          </p>
        {{/if}}
        <p data-test-delete-leftovers>
          ログとバックアップはこの名前で残り、同じ名前で作ったアプリのものになります。
        </p>
      </ConfirmDialog>
    {{/if}}
  </template>
}
