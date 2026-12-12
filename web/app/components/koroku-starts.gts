import type { TOC } from '@ember/component/template-only';
import {
  previousEndLabel,
  previousEndNote,
  previousEndStatus,
  systemdResult,
} from 'koroku-console/utils/koroku-starts';
import type { KorokuStart } from 'koroku-console/utils/types';
import RelativeTime from './relative-time';
import StatusIndicator from './status-indicator';

/**
 * koroku's own starts, newest first, with how the process before each
 * ended as systemd judged it (ARCHITECTURE 10.11). Ends that were not on
 * purpose say what happened and where to look.
 */
const KorokuStarts: TOC<{ Args: { starts: KorokuStart[] } }> = <template>
  <section class="pane" aria-labelledby="starts-title" data-test-koroku-starts>
    <div class="pane-header">
      <h2 class="pane-title" id="starts-title">koroku の起動</h2>
    </div>
    <p class="pane-description">
      新しい順に
      {{@starts.length}}
      件。前回の終わり方は、systemd
      の判定です。応答がなかった時間そのものは、外の死活監視の記録で確かめてください。
    </p>
    <ul class="box job-rows">
      {{#each @starts as |start|}}
        <li
          class="job"
          data-test-koroku-start={{start.previous_end}}
          data-unexpected={{if start.unexpected "true"}}
        >
          <span class="job-name">
            <RelativeTime @time={{start.started_at}} />
          </span>
          <span class="job-state">
            <StatusIndicator
              @kind={{previousEndStatus start}}
              @label={{previousEndLabel start.previous_end}}
              @quiet={{if start.unexpected false true}}
            />
          </span>
          <dl class="job-facts">
            <div>
              <dt>版</dt>
              <dd class="mono">{{start.version}}</dd>
            </div>
            {{#if start.host_rebooted}}
              <div data-test-host-rebooted>
                <dt>ホスト</dt>
                <dd>再起動をまたいだ</dd>
              </div>
            {{/if}}
          </dl>
          {{#if start.unexpected}}
            <p class="job-note" data-test-koroku-start-note>
              {{previousEndNote start.previous_end}}
              {{#if (systemdResult start)}}
                <code class="mono">{{systemdResult start}}</code>
              {{/if}}
            </p>
          {{/if}}
        </li>
      {{/each}}
    </ul>
  </section>
</template>;

export default KorokuStarts;
