// Restore drills of the mock API (ARCHITECTURE 10.12): the history of each
// app, the log a drill writes (as internal/drill would) and a manual drill
// that the mock finishes by itself. Nothing here is real.

import { snapshots } from './fixtures.mjs';

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const MIB = 1024 ** 2;

/** How long a manual drill takes in the mock. */
const MANUAL_DRILL = 9 * SECOND;

let nextId = 30;

function ago(ms) {
  return new Date(Date.now() - ms).toISOString();
}

function stamp(ms) {
  return new Date(ms).toISOString().replace(/\.\d{3}Z$/, 'Z');
}

const LOAD_HOOK =
  'pg_restore --clean --if-exists --no-owner -U "$POSTGRES_USER" -d "$POSTGRES_DB"';

/** The volume `uploads`, written out and verified. */
function volumeTarget(snapshotAgo, overrides = {}) {
  const [volume] = snapshots();
  return {
    kind: 'volume',
    target: 'uploads',
    snapshot_id: volume.id,
    snapshot_time: ago(snapshotAgo),
    status: 'succeeded',
    check: 'restored',
    reason: '',
    message: '',
    bytes: Math.round(200.4 * MIB),
    files: 1834,
    duration_ms: 13400,
    ...overrides,
  };
}

/**
 * The dump of `db`: loaded when the app has a load hook, otherwise only
 * read out of the repository.
 */
function dumpTarget(app, snapshotAgo, overrides = {}) {
  const dump = snapshots()[1];
  const loads = Boolean(app.load_hook_command);
  return {
    kind: 'dump',
    target: app.dump_hook_service || 'db',
    snapshot_id: dump.id,
    snapshot_time: ago(snapshotAgo),
    status: 'succeeded',
    check: loads ? 'loaded' : 'read',
    reason: loads ? '' : 'no_load_hook',
    message: loads ? '' : 'the app has no load hook',
    bytes: Math.round(18.4 * MIB),
    files: 0,
    duration_ms: loads ? 31200 : 2100,
    ...overrides,
  };
}

const ORDER = { succeeded: 0, warning: 1, failed: 2 };

/** The worst of the targets' outcomes is the drill's (ARCHITECTURE 10.12). */
function worst(targets) {
  return targets.reduce(
    (status, target) =>
      ORDER[target.status] > ORDER[status] ? target.status : status,
    'succeeded',
  );
}

/** A drill that started `startedAgo` ago and ended. */
function drill(startedAgo, targets, overrides = {}) {
  const took = targets.reduce((sum, t) => sum + t.duration_ms, 4 * SECOND);
  return {
    id: nextId++,
    trigger: 'scheduled',
    scope: 'all',
    status: worst(targets),
    error: '',
    started_at: ago(startedAgo),
    finished_at: ago(startedAgo - took),
    actor: null,
    targets,
    ...overrides,
  };
}

/** Every `days` days for a while, newest first, all of them fine. */
function routine(app, firstAgo, days, count = 3) {
  return Array.from({ length: count }, (_, n) => {
    const at = firstAgo + n * days * DAY;
    // Drills run at 04:00, the snapshots are from 03:00.
    return drill(at, [
      volumeTarget(at + HOUR),
      dumpTarget(app, at + HOUR - 20 * SECOND),
    ]);
  });
}

const OWNER = { id: 1, login: 'octo' };

const PG_RESTORE_ERROR = [
  'pg_restore: error: could not execute query: ERROR:  role "blog" does not exist',
  'Command was: ALTER TABLE public.posts OWNER TO blog;',
  'load hook: exit status 1',
].join('\n');

/**
 * The drills of each app in a scenario, newest first. `restore-drills`
 * shows every outcome: blog proves both of its targets (and once tried one
 * snapshot alone), blog-staging's
 * load hook fails, shop warns (an old volume snapshot, and too little
 * memory to load its dump) and has fallen behind its interval,
 * shop-staging has scheduled drills off.
 */
