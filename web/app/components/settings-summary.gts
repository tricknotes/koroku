import type { TOC } from '@ember/component/template-only';
import SettingsLink from 'koroku-console/components/settings-link';
import TabSection from 'koroku-console/components/tab-section';
import type { App } from 'koroku-console/utils/types';

/**
 * The settings behind what a tab shows, read only, with a link to the
 * settings page that changes them (ARCHITECTURE 9.1). The block holds the
 * `<dt>`/`<dd>` pairs of the summary.
 */
const SettingsSummary: TOC<{
  Element: HTMLElement;
  Args: {
    app: App;
    title: string;
    /** The settings page, e.g. `app.settings.deploy`. */
    route: string;
    /** The section of that page to open at. */
    section?: string;
  };
  Blocks: { default: [] };
}> = <template>
  <TabSection
    @title={{@title}}
    class="settings-summary"
    data-test-settings-summary
    ...attributes
  >
    <:actions>
      <SettingsLink @app={{@app}} @route={{@route}} @section={{@section}} />
    </:actions>
    <:default>
      <dl class="readout settings-summary-list">
        {{yield}}
      </dl>
    </:default>
  </TabSection>
</template>;

export default SettingsSummary;
