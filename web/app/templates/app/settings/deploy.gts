import Component from '@glimmer/component';
import { service } from '@ember/service';
import { array } from '@ember/helper';
import type Owner from '@ember/owner';
import { pageTitle } from 'ember-page-title';
import DeploySettings from 'koroku-console/components/deploy-settings';
import ReviewAppsPermission from 'koroku-console/components/review-apps-permission';
import UnsavedSettingsGuard from 'koroku-console/components/unsaved-settings-guard';
import type ApiService from 'koroku-console/services/api';
import type AppContext from 'koroku-console/utils/app-context';
import focusSection from 'koroku-console/modifiers/focus-section';
import { hasReviewTab } from 'koroku-console/utils/review';
import type SectionController from 'koroku-console/utils/section-controller';
import SettingsEditor, {
  DEPLOY_SETTINGS_FIELDS,
} from 'koroku-console/utils/settings-editor';

interface Signature {
  Args: { model: AppContext; controller: SectionController };
}

/**
 * How deployments are queued and carried out (ARCHITECTURE 9.1): automatic
 * deployment, the promotion source, blue/green, the safeguards, and
 * whether review apps may be created (9.9). The deploy tab shows a summary
 * of them.
 */
export default class AppSettingsDeployTemplate extends Component<Signature> {
  @service declare api: ApiService;

  editor: SettingsEditor;

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.editor = new SettingsEditor(
      this.api,
      args.model,
      DEPLOY_SETTINGS_FIELDS,
    );
  }

  get showsReviewPermission(): boolean {
    return hasReviewTab(this.args.model.app);
  }

  get focusReviewPermission(): boolean {
    return this.args.controller.section === 'review-apps-permission';
  }

  <template>
    {{pageTitle "デプロイ"}}
    <div class="settings-page" data-test-settings-deploy>
      <DeploySettings
        @editor={{this.editor}}
        @section={{@controller.section}}
      />
      {{#if this.showsReviewPermission}}
        <ReviewAppsPermission
          id="review-apps-permission"
          tabindex="-1"
          data-settings-section="review-apps-permission"
          @context={{@model}}
          {{focusSection this.focusReviewPermission}}
        />
      {{/if}}
    </div>
    <UnsavedSettingsGuard @editors={{array this.editor}} @what="設定" />
  </template>
}
