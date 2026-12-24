import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { fn } from '@ember/helper';
import { LinkTo } from '@ember/routing';
import type Owner from '@ember/owner';
import AsyncView from 'koroku-console/components/async-view';
import Badge from 'koroku-console/components/badge';
import Banner from 'koroku-console/components/banner';
import Button, { buttonClass } from 'koroku-console/components/button';
import ConfirmDialog from 'koroku-console/components/confirm-dialog';
import DbCopyPanel from 'koroku-console/components/db-copy-panel';
import DumpRestorePanel from 'koroku-console/components/dump-restore-panel';
import PitrPanel from 'koroku-console/components/pitr-panel';
import RestoreDrillPanel from 'koroku-console/components/restore-drill-panel';
import CopyButton from 'koroku-console/components/copy-button';
import EmptyState from 'koroku-console/components/empty-state';
import ErrorMessage from 'koroku-console/components/error-message';
import RelativeTime from 'koroku-console/components/relative-time';
import SettingsSummary from 'koroku-console/components/settings-summary';
import RowList from 'koroku-console/components/row-list';
import StatusIndicator from 'koroku-console/components/status-indicator';
import TimeUntil from 'koroku-console/components/time-until';
import type ApiService from 'koroku-console/services/api';
import type PollerService from 'koroku-console/services/poller';
import type SessionService from 'koroku-console/services/session';
import type BrowserService from 'koroku-console/services/browser';
import type AppContext from 'koroku-console/utils/app-context';
import { DUMP_INTERVALS } from 'koroku-console/utils/backup-form';
import {
  appBackupHealth,
  targetLabel,
} from 'koroku-console/utils/backup-status';
import { canRestoreDump } from 'koroku-console/utils/db-copy';
import { formatBytes, formatDateTimeJst } from 'koroku-console/utils/format';
import Loadable from 'koroku-console/utils/loadable';
import RestoreDrillRunner from 'koroku-console/utils/restore-drill-runner';
import {
  DEFAULT_DRILL_DAYS,
  drillIntervalLabel,
} from 'koroku-console/utils/restore-drill';
import { can } from 'koroku-console/utils/roles';
import { BACKUP_TRIGGER_LABELS } from 'koroku-console/utils/status';
import type {
  App,
  AppBackupStatus,
  BackupOverview,
  BackupRun,
  Snapshot,
} from 'koroku-console/utils/types';

/** A running backup is followed closely; an idle one is only looked at. */
const RUNNING_INTERVAL = 5000;
const IDLE_INTERVAL = 30000;

const SKELETON_ROWS = [1, 2, 3];

const KIND_LABELS: Record<Snapshot['kind'], string> = {
  volume: 'volume',
  dump: 'ダンプ',
};

function kindLabel(snapshot: Snapshot): string {
  return KIND_LABELS[snapshot.kind] ?? snapshot.kind;
}

function isVolume(snapshot: Snapshot): boolean {
  return snapshot.kind === 'volume';
}

function size(snapshot: Snapshot): string {
  return formatBytes(snapshot.size_bytes) || '—';
}

function restoreLabel(snapshot: Snapshot): string {
  return `${snapshot.target} をこのスナップショットからリストア`;
}

function downloadLabel(snapshot: Snapshot): string {
  return `${snapshot.target} のダンプをダウンロード`;
}

function restoreDumpLabel(snapshot: Snapshot): string {
  return `${snapshot.target} の DB をこのダンプの時点に戻す`;
}

function drillLabel(snapshot: Snapshot): string {
  return `${snapshot.target} をこのスナップショットから戻せるか訓練で試す`;
}

function shortId(id: string): string {
  return id.slice(0, 8);
}

function intervalLabel(hours: number): string {
  return (
    DUMP_INTERVALS.find((choice) => choice.hours === hours)?.label ??
    `${hours} 時間ごと`
  );
}

/** "12 分" from milliseconds, rounded up to whole minutes. */
function minutes(ms: number | undefined): string {
  return `${Math.max(1, Math.ceil((ms ?? 0) / 60000))} 分`;
}

function triggerLabel(run: Pick<BackupRun, 'trigger'>): string {
  return BACKUP_TRIGGER_LABELS[run.trigger] ?? run.trigger;
}

interface Signature {
  Args: { model: AppContext };
}

