import Component from '@glimmer/component';
import { on } from '@ember/modifier';
import { fn } from '@ember/helper';
import type AppContext from 'koroku-console/utils/app-context';
import { formatBytes } from 'koroku-console/utils/format';
import {
  checkLabel,
  drillIntervalLabel,
  drillKindLabel,
  drillStatusKind,
  drillStatusLabel,
  drillStatusQuiet,
  formatMs,
  latestFinishedDrill,
  reasonText,
  suggestsLoadHook,
  targetStatusLabel,
  DEFAULT_DRILL_DAYS,
} from 'koroku-console/utils/restore-drill';
import type RestoreDrillRunner from 'koroku-console/utils/restore-drill-runner';
import { can } from 'koroku-console/utils/roles';
import type { StatusKind } from 'koroku-console/utils/status';
import type {
  App,
  RestoreDrill,
  RestoreDrillTarget,
} from 'koroku-console/utils/types';
import Badge from './badge';
import Banner from './banner';
import Button from './button';
import EmptyState from './empty-state';
import ErrorMessage from './error-message';
import RelativeTime from './relative-time';
import RestoreDrillLog from './restore-drill-log';
import RoleNote from './role-note';
import RowList from './row-list';
import SettingsLink from './settings-link';
import StatusIndicator from './status-indicator';
import TimeUntil from './time-until';

const TRIGGERS: Record<RestoreDrill['trigger'], string> = {
  scheduled: '定期',
  manual: '手動',
};

function triggerLabel(drill: RestoreDrill): string {
  return TRIGGERS[drill.trigger] ?? drill.trigger;
}

function shortId(id: string | undefined): string {
  return (id ?? '').slice(0, 8);
}

/** The kind of the target's outcome, in the five states. */
function targetKind(target: RestoreDrillTarget): StatusKind {
  return drillStatusKind(target);
}

function duration(target: RestoreDrillTarget): string {
  return formatMs(target.duration_ms) || '—';
}

/** `200.0 MB（1,234 ファイル）`; `—` when nothing was written or read. */
function size(target: RestoreDrillTarget): string {
  const bytes = target.bytes > 0 ? formatBytes(target.bytes) : '';
  if (!bytes) return '—';
  return target.files > 0
    ? `${bytes}（${target.files.toLocaleString('ja-JP')} ファイル）`
    : bytes;
}

function drillDuration(drill: RestoreDrill): string {
  if (!drill.finished_at) return '—';
  const ms = Date.parse(drill.finished_at) - Date.parse(drill.started_at);
  return formatMs(ms) || '—';
}

/** `uploads、db`: what a drill took on. */
function scope(drill: RestoreDrill): string {
  return drill.targets.map((target) => target.target).join('、') || '—';
}

function isRunning(drill: RestoreDrill): boolean {
  return drill.status === 'running';
}

/** `{{#each (single x) key="id"}}` re-creates its block when x changes. */
function single<T>(item: T): T[] {
  return [item];
}

interface Signature {
  Args: {
    model: AppContext;
    runner: RestoreDrillRunner;
  };
}

/**
 * Restore drills of the app (ARCHITECTURE 10.12): how often they run, the
 * result of the latest one per target, the history with each drill's log,
 * and starting one now. The interval is set on the backup settings page;
 * a drill of one snapshot is started from the snapshot list.
 */
export default class RestoreDrillPanel extends Component<Signature> {
  get app(): App {
    return this.args.model.app;
  }

  get slug(): string {
    return this.args.model.slug;
  }

  get runner(): RestoreDrillRunner {
    return this.args.runner;
  }

  get canManage(): boolean {
    return can(this.app, 'manage');
  }

  get days(): number {
    return (
      this.runner.list.value?.days ??
      this.app.restore_drill_days ??
      DEFAULT_DRILL_DAYS
    );
  }

  get intervalText(): string {
    return drillIntervalLabel(this.days);
  }

  get scheduled(): boolean {
    return this.days > 0;
  }

  get overdueDays(): number {
    return this.days * 2;
  }

  get latest(): RestoreDrill | null {
    return latestFinishedDrill(this.runner.drills);
  }

  get shown(): RestoreDrill | null {
    return this.runner.shown;
  }

  /** The drill shown is not the newest: say which one it is. */
  get shownIsOlder(): boolean {
    const first = this.runner.drills[0];
    return Boolean(this.shown && first && this.shown.id !== first.id);
  }

  get noDrills(): boolean {
    return this.runner.list.loaded && this.runner.drills.length === 0;
  }

  get configured(): boolean {
    return this.runner.list.value?.configured ?? true;
  }

  isShown = (drill: RestoreDrill): boolean => this.shown?.id === drill.id;

  runNow = () => this.runner.start();

  open = (drill: RestoreDrill) => this.runner.open(drill);

  toggleLog = () => this.runner.toggleLog();

