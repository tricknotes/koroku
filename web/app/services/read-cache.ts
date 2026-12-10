import Service from '@ember/service';

/** Where one `Loadable` keeps its last value between two visits of a screen. */
export interface Kept<T> {
  read(): T | undefined;
  write(value: T): void;
  forget(): void;
}

/**
 * The last answer of the reads a screen starts with, by name. A screen that
 * is entered again (another tab and back, the list and back) shows it at
 * once and refreshes it behind, instead of starting from "loading".
 *
 * Only for what a screen displays. What a form is filled from is read
 * afresh: an old value there would be saved back as if it were chosen.
 *
 * It lives as long as the page, and is emptied when the session ends.
 */
export default class ReadCacheService extends Service {
  private values = new Map<string, unknown>();

  /** `key` is asked for on each use: an app's name may come from arguments. */
  slot<T>(key: () => string): Kept<T> {
    return {
      read: () => this.values.get(key()) as T | undefined,
      write: (value) => void this.values.set(key(), value),
      forget: () => void this.values.delete(key()),
    };
  }

  clear(): void {
    this.values.clear();
  }
}

declare module '@ember/service' {
  interface Registry {
    'read-cache': ReadCacheService;
  }
}
