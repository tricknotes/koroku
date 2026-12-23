import Component from '@glimmer/component';
import { tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import type Owner from '@ember/owner';
import type RouterService from '@ember/routing/router-service';
import type Transition from '@ember/routing/transition';
import ConfirmDialog from 'koroku-console/components/confirm-dialog';

const DEPLOY_ROUTE = 'app.deploy';

/** Edits that are saved on their own; `save` resolves true once they are. */
interface GuardedEditor {
  readonly dirty: boolean;
  readonly saving: boolean;
  save: () => Promise<boolean>;
}

interface Signature {
  Args: {
    /** The edits of the page, each saved on its own. */
    editors: GuardedEditor[];
    /** What has unsaved changes, as the dialog names it ("設定"). */
    what: string;
  };
}

/**
 * Leaving a settings page with unsaved changes would drop them, and going
 * to the deploy tab (its tab or the header's button) would deploy the saved
 * settings: asks first (ARCHITECTURE 9.1). Moving to a section of the same
 * page does not ask. Render it once on a page that edits settings.
 */
export default class UnsavedSettingsGuard extends Component<Signature> {
  @service declare router: RouterService;

  /** The move held back because of unsaved changes. */
  @tracked pending: Transition | null = null;
  /** The move held back is to the deploy tab. */
  @tracked toDeploy = false;
  private approved = false;

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.router.on('routeWillChange', this.guard);
  }

  willDestroy(): void {
    super.willDestroy();
    this.router.off('routeWillChange', this.guard);
  }

  guard = (transition: Transition) => {
    if (this.approved || transition.isAborted) return;
    if (transition.to?.name === transition.from?.name) return;
    if (!this.dirty.length) return;
    transition.abort();
    this.toDeploy = transition.to?.name === DEPLOY_ROUTE;
    this.pending = transition;
  };

  /** One string: line breaks in the template would put spaces between the sentences. */
  get message(): string {
    const ask = this.toDeploy
      ? 'デプロイは保存済みの設定で行われます。保存してからデプロイの画面に進みますか？'
      : '保存してから移動しますか？';
    return `${this.args.what}に保存していない変更があります。${ask}保存せずに進むと、変更は破棄されます。`;
  }

  get dirty(): GuardedEditor[] {
    return this.args.editors.filter((editor) => editor.dirty);
  }

  get saving(): boolean {
    return this.args.editors.some((editor) => editor.saving);
  }

  saveAndLeave = async () => {
    const transition = this.pending;
    if (!transition) return;
    this.pending = null;
    // A production change asks once more; the move waits for that answer.
    for (const editor of this.dirty) {
      if (!(await editor.save())) return;
    }
    this.leave(transition);
  };

  leaveWithoutSaving = () => {
    const transition = this.pending;
    this.pending = null;
    if (transition) this.leave(transition);
  };

  cancel = () => {
    this.pending = null;
  };

  private leave(transition: Transition): void {
    this.approved = true;
    transition.retry();
  }

  <template>
    {{#if this.pending}}
      <ConfirmDialog
        @title="保存していない変更があります"
        @confirmLabel="保存して進む"
        @altLabel="保存せずに進む"
        @busy={{this.saving}}
        @onConfirm={{this.saveAndLeave}}
        @onAlt={{this.leaveWithoutSaving}}
        @onCancel={{this.cancel}}
      >
        <p data-test-unsaved-dialog>{{this.message}}</p>
      </ConfirmDialog>
    {{/if}}
  </template>
}
