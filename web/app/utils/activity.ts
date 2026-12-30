// Japanese sentences for the activity of an app (`GET /api/apps/{slug}/
// activity`, ARCHITECTURE 10.7). The server records an action and a small
// JSON of details (docs/API.md); the console words them here.

import { formatBytes, formatDateTimeJst } from 'koroku-console/utils/format';
import { roleLabel } from './roles';
import { ENVIRONMENT_LABELS } from './status';
import { COMPOSE_SOURCE_LABELS } from './compose-source';
import type {
  ActivityEntry,
  AppRole,
  ComposeSource,
  Environment,
} from './types';

/** What an entry says: one line, and the specifics below it. */
export interface ActivityText {
  summary: string;
  details: string[];
}

/** Settings by the JSON name the server records, as the settings tab calls them. */
const SETTING_LABELS: Record<string, string> = {
  repo_full_name: 'リポジトリ',
  repo_url: 'リポジトリの URL',
  repo_id: 'リポジトリの ID',
  default_branch: '既定のブランチ',
  compose_path: 'Compose ファイルのパス',
  compose_source: 'Compose の置き場所',
  compose_content: 'koroku に書いた Compose',
  web_service: '公開するサービス',
  web_port: 'コンテナ側のポート',
  healthcheck_path: 'ヘルスチェックのパス',
  environment: '環境',
  relax_policy: 'ポリシー検査を緩める',
  memory_limit: 'メモリ上限（既定）',
  service_memory_limits: 'サービスごとのメモリ上限',
  memory_reservation: 'メモリの予約（本番）',
  service_memory_reservations: 'サービスごとのメモリの予約（本番）',
  backup_exclude_volumes: 'バックアップから外す volume',
  dump_hook_service: 'ダンプフックのサービス',
  dump_hook_command: 'ダンプフックのコマンド',
  backup_before_deploy: 'デプロイ前のバックアップ',
  dump_interval_hours: 'ダンプの間隔（時間）',
  restore_drill_days: 'リストアの訓練の間隔（日）',
  pitr_service: '時点指定の復旧のサービス',
  load_hook_service: 'ロードフックのサービス',
  load_hook_command: 'ロードフックのコマンド',
  post_load_service: 'コピー後のコマンドのサービス',
  post_load_command: 'コピー後のコマンド',
  env_source: '必要な環境変数の照合元',
  env_example_path: '.env.example のパス',
  env_excluded_services: '環境変数を渡さないサービス',
  access_protection: 'アクセスの保護',
  protection_exempt_paths: '保護を外すパス',
  auto_deploy: 'push での自動デプロイ',
  auto_deploy_branch: '自動デプロイするブランチ',
  auto_deploy_workflow: '先に待つワークフロー',
  idle_sleep: 'アクセスがない間は止める',
  idle_sleep_minutes: '止めるまでの時間（分）',
  review_apps_allowed: 'レビューアプリの許可',
  promote_from: '昇格元のステージングアプリ',
};

const MAX_VALUE = 60;

function clip(text: string): string {
  return text.length > MAX_VALUE ? `${text.slice(0, MAX_VALUE - 1)}…` : text;
}

