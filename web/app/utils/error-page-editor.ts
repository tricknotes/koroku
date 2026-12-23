import { tracked } from '@glimmer/tracking';
import type ApiService from 'koroku-console/services/api';
import { errorMessage, fieldErrors } from './errors';
import Loadable from './loadable';
import type { ErrorPage } from './types';

/** The server's limit, on the UTF-8 bytes. */
export const MAX_ERROR_PAGE_BYTES = 64 * 1024;

const EMPTY = 'HTML を入力してください。';
const TOO_LONG = '64 KB までです。画像を小さくするか、CSS を減らしてください。';
const REFUSED = 'この内容は保存できません。HTML のテキストを入力してください。';

export const ERROR_PAGE_TEMPLATE = `<!doctype html>
<html lang="ja">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>ただいま利用できません</title>
<style>
  body { margin: 0; min-height: 100vh; display: grid; place-content: center;
         padding: 24px; box-sizing: border-box;
         font-family: system-ui, sans-serif; text-align: center; }
</style>
</head>
<body>
<h1>ただいま利用できません</h1>
<p>時間をおいて、もう一度開いてください。</p>
</body>
</html>
`;

export function byteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

/**
 * The error page of one app while it is edited (ARCHITECTURE 8.5). It is
 * saved on its own, next to the settings of the page it is on, whose guard
 * against leaving unsaved changes it takes part in.
 */
export default class ErrorPageEditor {
  @tracked editing = false;
  @tracked html = '';
  @tracked saving = false;
  @tracked saved = false;
  @tracked removed = false;
  @tracked error: unknown = null;
  @tracked fieldError = '';

  /** What the form held when it was opened. */
  private opened = '';

  readonly page: Loadable<ErrorPage>;

  constructor(
    private readonly api: ApiService,
    private readonly slug: string,
  ) {
    this.page = new Loadable(() => this.api.getErrorPage(this.slug));
  }

  get dirty(): boolean {
    return this.editing && this.html !== this.opened;
  }

  start = () => {
    const page = this.page.value;
    this.html = page?.configured ? page.html : ERROR_PAGE_TEMPLATE;
    this.opened = this.html;
    this.saved = false;
    this.removed = false;
    this.error = null;
    this.fieldError = '';
    this.editing = true;
  };

  cancel = () => {
    if (this.saving) return;
    this.editing = false;
  };

  input = (html: string) => {
    this.html = html;
    this.fieldError = '';
  };

  save = async (): Promise<boolean> => {
    if (this.saving) return false;
    this.error = null;
    this.fieldError = '';
    if (this.html.trim() === '') this.fieldError = EMPTY;
    else if (byteLength(this.html) > MAX_ERROR_PAGE_BYTES) {
      this.fieldError = TOO_LONG;
    }
    if (this.fieldError) return false;
    this.saving = true;
    try {
      this.page.set(await this.api.putErrorPage(this.slug, this.html));
      this.editing = false;
      this.saved = true;
      return true;
    } catch (error) {
      if (fieldErrors(error)['html']) this.fieldError = REFUSED;
      else this.error = error;
      return false;
    } finally {
      this.saving = false;
    }
  };

  remove = async (): Promise<void> => {
    this.saving = true;
    this.saved = false;
    this.error = null;
    try {
      this.page.set(await this.api.deleteErrorPage(this.slug));
      this.removed = true;
    } catch (error) {
      this.error = error;
      // The page may be gone already, or gone without being unpublished.
      void this.page.load({ quiet: true });
    } finally {
      this.saving = false;
    }
  };

  get errorText(): string {
    return this.error ? errorMessage(this.error) : '';
  }
}
