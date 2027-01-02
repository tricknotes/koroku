import type { App } from 'koroku-console/utils/types';

type Repository = Pick<App, 'repo_full_name' | 'repo_url'>;

/** Where the repository can be looked at, when that is a web address. */
export function repositoryUrl(app: Repository): string | null {
  if (app.repo_full_name) return `https://github.com/${app.repo_full_name}`;
  return /^https?:\/\//.test(app.repo_url) ? app.repo_url : null;
}

export function repositoryName(app: Repository): string {
  return app.repo_full_name || app.repo_url;
}
