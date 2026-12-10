import { tracked } from '@glimmer/tracking';
import {
  errorMessage,
  unavailability,
  type Unavailability,
} from 'koroku-console/utils/errors';
import type { Kept } from 'koroku-console/services/read-cache';

/**
 * Tracked state of one asynchronous read: the value, whether it is loading
 * and the error if it failed. `<AsyncView>` renders it.
 */
export default class Loadable<T> {
  @tracked value: T | null = null;
  @tracked error: unknown = null;
  @tracked loading = false;
  @tracked loaded = false;
  /**
   * The value on screen is older than it looks: the latest quiet refresh
   * failed and the previous value was kept.
   */
  @tracked stale = false;

  private sequence = 0;
  /** The value on screen is the kept one of an earlier visit. */
  private fromEarlier = false;

  /**
   * With `kept`, the value of an earlier visit is there from the start
   * and each new one is kept for the next.
   */
  constructor(
    private readonly fetcher: () => Promise<T>,
    private readonly kept?: Kept<T>,
  ) {
    const earlier = kept?.read();
    if (earlier !== undefined) {
      this.value = earlier;
      this.loaded = true;
      this.fromEarlier = true;
    }
  }

  /**
   * Fetches the value. With `quiet` the previous value stays visible while
   * the request runs and a failure keeps it (used for polling). The first
   * fetch over a value kept from an earlier visit is quiet too.
   */
  async load(options: { quiet?: boolean } = {}): Promise<void> {
    const sequence = ++this.sequence;
    const quiet = options.quiet || this.fromEarlier;
    this.fromEarlier = false;
    if (!quiet) this.loading = true;
    try {
      const value = await this.fetcher();
      if (sequence !== this.sequence) return;
      this.kept?.write(value);
      this.value = value;
      this.error = null;
      this.loaded = true;
      this.stale = false;
    } catch (error) {
      if (sequence !== this.sequence) return;
      if (quiet && this.loaded) {
        this.stale = true;
        return;
      }
      this.error = error;
    } finally {
      if (sequence === this.sequence) this.loading = false;
    }
  }

  reload = (): Promise<void> => this.load();

  /** Replaces the value without a request (after a mutation returned it). */
  set(value: T): void {
    this.sequence++;
    this.fromEarlier = false;
    this.kept?.write(value);
    this.value = value;
    this.error = null;
    this.loaded = true;
    this.loading = false;
    this.stale = false;
  }

  /** Forgets the value and any request still running (back to not loaded). */
  reset(): void {
    this.sequence++;
    this.fromEarlier = false;
    this.kept?.forget();
    this.value = null;
    this.error = null;
    this.loaded = false;
    this.loading = false;
    this.stale = false;
  }

  get unavailable(): Unavailability | null {
    return unavailability(this.error);
  }

  get errorMessage(): string {
    return this.error ? errorMessage(this.error) : '';
  }
}