function str(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

function list(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((item): item is string => typeof item === 'string')
    : [];
}

/** A setting's value as the settings tab would show it. */
function settingValue(field: string, value: unknown): string {
  if (field === 'environment' && typeof value === 'string') {
    return ENVIRONMENT_LABELS[value as Environment] ?? value;
  }
  if (field === 'compose_source' && typeof value === 'string') {
    return COMPOSE_SOURCE_LABELS[value as ComposeSource] ?? value;
  }
  if (typeof value === 'boolean') return value ? '有効' : '無効';
  if (typeof value === 'number') return String(value);
  if (typeof value === 'string') return value ? clip(value) : '（なし）';
  if (Array.isArray(value)) {
    return value.length ? clip(value.join(', ')) : '（なし）';
  }
  if (value && typeof value === 'object') {
    const pairs = Object.entries(value).map(([k, v]) => `${k}=${String(v)}`);
    return pairs.length ? clip(pairs.join(', ')) : '（なし）';
  }
  return '（なし）';
}

function settingChange(change: unknown): string {
  if (!change || typeof change !== 'object') return '';
  const { field, from, to, secret } = change as Record<string, unknown>;
  const name = typeof field === 'string' ? field : '';
  const label = SETTING_LABELS[name] ?? name;
  if (secret) return `${label}（値は記録しません）`;
  return `${label}: ${settingValue(name, from)} → ${settingValue(name, to)}`;
}

function envDetails(details: Record<string, unknown>): string[] {
  const lines: string[] = [];
  const added = list(details['added']);
  const changed = list(details['changed']);
  const removed = list(details['removed']);
  const madePublic = list(details['made_public']);
  const madeSecret = list(details['made_secret']);
  const renamed = Array.isArray(details['renamed'])
    ? (details['renamed'] as Record<string, unknown>[])
    : [];
  if (added.length) lines.push(`追加: ${added.join(', ')}`);
  if (changed.length) lines.push(`値の変更: ${changed.join(', ')}`);
  for (const rename of renamed) {
    lines.push(`名前の変更: ${str(rename['from'])} → ${str(rename['to'])}`);
  }
  if (madePublic.length) lines.push(`公開に変更: ${madePublic.join(', ')}`);
  if (madeSecret.length) lines.push(`秘匿に変更: ${madeSecret.join(', ')}`);
  if (removed.length) lines.push(`削除: ${removed.join(', ')}`);
  return lines;
}

function taskDetails(details: Record<string, unknown>): string[] {
  const lines: string[] = [];
  const added = list(details['added']);
  const changed = list(details['changed']);
  const removed = list(details['removed']);
  if (added.length) lines.push(`追加: ${added.join(', ')}`);
  if (changed.length) lines.push(`変更: ${changed.join(', ')}`);
  if (removed.length) lines.push(`削除: ${removed.join(', ')}`);
  if (details['reordered'] === true) lines.push('並び順を変更');
  return lines;
}

function domainStatus(status: unknown): string {
  return status === 'active' ? '有効' : 'DNS の確認待ち';
}

function copyKind(kind: unknown): string {
  return kind === 'snapshot' ? 'バックアップから' : '稼働中から';
}

function memberName(details: Record<string, unknown>): string {
  const member = details['member'];
  if (member && typeof member === 'object') {
    const login = (member as Record<string, unknown>)['login'];
    if (typeof login === 'string' && login) return login;
  }
  return 'メンバー';
}

/** What changed in a saved registry credential; the token is never shown. */
function registryDetails(details: Record<string, unknown>): string[] {
  const lines: string[] = [];
  const from = details['from'];
  if (details['created'] === true) {
    lines.push(`ユーザー名: ${str(details['username'])}`);
  } else if (from && typeof from === 'object') {
    const before = from as Record<string, unknown>;
    if (str(before['registry']) !== str(details['registry'])) {
      lines.push(
        `レジストリ: ${str(before['registry'])} → ${str(details['registry'])}`,
      );
    }
    if (str(before['username']) !== str(details['username'])) {
      lines.push(
        `ユーザー名: ${str(before['username'])} → ${str(details['username'])}`,
      );
    }
  }
  if (details['created'] !== true && details['token_replaced'] === true) {
    lines.push('トークンを入れ替え');
  }
  return lines;
}

/** A workflow run's conclusion, as the reason a push was not deployed. */
const CONCLUSION_LABELS: Record<string, string> = {
  failure: '失敗した',
  cancelled: '取り消された',
  timed_out: 'タイムアウトした',
  action_required: '承認を待っている',
  startup_failure: '起動できなかった',
  skipped: 'スキップされた',
  stale: '古くなった',
  neutral: '成功しなかった',
};

function conclusionLabel(value: unknown): string {
  return CONCLUSION_LABELS[str(value)] ?? '成功しなかった';
}

function role(value: unknown): string {
  return roleLabel(typeof value === 'string' ? (value as AppRole) : null);
}

/** The sentence for an entry; an unknown action is shown as it is. */
export function describeActivity(entry: ActivityEntry): ActivityText {
  const d = entry.details ?? {};
  const hostname = str(d['hostname']);
  const snapshot = str(d['snapshot_id']).slice(0, 8);
  switch (entry.action) {
    case 'app.created': {
      const env = list(d['env_added']);
      const review = d['review'] as Record<string, unknown> | undefined;
      const details = env.length ? [`環境変数: ${env.join(', ')}`] : [];
      if (review) {
        details.unshift(
          `${str(review['parent'])} の PR #${String(review['pr_number'])} のレビューアプリ`,
        );
      }
      return {
        summary: review ? 'レビューアプリを作成' : 'アプリを作成',
        details,
      };
    }
    case 'review_app.created':
      return {
        summary: `PR #${String(d['pr_number'])} のレビューアプリ ${str(d['slug'])} を作成`,
        details: [],
      };
    case 'review_app.deleted':
      return {
        summary: `PR #${String(d['pr_number'])} のレビューアプリ ${str(d['slug'])} を削除`,
        details: [],
      };
    case 'app.settings_changed': {
      const changes = Array.isArray(d['changes']) ? d['changes'] : [];
      return {
        summary: '設定を変更',
        details: changes.map(settingChange).filter(Boolean),
      };
    }
    case 'app.started':
      return { summary: 'アプリを起動', details: [] };
    case 'app.stopped':
      return { summary: 'アプリを停止', details: [] };
    case 'app.restarted':
      return { summary: 'アプリを再起動', details: [] };
    case 'app.woken':
      return { summary: '休止中のアプリを起こした', details: [] };
    case 'env.changed':
      return {
        summary:
          d['replaced'] === true
            ? '環境変数を .env 形式でまとめて保存'
            : '環境変数を変更',
        details: envDetails(d),
      };
    case 'domain.added':
      return {
        summary: `ドメイン ${hostname} を追加`,
        details: [domainStatus(d['status'])],
      };
    case 'domain.verified':
      return {
        summary: `ドメイン ${hostname} を再検証`,
        details: [`結果: ${domainStatus(d['status'])}`],
      };
    case 'domain.primary':
      return {
        summary:
          d['is_primary'] === true
            ? `${hostname} をプライマリに設定`
            : `${hostname} のプライマリ指定を解除`,
        details: [],
      };
    case 'domain.forced':
      return {
        summary:
          d['force_active'] === true
            ? `${hostname} を強制有効化`
            : `${hostname} の強制有効化を解除`,
        details: [],
      };
    case 'domain.deleted':
      return { summary: `ドメイン ${hostname} を削除`, details: [] };
    case 'registry.set':
      return {
        summary:
          d['created'] === true
            ? `コンテナレジストリ ${str(d['registry'])} の認証を設定`
            : `コンテナレジストリ ${str(d['registry'])} の認証を変更`,
        details: registryDetails(d),
      };
    case 'registry.removed':
      return {
        summary: `コンテナレジストリ ${str(d['registry'])} の認証を削除`,
        details: [],
      };
    case 'error_page.set':
      return {
        summary:
          d['created'] === true ? 'エラーページを設定' : 'エラーページを変更',
        details:
          typeof d['bytes'] === 'number'
            ? [`大きさ: ${formatBytes(d['bytes'])}`]
            : [],
      };
    case 'link.added':
    case 'link.removed': {
      const added = entry.action === 'link.added';
      if (d['end'] === 'target') {
        return {
          summary: added
            ? 'ほかのアプリからこのアプリへのリンクを追加'
            : 'ほかのアプリからこのアプリへのリンクを削除',
          details: [],
        };
      }
      return {
        summary: `アプリ間リンク ${str(d['name'])} を${added ? '追加' : '削除'}`,
        details: Array.isArray(d['services'])
          ? [`使うサービス: ${d['services'].map(str).join('、')}`]
          : [],
      };
    }
    case 'error_page.removed':
      return { summary: 'エラーページを既定に戻した', details: [] };
    case 'backup.restored':
      return {
        summary: 'volume をリストア',
        details: [`スナップショット ${snapshot}`],
      };
    case 'backup.downloaded':
      return {
        summary: 'DB のダンプをダウンロード',
        details: [`スナップショット ${snapshot}`],
      };
    case 'db_copy.started':
      return {
        summary: `${str(d['source'])} の DB をこのアプリへコピー`,
        details: [copyKind(d['source_kind'])],
      };
    case 'db.pitr_restored':
      return {
        summary: 'DB を時点を指定して戻した',
        details: [`戻した日時 ${formatDateTimeJst(str(d['target_time']))}`],
      };
    case 'pitr.prepared':
      return {
        summary: `${str(d['service'])} の時点指定の復旧を準備した`,
        details: [],
      };
    case 'pitr.failed':
      return {
        summary: `${str(d['service'])} の時点指定の復旧の準備に失敗した`,
        details: [clip(str(d['error']))],
      };
    case 'db.restored':
      return {
        summary: 'DB をダンプから戻した',
        details: [`スナップショット ${snapshot}`],
      };
    case 'db_copy.sent':
      return {
        summary: 'この DB をステージングアプリへコピー',
        details: [copyKind(d['source_kind'])],
      };
    case 'task_run.started': {
      const name = str(d['task_name']);
      const command = `${str(d['service'])}: ${clip(str(d['command']))}`;
      return {
        summary: name ? `タスク「${name}」を実行` : 'コマンドを実行',
        details: [command],
      };
    }
    case 'tasks.changed':
      return { summary: '登録タスクを変更', details: taskDetails(d) };
    case 'member.role_set': {
      const who = memberName(d);
      return {
        summary: str(d['from'])
          ? `${who} のロールを${role(d['from'])}から${role(d['to'])}に変更`
          : `${who} に${role(d['to'])}のロールを付与`,
        details: [],
      };
    }
    case 'member.role_removed':
      return {
        summary: `${memberName(d)} のロール（${role(d['from'])}）を外す`,
        details: [],
      };
    case 'auto_deploy.skipped':
      return {
        summary: `ワークフローが${conclusionLabel(d['conclusion'])}ため自動デプロイせず`,
        details: [
          `ワークフロー: ${str(d['workflow'])}`,
          `コミット: ${str(d['commit_sha']).slice(0, 7)}（${str(d['branch'])}）`,
        ],
      };
    case 'auto_deploy.dropped':
      return {
        summary: `コマンドの実行中に預かった自動デプロイを${droppedReasonLabel(d['reason'])}ため取りやめ`,
        details: [
          `コミット: ${str(d['commit_sha']).slice(0, 7)}（${str(d['branch'])}）`,
          ...(str(d['pusher']) ? [`push: ${str(d['pusher'])}`] : []),
        ],
      };
    default:
      return { summary: entry.action, details: [] };
  }
}

/** Why a deferred auto-deploy was not queued (ARCHITECTURE 5.2). */
function droppedReasonLabel(reason: unknown): string {
  switch (reason) {
    case 'disk_full':
      return 'ディスク使用率が上限を超えていた';
    case 'auto_deploy_disabled':
      return '自動デプロイが無効になった';
    case 'stopped':
      return 'アプリが停止中になった';
    case 'branch_changed':
      return '追うブランチが変わった';
    case 'workflow_changed':
      return '待つワークフローが変わった';
    default:
      return '積めなかった';
  }
}

/** Who did it: the GitHub login, or koroku for what it did by itself. */
export function activityActor(entry: ActivityEntry): string {
  return entry.actor?.login ?? 'koroku';
}
