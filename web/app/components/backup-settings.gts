import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { eq, fn } from '@ember/helper';
import type Owner from '@ember/owner';
import focusSection from 'koroku-console/modifiers/focus-section';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import BackupForm, {
  DUMP_INTERVALS,
  parseList,
  volumeChoices,
  type VolumeChoice,
} from 'koroku-console/utils/backup-form';
import { findPreset, HOOK_PRESETS } from 'koroku-console/utils/db-copy';
import { DRILL_INTERVALS } from 'koroku-console/utils/restore-drill';
import {
  inputChecked,
  inputValue,
  preventDefault,
  setChecked,
  setValue,
} from 'koroku-console/utils/dom';
import { fieldErrors } from 'koroku-console/utils/errors';
import Loadable from 'koroku-console/utils/loadable';
import { can } from 'koroku-console/utils/roles';
import type { App, AppVolume, Snapshot } from 'koroku-console/utils/types';
import Banner from './banner';
import Button from './button';
import ErrorMessage from './error-message';
import FormField from './form-field';
import Icon from './icon';
import RelativeTime from './relative-time';
import RoleNote from './role-note';

const SKELETON_ROWS = [1, 2, 3];

interface Signature {
  Args: {
    model: AppContext;
    /** Led here by a link (`?section=backup`): in view and focused. */
    focus: boolean;
  };
}

/**
 * What the backups take (ARCHITECTURE 10.2, 10.8): the volumes, the dump
 * hook and how often it runs, whether a deployment backs up first, and how
 * often a restore drill proves the backups can be restored (10.12). On
 * the backup settings page, shown once backups are configured; the backups
 * tab shows a summary.
 */
export default class BackupSettings extends Component<Signature> {
  @service declare api: ApiService;

  /** The app's named volumes, offered as checkboxes. */
  volumeList = new Loadable<AppVolume[]>(() => this.api.listVolumes(this.slug));
  /** When each volume was last taken. */
  snapshots = new Loadable<Snapshot[]>(() => this.api.listSnapshots(this.slug));

  @tracked form: BackupForm;
  /** Volume names typed in by hand, so they stay listed until saved. */
  @tracked addedVolumes: string[] = [];
  @tracked volumeName = '';
  @tracked saving = false;
  @tracked saved = false;
  @tracked nothingToSave = false;
  @tracked saveError: unknown = null;
  @tracked errors: Record<string, string> = {};

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.form = new BackupForm(this.app);
    void this.volumeList.load();
    void this.snapshots.load();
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

  /** The first answer about the volumes is still on its way. */
  get volumesLoading(): boolean {
    return !this.volumeList.loaded && !this.volumeList.error;
  }

  /**
   * The volume list could not be read. A backend that does not have the
   * endpoint is not a failure to report: the tab then works as it did
   * before the list existed.
   */
  get volumesFailed(): boolean {
    return Boolean(this.volumeList.error) && !this.volumeList.unavailable;
  }

  /** The volume list is on screen (and not what stands in for it). */
  get volumesListed(): boolean {
    return this.volumeList.loaded && !this.volumeList.error;
  }

  /**
   * The app's named volumes with what the form says about each. Without
   * the volume list, the volumes that have a snapshot stand in for it.
   */
  get volumes(): VolumeChoice[] {
    return volumeChoices({
      listed: this.volumesListed ? this.volumeList.value : null,
      snapshots: this.snapshots.value ?? [],
      excluded: this.form.excluded,
      also: [...(this.app.backup_exclude_volumes ?? []), ...this.addedVolumes],
    });
  }

  get otherErrors(): string[] {
    const known = new Set([
      'backup_exclude_volumes',
      'dump_hook_service',
      'dump_hook_command',
      'dump_interval_hours',
      'restore_drill_days',
    ]);
    return Object.entries(this.errors)
      .filter(([name]) => !known.has(name))
      .map(([name, reason]) => `${name}: ${reason}`);
  }

  chooseInterval = (event: Event) => {
    this.form.dumpIntervalHours = Number(inputValue(event));
    this.touch();
  };

