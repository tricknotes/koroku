import Component from '@glimmer/component';
import { service } from '@ember/service';
import type Owner from '@ember/owner';
import { LinkTo } from '@ember/routing';
import { pageTitle } from 'ember-page-title';
import { buttonClass } from 'koroku-console/components/button';
import EmptyState from 'koroku-console/components/empty-state';
import type BrowserService from 'koroku-console/services/browser';

/**
 * Where the login window of a re-login lands: it tells the page that
 * opened it, which goes on with the refused operation, and closes
 * (ARCHITECTURE 10.3). A browser that keeps it open shows what to do.
 */
export default class ReauthenticatedTemplate extends Component {
  @service declare browser: BrowserService;

  constructor(owner: Owner, args: object) {
    super(owner, args);
    this.browser.announceLogin();
    this.browser.closeWindow();
  }

  <template>
    {{pageTitle "再ログインしました"}}

    <div class="box" data-test-reauthenticated>
      <EmptyState
        @title="再ログインしました"
        @description="このウィンドウは閉じてかまいません。元の画面で操作が続きます。"
      >
        <:action>
          <LinkTo
            @route="index"
            class={{buttonClass "default"}}
            data-test-back-to-list
          >
            アプリ一覧へ
          </LinkTo>
        </:action>
      </EmptyState>
    </div>
  </template>
}