export function drillHistory(name, state) {
  const drills = new Map();
  if (name === 'restore-drills' || name === 'restore-drills-running') {
    const blog = state.apps.get('blog');
    const blogStaging = state.apps.get('blog-staging');
    const shop = state.apps.get('shop');
    const shopStaging = state.apps.get('shop-staging');
    const [latest, ...older] = routine(blog, 15 * HOUR, 7);
    drills.set('blog', [
      latest,
      // One snapshot picked from the list: it stands beside the drills of
      // every target without counting for the schedule.
      drill(3 * DAY + 6 * HOUR, [volumeTarget(4 * DAY + 16 * HOUR)], {
        trigger: 'manual',
        scope: 'snapshot',
        actor: OWNER,
      }),
      ...older,
    ]);
    drills.set('blog-staging', [
      drill(
        3 * HOUR,
        [
          volumeTarget(4 * HOUR),
          dumpTarget(blogStaging, 4 * HOUR - 20 * SECOND, {
            status: 'failed',
            check: '',
            reason: 'error',
            message: PG_RESTORE_ERROR,
            duration_ms: 24800,
          }),
        ],
        { trigger: 'manual', actor: OWNER },
      ),
      drill(2 * DAY + 15 * HOUR, [], {
        status: 'failed',
        error: 'interrupted: koroku restarted while the drill was running',
        finished_at: ago(2 * DAY + 15 * HOUR - 40 * SECOND),
      }),
      ...routine(blogStaging, 3 * DAY + 15 * HOUR, 1, 2),
    ]);
    drills.set('shop', [
      drill(29 * DAY + 15 * HOUR, [
        volumeTarget(3 * DAY + 16 * HOUR, {
          status: 'warning',
          reason: 'stale',
          message: 'the newest snapshot is 76h0m0s old (more than 48h0m0s)',
          bytes: Math.round(1.6 * 1024 * MIB),
          files: 12406,
          duration_ms: 71200,
        }),
        dumpTarget(shop, 29 * DAY + 16 * HOUR - 20 * SECOND, {
          check: 'read',
          status: 'warning',
          reason: 'memory',
          message:
            'the host has 612.4 MiB of memory available, less than the 1.0 GiB a drill may use',
          duration_ms: 3900,
        }),
      ]),
      ...routine(shop, 43 * DAY + 15 * HOUR, 14, 2),
    ]);
    drills.set('shop-staging', [
      drill(
        12 * DAY + 5 * HOUR,
        [
          volumeTarget(12 * DAY + 14 * HOUR),
          dumpTarget(shopStaging, 12 * DAY + 14 * HOUR - 20 * SECOND),
        ],
        { trigger: 'manual', actor: OWNER },
      ),
    ]);
    if (name === 'restore-drills-running') {
      const running = newDrill(blog, null, { startedAgo: 6 * SECOND });
      running.mockFinishAt = Date.now() + 10 * MINUTE;
      drills.get('blog').unshift(running);
    }
    return drills;
  }
  // Every other scenario: only the apps that chose an interval were
  // drilled, and it went well.
  for (const app of state.apps.values()) {
    if (!app.current_deployment || app.review || !app.restore_drill_days) {
      continue;
    }
    drills.set(app.slug, routine(app, 15 * HOUR, app.restore_drill_days));
  }
  return drills;
}

/** What a drill of `app` restores: every target, or one snapshot. */
function plannedTargets(app, snapshot) {
  const all = [volumeTarget(9 * HOUR), dumpTarget(app, 9 * HOUR - 20 * SECOND)];
  if (!snapshot) return all;
  const kind = snapshot.kind;
  const base = all.find((target) => target.kind === kind) ?? all[0];
  return [
    {
      ...base,
      target: snapshot.target,
      snapshot_id: snapshot.id,
      snapshot_time: snapshot.time,
    },
  ];
}

