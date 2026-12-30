/** One service and whether it receives the app's variables. */
export interface EnvServiceChoice {
  name: string;
  receives: boolean;
  /** The app has no container of that name (known only once it answered). */
  unknown: boolean;
}

/**
 * The services to choose from (ARCHITECTURE 6): the app's own, and the
 * names in the setting or typed in that it does not have. `running` is null
 * while the app's services are not known.
 */
export function envServiceChoices(from: {
  running: string[] | null;
  excluded: string[];
  also: string[];
}): EnvServiceChoice[] {
  const own = new Set(from.running ?? []);
  const names = new Set([...own, ...from.excluded, ...from.also]);
  return [...names].sort().map((name) => ({
    name,
    receives: !from.excluded.includes(name),
    unknown: from.running !== null && !own.has(name),
  }));
}
