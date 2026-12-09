import Component from '@glimmer/component';
import { service } from '@ember/service';
import { array } from '@ember/helper';
import type Owner from '@ember/owner';
import { pageTitle } from 'ember-page-title';
import IdleSleepSettings from 'koroku-console/components/idle-sleep-settings';
import MemorySettings from 'koroku-console/components/memory-settings';
import UnsavedSettingsGuard from 'koroku-console/components/unsaved-settings-guard';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import Loadable from 'koroku-console/utils/loadable';
import type SectionController from 'koroku-console/utils/section-controller';
import SettingsEditor, {
  IDLE_SLEEP_FIELDS,
} from 'koroku-console/utils/settings-editor';
import type { App, ServiceStatus } from 'koroku-console/utils/types';

interface Signature {
  Args: { model: AppContext; controller: SectionController };
}

/**
 * Memory (ARCHITECTURE 9.1): the limits and reservations of the services
 * (6.2, 9.5) and stopping the app while nobody uses it (8.4). The
 * resources tab shows what the services use against them.
 */
export default class AppSettingsResourcesTemplate extends Component<Signature> {
  @service declare api: ApiService;

  /** The running services, offered as names for a per-service value. */
  services = new Loadable<ServiceStatus[]>(() =>
    this.api.listServices(this.args.model.slug),
  );

  idleEditor: SettingsEditor;

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.idleEditor = new SettingsEditor(
      this.api,
      args.model,
      IDLE_SLEEP_FIELDS,
    );
    void this.services.load();
  }

  get app(): App {
    return this.args.model.app;
  }

  focuses = (id: string): boolean => this.args.controller.section === id;

  /** The next reservations come from the server: ask again. */
  saved = (app: App) => {
    this.args.model.set(app);
    void this.services.load({ quiet: true });
  };

  <template>
    {{pageTitle "リソース"}}
    <div class="settings-page" data-test-settings-resources>
      <MemorySettings
        @app={{this.app}}
        @services={{this.services.value}}
        @focus={{this.focuses "memory"}}
        @onSaved={{this.saved}}
      />
      <IdleSleepSettings
        @editor={{this.idleEditor}}
        @focus={{this.focuses "idle-sleep"}}
      />
    </div>
    <UnsavedSettingsGuard @editors={{array this.idleEditor}} @what="設定" />
  </template>
}