  chooseDrillDays = (event: Event) => {
    this.form.restoreDrillDays = Number(inputValue(event));
    this.touch();
  };

  toggleVolume = (name: string, event: Event) => {
    this.form.setIncluded(name, inputChecked(event));
    this.touch();
  };

  setVolumeName = (event: Event) => {
    this.volumeName = inputValue(event);
  };

  /** Takes the typed names out of the backup. */
  excludeTyped = () => {
    const names = parseList(this.volumeName);
    if (names.length === 0) return;
    this.addedVolumes = [...new Set([...this.addedVolumes, ...names])];
    for (const name of names) this.form.setIncluded(name, false);
    this.volumeName = '';
    this.touch();
  };

  /** Enter in the name field adds the name instead of saving the form. */
  excludeOnEnter = (event: KeyboardEvent) => {
    if (event.key !== 'Enter') return;
    event.preventDefault();
    this.excludeTyped();
  };

  touch = () => {
    this.saved = false;
    this.nothingToSave = false;
  };

  /** Fills the dump hook from a preset; the choice itself is not kept. */
  applyDumpPreset = (event: Event) => {
    const preset = findPreset(inputValue(event));
    if (preset) {
      this.form.dumpHookService = preset.service;
      this.form.dumpHookCommand = preset.dump;
    }
    (event.target as HTMLSelectElement).value = '';
    this.touch();
  };

  save = async () => {
    this.saved = false;
    this.nothingToSave = false;
    this.saveError = null;
    this.errors = this.form.validate();
    if (Object.keys(this.errors).length > 0) return;

    const patch = this.form.patch(this.app);
    if (Object.keys(patch).length === 0) {
      this.nothingToSave = true;
      return;
    }

    this.saving = true;
    try {
      const app = await this.api.updateApp(this.slug, patch);
      this.args.model.set(app);
      this.form = new BackupForm(app);
      // What was typed in is saved now, or was put back in and is gone.
      this.addedVolumes = [];
      this.saved = true;
    } catch (error) {
      this.saveError = error;
      this.errors = fieldErrors(error);
    } finally {
      this.saving = false;
    }
    // The list follows the saved exclusions: a name that matches no volume
    // is only listed while it is excluded.
    if (this.saved) await this.volumeList.load({ quiet: true });
  };

  <template>
    <section
      class="pane"
      id="settings-backup"
      tabindex="-1"
      aria-labelledby="backup-settings-title"
      data-settings-section="backup"
      {{focusSection @focus}}
    >
      <div class="pane-header">
        <h2 class="pane-title" id="backup-settings-title">
          バックアップの設定
        </h2>
      </div>

