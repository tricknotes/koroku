import Service from '@ember/service';

/**
 * Carries "a login just finished" between the console's windows. The login
 * window cannot reach the page that opened it through `window.opener`: the
 * console sends `Cross-Origin-Opener-Policy: same-origin`, so the trip
 * through GitHub cuts the link (ARCHITECTURE 10.3).
 */
const LOGIN_CHANNEL = 'koroku-login';

/**
 * Things only the browser can do for the page: navigation that leaves the
 * SPA (downloads, full reloads, the login window), messages between the
 * console's windows and the clipboard. Kept behind a service so
 * tests can observe them instead of leaving the test page.
 */
export default class BrowserService extends Service {
  /** Query string of the page as it was loaded (`?login_error=...`). */
  get search(): string {
    return window.location.search;
  }

  /** The page is not on screen: a background tab or a minimised window. */
  get hidden(): boolean {
    return document.hidden;
  }

  /** Calls `handler` whenever the page comes back on screen; returns how to stop. */
  onShown(handler: () => void): () => void {
    const listener = () => {
      if (!document.hidden) handler();
    };
    document.addEventListener('visibilitychange', listener);
    return () => document.removeEventListener('visibilitychange', listener);
  }

  assign(url: string): void {
    window.location.assign(url);
  }

  reload(): void {
    window.location.reload();
  }

  /** Opens `url` in a small window of its own; false when it was refused. */
  openWindow(url: string): boolean {
    return (
      window.open(url, 'koroku-login', 'popup,width=520,height=720') !== null
    );
  }

  /** Closes this window; browsers allow it only for a window a script opened. */
  closeWindow(): void {
    window.close();
  }

  /** Tells the console's other windows that a login finished. */
  announceLogin(): void {
    const channel = new BroadcastChannel(LOGIN_CHANNEL);
    channel.postMessage('login');
    channel.close();
  }

  /** Calls `handler` when another window announces a login; returns how to stop. */
  onLogin(handler: () => void): () => void {
    const channel = new BroadcastChannel(LOGIN_CHANNEL);
    channel.onmessage = () => handler();
    return () => channel.close();
  }

  /** Puts text on the clipboard; rejects when the browser refuses. */
  async copy(text: string): Promise<void> {
    await navigator.clipboard.writeText(text);
  }
}

declare module '@ember/service' {
  interface Registry {
    browser: BrowserService;
  }
}
