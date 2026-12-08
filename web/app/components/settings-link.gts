import type { TOC } from '@ember/component/template-only';
import { hash } from '@ember/helper';
import { LinkTo } from '@ember/routing';
import { buttonClass } from 'koroku-console/components/button';
import { can } from 'koroku-console/utils/roles';
import type { App } from 'koroku-console/utils/types';

function linkLabel(app: App): string {
  return can(app, 'manage') ? '設定を変える' : '設定を見る';
}

/**
 * The way from what a tab shows to the settings behind it (ARCHITECTURE
 * 9.1): a page of the settings tab, opened at one of its sections.
 */
const SettingsLink: TOC<{
  Element: HTMLAnchorElement;
  Args: {
    app: App;
    /** The settings page, e.g. `app.settings.deploy`. */
    route: string;
    /** The section of that page to open at. */
    section?: string;
  };
}> = <template>
  <LinkTo
    @route={{@route}}
    @model={{@app.slug}}
    @query={{hash section=@section}}
    class={{buttonClass "default" "small"}}
    data-test-settings-link={{@route}}
    ...attributes
  >{{linkLabel @app}}</LinkTo>
</template>;

export default SettingsLink;
