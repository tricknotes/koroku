import Component from '@glimmer/component';
import { service } from '@ember/service';
import { eq } from '@ember/helper';
import ConfirmDialog from './confirm-dialog';
import type SessionService from 'koroku-console/services/session';

/**
 * Asks for a new login when the API refuses a dangerous operation because
 * the login is older than ten minutes. The login runs in a window of its
 * own; once it ends, the refused operation goes on by itself
 * (ARCHITECTURE 10.3).
 */
export default class ReauthDialog extends Component {
  @service declare session: SessionService;

  <template>
    {{#if this.session.reauthStep}}
      {{#if (eq this.session.reauthStep "waiting")}}
        <ConfirmDialog
          @title="ログインのウィンドウで続けてください"
          @confirmLabel="ウィンドウを開き直す"
          @onConfirm={{this.session.openLoginWindow}}
          @onCancel={{this.session.cancelReauth}}
        >
          <p data-test-reauth-dialog="waiting">
            GitHub
            でのログインが終わると、この画面で操作を続けます。入力した内容はそのまま残ります。
          </p>
          <p>ウィンドウが見当たらないときは、開き直してください。</p>
        </ConfirmDialog>
      {{else if (eq this.session.reauthStep "blocked")}}
        <ConfirmDialog
          @title="ログインのウィンドウを開けませんでした"
          @confirmLabel="開き直す"
          @altLabel="このページで再ログイン"
          @onConfirm={{this.session.openLoginWindow}}
          @onAlt={{this.session.reauthenticateHere}}
          @onCancel={{this.session.cancelReauth}}
        >
          <p data-test-reauth-dialog="blocked">
            ブラウザーがポップアップを止めています。このサイトのポップアップを許可して開き直してください。
          </p>
          <p data-test-reauth-here-warning>
            「このページで再ログイン」では、このページを読み直すため、入力した内容は失われます。
          </p>
        </ConfirmDialog>
      {{else}}
        <ConfirmDialog
          @title="もう一度ログインしてください"
          @confirmLabel="GitHub で再ログイン"
          @onConfirm={{this.session.openLoginWindow}}
          @onCancel={{this.session.cancelReauth}}
        >
          <p data-test-reauth-dialog="ask">
            この操作には、直近 10 分以内のログインが必要です。
          </p>
          <p>
            別のウィンドウで GitHub
            にログインすると、この操作をそのまま続けます。入力した内容は消えません。
          </p>
        </ConfirmDialog>
      {{/if}}
    {{/if}}
  </template>
}
