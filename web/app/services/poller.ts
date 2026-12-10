import Service, { service } from '@ember/service';
import { registerDestructor } from '@ember/destroyable';
import type BrowserService from './browser';

/**
 * Repeats a callback for as long as its owner lives. A service so tests can
 * register a fake and tick by hand instead of waiting on real timers.
 *
 * Nothing is asked for while the page is hidden (a background tab, a
 * minimised window): a console left open would otherwise keep koroku
 * running commands for screens nobody looks at. A tick that came due
 * meanwhile runs as soon as the page is shown again.
 */
export default class PollerService extends Service {
  @service declare browser: BrowserService;

  every(owner: object, interval: number, callback: () => unknown): void {
    let stopped = false;
    let waiting = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const tick = async () => {
      if (stopped) return;
      if (this.browser.hidden) {
        waiting = true;
        return;
      }
      try {
        await callback();
      } catch {
        // A failed refresh is retried on the next tick.
      }
      if (!stopped) timer = setTimeout(() => void tick(), interval);
    };

    timer = setTimeout(() => void tick(), interval);
    const stopWatching = this.browser.onShown(() => {
      if (!waiting) return;
      waiting = false;
      void tick();
    });
    registerDestructor(owner, () => {
      stopped = true;
      clearTimeout(timer);
      stopWatching();
    });
  }
}

declare module '@ember/service' {
  interface Registry {
    poller: PollerService;
  }
}
