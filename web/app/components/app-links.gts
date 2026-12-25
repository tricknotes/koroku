import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { fn } from '@ember/helper';
import { LinkTo } from '@ember/routing';
import type Owner from '@ember/owner';
import AsyncView from './async-view';
import Banner from './banner';
import Button from './button';
import ConfirmDialog from './confirm-dialog';
import CopyButton from './copy-button';
import EnvironmentBadge from './environment-badge';
import ErrorMessage from './error-message';
import FormField from './form-field';
import Icon from './icon';
import RoleNote from './role-note';
import StatusIndicator from './status-indicator';
import type ApiService from 'koroku-console/services/api';
import type PollerService from 'koroku-console/services/poller';
import type AppContext from 'koroku-console/utils/app-context';
import { preventDefault, setValue } from 'koroku-console/utils/dom';
import { fieldErrors } from 'koroku-console/utils/errors';
import {
  LINK_NAME_PROBLEM,
  databaseServices,
  linkRefusals,
  linkState,
  validLinkName,
} from 'koroku-console/utils/links';
import Loadable from 'koroku-console/utils/loadable';
import { can } from 'koroku-console/utils/roles';
import type { App, AppLink, AppLinks } from 'koroku-console/utils/types';

/** The states follow deploys and stops of either app. */
const REFRESH_INTERVAL = 30000;

const FIELD_MESSAGES: Record<string, string> = {
  name: 'この名前のリンクはすでにあるか、名前として使えません。',
  app: 'このアプリにはつなげません。削除されたか、休止する設定になっています。',
  services: '稼働中のリリースにないサービスが含まれています。',
};

function urlOf(link: AppLink): string {
  return link.url ?? '';
}

function joined(services: string[]): string {
  return services.join('、');
}

interface Choice {
  slug: string;
  label: string;
  disabled: boolean;
}

interface Signature {
  Element: HTMLElement;
  Args: { context: AppContext };
}

/**
 * Links between apps (ARCHITECTURE 6.4), on the 公開 page: the names this
 * app reaches other apps by, and the apps that reach this one. Adding and
 * deleting take effect at once, outside the settings form.
 */
export default class AppLinksPanel extends Component<Signature> {
  @service declare api: ApiService;
  @service declare poller: PollerService;

  links = new Loadable<AppLinks>(() => this.api.listLinks(this.slug));
  /** What the form offers; read when it opens. */
  options = new Loadable<{ apps: App[]; services: string[] }>(() =>
    this.readOptions(),
  );

  @tracked adding = false;
  @tracked name = '';
  @tracked target = '';
  @tracked chosen: string[] = [];
  @tracked saving = false;
  @tracked formError: unknown = null;
  @tracked problems: Record<string, string> = {};