export default class AppBackupsTemplate extends Component<Signature> {
  @service declare api: ApiService;
  @service declare poller: PollerService;
  @service declare session: SessionService;
  @service declare browser: BrowserService;

  overview = new Loadable<BackupOverview>(() => this.api.getBackups());
  /** This app's outcome only: other apps' failures stay out of this tab. */
  status = new Loadable<AppBackupStatus>(() =>
    this.api.getAppBackupStatus(this.slug),
  );
  snapshots = new Loadable<Snapshot[]>(() => this.api.listSnapshots(this.slug));
  /** Restore drills (ARCHITECTURE 10.12), started here and on the rows. */
  drills: RestoreDrillRunner;

  @tracked starting = false;
  @tracked runError: unknown = null;

  /** The dump snapshot whose restore is being confirmed (ARCHITECTURE 10.8). */
  @tracked dumpToRestore: Snapshot | null = null;

  @tracked restoring: Snapshot | null = null;
  @tracked restoreBusy = false;
  @tracked restored: Snapshot | null = null;
  @tracked restoreError: unknown = null;

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.drills = new RestoreDrillRunner(this.api, this.slug);
    void this.load();
    this.poller.every(this, RUNNING_INTERVAL, () => this.followRun());
    this.poller.every(this, RUNNING_INTERVAL, () => this.drills.follow());
    this.poller.every(this, IDLE_INTERVAL, () => this.refreshOverview());
  }

  get slug(): string {
    return this.args.model.slug;
  }

  get app(): App {
    return this.args.model.app;
  }

  /** Running, restoring, downloading and the settings need manage. */
  get canManage(): boolean {
    return can(this.app, 'manage');
  }

  get readOnly(): boolean {
    return !this.canManage;
  }

  get isOwner(): boolean {
    return this.session.isOwner;
  }

  get health() {
    const status = this.status.value;
    return status ? appBackupHealth(this.overview.value, status) : null;
  }

  /** When all of this app's targets were last stored. */
  get lastSuccessAt(): string | null {
    const status = this.status.value;
    return status ? status.last_success_at : null;
  }

  get running(): boolean {
    return this.overview.value?.running ?? false;
  }

  /** Loaded and nothing there: the empty state then holds the one action. */
  get noSnapshots(): boolean {
    return this.snapshots.loaded && this.snapshots.value?.length === 0;
  }

  /** A backend that knows restore drills reports their interval. */
  get drillsAvailable(): boolean {
    return this.app.restore_drill_days !== undefined;
  }

  /** Whether this dump can be loaded back into the app from here. */
  canRestore = (snapshot: Snapshot): boolean =>
    canRestoreDump(this.app, snapshot);

  /** The newest dump result, when it took longer than half its interval. */
  get slowDump() {
    if (!this.status.value?.dump_slow) return null;
    return (
      this.status.value.last_run?.targets.find(
        (target) => target.kind === 'dump',
      ) ?? null
    );
  }

  /** `すべて`, or how many volumes are left out. */
  get volumeSummary(): string {
    const excluded = this.app.backup_exclude_volumes ?? [];
    return excluded.length === 0
      ? 'すべての named volume'
      : `${excluded.join('、')} を除くすべて`;
  }

  get intervalText(): string {
    return intervalLabel(this.app.dump_interval_hours ?? 24);
  }

  get drillIntervalText(): string {
    return drillIntervalLabel(
      this.app.restore_drill_days ?? DEFAULT_DRILL_DAYS,
    );
  }

  get lateHours(): number {
    return (this.app.dump_interval_hours ?? 24) * 2;
  }

  get restoreExample(): string {
    const service = this.app.dump_hook_service || 'db';
    return `docker compose -p koroku-${this.slug} exec -T ${service} psql -U postgres app < dump.sql`;
  }

  /**
   * The overview first: without backups there are no snapshots to ask for
   * and no settings to show the volumes in.
   */
  private async load(): Promise<void> {
    await this.overview.load();
    if (!this.overview.value?.configured) return;
    await Promise.all([
      this.status.load(),
      this.snapshots.load(),
      this.drillsAvailable ? this.drills.load() : null,
    ]);
  }

  /** What a finished run may have changed: snapshots, and volumes it saw. */
  private async refreshResults(): Promise<void> {
    await Promise.all([
      this.status.load({ quiet: true }),
      this.snapshots.load({ quiet: true }),
    ]);
  }

  reload = () => this.load();

  /** Follows a running backup until it ends, then shows what it produced. */
  private async followRun(): Promise<void> {
    if (!this.running) return;
    await this.overview.load({ quiet: true });
    if (!this.running) await this.refreshResults();
  }

  /** Notices a scheduled run that started while the tab was open. */
  private async refreshOverview(): Promise<void> {
    if (!this.overview.value?.configured || this.running) return;
    await this.overview.load({ quiet: true });
  }

  downloadUrl = (snapshot: Snapshot): string =>
    this.api.snapshotDownloadUrl(this.slug, snapshot.id);

  /**
   * A download is a plain link, so a `reauth_required` answer would land in
   * a file. Ask for the confirmation first, then start the download.
   */
  checkDownload = async (event: Event) => {
    if (this.session.recentlyAuthenticated) return;
    event.preventDefault();
    const link = event.currentTarget as HTMLAnchorElement;
    if (await this.session.requestReauth()) this.browser.assign(link.href);
  };

  runNow = async () => {
    if (this.starting || this.running) return;
    this.starting = true;
    this.runError = null;
    try {
      await this.api.runBackup();
    } catch (error) {
      this.runError = error;
    } finally {
      this.starting = false;
    }
    await this.overview.load({ quiet: true });
    if (!this.running) await this.refreshResults();
  };

  requestRestore = (snapshot: Snapshot) => {
    this.restoring = snapshot;
    this.restored = null;
    this.restoreError = null;
  };

  cancelRestore = () => {
    this.restoring = null;
  };

  requestDumpRestore = (snapshot: Snapshot) => {
    this.dumpToRestore = snapshot;
  };

  closeDumpRestore = () => {
    this.dumpToRestore = null;
  };

  /** Starts a drill of one snapshot; its progress shows in the drill section. */
  drillSnapshot = (snapshot: Snapshot) => this.drills.start(snapshot);

  confirmRestore = async () => {
    const snapshot = this.restoring;
    if (!snapshot) return;
    this.restoreBusy = true;
    try {
      await this.api.restoreSnapshot(this.slug, snapshot.id);
      this.restored = snapshot;
    } catch (error) {
      this.restoreError = error;
    } finally {
      this.restoreBusy = false;
      this.restoring = null;
    }
    // The restore stops and starts the app.
    await this.args.model.reload();
  };

  <template>
    <AsyncView
      @data={{this.overview}}
      @errorTitle="バックアップの状況を取得できませんでした"
      as |overview|
    >
      {{#if overview.configured}}
        <div class="pane-notices" aria-live="polite">
          {{#if this.overview.stale}}
            <Banner @tone="warning" data-test-stale>
              最新の状態を取得できていません。表示は最後に取得できた内容です。
            </Banner>
          {{/if}}
          {{#if this.health.failedRun}}
            <Banner
              @tone="error"
              @title={{if
                this.health.failedRun.whole_run
                "直近のバックアップの実行が、取得の前に失敗しました"
                "直近のバックアップで、このアプリの取得に失敗しました"
              }}
              data-test-backup-failed
            >
              {{#if this.health.failedRun.whole_run}}
                <span>
                  {{#if this.health.failedRun.error}}
                    {{this.health.failedRun.error}}
                  {{else}}
                    このアプリを含め、どのアプリも取得できていません。
                  {{/if}}
                </span>
              {{else}}
                <ul class="banner-list" data-test-backup-failures>
                  {{#each this.health.failures as |failure|}}
                    <li><strong>{{targetLabel failure}}</strong>:
                      {{failure.error}}</li>
                  {{/each}}
                </ul>
              {{/if}}
              <span class="banner-detail">
                {{triggerLabel this.health.failedRun}}実行、開始は
                <RelativeTime @time={{this.health.failedRun.started_at}} />
              </span>
              {{#if this.health.stale}}
                <span class="banner-detail">
                  24 時間以上、このアプリのバックアップが成功していません。
                </span>
              {{/if}}
            </Banner>
          {{else if this.health.stale}}
            <Banner @tone="warning" data-test-backup-warning>
              {{#if this.status.value.last_success_at}}
                24 時間以上、このアプリのバックアップが成功していません。
              {{else}}
                このアプリはまだ一度もバックアップに成功していません。
              {{/if}}
            </Banner>
          {{/if}}
          {{#if this.health.warnings.length}}
            <Banner
              @tone="warning"
              @title="一部のファイルを読めずに保存しました"
              data-test-backup-target-warnings
            >
              <ul class="banner-list">
                {{#each this.health.warnings as |warning|}}
                  <li><strong>{{targetLabel warning}}</strong>:
                    {{warning.error}}</li>
                {{/each}}
              </ul>
              <span
                class="banner-detail"
              >稼働中に変わったか消えたファイルです。スナップショットは保存されています。</span>
            </Banner>
          {{/if}}
          {{#if this.status.value.dump_warning}}
            <Banner
              @tone="warning"
              @title="ダンプが {{this.lateHours}} 時間以上取れていません"
              data-test-dump-late
            >
              ダンプの間隔は「{{this.intervalText}}」です。下のスナップショットと、直近の失敗の理由を確かめてください。
            </Banner>
          {{/if}}
          {{#if this.slowDump}}
            <Banner
              @tone="warning"
              @title="ダンプに時間がかかっています"
              data-test-dump-slow
            >
              直近のダンプに約
              {{minutes this.slowDump.duration_ms}}
              かかりました。間隔（{{this.intervalText}}）の半分を超えていて、DB
              にダンプの負荷がかかり続けます。間隔を長くしてください。
            </Banner>
          {{/if}}
          {{#if this.restored}}
            <Banner data-test-restored>
              volume
              <strong>{{this.restored.target}}</strong>
              をリストアしました。アプリは元の状態に戻っています。
            </Banner>
          {{/if}}
          {{#if this.drills.startedFor}}
            <Banner data-test-drill-started>
              スナップショット
              <code>{{shortId this.drills.startedFor.id}}</code>
              （{{this.drills.startedFor.target}}）の訓練を始めました。進み具合と結果は「リストアの訓練」に出ます。
            </Banner>
          {{/if}}
          <ErrorMessage @error={{this.restoreError}} />
          <ErrorMessage @error={{this.runError}} />
        </div>

        <section class="pane" aria-labelledby="backup-status-title">
          <h2 class="visually-hidden" id="backup-status-title">
            バックアップの状況
          </h2>
          <div class="box backup-summary" data-test-backup-summary>
            <dl class="facts">
              <div class="fact">
                <dt>状態</dt>
                <dd aria-live="polite" data-test-backup-state>
                  {{#if this.health}}
                    <StatusIndicator
                      @kind={{this.health.kind}}
                      @label={{this.health.label}}
                      @quiet={{this.health.quiet}}
                    />
                  {{/if}}
                </dd>
              </div>
              <div class="fact">
                <dt>最終成功</dt>
                <dd data-test-backup-last-success>
                  {{#if this.lastSuccessAt}}
                    <RelativeTime @time={{this.lastSuccessAt}} />
                  {{else}}
                    <span class="fact-none">まだありません</span>
                  {{/if}}
                </dd>
              </div>
              <div class="fact">
                <dt>次回の実行</dt>
                <dd data-test-backup-next-run>
                  {{#if overview.next_run_at}}
                    <TimeUntil @time={{overview.next_run_at}} />
                  {{else}}
                    <span class="fact-none">—</span>
                  {{/if}}
                </dd>
              </div>
            </dl>
            {{#if this.canManage}}
              {{#unless this.noSnapshots}}
                <Button
                  @busy={{overview.running}}
                  @busyLabel="実行中…"
                  @disabled={{this.starting}}
                  data-test-backup-run
                  {{on "click" this.runNow}}
                >今すぐ実行</Button>
              {{/unless}}
            {{/if}}
          </div>
          <p class="backup-note">
            バックアップは、すべてのアプリと基盤の設定をまとめて 1
            回の実行で取ります。{{#if this.isOwner}}実行の履歴は<LinkTo
                @route="system.jobs"
              >システムの定期処理</LinkTo>にあります。{{/if}}
          </p>
        </section>

        <section class="pane" aria-labelledby="snapshots-title">
          <div class="pane-header">
            <h2 class="pane-title" id="snapshots-title">スナップショット</h2>
          </div>

          <AsyncView
            @data={{this.snapshots}}
            @errorTitle="スナップショットの一覧を取得できませんでした"
          >
            <:loading>
              <div
                class="row-list snapshot-rows"
                role="status"
                aria-label="読み込み中"
                data-test-loading
              >
                {{#each SKELETON_ROWS as |n|}}
                  <div class="row" aria-hidden="true" data-skeleton={{n}}>
                    <span class="skeleton snapshot-skeleton"></span>
                  </div>
                {{/each}}
              </div>
            </:loading>

            <:default as |snapshots|>
              {{#if snapshots.length}}
                <RowList class="snapshot-rows" @label="スナップショット">
                  <:header>
                    <span>取得日時</span>
                    <span>種類</span>
                    <span>対象</span>
                    <span>サイズ</span>
                    <span>ID</span>
                  </:header>
                  <:rows as |Row|>
                    {{#each snapshots key="id" as |snapshot|}}
                      <Row data-test-snapshot={{snapshot.id}}>
                        <div class="snapshot-time">
                          <span class="cell-label">取得日時</span>
                          <RelativeTime @time={{snapshot.time}} />
                        </div>
                        <div class="snapshot-kind">
                          <span class="visually-hidden">種類</span>
                          <Badge data-test-snapshot-kind>
                            {{kindLabel snapshot}}
                          </Badge>
                        </div>
                        <div class="snapshot-target">
                          <span class="cell-label">対象</span>
                          <span>{{snapshot.target}}</span>
                        </div>
                        <div class="snapshot-size" data-test-snapshot-size>
                          <span class="cell-label">サイズ</span>
                          <span>{{size snapshot}}</span>
                        </div>
                        <div class="snapshot-id">
                          <span class="cell-label">ID</span>
                          <span class="mono">{{snapshot.id}}</span>
                        </div>
                        <div class="snapshot-action">
                          {{#if this.readOnly}}
                            {{! Restoring, downloading and drills need manage. }}
                          {{else if (isVolume snapshot)}}
                            <Button
                              @size="small"
                              @disabled={{this.restoreBusy}}
                              class="button-danger-outline"
                              aria-label={{restoreLabel snapshot}}
                              data-test-snapshot-restore
                              {{on "click" (fn this.requestRestore snapshot)}}
                            >リストア</Button>
                          {{else}}
                            {{#if (this.canRestore snapshot)}}
                              <Button
                                @size="small"
                                class="button-danger-outline"
                                aria-label={{restoreDumpLabel snapshot}}
                                data-test-snapshot-restore-dump
                                {{on
                                  "click"
                                  (fn this.requestDumpRestore snapshot)
                                }}
                              >この時点に戻す</Button>
                            {{/if}}
                            <a
                              class={{buttonClass "default" "small"}}
                              href={{this.downloadUrl snapshot}}
                              download
                              aria-label={{downloadLabel snapshot}}
                              data-test-snapshot-download
                              {{on "click" this.checkDownload}}
                            >ダウンロード</a>
                          {{/if}}
                          {{#if this.canManage}}
                            {{#if this.drillsAvailable}}
                              <Button
                                @size="small"
                                @disabled={{this.drills.busy}}
                                aria-label={{drillLabel snapshot}}
                                data-test-snapshot-drill
                                {{on "click" (fn this.drillSnapshot snapshot)}}
                              >試す</Button>
                            {{/if}}
                          {{/if}}
                        </div>
                      </Row>
                    {{/each}}
                  </:rows>
                </RowList>

                <details class="disclosure" data-test-dump-help>
                  <summary>ダンプを手で DB に戻すには</summary>
                  <p>
                    ロードフックがあれば、ダンプの行の「この時点に戻す」で
                    koroku
                    の中で戻せます。手で戻すときは、ダウンロードしたファイルをサーバーに置き、DB
                    のサービスへ標準入力で渡します。PostgreSQL の例:
                  </p>
                  <div class="command">
                    <pre class="code-block">{{this.restoreExample}}</pre>
                    <CopyButton
                      @text={{this.restoreExample}}
                      @label="コマンド"
                    />
                  </div>
                  <p>
                    サービス名、ユーザー名、データベース名はアプリに合わせて読み替えてください。
                  </p>
                </details>
              {{else}}
                <div class="box" data-test-no-snapshots>
                  <EmptyState
                    @title="スナップショットはまだありません"
                    @description="定期実行を待つか、いま 1 回実行すると、このアプリの volume とダンプがここに並びます。"
                  >
                    <:action>
                      {{#if this.canManage}}
                        <Button
                          @busy={{overview.running}}
                          @busyLabel="実行中…"
                          @disabled={{this.starting}}
                          data-test-backup-run
                          {{on "click" this.runNow}}
                        >今すぐ実行</Button>
                      {{/if}}
                    </:action>
                  </EmptyState>
                </div>
              {{/if}}
            </:default>
          </AsyncView>
        </section>

        {{#if this.drillsAvailable}}
          <RestoreDrillPanel @model={{@model}} @runner={{this.drills}} />
        {{/if}}

        <SettingsSummary
          @app={{this.app}}
          @title="バックアップの設定"
          @route="app.settings.backups"
          @section="backup"
          data-test-backup-settings-summary
        >
          <dt>対象の volume</dt>
          <dd data-test-backup-summary-volumes>{{this.volumeSummary}}</dd>
          <dt>ダンプフック</dt>
          <dd data-test-backup-summary-dump>
            {{#if this.app.dump_hook_service}}
              <span class="mono">{{this.app.dump_hook_service}}:
                {{this.app.dump_hook_command}}</span>
            {{else}}
              なし
            {{/if}}
          </dd>
          {{#if this.app.dump_hook_service}}
            <dt>ダンプの間隔</dt>
            <dd data-test-backup-summary-interval>{{this.intervalText}}</dd>
          {{/if}}
          {{#if this.drillsAvailable}}
            <dt>定期の訓練</dt>
            <dd data-test-backup-summary-drill>{{this.drillIntervalText}}</dd>
          {{/if}}
          <dt>デプロイの前</dt>
          <dd data-test-backup-summary-before-deploy>
            {{if this.app.backup_before_deploy "バックアップを取る" "取らない"}}
          </dd>
        </SettingsSummary>
      {{else}}
        <div class="box unconfigured" data-test-backups-unconfigured>
          <p class="empty-state-title">バックアップは設定されていません</p>
          <p class="empty-state-description">
            このアプリのデータは、どこにも退避されていません。サーバーに次の 2
            つを置いて koroku を再起動すると、定期的に取得されます。
          </p>
          <ul class="unconfigured-list">
            <li>
              <code>/etc/koroku/config.toml</code>
              の
              <code>[storage]</code>
              （オブジェクトストレージの接続情報）
            </li>
            <li>
              <code>/etc/koroku/restic.key</code>
              （restic のリポジトリパスワード）
            </li>
          </ul>
          <div class="empty-state-action">
            <Button
              @busy={{this.overview.loading}}
              data-test-backups-recheck
              {{on "click" this.reload}}
            >もう一度確認</Button>
          </div>
        </div>
      {{/if}}

      {{#if overview.configured}}
        <PitrPanel @model={{@model}} />
      {{/if}}

      {{#if overview.configured}}
        <DumpRestorePanel
          @model={{@model}}
          @requested={{this.dumpToRestore}}
          @onClose={{this.closeDumpRestore}}
        />
      {{/if}}

      {{#unless @model.isProduction}}
        <DbCopyPanel
          @model={{@model}}
          @backupsConfigured={{overview.configured}}
        />
      {{/unless}}
    </AsyncView>

    {{#if this.restoring}}
      <ConfirmDialog
        @title="volume をリストアしますか？"
        @confirmLabel="リストアする"
        @danger={{true}}
        @requireText={{this.slug}}
        @busy={{this.restoreBusy}}
        @onConfirm={{this.confirmRestore}}
        @onCancel={{this.cancelRestore}}
      >
        <p>
          volume
          <strong>{{this.restoring.target}}</strong>
          を、{{formatDateTimeJst this.restoring.time}}
          に取得したスナップショット
          <code>{{this.restoring.id}}</code>
          の内容に戻します。
        </p>
        <ul>
          <li>
            リストアの間、{{if @model.isProduction "本番アプリ" "アプリ"}}
            <strong>{{this.slug}}</strong>
            は<strong>停止</strong>し、アクセスには 503 のページが返ります。
          </li>
          <li>
            いまの volume の中身は消さずにサーバー上へ<strong>退避</strong>し、7
            日間残します。
          </li>
          <li>
            終わると、稼働中だったアプリは起動します。完了までこの画面で待ちます。
          </li>
        </ul>
      </ConfirmDialog>
    {{/if}}
  </template>
}
