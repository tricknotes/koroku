import Component from '@glimmer/component';
import { service } from '@ember/service';
import type Owner from '@ember/owner';
import { pageTitle } from 'ember-page-title';
import AsyncView from 'koroku-console/components/async-view';
import BackupSettings from 'koroku-console/components/backup-settings';
import LoadHookSettings from 'koroku-console/components/load-hook-settings';
import PitrSettings from 'koroku-console/components/pitr-settings';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import Loadable from 'koroku-console/utils/loadable';
import type SectionController from 'koroku-console/utils/section-controller';
import type { BackupOverview } from 'koroku-console/utils/types';

interface Signature {
  Args: { model: AppContext; controller: SectionController };
}

/**
 * What the backups take and how dumps go back in (ARCHITECTURE 9.1): the
 * backup targets, point-in-time recovery, the load hook and the command
 * after a copy. Without backups configured, only the load hook remains:
 * copying another app's data does not need them.
 */
export default class AppSettingsBackupsTemplate extends Component<Signature> {
  @service declare api: ApiService;

  overview = new Loadable<BackupOverview>(() => this.api.getBackups());

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    void this.overview.load();
  }

  focuses = (id: string): boolean => this.args.controller.section === id;

  <template>
    {{pageTitle "バックアップ"}}
    <div class="settings-page" data-test-settings-backups>
      <AsyncView
        @data={{this.overview}}
        @errorTitle="バックアップの状況を取得できませんでした"
        as |overview|
      >
        {{#if overview.configured}}
          <BackupSettings @model={{@model}} @focus={{this.focuses "backup"}} />
          <PitrSettings @model={{@model}} @focus={{this.focuses "pitr"}} />
        {{else}}
          <p class="muted settings-note" data-test-backups-unconfigured>
            バックアップが設定されていないため、バックアップの対象と時点指定の復旧は使えません。設定の方法はバックアップタブにあります。
          </p>
        {{/if}}
        <LoadHookSettings @model={{@model}} @section={{@controller.section}} />
      </AsyncView>
    </div>
  </template>
}
