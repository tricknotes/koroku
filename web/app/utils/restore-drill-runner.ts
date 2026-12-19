import { tracked } from '@glimmer/tracking';
import type ApiService from 'koroku-console/services/api';
import Loadable from './loadable';
import { latestFinishedDrill, runningDrill } from './restore-drill';
import type { RestoreDrill, RestoreDrills, Snapshot } from './types';

/**
 * The restore drills of one app on the backups tab (ARCHITECTURE 10.12):
 * their list, starting one (of every target, or of one snapshot from the
 * snapshot list) and which drill is open. Shared by the drill section and
 * the snapshot rows, which both start drills.
 */
export default class RestoreDrillRunner {
  list: Loadable<RestoreDrills>;

  @tracked starting = false;
  @tracked startError: unknown = null;
  /** The snapshot a drill was just started for from its row; null if none. */
  @tracked startedFor: Snapshot | null = null;
  /** The drill whose result is shown; null for the latest. */
  @tracked openId: number | null = null;
  /** Whether the log of the shown drill is open. */
  @tracked logOpen = false;

  constructor(
    private readonly api: ApiService,
    private readonly slug: string,
  ) {
    this.list = new Loadable<RestoreDrills>(() =>
      this.api.listRestoreDrills(this.slug),
    );
  }

  get drills(): RestoreDrill[] {
    return this.list.value?.drills ?? [];
  }

  get running(): RestoreDrill | null {
    return runningDrill(this.drills);
  }

  /** A drill runs or is being started: no second one is offered. */
  get busy(): boolean {
    return this.starting || this.running !== null;
  }

  /**
   * The drill whose targets are shown: the one chosen in the history, else
   * a running one (its progress), else the latest that ended.
   */
  get shown(): RestoreDrill | null {
    const drills = this.drills;
    return (
      drills.find((drill) => drill.id === this.openId) ??
      this.running ??
      latestFinishedDrill(drills) ??
      null
    );
  }

  load(): Promise<void> {
    return this.list.load();
  }

  /** Follows a running drill until it ends. */
  async follow(): Promise<void> {
    if (!this.running) return;
    await this.list.load({ quiet: true });
  }

  open(drill: RestoreDrill): void {
    this.openId = drill.id;
    this.logOpen = true;
  }

  toggleLog(): void {
    this.logOpen = !this.logOpen;
  }

  /**
   * Starts a drill: of every target of the app, or of `snapshot` only. The
   * new drill is shown with its log, so its progress can be followed.
   */
  async start(snapshot?: Snapshot): Promise<void> {
    if (this.busy) return;
    this.starting = true;
    this.startError = null;
    this.startedFor = null;
    try {
      const drill = await this.api.startRestoreDrill(this.slug, snapshot?.id);
      const current = this.list.value;
      if (current) {
        this.list.set({
          ...current,
          drills: [drill, ...current.drills.filter((d) => d.id !== drill.id)],
        });
      }
      this.openId = drill.id;
      this.logOpen = true;
      this.startedFor = snapshot ?? null;
    } catch (error) {
      this.startError = error;
    } finally {
      this.starting = false;
    }
    // The next scheduled drill counts from this one.
    await this.list.load({ quiet: true });
  }
}
