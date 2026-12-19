import Component from '@glimmer/component';
import { cached, tracked } from '@glimmer/tracking';
import { service } from '@ember/service';
import { on } from '@ember/modifier';
import { registerDestructor } from '@ember/destroyable';
import type Owner from '@ember/owner';
import type ApiService from 'koroku-console/services/api';
import type EventSourceService from 'koroku-console/services/event-source';
import type { Stream } from 'koroku-console/services/event-source';
import { parseCopyLog, type ParsedCopyLog } from 'koroku-console/utils/db-copy';
import DeployLogBuffer from 'koroku-console/utils/deploy-log-buffer';
import { drillStepLabel } from 'koroku-console/utils/restore-drill';
import type { RestoreDrill } from 'koroku-console/utils/types';
import Banner from './banner';
import Button, { buttonClass } from './button';
import DeploymentSteps from './deployment-steps';
import Icon from './icon';

type StreamState = 'streaming' | 'ended' | 'failed';

interface Signature {
  Element: HTMLDivElement;
  Args: {
    slug: string;
    drill: RestoreDrill;
    /** The log reached its end: the drill has its final status now. */
    onLogEnd?: () => unknown;
  };
}

/**
 * The log of one restore drill (ARCHITECTURE 10.12), step by step, live
 * over SSE while it runs: the check, each volume and dump, and the end.
 */
export default class RestoreDrillLog extends Component<Signature> {
  @service declare api: ApiService;
  @service('event-source') declare eventSource: EventSourceService;

  buffer = new DeployLogBuffer();

  @tracked streamState: StreamState = 'streaming';

  private stream: Stream | null = null;

  constructor(owner: Owner, args: Signature['Args']) {
    super(owner, args);
    this.open();
    registerDestructor(this, () => {
      this.stream?.close();
      this.buffer.stop();
    });
  }

  get url(): string {
    return this.api.restoreDrillLogUrl(this.args.slug, this.args.drill.id);
  }

  @cached
  get log(): ParsedCopyLog {
    const { status, finished_at } = this.args.drill;
    // A drill with warnings ran to its end, as one that succeeded.
    const log = parseCopyLog(this.buffer.lines, {
      status: status === 'warning' ? 'succeeded' : status,
      finished_at,
    });
    // A target that failed does not end the drill: its step is marked
    // from the drill's results (`Volume <name>`, `Dump of <name>`).
    for (const target of this.args.drill.targets) {
      if (target.status !== 'failed') continue;
      const step = log.steps.find(
        (entry) =>
          entry.key === target.kind &&
          entry.title.endsWith(` ${target.target}`),
      );
      if (step) step.state = 'failed';
    }
    return log;
  }

  get streamFailed(): boolean {
    return this.streamState === 'failed';
  }

  get waiting(): boolean {
    return this.streamState === 'streaming' && this.log.steps.length === 0;
  }

  reconnect = () => {
    this.stream?.close();
    this.buffer.clear();
    this.streamState = 'streaming';
    this.open();
  };

  private open(): void {
    this.stream = this.eventSource.open(this.url, {
      message: (line) => this.buffer.push(line),
      end: () => {
        this.stream?.close();
        this.buffer.flush();
        this.streamState = 'ended';
        void this.args.onLogEnd?.();
      },
      error: (closed) => {
        if (!closed) return;
        this.stream?.close();
        this.buffer.flush();
        this.streamState = 'failed';
      },
    });
  }

  <template>
    <div
      class="deploy-detail copy-detail drill-log"
      data-test-drill-log={{@drill.id}}
      ...attributes
    >
      <div class="deploy-detail-bar">
        <p class="copy-detail-title">訓練 #{{@drill.id}} のログ</p>
        <div class="deploy-detail-actions">
          <a
            class={{buttonClass "default" "small"}}
            href="{{this.url}}?format=text"
            target="_blank"
            rel="noopener noreferrer"
            data-test-drill-log-text
          >全文を開く<Icon @name="external" /></a>
        </div>
      </div>
      {{#if this.streamFailed}}
        <Banner @tone="error" data-test-drill-log-error>
          <:default>ログに接続できませんでした。</:default>
          <:actions>
            <Button @size="small" {{on "click" this.reconnect}}>再接続</Button>
          </:actions>
        </Banner>
      {{/if}}
      {{#if this.log.steps.length}}
        <DeploymentSteps
          @steps={{this.log.steps}}
          @label={{drillStepLabel}}
          @listLabel="訓練の手順"
        />
      {{else if this.waiting}}
        <p class="deploy-note">ログを待っています…</p>
      {{else}}
        <p class="deploy-note">ログは残っていません。</p>
      {{/if}}
    </div>
  </template>
}