  /** The log ended: the list has the drill's final status and results. */
  logEnded = () => this.runner.list.load({ quiet: true });

  <template>
    <section
      class="pane restore-drill"
      aria-labelledby="restore-drill-title"
      data-test-restore-drill
    >
      <div class="pane-header">
        <h2 class="pane-title" id="restore-drill-title">リストアの訓練</h2>
        <div class="tab-section-actions">
          <SettingsLink
            @app={{this.app}}
            @route="app.settings.backups"
            @section="backup"
          />
        </div>
      </div>
      <p class="backup-note">
        最新のスナップショットを、本番から切り離した使い捨ての場所へ実際に戻して、バックアップから戻せることを確かめます。volume
        は作業用のディレクトリに書き出して中身を検証し、ダンプはネットワークから切り離した使い捨てのコンテナへロードフックで流し込みます。本番のデータやコンテナには触れません。
      </p>

      <div aria-live="polite">
        {{#if this.runner.list.value.overdue}}
          <Banner
            @tone="warning"
            @title="定期の訓練が {{this.overdueDays}} 日以上終わっていません"
            data-test-drill-overdue
          >
            定期の訓練の間隔は「{{this.intervalText}}」です。バックアップのほかの処理が長引いていないか、下の履歴と合わせて確かめてください。
          </Banner>
        {{/if}}
        <ErrorMessage @error={{this.runner.startError}} />
      </div>

      {{#if this.runner.list.value}}
        {{#if this.configured}}
          <div class="box backup-summary drill-summary" data-test-drill-summary>
            <dl class="facts">
              <div class="fact">
                <dt>定期の訓練</dt>
                <dd data-test-drill-schedule>{{this.intervalText}}</dd>
              </div>
              <div class="fact">
                <dt>次回</dt>
                <dd data-test-drill-next>
                  {{#if this.runner.list.value.next_at}}
                    <TimeUntil @time={{this.runner.list.value.next_at}} />
                  {{else}}
                    <span class="fact-none">—</span>
                  {{/if}}
                </dd>
              </div>
              <div class="fact">
                <dt>直近の結果</dt>
                <dd data-test-drill-latest>
                  {{#if this.latest}}
                    <StatusIndicator
                      @kind={{drillStatusKind this.latest}}
                      @label={{drillStatusLabel this.latest}}
                      @quiet={{drillStatusQuiet this.latest}}
                    />
                    <RelativeTime @time={{this.latest.started_at}} />
                  {{else}}
                    <span class="fact-none">まだありません</span>
                  {{/if}}
                </dd>
              </div>
            </dl>
            {{#if this.canManage}}
              <Button
                @busy={{if this.runner.running true false}}
                @busyLabel="訓練中…"
                @disabled={{this.runner.starting}}
                data-test-drill-run
                {{on "click" this.runNow}}
              >いま試す</Button>
            {{/if}}
          </div>
          {{#unless this.scheduled}}
            <p class="muted drill-off" data-test-drill-off>
              定期の訓練はしない設定です。戻せることは「いま試す」で確かめられます。
            </p>
          {{/unless}}
        {{else}}
          <p class="muted" data-test-drill-unconfigured>
            バックアップが設定されていないため、訓練はできません。
          </p>
        {{/if}}
      {{else if this.runner.list.error}}
        <ErrorMessage @error={{this.runner.list.error}} />
      {{/if}}

      {{#unless this.canManage}}
        <RoleNote @needed="manage" @what="訓練を始める操作" />
      {{/unless}}

      {{#if this.shown}}
        <h3 class="subsection-title" data-test-drill-result-title>
          {{#if this.shownIsOlder}}
            訓練 #{{this.shown.id}}
            の結果
          {{else if (isRunning this.shown)}}
            実行中の訓練
          {{else}}
            直近の結果
          {{/if}}
        </h3>
        <p class="drill-meta" data-test-drill-meta>
          <StatusIndicator
            @kind={{drillStatusKind this.shown}}
            @label={{drillStatusLabel this.shown}}
            @quiet={{drillStatusQuiet this.shown}}
          />
          <span>{{triggerLabel this.shown}}・開始
            <RelativeTime @time={{this.shown.started_at}} /></span>
          {{#if this.shown.actor}}
            <span>実行: {{this.shown.actor.login}}</span>
          {{/if}}
        </p>

        {{#if this.shown.error}}
          <Banner
            @tone="error"
            @title="訓練が、戻す前に失敗しました"
            data-test-drill-error
          >
            <span class="deploy-error-reason">{{this.shown.error}}</span>
          </Banner>
        {{/if}}

        {{#if this.shown.targets.length}}
          <ul class="drill-targets" aria-label="対象ごとの結果">
            {{#each this.shown.targets as |target|}}
              <li
                class="box drill-target"
                data-test-drill-target="{{target.kind}}:{{target.target}}"
              >
                <div class="drill-target-head">
                  <Badge>{{drillKindLabel target}}</Badge>
                  <strong class="drill-target-name">{{target.target}}</strong>
                  <StatusIndicator
                    @kind={{targetKind target}}
                    @label={{targetStatusLabel target}}
                    @quiet={{drillStatusQuiet target}}
                    data-test-drill-target-status
                  />
                </div>
                <dl class="readout drill-target-facts">
                  <dt>スナップショット</dt>
                  <dd data-test-drill-snapshot>
                    {{#if target.snapshot_time}}
                      <RelativeTime @time={{target.snapshot_time}} />
                      に取得
                      <code>{{shortId target.snapshot_id}}</code>
                    {{else}}
                      なし
                    {{/if}}
                  </dd>
                  <dt>確かめたこと</dt>
                  <dd data-test-drill-check>{{checkLabel target}}</dd>
                  <dt>所要時間</dt>
                  <dd data-test-drill-duration>{{duration target}}</dd>
                  <dt>大きさ</dt>
                  <dd data-test-drill-size>{{size target}}</dd>
                </dl>
                {{#if (reasonText target)}}
                  <p class="drill-reason" data-test-drill-reason>
                    {{reasonText target}}
                    {{#if (suggestsLoadHook target)}}
                      <SettingsLink
                        @app={{this.app}}
                        @route="app.settings.backups"
                        @section="load-hook"
                        data-test-drill-load-hook-link
                      />
                    {{/if}}
                  </p>
                {{/if}}
                {{#if target.message}}
                  <p
                    class="drill-message mono"
                    data-test-drill-message
                  >{{target.message}}</p>
                {{/if}}
              </li>
            {{/each}}
          </ul>
        {{else if (isRunning this.shown)}}
          <p class="muted" data-test-drill-running>
            戻しています。終わると、対象ごとの結果がここに並びます。
          </p>
        {{/if}}

        <div class="drill-log-toggle">
          <Button
            @size="small"
            aria-expanded={{if this.runner.logOpen "true" "false"}}
            data-test-drill-log-toggle
            {{on "click" this.toggleLog}}
          >{{if this.runner.logOpen "ログを閉じる" "ログを表示"}}</Button>
        </div>
        {{#if this.runner.logOpen}}
          {{! A new log per drill, so that its stream starts over. }}
          {{#each (single this.shown) key="id" as |drill|}}
            <RestoreDrillLog
              @slug={{this.slug}}
              @drill={{drill}}
              @onLogEnd={{this.logEnded}}
            />
          {{/each}}
        {{/if}}
      {{else if this.noDrills}}
        {{#if this.configured}}
          <div class="box" data-test-drill-empty>
            <EmptyState
              @title="訓練はまだしていません"
              @description={{if
                this.canManage
                "「いま試す」で、最新のスナップショットから戻せるかをいま確かめられます。"
                "訓練をすると、対象ごとに戻せたかどうかがここに並びます。"
              }}
            />
          </div>
        {{/if}}
      {{/if}}

      {{#if this.runner.drills.length}}
        <h3 class="subsection-title">履歴</h3>
        <RowList class="restore-rows drill-rows" @label="訓練の履歴">
          <:header>
            <span>状態</span>
            <span>対象</span>
            <span>種類</span>
            <span>開始</span>
            <span>所要時間</span>
          </:header>
          <:rows as |Row|>
            {{#each this.runner.drills key="id" as |drill|}}
              <Row
                class={{if (this.isShown drill) "is-selected"}}
                data-test-drill={{drill.id}}
              >
                <div class="restore-status">
                  <StatusIndicator
                    @kind={{drillStatusKind drill}}
                    @label={{drillStatusLabel drill}}
                    @quiet={{drillStatusQuiet drill}}
                  />
                </div>
                <div class="restore-source">
                  <span class="cell-label">対象</span>
                  <span>{{scope drill}}</span>
                </div>
                <div class="restore-size">
                  <span class="cell-label">種類</span>
                  <span>{{triggerLabel drill}}</span>
                  {{#if drill.actor}}
                    <span
                      class="deploy-actor restore-actor"
                      title="始めた人"
                    >{{drill.actor.login}}</span>
                  {{/if}}
                </div>
                <div class="restore-time">
                  <span class="cell-label">開始</span>
                  <RelativeTime @time={{drill.started_at}} />
                </div>
                <div class="restore-duration">
                  <span class="cell-label">所要時間</span>
                  <span>{{drillDuration drill}}</span>
                </div>
                <div class="restore-action">
                  <Button
                    @size="small"
                    aria-label="訓練 #{{drill.id}} の結果とログを表示"
                    aria-pressed={{if (this.isShown drill) "true" "false"}}
                    data-test-drill-open
                    {{on "click" (fn this.open drill)}}
                  >表示</Button>
                </div>
              </Row>
            {{/each}}
          </:rows>
        </RowList>
      {{/if}}
    </section>
  </template>
}
