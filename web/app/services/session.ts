import Service, { service } from '@ember/service';
import { tracked } from '@glimmer/tracking';
import type RouterService from '@ember/routing/router-service';
import { ApiError } from 'koroku-console/utils/errors';
import type { ReauthMethod, SessionUser } from 'koroku-console/utils/types';
import type ApiService from './api';
import type BrowserService from './browser';

/** Where the OAuth flow starts; `return_to` brings the user back. */
export function loginUrl(returnTo?: string): string {
  if (!returnTo || returnTo === '/') return '/auth/github/login';
  return `/auth/github/login?return_to=${encodeURIComponent(returnTo)}`;
}

/** The page the login window comes back to; it tells this one and closes. */
export const REAUTHENTICATED_PATH = '/reauthenticated';

/**
 * The "log in again" dialog: asking, waiting for the login window, or
 * offering this page instead because the window was refused. For users with
 * a passkey: asking for it, or waiting for the browser's own dialog.
 */
export type ReauthStep =
  'ask' | 'waiting' | 'blocked' | 'passkey' | 'passkey-waiting';

/** Who is logged in, as reported by `GET /api/session`. */
export default class SessionService extends Service {
  @service declare api: ApiService;
  @service declare router: RouterService;
  @service declare browser: BrowserService;

  @tracked authenticated = false;
  @tracked user: SessionUser | null = null;
  /** `code` of the `?login_error=` redirect, kept for the login page. */
  @tracked loginError: string | null = null;
  /** Set when the session could not be determined at all. */
  @tracked loadError: unknown = null;
  /**
   * Until when (ms since the epoch) dangerous operations work without
   * logging in again; `null` when the server does not ask for it.
   */
  @tracked reauthUntil: number | null = null;
  /** How the user opens that window again (ARCHITECTURE 10.13). */
  @tracked reauthMethod: ReauthMethod = 'github';
  /** Why the last attempt to confirm with a passkey failed. */
  @tracked passkeyError: unknown = null;
  /** Where the "log in again" dialog is; `null` while it is closed. */
  @tracked reauthStep: ReauthStep | null = null;

  private reauthWaiters: ((done: boolean) => void)[] = [];
  private stopListening: (() => void) | null = null;
  private passkeyDialog: AbortController | null = null;

  private pending: Promise<void> | null = null;

  /** Loads the session once; later calls reuse the first result. */
  load(): Promise<void> {
    this.pending ??= this.fetchSession();
    return this.pending;
  }

  private async fetchSession(): Promise<void> {
    try {
      const session = await this.api.getSession();
      this.authenticated = session.authenticated;
      this.user = session.authenticated ? (session.user ?? null) : null;
      this.reauthUntil = session.reauth_until
        ? Date.parse(session.reauth_until)
        : null;
      this.reauthMethod = session.reauth_method ?? 'github';
    } catch (error) {
      this.pending = null;
      this.loadError = error;
    }
  }

  /** Forgets the session and shows the login page (also used on any 401). */
  invalidate(): void {
    this.authenticated = false;
    this.user = null;
    if (this.router.currentRouteName !== 'login') {
      this.router.transitionTo('login');
    }
  }

  /**
   * The owner may do everything and manages the members; a member only
   * what its roles allow (ARCHITECTURE 10.7). Older backends let in the
   * owner only and do not say so.
   */
  get isOwner(): boolean {
    return this.user?.owner ?? true;
  }

  /**
   * Whether a dangerous operation would be accepted now. Checked before a
   * plain link (a dump download) that cannot show the API's refusal.
   */
  get recentlyAuthenticated(): boolean {
    return this.reauthUntil === null || Date.now() < this.reauthUntil;
  }

  /** The user confirms with a passkey instead of logging in again. */
  get usesPasskey(): boolean {
    return this.reauthMethod === 'passkey';
  }

  /**
   * Asks for a new login or a passkey (the API refused with
   * `reauth_required`, naming the method) and resolves once the dialog ends:
   * true after the confirmation, false when the user gave up. Asking again
   * while the dialog is open joins it.
   */
  requestReauth(method = this.reauthMethod): Promise<boolean> {
    this.reauthUntil = 0;
    this.reauthMethod = method;
    this.reauthStep ??= this.usesPasskey ? 'passkey' : 'ask';
    return this.waitForReauth();
  }

  /**
   * Opens the GitHub login in its own window, or the browser's passkey
   * dialog, right away (a button that says so) and resolves like
   * `requestReauth`.
   */
  reauthenticate(): Promise<boolean> {
    const done = this.waitForReauth();
    if (this.usesPasskey) void this.confirmWithPasskey();
    else this.openLoginWindow();
    return done;
  }

  /**
   * Has the browser ask for a passkey. Has to run from a click: some
   * browsers show their dialog only then.
   */
  confirmWithPasskey = async (): Promise<void> => {
    const dialog = new AbortController();
    this.passkeyDialog = dialog;
    this.passkeyError = null;
    this.reauthStep = 'passkey-waiting';
    try {
      const options = await this.api.passkeyRequestOptions();
      const assertion = await this.browser.usePasskey(options, dialog.signal);
      const { reauth_until } = await this.api.confirmWithPasskey(assertion);
      this.reauthUntil = Date.parse(reauth_until);
      if (this.passkeyDialog === dialog) this.endReauth(true);
    } catch (error) {
      // Closed meanwhile: nobody is left to tell.
      if (this.passkeyDialog !== dialog) return;
      if (error instanceof ApiError && error.code === 'no_passkeys') {
        // The last one was deleted in another window.
        await this.refresh();
        this.reauthStep = 'ask';
        return;
      }
      this.passkeyError = error;
      this.reauthStep = 'passkey';
    }
  };

  /**
   * Starts the login in a window of its own, so this page keeps what was
   * typed (ARCHITECTURE 10.3). Has to run from a click, or the browser
   * refuses the window.
   */
  openLoginWindow = (): void => {
    this.stopListening ??= this.browser.onLogin(() => void this.loggedIn());
    this.reauthStep = this.browser.openWindow(loginUrl(REAUTHENTICATED_PATH))
      ? 'waiting'
      : 'blocked';
  };

  /** The login window was refused: log in with this page, losing the form. */
  reauthenticateHere = (): void => {
    this.browser.assign(loginUrl(this.router.currentURL ?? '/'));
  };

  cancelReauth = (): void => {
    this.endReauth(false);
  };

  /** Reads the session again: a login in another window changed it. */
  async refresh(): Promise<void> {
    this.pending = null;
    await this.load();
  }

  private waitForReauth(): Promise<boolean> {
    return new Promise((resolve) => this.reauthWaiters.push(resolve));
  }

  private async loggedIn(): Promise<void> {
    await this.refresh();
    this.endReauth(true);
  }

  private endReauth(done: boolean): void {
    this.stopListening?.();
    this.stopListening = null;
    const dialog = this.passkeyDialog;
    this.passkeyDialog = null;
    dialog?.abort();
    this.passkeyError = null;
    this.reauthStep = null;
    const waiters = this.reauthWaiters;
    this.reauthWaiters = [];
    for (const resolve of waiters) resolve(done);
  }

  async logout(): Promise<void> {
    await this.api.logout();
    this.invalidate();
  }
}

declare module '@ember/service' {
  interface Registry {
    session: SessionService;
  }
}