/** A manual drill, running; `settleDrills` finishes it. */
export function newDrill(
  app,
  snapshot,
  { actor = OWNER, startedAgo = 0 } = {},
) {
  return {
    id: nextId++,
    trigger: 'manual',
    scope: snapshot ? 'snapshot' : 'all',
    status: 'running',
    error: '',
    started_at: ago(startedAgo),
    finished_at: null,
    actor,
    targets: [],
    mockTargets: plannedTargets(app, snapshot),
    mockFinishAt: Date.now() + MANUAL_DRILL - startedAgo,
  };
}

/** Ends the drills whose time is up. */
export function settleDrills(state) {
  for (const list of state.drills?.values() ?? []) {
    for (const entry of list) {
      if (entry.status !== 'running' || entry.mockFinishAt > Date.now()) {
        continue;
      }
      entry.targets = entry.mockTargets;
      entry.status = worst(entry.targets);
      entry.finished_at = new Date().toISOString();
    }
  }
}

export function drillJson(entry) {
  const { mockFinishAt, mockTargets, ...json } = entry;
  void mockFinishAt;
  void mockTargets;
  return json;
}

/**
 * `GET /api/apps/{slug}/restore-drills`: the next scheduled drill counts
 * from the latest drill of every target, at 04:00 (JST) at the earliest
 * tomorrow.
 */
export function drillList(state, app) {
  const days = app.restore_drill_days ?? 0;
  if (!state.backups.configured) {
    return {
      configured: false,
      days,
      next_at: null,
      overdue: false,
      drills: [],
    };
  }
  const list = state.drills.get(app.slug) ?? [];
  const full = list.find((entry) => entry.scope === 'all');
  const last = full ? Date.parse(full.started_at) : null;
  let next = null;
  let overdue = false;
  if (days > 0) {
    const due = (last ?? Date.now()) + days * DAY;
    next = nextFourOClock(Math.max(due, Date.now()));
    overdue = last !== null && Date.now() - last > 2 * days * DAY;
  }
  return {
    configured: true,
    days,
    next_at: next ? new Date(next).toISOString() : null,
    overdue,
    drills: list.map(drillJson),
  };
}

/** 04:00 JST (19:00 UTC) on or after `ms`. */
function nextFourOClock(ms) {
  const at = new Date(ms);
  at.setUTCHours(19, 0, 0, 0);
  if (at.getTime() < ms) at.setUTCDate(at.getUTCDate() + 1);
  return at.getTime();
}

/** Apps whose latest finished drill of every target did not succeed. */
export function drillProblems(state, visible) {
  const problems = [];
  for (const [slug, list] of state.drills ?? []) {
    if (!visible(slug)) continue;
    const latest = list.find(
      (entry) => entry.scope === 'all' && entry.status !== 'running',
    );
    if (latest && latest.status !== 'succeeded') {
      problems.push({ app: slug, status: latest.status });
    }
  }
  return problems;
}

