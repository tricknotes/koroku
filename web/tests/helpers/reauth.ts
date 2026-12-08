import { click, settled } from '@ember/test-helpers';
import type { Fakes } from './fakes';

/** The re-login dialog's main button, beside any dialog under it. */
export const REAUTH_CONFIRM =
  '[data-test-dialog]:has([data-test-reauth-dialog]) [data-test-dialog-confirm]';

/** A session that logged in a moment ago (ARCHITECTURE 10.3). */
export function freshSession(): object {
  return {
    authenticated: true,
    user: { id: 1, login: 'octo', avatar_url: '' },
    reauth_until: new Date(Date.now() + 10 * 60 * 1000).toISOString(),
  };
}

/** A session whose login is older than ten minutes. */
export const STALE_SESSION = {
  authenticated: true,
  user: { id: 1, login: 'octo', avatar_url: '' },
  reauth_until: '2026-01-01T00:00:00Z',
};

/**
 * Logs in again from the dialog on screen: the login window opens, GitHub
 * is done, and the window tells this page, which reads the new session.
 */
export async function logInAgain(
  fakes: Fakes,
  session: object = freshSession(),
): Promise<void> {
  await click(REAUTH_CONFIRM);
  fakes.api.on('GET', '/api/session', session);
  fakes.browser.finishLogin();
  await settled();
}