      {{#if this.form.available}}
        {{#if this.readOnly}}
          <RoleNote @needed="manage" @what="バックアップの設定の変更" />
        {{/if}}
        <form
          novalidate
          data-test-backup-form
          {{on "submit" (preventDefault this.save)}}
          {{on "input" this.touch}}
        >
          <fieldset class="role-fieldset" disabled={{this.readOnly}}>
            <div class="form-group">
              <div>
                <h3 class="form-group-title">対象の volume</h3>
                <p class="form-group-description">
                  外したもの以外の named volume をすべて取ります。DB
                  のデータはダンプフックで取ります。
                </p>
              </div>
              <div class="form-group-body">
                {{#if this.volumesLoading}}
                  <div
                    class="volume-loading"
                    role="status"
                    aria-label="volume の一覧を読み込み中"
                    data-test-volumes-loading
                  >
                    {{#each SKELETON_ROWS as |n|}}
                      <span
                        class="skeleton"
                        aria-hidden="true"
                        data-skeleton={{n}}
                      ></span>
                    {{/each}}
                  </div>
                {{else}}
                  {{#if this.volumesFailed}}
                    <Banner
                      class="volume-list-error"
                      @tone="warning"
                      @title="volume の一覧を取得できませんでした"
                      data-test-volumes-error
                    >
                      <:default>
                        <span>{{this.volumeList.errorMessage}}</span>
                        <span class="banner-detail">
                          スナップショットのある volume と、対象から外した
                          volume だけを表示しています。
                        </span>
                      </:default>
                      <:actions>
                        <Button
                          @size="small"
                          @busy={{this.volumeList.loading}}
                          data-test-volumes-retry
                          {{on "click" this.volumeList.reload}}
                        >再読み込み</Button>
                      </:actions>
                    </Banner>
                  {{/if}}
                  {{#if this.volumes.length}}
                    <fieldset class="option-group" data-test-volumes>
                      <legend>バックアップする volume</legend>
                      {{#each this.volumes key="name" as |volume|}}
                        <label class="option" data-test-volume={{volume.name}}>
                          <input
                            type="checkbox"
                            checked={{volume.included}}
                            data-test-volume-include
                            {{on "change" (fn this.toggleVolume volume.name)}}
                          />
                          <span class="option-body">
                            <span class="option-label">{{volume.name}}</span>
                            <span class="option-hint" data-test-volume-hint>
                              {{#if volume.missing}}
                                {{#if volume.included}}
                                  この名前の volume
                                  は、いまはありません。作られたらバックアップします
                                {{else}}
                                  バックアップしません（この名前の volume
                                  は、いまはありません）
                                {{/if}}
                              {{else if volume.included}}
                                {{#if volume.latest}}
                                  最終取得
                                  <RelativeTime @time={{volume.latest}} />
                                {{else}}
                                  次回のバックアップから取ります
                                {{/if}}
                              {{else}}
                                バックアップしません
                              {{/if}}
                            </span>
                          </span>
                        </label>
                      {{/each}}
                    </fieldset>
                  {{else if this.volumesListed}}
                    <p class="muted" data-test-no-volumes>
                      このアプリには named volume がありません。Compose
                      ファイルに named volume
                      があれば、デプロイのあと、ここに並びます。
                    </p>
                  {{else}}
                    <p class="muted" data-test-no-volumes>
                      表示できる volume がありません。
                    </p>
                  {{/if}}
                {{/if}}

                <FormField
                  @label="一覧にない volume を名前で外す"
                  @hint="まだ作られていない volume も外しておけます。"
                  @error={{this.errors.backup_exclude_volumes}}
                  data-test-field-group="backup_exclude_volumes"
                  as |field|
                >
                  <div class="inline-add">
                    <input
                      id={{field.id}}
                      type="text"
                      spellcheck="false"
                      autocomplete="off"
                      placeholder="pgdata"
                      value={{this.volumeName}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-exclude-name
                      {{on "input" this.setVolumeName}}
                      {{on "keydown" this.excludeOnEnter}}
                    />
                    <Button
                      data-test-exclude-add
                      {{on "click" this.excludeTyped}}
                    >対象から外す</Button>
                  </div>
                </FormField>
              </div>
            </div>

            <div class="form-group">
              <div>
                <h3 class="form-group-title">ダンプフック</h3>
                <p class="form-group-description">
                  コマンドの標準出力をダンプとして保存します。DB
                  のコピーのコピー元にも使います。
                </p>
              </div>
              <div class="form-group-body">
                <FormField @label="種類から入力" as |field|>
                  <select
                    id={{field.id}}
                    data-test-dump-preset
                    {{on "change" this.applyDumpPreset}}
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
                    @error={{this.errors.dump_hook_service}}
                    data-test-field-group="dump_hook_service"
                    as |field|
                  >
                    <input
                      id={{field.id}}
                      type="text"
                      spellcheck="false"
                      autocomplete="off"
                      placeholder="db"
                      value={{this.form.dumpHookService}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-field="dump_hook_service"
                      {{on "input" (setValue this.form "dumpHookService")}}
                    />
                  </FormField>
                  <FormField
                    class="field-wide"
                    @label="コマンド"
                    @error={{this.errors.dump_hook_command}}
                    data-test-field-group="dump_hook_command"
                    as |field|
                  >
                    <input
                      id={{field.id}}
                      type="text"
                      class="mono"
                      spellcheck="false"
                      autocomplete="off"
                      placeholder="pg_dump -U postgres app"
                      value={{this.form.dumpHookCommand}}
                      aria-describedby={{field.describedBy}}
                      aria-invalid={{field.invalid}}
                      data-test-field="dump_hook_command"
                      {{on "input" (setValue this.form "dumpHookCommand")}}
                    />
                  </FormField>
                </div>
                {{#if this.form.intervalAvailable}}
                  <FormField
                    @label="ダンプの間隔"
                    @hint="日次のバックアップ（03:00）から数えた時刻に、ダンプだけを取ります。直近 48 時間のダンプはすべて残ります。1 日より短くするなら、PostgreSQL は pg_dump -Fc -Z0（圧縮しない出力）が向いています。変わらない部分が重複として省かれ、保存先が増えにくくなります。"
                    @error={{this.errors.dump_interval_hours}}
                    data-test-field-group="dump_interval_hours"
                    as |field|
                  >
                    <select
                      id={{field.id}}
                      aria-describedby={{field.describedBy}}
                      data-test-field="dump_interval_hours"
                      {{on "change" this.chooseInterval}}
                    >
                      {{#each DUMP_INTERVALS key="hours" as |choice|}}
                        <option
                          value={{choice.hours}}
                          selected={{eq
                            choice.hours
                            this.form.dumpIntervalHours
                          }}
                        >{{choice.label}}</option>
                      {{/each}}
                    </select>
                  </FormField>
                {{/if}}
              </div>
            </div>

            <div class="form-group">
              <div>
                <h3 class="form-group-title">デプロイの前</h3>
                <p class="form-group-description">
                  失敗したらデプロイを中止します。
                </p>
              </div>
              <div class="form-group-body">
                <label class="option">
                  <input
                    type="checkbox"
                    checked={{this.form.backupBeforeDeploy}}
                    data-test-field="backup_before_deploy"
                    {{on "change" (setChecked this.form "backupBeforeDeploy")}}
                  />
                  <span class="option-body">
                    <span class="option-label">
                      デプロイの前にバックアップを取る
                    </span>
                  </span>
                </label>
              </div>
            </div>

            {{#if this.form.drillAvailable}}
              <div class="form-group" data-test-drill-settings>
                <div>
                  <h3 class="form-group-title">リストアの訓練</h3>
                  <p class="form-group-description">
                    最新のスナップショットを本番から切り離した場所へ戻して、戻せることを確かめます。本番のデータやコンテナには触れません。
                  </p>
                </div>
                <div class="form-group-body">
                  <FormField
                    @label="定期の訓練"
                    @hint="夜間（日次のバックアップのあと）に、前回の訓練からこの日数がたっていれば訓練します。訓練のたびに、戻すデータをすべてストレージから取り出します。結果はバックアップタブに出ます。"
                    @error={{this.errors.restore_drill_days}}
                    data-test-field-group="restore_drill_days"
                    as |field|
                  >
                    <select
                      id={{field.id}}
                      aria-describedby={{field.describedBy}}
                      data-test-field="restore_drill_days"
                      {{on "change" this.chooseDrillDays}}
                    >
                      {{#each DRILL_INTERVALS key="days" as |choice|}}
                        <option
                          value={{choice.days}}
                          selected={{eq choice.days this.form.restoreDrillDays}}
                        >{{choice.label}}</option>
                      {{/each}}
                    </select>
                  </FormField>
                </div>
              </div>
            {{/if}}

            <div aria-live="polite">
              <ErrorMessage @error={{this.saveError}} />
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
                @busy={{this.saving}}
                @busyLabel="保存中…"
                data-test-backup-save
              >保存</Button>
              <p class="form-status" aria-live="polite">
                {{#if this.saved}}
                  <span class="form-saved" data-test-backup-saved>
                    <Icon @name="check" />
                    保存しました。次回のバックアップから反映されます。
                  </span>
                {{else if this.nothingToSave}}
                  <span data-test-backup-unchanged>変更はありません。</span>
                {{else}}
                  次回のバックアップから反映されます。
                {{/if}}
              </p>
            </div>
          </fieldset>
        </form>
      {{else}}
        <p class="muted" data-test-backup-settings-unavailable>
          バックアップの設定は、このサーバーではまだ利用できません。
        </p>
      {{/if}}
    </section>
  </template>
}
