import Component from '@glimmer/component';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { eq } from '@ember/helper';
import { LinkTo } from '@ember/routing';
import type RouterService from '@ember/routing/router-service';
import { pageTitle } from 'ember-page-title';
import type AppContext from 'koroku-console/utils/app-context';
import { inputValue } from 'koroku-console/utils/dom';
import { canDeleteApp } from 'koroku-console/utils/roles';
import type { App } from 'koroku-console/utils/types';

/** One page of the settings tab (ARCHITECTURE 9.1). */
interface SettingsPage {
  route: string;
  title: string;
}

interface Signature {
  Args: { model: AppContext };
}

/**
 * The settings tab: every setting of the app, on one page per concern
 * (ARCHITECTURE 9.1). A list beside the page picks it on a wide screen, a
 * select above it on a narrow one.
 */
export default class AppSettingsTemplate extends Component<Signature> {
  @service declare router: RouterService;

  get app(): App {
    return this.args.model.app;
  }

  get pages(): SettingsPage[] {
    const pages: SettingsPage[] = [
      { route: 'app.settings.index', title: '一般' },
      { route: 'app.settings.publish', title: '公開' },
      { route: 'app.settings.deploy', title: 'デプロイ' },
      { route: 'app.settings.resources', title: 'リソース' },
      { route: 'app.settings.backups', title: 'バックアップ' },
    ];
    if (canDeleteApp(this.app)) {
      pages.push({ route: 'app.settings.danger', title: '危険な操作' });
    }
    return pages;
  }

  /** `<LinkTo>` adds the `active` class; assistive technology needs this. */
  current = (route: string): 'page' | undefined =>
    this.router.currentRouteName === route ? 'page' : undefined;

  open = (event: Event) => {
    this.router.transitionTo(inputValue(event), this.app.slug);
  };

  <template>
    {{pageTitle "設定"}}
    <div class="settings-layout" data-test-settings>
      <nav
        class="settings-index"
        aria-label="設定の項目"
        data-test-settings-index
      >
        <ul>
          {{#each this.pages key="route" as |page|}}
            <li>
              <LinkTo
                @route={{page.route}}
                @model={{this.app.slug}}
                aria-current={{this.current page.route}}
                data-test-settings-page-link={{page.route}}
              >{{page.title}}</LinkTo>
            </li>
          {{/each}}
        </ul>
      </nav>

      <div class="settings-jump" data-test-settings-jump>
        <label for="settings-jump-select">設定の項目</label>
        <select
          id="settings-jump-select"
          data-test-settings-jump-select
          {{on "change" this.open}}
        >
          {{#each this.pages key="route" as |page|}}
            <option
              value={{page.route}}
              selected={{eq page.route this.router.currentRouteName}}
            >{{page.title}}</option>
          {{/each}}
        </select>
      </div>

      <div class="settings-content">
        {{outlet}}
      </div>
    </div>
  </template>
}