  @tracked deleting: AppLink | null = null;
  @tracked removing = false;
  @tracked error: unknown = null;
  @tracked notice = '';

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    void this.links.load();
    this.poller.every(this, REFRESH_INTERVAL, async () => {
      if (!this.saving && !this.removing)
        await this.links.load({ quiet: true });
    });
  }

  get app(): App {
    return this.args.context.app;
  }

  get slug(): string {
    return this.args.context.slug;
  }

  /** A link reaches into another app: the owner's decision. */
  get isOwner(): boolean {
    return can(this.app, 'owner');
  }

  private async readOptions(): Promise<{ apps: App[]; services: string[] }> {
    const [apps, running] = await Promise.all([
      this.api.listApps(),
      this.api.listServices(this.slug),
    ]);
    const services = new Set([
      this.app.web_service,
      ...running.map((s) => s.name),
    ]);
    return {
      apps: apps.filter((a) => a.slug !== this.slug),
      services: [...services],
    };
  }

  get choices(): Choice[] {
    return (this.options.value?.apps ?? []).map((a) => ({
      slug: a.slug,
      label:
        a.slug +
        (a.environment === 'production' ? '（本番）' : '') +
        (a.idle_sleep ? '（休止する設定のため選べません）' : ''),
      disabled: Boolean(a.idle_sleep),
    }));
  }

  get targetApp(): App | undefined {
    return this.options.value?.apps.find((a) => a.slug === this.target);
  }

  /** What the calling services will use, once both parts are known. */
  get url(): string {
    const target = this.targetApp;
    const name = this.name.trim();
    if (!target || !validLinkName(name)) return '';
    return `http://${name}:${target.web_port}`;
  }

  get crossesEnvironments(): boolean {
    const target = this.targetApp;
    return Boolean(target && target.environment !== this.app.environment);
  }

  get chosenDatabases(): string[] {
    const databases = databaseServices(this.app);
    return this.chosen.filter((name) => databases.has(name));
  }

  get refusals(): string[] {
    return linkRefusals(this.formError, this.name.trim());
  }

  /** An error that is about neither a field nor the two releases. */
  get otherError(): unknown {
    if (this.refusals.length || Object.keys(this.problems).length) return null;
    return this.formError;
  }

  isChosen = (name: string): boolean => this.chosen.includes(name);

  isTarget = (slug: string): boolean => this.target === slug;

  crosses = (link: AppLink): boolean =>
    link.app !== null && link.app.environment !== this.app.environment;

  toggle = (name: string, event: Event) => {
    const checked = (event.target as HTMLInputElement).checked;
    this.chosen = checked
      ? [...this.chosen, name]
      : this.chosen.filter((n) => n !== name);
  };

  startAdd = () => {
    this.name = '';
    this.target = '';
    this.chosen = [this.app.web_service];
    this.problems = {};
    this.formError = null;
    this.error = null;
    this.notice = '';
    this.adding = true;
    this.options.reset();
    void this.options.load();
  };

  cancelAdd = () => {
    if (!this.saving) this.adding = false;
  };

  add = async () => {
    if (this.saving) return;
    const name = this.name.trim();
    const problems: Record<string, string> = {};
    if (!this.target) problems['app'] = 'つなぐアプリを選んでください。';
    if (!validLinkName(name)) problems['name'] = LINK_NAME_PROBLEM;
    else if (this.links.value?.calls.some((l) => l.name === name)) {
      problems['name'] = 'この名前のリンクはすでにあります。';
    }
    if (!this.chosen.length) {
      problems['services'] = 'サービスを 1 つ以上選んでください。';
    }
    this.problems = problems;
    this.formError = null;
    if (Object.keys(problems).length) return;

    this.saving = true;
    try {
      this.links.set(
        await this.api.createLink(this.slug, {
          name,
          app: this.target,
          services: this.chosen,
        }),
      );
      this.adding = false;
      this.notice = `${this.target} に ${name} の名前でつなぎました。デプロイし直さずに使えます。`;
    } catch (error) {
      this.formError = error;
      const fields = fieldErrors(error);
      this.problems = Object.fromEntries(
        Object.keys(fields).map((f) => [f, FIELD_MESSAGES[f] ?? fields[f]!]),
      );
    } finally {
      this.saving = false;
    }
  };

  requestDelete = (link: AppLink) => {
    this.error = null;
    this.notice = '';
    this.deleting = link;
  };

  cancelDelete = () => {
    this.deleting = null;
  };

  confirmDelete = async () => {
    const link = this.deleting;
    if (!link) return;
    this.removing = true;
    try {
      this.links.set(await this.api.deleteLink(this.slug, link.id));
      this.notice = `リンク ${link.name} を削除しました。`;
    } catch (error) {
      this.error = error;
      await this.links.load({ quiet: true });
    } finally {
      this.removing = false;
      this.deleting = null;
    }
  };

  <template>
    <section
      class="pane app-links"
      aria-labelledby="app-links-title"
      data-test-app-links
      ...attributes
    >
      <div class="pane-header">
        <h2 class="pane-title" id="app-links-title">アプリ間リンク</h2>
        {{#if this.isOwner}}
          {{#if this.links.loaded}}
            {{#unless this.adding}}
              <Button
                data-test-link-add
                {{on "click" this.startAdd}}
              >リンクを追加…</Button>
            {{/unless}}
          {{/if}}
        {{/if}}
      </div>
      <p class="pane-description">
        同じホストのほかのアプリの公開サービスを、公開の URL
        を通さずに、決めた名前で呼べるようにします。追加と削除はすぐに反映されます。
      </p>

      {{#if this.links.stale}}
        <Banner @tone="warning" data-test-stale>
          最新の状態を取得できていません。表示は最後に取得できた内容です。
        </Banner>
      {{/if}}

      <div class="domain-feedback" aria-live="polite">
        {{#if this.notice}}
          <p class="domain-notice" data-test-link-notice>
            <Icon @name="info" />{{this.notice}}
          </p>
        {{/if}}
        <ErrorMessage @error={{this.error}} />
      </div>

      {{#if this.adding}}
        <form
          class="app-link-form"
          novalidate
          aria-label="リンクを追加"
          data-test-link-form
          {{on "submit" (preventDefault this.add)}}
        >
          <AsyncView
            @data={{this.options}}
            @errorTitle="アプリとサービスの一覧を取得できませんでした"
          >
            <:default as |options|>
              <div class="registry-fields">
                <FormField
                  @label="つなぐアプリ"
                  @hint="届くのは、このアプリの公開サービスだけです。"
                  @error={{this.problems.app}}
                  as |field|
                >
                  <select
                    id={{field.id}}
                    aria-describedby={{field.describedBy}}
                    aria-invalid={{field.invalid}}
                    data-test-link-target
                    {{on "change" (setValue this "target")}}
                  >
                    <option
                      value=""
                      selected={{this.isTarget ""}}
                    >選んでください</option>
                    {{#each this.choices key="slug" as |choice|}}
                      <option
                        value={{choice.slug}}
                        disabled={{choice.disabled}}
                        selected={{this.isTarget choice.slug}}
                      >{{choice.label}}</option>
                    {{/each}}
                  </select>
                </FormField>
                <FormField
                  @label="呼ぶときの名前"
                  @hint="{{this.slug}} の中だけで使う名前です。ステージングと本番で同じ名前にすると、設定を分けずに済みます。"
                  @error={{this.problems.name}}
                  as |field|
                >
                  <input
                    id={{field.id}}
                    type="text"
                    class="mono"
                    placeholder="logs"
                    spellcheck="false"
                    autocapitalize="off"
                    autocomplete="off"
                    value={{this.name}}
                    aria-describedby={{field.describedBy}}
                    aria-invalid={{field.invalid}}
                    data-test-link-name
                    {{on "input" (setValue this "name")}}
                  />
                </FormField>
              </div>

              <fieldset class="option-group" data-test-link-services>
                <legend>{{this.slug}} の、この名前を使うサービス</legend>
                {{#each options.services as |name|}}
                  <label class="option">
                    <input
                      type="checkbox"
                      checked={{this.isChosen name}}
                      data-test-link-service={{name}}
                      {{on "change" (fn this.toggle name)}}
                    />
                    <span class="option-body">
                      <span class="option-label mono">{{name}}</span>
                    </span>
                  </label>
                {{/each}}
                {{#if this.problems.services}}
                  <p class="field-error" data-test-field-error>
                    {{this.problems.services}}
                  </p>
                {{/if}}
              </fieldset>

              {{#if this.url}}
                <dl class="readout" data-test-link-preview>
                  <dt>URL</dt>
                  <dd class="mono">{{this.url}}</dd>
                </dl>
              {{/if}}

              <div class="app-link-warnings" aria-live="polite">
                {{#if this.chosenDatabases.length}}
                  <Banner @tone="warning" data-test-link-database>
                    <strong class="mono">{{joined
                        this.chosenDatabases
                      }}</strong>
                    はバックアップか復旧の対象の DB
                    です。選ぶと、つなぐアプリからこの DB
                    のポートへ届くようになります。
                  </Banner>
                {{/if}}
                {{#if this.crossesEnvironments}}
                  <Banner @tone="warning" data-test-link-environments>
                    {{#if @context.isProduction}}
                      本番のアプリからステージングのアプリにつなぎます。
                    {{else}}
                      ステージングのアプリから本番のアプリにつなぎます。
                    {{/if}}
                  </Banner>
                {{/if}}
              </div>
              <p class="registry-advice">
                つないだサービスどうしは、互いのすべてのポートに届きます（アクセスの保護も通りません）。リンクを使わないサービスと、つなぐアプリの
                DB などには届きません。
              </p>
            </:default>
          </AsyncView>

          <div aria-live="polite">
            <ErrorMessage @error={{this.otherError}} />
            {{#if this.refusals.length}}
              <ul class="form-problems" data-test-link-refusals>
                {{#each this.refusals as |line|}}
                  <li>{{line}}</li>
                {{/each}}
              </ul>
            {{/if}}
          </div>
          <div class="registry-form-actions">
            <Button
              @disabled={{this.saving}}
              data-test-link-cancel
              {{on "click" this.cancelAdd}}
            >キャンセル</Button>
            <Button
              @type="submit"
              @variant="primary"
              @busy={{this.saving}}
              @busyLabel="つないでいます…"
              data-test-link-save
            >追加</Button>
          </div>
        </form>
      {{/if}}

      <AsyncView
        @data={{this.links}}
        @errorTitle="リンクの一覧を取得できませんでした"
      >
        <:default as |links|>
          <ul
            class="row-list domain-items"
            aria-label="このアプリから呼ぶリンク"
          >
            {{#each links.calls key="id" as |link|}}
              <li class="domain-item" data-test-link={{link.name}}>
                <div class="domain-item-head app-link-head">
                  <div class="domain-item-name">
                    <span class="domain-hostname">{{link.url}}</span>
                    <CopyButton @text={{urlOf link}} @label="URL" />
                  </div>
                  <div class="domain-item-status">
                    {{#let (linkState link) as |state|}}
                      <StatusIndicator
                        @kind={{state.kind}}
                        @label={{state.label}}
                        data-test-link-state
                      />
                    {{/let}}
                  </div>
                  <div class="domain-item-actions">
                    {{#if this.isOwner}}
                      <Button
                        @size="small"
                        class="button-danger-outline"
                        aria-label="リンク {{link.name}} を削除"
                        data-test-link-delete
                        {{on "click" (fn this.requestDelete link)}}
                      >削除…</Button>
                    {{/if}}
                  </div>
                </div>
                <p class="app-link-detail">
                  <span class="mono">{{joined link.services}}</span>
                  <span aria-hidden="true">→</span>
                  <span class="visually-hidden">から</span>
                  {{#if link.app}}
                    <LinkTo
                      @route="app"
                      @model={{link.app.slug}}
                      data-test-link-app
                    >{{link.app.slug}}</LinkTo>
                    {{#if (this.crosses link)}}
                      <EnvironmentBadge @environment={{link.app.environment}} />
                    {{/if}}
                  {{else}}
                    <span data-test-link-hidden>ロールのない別のアプリ</span>
                  {{/if}}
                </p>
              </li>
            {{else}}
              <li class="domain-item domain-none" data-test-no-links>
                このアプリから呼ぶリンクはありません。
              </li>
            {{/each}}
          </ul>

          {{#if links.called_by.length}}
            <h3 class="app-links-incoming" id="app-links-incoming">
              このアプリを呼ぶアプリ
            </h3>
            <ul
              class="row-list domain-items"
              aria-labelledby="app-links-incoming"
            >
              {{#each links.called_by key="id" as |link|}}
                <li class="domain-item" data-test-link-from={{link.id}}>
                  <div class="domain-item-head app-link-head">
                    <div class="domain-item-name">
                      {{#if link.app}}
                        <LinkTo
                          @route="app"
                          @model={{link.app.slug}}
                          data-test-link-app
                        >{{link.app.slug}}</LinkTo>
                        {{#if (this.crosses link)}}
                          <EnvironmentBadge
                            @environment={{link.app.environment}}
                          />
                        {{/if}}
                        <span class="app-link-note">
                          <span class="mono">{{joined link.services}}</span>
                          から
                          <span class="mono">{{link.name}}</span>
                          の名前で
                        </span>
                      {{else}}
                        <span
                          data-test-link-hidden
                        >ロールのない別のアプリ</span>
                      {{/if}}
                    </div>
                    <div class="domain-item-status">
                      {{#let (linkState link) as |state|}}
                        <StatusIndicator
                          @kind={{state.kind}}
                          @label={{state.label}}
                          data-test-link-state
                        />
                      {{/let}}
                    </div>
                  </div>
                </li>
              {{/each}}
            </ul>
          {{/if}}
        </:default>
      </AsyncView>

      {{#unless this.isOwner}}
        <RoleNote @needed="owner" @what="リンク" />
      {{/unless}}
    </section>

    {{#if this.deleting}}
      <ConfirmDialog
        @title="リンクを削除しますか？"
        @confirmLabel="削除する"
        @danger={{true}}
        @busy={{this.removing}}
        @onConfirm={{this.confirmDelete}}
        @onCancel={{this.cancelDelete}}
      >
        <p>
          <strong class="mono">{{joined this.deleting.services}}</strong>
          から
          <strong class="mono">{{this.deleting.url}}</strong>
          にすぐに届かなくなります。以前のリリースに戻しても、リンクは戻りません。
        </p>
      </ConfirmDialog>
    {{/if}}
  </template>
}