/** The lines of a drill's log, each with when it is written. */
function script(entry, app) {
  const slug = app?.slug ?? 'app';
  const project = `korokudrill-${slug}-${entry.id}`;
  const targets =
    entry.status === 'running' ? entry.mockTargets : entry.targets;
  const lines = [
    [0, `check Restore drill of ${slug}`],
    [
      0,
      `Nothing of ${slug} is touched: snapshots are restored into a scratch directory and an isolated project.`,
    ],
  ];
  let at = 1;
  const size = (bytes) => `${(bytes / MIB).toFixed(1)} MiB`;
  for (const target of targets) {
    const taken = target.snapshot_time
      ? stamp(Date.parse(target.snapshot_time))
      : '';
    if (target.kind === 'volume') {
      lines.push([at, `volume Volume ${target.target}`]);
      lines.push([
        at,
        `Snapshot ${target.snapshot_id}, taken ${taken}, ${size(target.bytes)}.`,
      ]);
      if (target.reason === 'disk') {
        lines.push([at, `Skipped: ${target.message}.`]);
      } else {
        lines.push([
          at + 1,
          `restic | restoring snapshot ${target.snapshot_id} to /var/lib/koroku/restore-drills/${entry.id}/${target.target}`,
        ]);
        lines.push([
          at + 12,
          `restic | Summary: Restored ${target.files} files/dirs (${size(target.bytes)}) in 0:12`,
        ]);
        lines.push([
          at + 13,
          `Restored and verified ${target.files} files, ${size(target.bytes)}.`,
        ]);
      }
      at += 14;
      continue;
    }
    lines.push([at, `dump Dump of ${target.target}`]);
    lines.push([
      at,
      `Snapshot ${target.snapshot_id}, taken ${taken}, ${size(target.bytes)}.`,
    ]);
    if (target.check === 'read') {
      const why =
        target.reason === 'memory'
          ? 'not enough free memory to start the isolated container'
          : target.reason === 'no_load_hook'
            ? 'the app has no load hook'
            : 'the load hook cannot run isolated';
      lines.push([at + 1, `Reading the dump only: ${why}.`]);
      lines.push([at + 3, `Read ${size(target.bytes)}.`]);
      at += 4;
      continue;
    }
    lines.push([
      at + 1,
      `Starting service ${target.target} alone in project ${project}: internal network only, no published ports, new volumes, at most 1 CPU and 1g of memory.`,
    ]);
    lines.push([
      at + 3,
      `compose | Container ${project}-${target.target}-1  Started`,
    ]);
    lines.push([
      at + 9,
      `compose | Container ${project}-${target.target}-1  Healthy`,
    ]);
    lines.push([
      at + 9,
      `Loading the dump with the load hook: ${app?.load_hook_command || LOAD_HOOK}`,
    ]);
    if (target.status === 'failed') {
      for (const line of target.message.split('\n')) {
        lines.push([at + 20, `load | ${line}`]);
      }
    } else {
      lines.push([at + 28, `Loaded ${size(target.bytes)} with the load hook.`]);
    }
    lines.push([at + 30, `Removed project ${project} and its volumes.`]);
    at += 31;
  }
  if (entry.error) {
    lines.push([at, `failed Drill failed: ${entry.error}`]);
    return lines;
  }
  for (const target of targets) {
    lines.push([
      at,
      `Result: ${target.kind} ${target.target}: ${target.status} ${target.message.split('\n')[0]}`.trimEnd(),
    ]);
  }
  const status = worst(targets);
  // The server ends a drill whose target failed with a failed headline.
  lines.push([
    at,
    status === 'failed'
      ? 'failed Restore drill failed'
      : `done Restore drill ${status}`,
  ]);
  return lines;
}

const STEP = /^(check|volume|dump|done|failed) /;

/** The log of a drill; a running one is fed as its time passes. */
export function drillLog(entry, app) {
  const start = Date.parse(entry.started_at);
  const raw = script(entry, app);
  const last = raw[raw.length - 1][0] || 1;
  const all = raw.map(([seconds, text]) => ({
    at: start + seconds * SECOND,
    seconds,
    text: STEP.test(text)
      ? `==> ${stamp(start + seconds * SECOND)} ${text}`
      : text,
  }));
  const running = entry.status === 'running';
  // The mock squeezes the script into the time the drill takes.
  const scale = running ? (entry.mockFinishAt - start) / (last * SECOND) : 1;
  const due = (line) =>
    !running || start + line.seconds * SECOND * scale <= Date.now();
  let sent = all.filter(due);
  const lines = sent.map((line) => line.text);
  if (!running) return { lines, end: entry.status };
  return {
    lines,
    next: () => {
      const more = all.filter((line) => due(line) && !sent.includes(line));
      sent = [...sent, ...more];
      if (entry.status !== 'running') {
        const rest = all.filter((line) => !sent.includes(line));
        sent = all;
        return {
          lines: [...more, ...rest].map((line) => line.text),
          end: entry.status,
        };
      }
      return { lines: more.map((line) => line.text) };
    },
  };
}
