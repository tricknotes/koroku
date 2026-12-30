# koroku HTTP API

管理 UI（`web/`）と `koroku` の間の取り決め。ARCHITECTURE 9 章の一覧を、リクエストとレスポンスの形まで具体化したもの。食い違いがあれば実装（`internal/api`）とこのファイルを同時に直す。

## 共通

- JSON は `Content-Type: application/json`。時刻は RFC 3339（UTC）。未設定の時刻は `null`。
- 変更系（`POST` / `PUT` / `PATCH` / `DELETE`）のリクエストボディは JSON オブジェクト 1 つ。未知のフィールドは `400 invalid_json`。
- 変更系のリクエストには、管理 UI のオリジンと一致する `Origin` ヘッダーが要る（ブラウザーの `fetch` は自動で付ける）。なければ `403 forbidden_origin`。
- ボディのある変更系リクエストは `Content-Type: application/json` でなければ `415 unsupported_media_type`。
- ブラウザーが `Sec-Fetch-Site` で同一オリジン以外（`same-site`、`cross-site`）と申告した API リクエストは、参照系も含めて `403 forbidden_origin`。
- GitHub の Webhook（`POST /webhooks/github`）は、上の 3 つの規則とセッションの対象外。署名で認証する（下の「GitHub の Webhook」の節）。
- `--insecure-no-auth`（開発用）のときは、Host がループバック名（`localhost`、`127.0.0.1` など）でなければ `403 forbidden_host`。
- エラーは次の形。`code` は安定した識別子で、UI はこれを日本語の文言に対応づける。`message` は英語の補足。

```json
{ "error": { "code": "validation_failed", "message": "some fields are invalid", "details": { "web_port": "must be between 1 and 65535" } } }
```

| ステータス | `code` | 意味 |
| --- | --- | --- |
| 400 | `invalid_json`、`invalid_limit` など | リクエストの形が不正 |
| 401 | `unauthenticated` | 未ログイン（`/auth/*` と `GET /api/session` 以外のすべて） |
| 401 | `invalid_token` | `Authorization: Bearer` の API トークンが期限切れ・失効・形式違い（API トークンの節） |
| 403 | `forbidden_origin` | 変更系リクエストの `Origin` が管理 UI のものではない |
| 403 | `token_not_allowed` | API トークンでは使えない API（API トークンの節） |
| 403 | `reauth_required` | 直近 10 分以内のログインが要る操作（ARCHITECTURE 10.3）。UI は再ログインを案内する |
| 403 | `forbidden_role` | ユーザーのロールではできない操作（ARCHITECTURE 10.7）。`details.required` は要るもの（`view` / `deploy` / `manage` / `owner`）。設定の `PATCH` でオーナー専用の項目を変えようとしたときは `details.fields` に項目名（`relax_policy`、`repository`、`compose_source`、`compose_content`、`promote_from`）、ドメインの `PATCH` で強制有効化を変えようとしたときは `force_active` |
| 404 | `not_found`、`app_not_found`、`deployment_not_found`、`domain_not_found`、`task_not_found`、`task_run_not_found`、`db_copy_not_found` | 対象がない。メンバーがロールを持たないアプリ（とそのデプロイ・実行・コピー）も、存在しないものとして同じ 404 になる（`code` も `message` も、存在しないときと同じ） |
| 409 | `slug_taken`、`no_free_port`、`not_cancelable`、`hostname_taken`、`busy`、`too_many_tokens`、`not_deployed`、`promotion_unavailable`、`promotion_stale` | 状態の衝突 |
| 422 | `validation_failed`（`details` はフィールド名 → 理由）、`ref_unresolvable` | 入力値が不正 |
| 422 | `too_many_domains`（`details.limit`） | アプリの独自ドメインが上限（20 個）に達している（独自ドメインの節） |
| 429 | `rate_limited` | API トークンの利用回数の上限（1 分あたり 120 回）を超えた。`Retry-After` あり |
| 507 | `disk_full`（`details.used_percent`、`details.limit_percent`） | ディスク使用率が上限超過でデプロイ拒否 |
| 500 | `internal` | サーバー側の失敗（詳細はサーバーログ） |
| 503 | `not_configured` | その機能に必要な設定（GitHub App、オブジェクトストレージなど）がない |
| 503 | `draining` | `koroku` が更新のための再起動を待っていて、新しい処理（アプリの操作、コマンド、DB のコピーや復旧、リストア、手動のバックアップ）を始めない（ARCHITECTURE 10.10）。デプロイは断らずに積み、再起動のあとに動く |

## 権限

ログインできるのは、オーナー（`config.toml` の `[github] allowed_user_id`）と、アプリのロールを 1 つ以上持つメンバー（ARCHITECTURE 10.7）。各エンドポイントの要件は次のとおりで、ロールは `view` < `deploy` < `manage` の順に上のものが下のものを含む。オーナーはすべてを使える。

| 要件 | エンドポイント |
| --- | --- |
| 全ユーザー | `GET /api/session`、`GET /api/apps`（メンバーにはロールのあるアプリだけ）、`GET /api/system`（メンバーには `log_archive.last_error` と `caddy.last_error` を空にして返す）、`GET /api/backups`（メンバーには `runs` を空にし、`problems` と `drill_problems` はロールのあるアプリだけ、`system_failed` は `false` で返す）、セッション・ログイン履歴・API トークン（メンバーは自分のものだけ） |
| オーナーだけ | `POST /api/apps`、`DELETE /api/apps/{slug}`、`GET /api/repos`、`GET /api/repos/{owner}/{repo}/compose`、`GET /api/repos/{owner}/{repo}/env-presets`、`/api/system/*`（`docker`、`containers`、`github`、`prune`）、`/api/members*` |
| `view` | `PUT`・`DELETE /api/apps/{slug}/pin`、アプリと、その下の参照系（`GET /api/apps/{slug}`、`services`、`memory`、`compose`、`containers`、`activity`、`env`（キーだけ）、`env/requirements`、`registry-credential`（トークンは返さない）、`error-page`、`deployments`、`domains`、`logs`、`logs/history`、`logs/archives`、`logs/archives/url`、`backups`、`backups/status`、`restore-drills`（とその 1 件の `log`）、`volumes`、`db-copies`、`pitr`、`pitr/restores`（とその 1 件、`logs`）、`tasks`、`task-runs`）、`GET /api/deployments/{id}`（と `logs`）、`GET /api/task-runs/{id}`（と `logs`）、`GET /api/db-copies/{id}`（と `logs`）。`GET /api/repos/{owner}/{repo}/branches` と `commits` は、そのリポジトリ（`repo_full_name`）から作ったアプリに `view` 以上があれば使える |
| `deploy` | `POST /api/apps/{slug}/deployments`（ロールバックと昇格を含む）、`GET /api/apps/{slug}/promotion`、`POST /api/apps/{slug}/start`・`stop`・`restart`・`wake`、`POST /api/deployments/{id}/cancel` |
| `manage` | `PATCH /api/apps/{slug}`（オーナー専用の項目を除く）、環境変数の変更系、`PUT`・`DELETE /api/apps/{slug}/registry-credential`、`PUT`・`DELETE /api/apps/{slug}/error-page`、ドメインの変更系、`POST /api/apps/{slug}/backups/restore`、`GET /api/apps/{slug}/backups/{snapshot}/download`、`POST /api/apps/{slug}/restore-drills`、`POST /api/apps/{slug}/db-copies`（送り側の `manage` も要る。送り側にロールがなければ `404 source_not_found`）、`POST /api/apps/{slug}/db-restores`、`POST /api/apps/{slug}/pitr/restores`、`PUT /api/apps/{slug}/tasks`、`POST /api/apps/{slug}/task-runs`、`POST /api/task-runs/{id}/cancel`。`POST /api/backups` は、どれかのアプリに `manage` があれば使える（実行はホスト全体の 1 回） |

- 要件を満たさなければ `403 forbidden_role`。ロールのないアプリに関わるものは `404`（共通の表）。判定は再ログイン（`reauth_required`）より先に行う。
- `PATCH /api/apps/{slug}` で `environment`、`relax_policy`、リポジトリ（`repo_full_name`、`repo_url`、`repo_id`）、`promote_from` を今と違う値にできるのはオーナーだけ。本番アプリの `auto_deploy` を有効にすること（と、有効なまま追うブランチや `auto_deploy_workflow` を変えること）もオーナーだけ（`details.fields` に `auto_deploy`）。今と同じ値を送るのはかまわない。
- `PATCH /api/apps/{slug}/domains/{id}` で `force_active` を今と違う値にできるのはオーナーだけ（`details.fields` に `force_active`）。`is_primary` は `manage` で変えられる。
- API トークンも、トークンのユーザーとして同じ要件で判定する。

## メンバー

オーナーだけが使える。メンバーの形:

```json
{
  "github_user_id": 583231,
  "login": "octocat",
  "avatar_url": "https://avatars.githubusercontent.com/u/583231",
  "added_at": "2026-11-21T03:00:00Z",
  "roles": [{"app": "blog", "role": "deploy"}, {"app": "blog-staging", "role": "manage"}]
}
```

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/members` | `{"owner": {"github_user_id": 1}, "members": [メンバー, ...]}`（加えた順）。`roles` は slug 順 |
| `POST /api/members` | 追加。ボディ `{"login": "octocat"}`（先頭の `@` は無視）。GitHub の公開 API で数値の ID を引き、ロールなしで加える。201 でメンバー。直近 10 分以内のログインでなければ `403 reauth_required`。login の形でなければ `422 validation_failed`（`details.login`）、GitHub にいない（organization を含む）なら `404 user_not_found`、オーナーなら `422 is_owner`、すでにメンバーなら `409 member_exists`。GitHub が答えなければ `502 github_error` か `503 github_rate_limited` |
| `DELETE /api/members/{id}` | 204。外す。ロール、セッション、API トークンも消える。なければ `404 member_not_found` |
| `PUT /api/members/{id}/roles/{slug}` | ボディ `{"role": "view"}`（`view` / `deploy` / `manage`）。そのアプリのロールを決める（置き換え）。200 でメンバー。ロールを与えるか上げるときは直近 10 分以内のログインが要る（下げるときは要らない）。不正な `role` は `422 validation_failed`。メンバーでなければ `404 member_not_found`、アプリがなければ `404 app_not_found` |
| `DELETE /api/members/{id}/roles/{slug}` | そのアプリのロールを外す。200 でメンバー。ロールが 1 つもなくなったメンバーのセッションと API トークンは消える |

`{id}` は GitHub のユーザー ID（数値）。

## セッション

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/session` | 常に 200。`{"authenticated": true, "user": {"id": 1, "login": "octo", "avatar_url": "https://...", "owner": true}, "reauth_until": "2026-11-19T03:10:00Z"}` か `{"authenticated": false}`。`reauth_until` は再ログインなしで危険な操作ができる期限（ログインから 10 分。`--insecure-no-auth` では `null`）。`owner` はオーナーなら `true`、メンバーなら `false`（`--insecure-no-auth` では `true`） |
| `GET /auth/github/login?return_to=/apps/blog/env` | GitHub の認可画面へリダイレクト（ページ遷移で開く）。`return_to` はログイン後に戻るパス（省略時は `/`）。`/` で始まらないもの、`//` や `\` を含むものは無視して `/` に戻す |
| `GET /auth/github/callback` | GitHub からの戻り先。成功すると Cookie を発行して `return_to` へ、拒否なら `/?login_error=<code>` へリダイレクト。`code` は `not_allowed`（オーナーでも、ロールを持つメンバーでもない）、`state_mismatch`（state か PKCE の verifier の Cookie がないか、`state` と一致しない）、`github_error`（`code` がない、GitHub が断った、GitHub への問い合わせが上限に達している）、`not_configured`（GitHub App が未設定）。GitHub への問い合わせの上限は、クライアントのアドレスごとに 1 分あたり 10 回（IPv6 は /64 ごと）、全体で 1 分あたり 60 回。`state_mismatch` と `code` のないリクエストは上限に数えず、自分の上限を超えたアドレスのリクエストは全体の上限に数えない（ARCHITECTURE 10 章） |
| `POST /auth/logout` | 204。セッションを破棄 |
| `GET /api/sessions` | 有効なセッションの一覧（新しい順）。メンバーには自分のもの、オーナーには全員のもの。`{"sessions": [{"id": "9f2c41d07a1b3e55", "created_at": "...", "last_seen_at": "...", "expires_at": "...", "ip": "203.0.113.5", "user_agent": "Mozilla/5.0 ...", "current": true, "user": {"id": 1, "login": "octo"}}]}`。`last_seen_at` は 1 分単位の目安 |
| `DELETE /api/sessions/{id}` | 204。そのセッションを終了する（自分のセッションを指定するとログアウトと同じ）。メンバーは自分のものだけ、オーナーは誰のものでも終了できる。なければ `404 session_not_found` |
| `POST /api/sessions/revoke-others` | このセッション以外の、自分のセッションをすべて終了する（オーナーでもメンバーのものは終了しない）。200 で `{"revoked": 2}` |
| `GET /api/login-events` | ログイン履歴（新しい順、最大 50 件）。メンバーには自分のもの、オーナーには全員のもの（拒否した試みを含む）。`{"events": [{"at": "...", "outcome": "succeeded", "github_user_id": 1, "login": "octo", "ip": "203.0.113.5", "user_agent": "Mozilla/5.0 ..."}]}`。`outcome` は `succeeded` / `not_allowed`（古い版が残した `two_factor_required` / `two_factor_unknown` もありうる） |

`--insecure-no-auth` のとき、`/api/sessions` は空の一覧、`/api/login-events` は空の履歴を返し、`reauth_required` は起きない。

再ログイン（`403 reauth_required`）が要る操作: アプリの作成（`POST /api/apps`）、アプリの削除、本番アプリのデプロイ作成、`PUT /api/apps/{slug}/env`、`PUT`・`DELETE /api/apps/{slug}/env/{key}`、`PUT`・`DELETE /api/apps/{slug}/registry-credential`、volume のリストア、DB ダンプのダウンロード、DB のコピー（`POST /api/apps/{slug}/db-copies`）、ダンプからの復旧（`POST /api/apps/{slug}/db-restores`）、時点指定の復旧（`POST /api/apps/{slug}/pitr/restores`）、`PATCH /api/apps/{slug}` で `environment`・`relax_policy`・`repo_full_name`・`repo_url`・`repo_id`・`compose_source`・`compose_content` のいずれかを今と違う値にするもの、`access_protection` を `true` から `false` にするもの、`protection_exempt_paths` を今と違う一覧にするもの、本番アプリ（同じリクエストで変える値を含む）で `auto_deploy` を `true` にするものと、`auto_deploy` が `true` のまま追うブランチ（`auto_deploy_branch`、空なら `default_branch`）か `auto_deploy_workflow` を変えるもの。本番アプリで `dump_hook_service`・`dump_hook_command`・`load_hook_service`・`load_hook_command`・`post_load_service`・`post_load_command`・`pitr_service` のいずれかを今と違う値にするものも同じ（アプリのコンテナの中で動くコマンドの設定のため。staging アプリでは求めない）。`GET /api/apps/{slug}/env` は断らず、秘匿の値を隠して返す（環境変数の節）。

## API トークン

手元の Claude Code などが koroku の状態を読むための、読み取り専用のトークン（ARCHITECTURE 10.5）。管理 UI の「セキュリティ」画面で発行する。

**管理（セッション Cookie でだけ使える）**

トークンの形: `{"id": "3fa9c2d17b40e815", "user": {"id": 1, "login": "octo"}, "name": "ノート PC の Claude Code", "created_at": "...", "expires_at": "...", "last_used_at": null, "last_used_ip": ""}`。`last_used_at` は 1 分単位の目安で、まだ使われていなければ `null`。`user` は発行したユーザーで、トークンはそのユーザーの権限で動く（メンバーのトークンは、そのメンバーがロールを持つアプリしか読めない）。メンバーを外すか、メンバーがロールをすべて失うとトークンは消える。

一覧と失効は、メンバーには自分のトークン、オーナーには全員のトークンが対象。発行は自分のトークンだけ。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/tokens` | 期限内のトークンの一覧（新しい順）。`{"tokens": [トークン, ...]}` |
| `POST /api/tokens` | 発行。ボディ `{"name": "...", "expires_in_days": 30}`。`name` は 1〜100 文字、`expires_in_days` は `7` / `30` / `90` のいずれか（それ以外は 422）。直近 10 分以内のログインでなければ `403 reauth_required`。自分の有効なトークンが 20 個あれば `409 too_many_tokens`。201 で `{"token": トークン, "value": "koroku_ro_..."}`。**`value` はこの応答でしか返らない** |
| `DELETE /api/tokens/{id}` | 204。失効させる（再ログインは要らない）。なければ `404 token_not_found` |

**使い方**: `Authorization: Bearer koroku_ro_...` を付けて `GET` する。クエリパラメーターや Cookie では受けない。

```sh
curl -fsS -H "Authorization: Bearer $KOROKU_TOKEN" "$KOROKU_URL/api/apps"
```

トークンで使えるのは次の `GET` だけ。

| パス | 内容 |
| --- | --- |
| `/api/apps`、`/api/apps/{slug}` | アプリ |
| `/api/apps/{slug}/services` | サービスの状態 |
| `/api/apps/{slug}/memory` | メモリ使用量の推移と上限の目安 |
| `/api/apps/{slug}/deployments`、`/api/deployments/{id}` | デプロイ |
| `/api/deployments/{id}/logs` | デプロイログ（SSE、`?format=text` で全文） |
| `/api/apps/{slug}/logs/history`、`/api/apps/{slug}/logs` | 実行ログ（過去分の検索と、ライブの SSE） |
| `/api/apps/{slug}/env/requirements` | 必要な環境変数との照合（キーと設定の有無だけ） |
| `/api/apps/{slug}/activity` | 操作の記録（値は含まない） |
| `/api/apps/{slug}/domains` | ドメインと検証の状態 |
| `/api/apps/{slug}/tasks`、`/api/apps/{slug}/task-runs`、`/api/task-runs/{id}` | 登録タスクと実行の記録 |
| `/api/task-runs/{id}/logs` | タスクの実行ログ（SSE、`?format=text` で全文） |
| `/api/repos/{owner}/{repo}/branches`、`/api/repos/{owner}/{repo}/commits` | アプリのリポジトリのブランチとコミット |
| `/api/apps/{slug}/compose`、`/api/apps/{slug}/containers` | Compose の構成とコンテナ（秘匿の値は伏せてある） |
| `/api/system` | ホストの状態 |

- それ以外（環境変数の値 `GET /api/apps/{slug}/env`、DB ダンプのダウンロード、退避済みログの URL、セッション、トークンの管理、すべての変更系）は、トークンが有効でも `403 token_not_allowed`。
- 期限切れ・失効・形式違い（`Bearer ` の後ろが空など）は `401 invalid_token`。
- トークンごとに 1 分あたり 120 回まで。超えたら `429 rate_limited`（`Retry-After` は秒数）。
- トークンのリクエストでは Cookie を見ない（両方を付けてもトークンとしてだけ扱う）。`Origin` は要らない（`GET` だけのため）。`Sec-Fetch-Site` の検査はそのまま掛かる。

## アクセスの保護

ARCHITECTURE 8.3。管理 UI の画面からは呼ばない。ブラウザーのページ遷移と Caddy の `forward_auth` だけが使う。

| メソッドとパス | 呼ばれるホスト | 内容 |
| --- | --- | --- |
| `GET /auth/gate?host=<ホスト名>&return=<パス>` | 管理 UI | `host` が保護しているアプリのホスト名でなければ `400 unknown_host`（HTML。リダイレクトしない）。未ログインなら `/auth/github/login?return_to=<このURL>` へ 303。ログイン済みなら 1 回限りのコード（60 秒）を発行し、`https://<host>/.koroku/auth/callback?code=<コード>&return=<パス>` へ 303。`return` は `/` で始まり `//` と `\` を含まない 2048 バイト以内のパスだけを受け付け、ほかは `/` にする。`--insecure-no-auth` ではコードを発行せず `https://<host><return>` へ 303 |
| `GET /auth/gate/check` | アプリ（Caddy の `forward_auth`） | Caddy が元のリクエストの `Host`、`Cookie`、`X-Forwarded-Method`、`X-Forwarded-Uri` を付けて呼ぶ。`__Host-koroku_gate` が、このホスト名に発行され、元のセッションが有効なグラントなら 204。そうでなければ、元のメソッドが `GET` / `HEAD` なら `https://<console_host>/auth/gate?host=...&return=<元の URI>` へ 302、ほかは 401。保護していない、または未知のホスト名では 403。保護を外したアプリ（Caddy の設定がまだ古い間）は 204。`--insecure-no-auth` では常に 204 |
| `GET /.koroku/auth/callback?code=<コード>&return=<パス>` | アプリ | コードを消費してグラントを作り、`__Host-koroku_gate`（`Secure`、`HttpOnly`、`SameSite=Lax`、`Path=/`、期限は元のセッションと同じ）を発行して `return` へ 303。コードが無効・期限切れ・使用済み・別のホスト向け、または元のセッションがもうなければ 400 で、やり直しのリンクを載せた HTML を返す |
| `GET` / `POST /.koroku/auth/logout` | アプリ | そのホストのグラントを消し、Cookie を削除して 200（HTML）。管理 UI からはログアウトしない |

- アプリのホスト名（`<slug>.<base_domain>` と有効な独自ドメイン）で `koroku` に届くリクエストは、上の 3 つ（`/auth/gate/check` と `/.koroku/auth/*`）以外は 404。上の 3 つも、この綴りのとおりに届いたものだけに応える。`.` や `..` の区切り、重複した `/`、大文字を含む別の綴り（`/x/../.koroku/auth/logout`、`/.KOROKU/auth/logout` など）は 404。
- `/.koroku/` で始まるその他のパスは Caddy が 404 を返し、アプリには届かない。

## 死活

`GET /healthz`（`HEAD` も可）。外の死活監視と、`koroku` 自身の systemd の watchdog が使う（ARCHITECTURE 10.11）。ログインは要らず、管理 UI のホスト名とループバックで応える。アプリのホスト名では 404。

- 健全なら `200 {"status": "ok"}`。そうでなければ `503 {"status": "unhealthy", "failing": ["db", "loop:deploy"]}`。`failing` は `db`（読み取りの接続で `SELECT 1` が 2 秒以内に返らない）と `loop:<名前>`（常駐のループが回っていない）だけで、エラーの本文は返さない。
- 結果は 5 秒持つ。`Cache-Control: no-store`。
- `--insecure-no-auth` では、ほかのパスと同じくループバックのホスト名でだけ応える。

## システム

`GET /api/system`

```json
{
  "version": "v0.1.0",
  "base_domain": "dev.example.com",
  "disk": { "total_bytes": 42949672960, "used_bytes": 8589934592, "used_percent": 21.5 },
  "memory": { "total_bytes": 4294967296, "available_bytes": 2147483648 },
  "docker_version": "29.8.0"
}
```

`disk`、`memory` は取得できなければ `null`、`docker_version` は空文字。

管理 UI のために、次のフィールドも返す（ARCHITECTURE 9.1）:

```json
{
  "disk_limit_percent": 85,
  "log_archive": { "configured": true, "last_success_at": "2026-11-18T03:10:05Z", "last_error": "" },
  "caddy": { "enabled": true, "last_loaded_at": "2026-11-18T03:00:02Z", "last_error": "" },
  "webhook": { "url": "https://console.dev.example.com/webhooks/github", "secret_configured": true }
}
```

- `disk_limit_percent` を超えるとデプロイが拒否される。UI はこの値で警告を出す。
- `log_archive.last_success_at` はログ退避が最後に成功した時刻（まだなければ `null`）。オブジェクトストレージが未設定なら `configured: false`。
- `webhook` は自動デプロイ（ARCHITECTURE 5.2）のための GitHub App の Webhook。`url` は App に設定する Webhook URL（`console_url` + `/webhooks/github`）、`secret_configured` は `[github] webhook_secret` が設定されているか。
- `caddy.last_loaded_at` は Caddy へ設定を最後に投入できた時刻、`last_error` は直近の投入か、アプリごとのエラーページの書き出し（ARCHITECTURE 8.5）が失敗していればその理由（成功していれば空文字）。`[caddy] enabled = false` なら `enabled: false`。

システム画面のために、さらに次が加わる（ARCHITECTURE 9.1）:

```json
{
  "swap": { "total_bytes": 2147483648, "used_bytes": 104857600 },
  "log_archive": { "configured": true, "last_success_at": "2026-11-18T03:10:05Z", "last_error": "", "next_run_at": "2026-11-18T07:10:00Z" }
}
```

- `swap` はホストの swap の大きさと使用量。swap がない、または取得できなければ `null`。
- `log_archive.next_run_at` は次にログ退避が走る予定の時刻。オブジェクトストレージが未設定なら `null`。

アクセスがない間の休止（ARCHITECTURE 8.4）のために、次が加わる:

```json
{
  "idle_sleep": { "available": true }
}
```

- `idle_sleep.available` は、このホストでアプリの休止を有効にできるか。Caddy が有効でアプリ別のアクセスログ（`[caddy] access_log_dir`）があるときだけ `true`。`false` のホストでは `PATCH /api/apps/{slug}` で `idle_sleep` を `true` にできない。

本番アプリのメモリの予約（ARCHITECTURE 6.2）の合計も加わる。オーナーだけに返し、メンバーには `null`（内訳にほかのアプリの名前が入るため）。

```json
{
  "memory_reservation": {
    "total_bytes": 1879048192,
    "next_total_bytes": 1342177280,
    "margin_bytes": 1073741824,
    "warning": false,
    "apps": [
      { "slug": "shop", "environment": "production", "total_bytes": 1610612736, "services": { "db": 536870912, "web": 1073741824 },
        "next_total_bytes": 1073741824, "next_services": { "db": 536870912, "web": 536870912 } },
      { "slug": "blog", "environment": "production", "total_bytes": 268435456, "services": { "web": 268435456 },
        "next_total_bytes": null, "next_services": null }
    ]
  }
}
```

- 数えるのは、停止していない（`desired_state` が `running`）アプリの、稼働中のリリースが予約している量（デプロイのときの記録）。予約のないアプリは、次のデプロイで予約が付くのでなければ `apps` に出ない。`apps` は予約の多い順。
- `next_services` と `next_total_bytes` は、保存済みの設定で次のデプロイが付ける予約（稼働中のリリースが記録したサービスの形に今の設定を当てた値。ARCHITECTURE 6.2）。形を記録する前のデプロイが稼働中なら `null`。上の `next_total_bytes` はその合計で、`null` のアプリは今の予約で数える。
- `environment` はアプリの今の設定。staging に切り替えてまだデプロイしていないアプリは、`staging` のまま予約を持って出る（次のデプロイで外れる）。
- `warning` は、`total_bytes` に `margin_bytes`（1 GiB。ホスト、ビルド、staging アプリのための余白）を足すと `memory.total_bytes` を超えるとき `true`。`memory` が取れなければ `false`。

`koroku` の起動の履歴（ARCHITECTURE 10.11）も加わる。`starts` はオーナーだけに返し、メンバーには `null`。`unexpected_restart` は全ユーザーに返す。

```json
{
  "starts": [
    { "started_at": "2026-12-12T03:00:10Z", "version": "v0.2.0", "host_rebooted": false,
      "previous_end": "watchdog", "unexpected": true,
      "result": "watchdog", "exit_code": "dumped", "exit_status": "ABRT", "stopped_at": "2026-12-12T03:00:00Z" },
    { "started_at": "2026-12-10T21:00:05Z", "version": "v0.2.0", "host_rebooted": true,
      "previous_end": "stopped", "unexpected": false,
      "result": "success", "exit_code": "exited", "exit_status": "0", "stopped_at": "2026-12-10T20:59:40Z" }
  ],
  "unexpected_restart": { "started_at": "2026-12-12T03:00:10Z", "previous_end": "watchdog", "unexpected": true, "...": "starts の行と同じ形" }
}
```

- `starts` は新しい順に 20 件。1 件目がいま動いているプロセスの起動。
- `previous_end` は、その起動の前のプロセスの終わり方。`first`（初めての起動）、`stopped`（停止・再起動・更新）、`watchdog`、`crashed`（異常終了）、`oom`（メモリ不足で kill）、`timeout`（起動か停止が時間内に終わらなかった）、`host_down`（ホストごと突然止まった）、`restored`（`koroku restore-system` の後）、`unknown`（記録なし）。`unexpected` は `watchdog`、`crashed`、`oom`、`timeout`、`host_down` のとき `true`。
- `result`、`exit_code`、`exit_status` は systemd の `SERVICE_RESULT`、`EXIT_CODE`、`EXIT_STATUS` のまま。記録がなければ空文字、`stopped_at` は `null`。
- `host_rebooted` は、前の起動からホストが再起動したか（`boot_id` が違う）。
- `unexpected_restart` は、直近 24 時間の `unexpected` な起動のうち最新のもの。なければ `null`。

`GET /api/system/docker`: Docker のディスク使用量。

```json
{
  "items": [
    { "type": "images", "total_bytes": 5368709120, "reclaimable_bytes": 1073741824, "count": 12 },
    { "type": "containers", "total_bytes": 1048576, "reclaimable_bytes": 0, "count": 6 },
    { "type": "volumes", "total_bytes": 2147483648, "reclaimable_bytes": 0, "count": 4 },
    { "type": "build_cache", "total_bytes": 3221225472, "reclaimable_bytes": 3221225472, "count": 58 }
  ]
}
```

- `reclaimable_bytes` は `POST /api/system/prune` で空く見込みで、Docker の回収可能（Reclaimable）ではない。イメージはどのコンテナにも使われていないタグのないイメージ（Compose がビルドしたものは層がビルドキャッシュに残るので除く）、ビルドキャッシュは 1 週間使われておらず、その先の記録も同じであるもの。volume とコンテナは消さないので常に 0。見込みは少なめに出る（ARCHITECTURE 10 章）。

`GET /api/system/containers`: 稼働中のコンテナのメモリと CPU を、アプリごとにまとめたもの（ARCHITECTURE 9.3）。`docker stats` が数秒かかるので `/api/system` とは分けている。

```json
{
  "cpu_count": 2,
  "memory_total_bytes": 4294967296,
  "groups": [
    {
      "app": "blog",
      "memory_bytes": 412090368,
      "memory_limit_bytes": 1073741824,
      "cpu_percent": 6.3,
      "containers": [
        { "name": "koroku-blog-web-1", "project": "koroku-blog", "service": "web", "memory_bytes": 314572800, "memory_limit_bytes": 536870912, "cpu_percent": 6.04 },
        { "name": "koroku-blog-db-1", "project": "koroku-blog", "service": "db", "memory_bytes": 97517568, "memory_limit_bytes": 536870912, "cpu_percent": 0.26 }
      ]
    },
    {
      "app": null,
      "memory_bytes": 20971520,
      "memory_limit_bytes": null,
      "cpu_percent": 0.02,
      "containers": [
        { "name": "registry", "project": "", "service": "", "memory_bytes": 20971520, "memory_limit_bytes": null, "cpu_percent": 0.02 }
      ]
    }
  ]
}
```

- `cpu_count` は Docker から見た CPU のコア数、`memory_total_bytes` はメモリの総量（`docker info`）。
- `groups` はアプリごと（`app` は slug）にメモリの多い順。koroku のアプリでないコンテナは `app: null` の 1 グループにまとめて最後に置く。稼働中のコンテナがなければ空の配列。
- `cpu_percent` は `docker stats` の `CPUPerc` と同じく **1 コアを 100% とする値**で、0〜`cpu_count` × 100。計測の瞬間値。
- `memory_bytes` は `docker stats` の使用量。`memory_limit_bytes` はコンテナのメモリ上限で、上限がなければ `null`。グループの `memory_limit_bytes` は、全コンテナに上限があるときだけその合計、1 つでもなければ `null`。
- `project`、`service` は Compose のラベル。Compose で作られていなければ空文字。blue/green のアプリ（ARCHITECTURE 7.2）の公開サービスの色の付いたコンテナは、`service` を公開サービスの名前にして `color`（`blue` / `green`）を付ける。ほかのコンテナには `color` がない。
- Docker に問い合わせられなければ `500 internal`。

`POST /api/system/prune`: ボディ `{"images": true, "builder": true}`（省略時は両方）。200 で `{"output": "...", "reclaimed_bytes": 1073741824}`（コマンド出力の要約と、Docker が空けたと報告した量の合計）。コマンドが失敗したら `500 prune_failed`（`details.output` にそこまでの出力）。

## アプリ

アプリの形:

```json
{
  "slug": "blog",
  "repo_full_name": "octo/blog",
  "repo_url": "",
  "default_branch": "main",
  "compose_path": "",
  "compose_source": "repository",
  "compose_content": "",
  "compose_content_hidden": false,
  "web_service": "web",
  "web_port": 3000,
  "host_port": 20000,
  "healthcheck_path": "/",
  "desired_state": "running",
  "environment": "staging",
  "relax_policy": false,
  "memory_limit": "",
  "service_memory_limits": { "db": "1g" },
  "memory_reservation": "",
  "service_memory_reservations": { "worker": "0" },
  "env_source": "compose",
  "env_example_path": "",
  "env_excluded_services": [],
  "access_protection": true,
  "protection_exempt_paths": ["/webhooks/"],
  "promote_from": "",
  "paired_apps": [{ "slug": "blog-production", "environment": "production" }],
  "auto_deploy": false,
  "auto_deploy_branch": "",
  "auto_deploy_workflow": "",
  "idle_sleep": false,
  "idle_sleep_minutes": 30,
  "sleeping_since": null,
  "blue_green": false,
  "blue_green_drain_seconds": 10,
  "alt_host_port": null,
  "web_color": null,
  "blue_green_problems": [],
  "review": null,
  "review_apps_allowed": false,
  "review_apps": { "count": 0, "failed": 0, "deploying": 0 },
  "url": "https://blog.dev.example.com",
  "primary_url": "https://www.example.org",
  "pending_domains": 0,
  "current_deployment": null,
  "latest_deployment": null,
  "created_at": "2026-11-18T03:00:00Z",
  "updated_at": "2026-11-18T03:00:00Z",
  "role": "owner",
  "pinned": false
}
```

`role` は、リクエストしたユーザーがこのアプリでできること（オーナーなら `owner`、メンバーならそのロール `view` / `deploy` / `manage`。ARCHITECTURE 10.7）。`pinned` は、リクエストしたユーザーがこのアプリをピン留めしているか（ARCHITECTURE 9.1）。

- `primary_url` はプライマリドメインがあればその URL、なければ `url` と同じ。`pending_domains` は検証待ちの独自ドメインの数。
- `desired_state` は `running` / `stopped`、`environment` は `production` / `staging`。
- `current_deployment` は稼働中の（最後に成功した）デプロイ、`latest_deployment` は最新のデプロイ。どちらも「デプロイ」の形か `null`。
- `compose_path` が空なら自動検出（`compose.yaml`、`compose.yml`、`docker-compose.yml`、`docker-compose.yaml` の順）。
- koroku に書く Compose（ARCHITECTURE 6.3）: `compose_source` は `repository`（既定。リポジトリのファイルを `compose_path` で読む）か `inline`（`compose_content` をデプロイする）。`compose_content` は Compose ファイルの本文で、64 KiB まで。`inline` のときは空にできず、YAML のマッピングでなければならない（違えば 422 `validation_failed` の `details.compose_content`）。`repository` の間も本文は保存したまま残る。`POST` と `PATCH` で送れ、`PATCH` で今と違う値にできるのはオーナーだけ（再ログインも要る）。応答の `compose_content` は、管理以上のロールにだけ返す。閲覧・デプロイのロールと API トークンには `null` で、`compose_content_hidden` が `true` になる。保存した本文は次のデプロイから使われる。
- `memory_limit` が空なら基盤の既定値。書式は数字 + 単位 `b` `k` `m` `g`（例 `512m`）。
- メモリの予約（ARCHITECTURE 6.2）: `memory_reservation`（全体）と `service_memory_reservations`（サービスごと）は、`environment` が `production` のアプリにだけ効く。空なら各サービスのメモリ上限の半分、`0` なら予約しない。書式はメモリ上限と同じで、`0` 以外は 6 MiB 以上。保存の時点で分かる上限（サービスごとの上限、なければ `memory_limit`、なければ基盤の既定値）を超えると `422 validation_failed`（`details.memory_reservation` か `details.service_memory_reservations`）。ただし、予約を送らずに上限（`memory_limit` か `service_memory_limits`）だけを変えたときは断らず、新しい上限を超える保存済みの予約をその上限まで下げて保存する（応答のアプリに下げた値が入る）。サービスごとの値に空文字は使えない（既定に戻すにはキーを消す）。どちらも、環境の切り替えと同じく次のデプロイから反映される。
- 必要な環境変数の読み取り方（ARCHITECTURE 9.4）: `env_source` は `compose`（既定。Compose ファイルの `${VAR}`）/ `dotenv`（`.env.example`）/ `off`。`env_example_path` は `dotenv` で読むファイルのパスで、空なら `.env.example`。
- 環境変数を渡さないサービス（ARCHITECTURE 6 章）: `env_excluded_services` は、アプリの環境変数を `env_file` で渡さない Compose のサービス名の配列（既定は空で、全サービスに渡す）。前後の空白と重複は除き、名前順に返す。サービス名として使えない文字があれば `422 validation_failed`（`details.env_excluded_services`）。Compose ファイルにない名前も保存でき、デプロイでは無視する。`POST` と `PATCH` で送れ、変えられるのは管理以上のロール。次のデプロイから反映される。
- アクセスの保護（ARCHITECTURE 8.3）: `access_protection` が `true` なら、アプリのホスト名（自動割当と有効な独自ドメイン）を開けるのは管理 UI にログインした本人だけになる。`POST` で省略すると `environment` が `staging` なら `true`、`production` なら `false`。`protection_exempt_paths` は保護を外すパスの前方一致の一覧（既定は空）。各要素は `/` で始まり、英数字と `. _ ~ - / @ : +` だけからなる 200 文字以内で、20 件まで。`/` そのもの、`/.koroku` で始まるもの、`.` や `..` の区切り、`//` は `422 validation_failed`（`details.protection_exempt_paths`）。重複は 1 つにまとめる。保護が外れるのは、送られた URI が登録したとおりの綴り（大文字・小文字も同じ）で始まり、パスに `.` や `..` の区切り、`//`、`\`、パーセントエンコードした `.`・`/`・`\` を含まないリクエストだけで、ほかはログインの確認に回る。どちらも変えると Caddy の設定を投入し直す。
- リポジトリの ID（ARCHITECTURE 5「リポジトリは ID で確かめる」）: `repo_id` は GitHub のリポジトリの数値の ID（`GET /api/repos` の `id`）。`POST` と `PATCH` で送れ、アプリの JSON には含まれない。正の整数でなければ `422 validation_failed`（`details.repo_id`）。GitHub App で取得するアプリ（`repo_full_name` があり `repo_url` が空）のデプロイは、取得の前に、`repo_full_name` がこの ID のリポジトリを指すことを確かめる。送らずに作ったアプリには、最初のデプロイが読めた ID を記録する。`PATCH` で `repo_full_name` か `repo_url` を変えて `repo_id` を送らなければ、保存してある ID は消え、次のデプロイが記録し直す。
- `promote_from` は昇格元の staging アプリの slug（ARCHITECTURE 9.7）。空なら組み合わせなし。`PATCH` で設定できるのは、自分が `production`（同じリクエストで変える値を含む）で、相手が同じリポジトリの `staging` アプリのときだけ。違えば 422 `validation_failed`（`details.promote_from`）。空文字で外す。
- `paired_apps` は `promote_from` で組み合わせた相手のアプリ（slug 順。読み取り専用。ARCHITECTURE 9.7）。本番アプリでは昇格元、staging アプリでは自分を昇格元にしているアプリが入り、なければ空の配列。`environment` は相手の今の環境。リクエストしたユーザーのロールがない相手は入らない（`promote_from` には slug が出る）。
- 自動デプロイ（ARCHITECTURE 5.2）: `auto_deploy` が `true` なら、GitHub に `auto_deploy_branch`（空なら `default_branch`）が push されたとき、そのコミットをデプロイする。既定は `false` と空。`true` にできるのは GitHub App で取得するアプリ（`repo_full_name` があり `repo_url` が空）だけで、ほかは `422 validation_failed`（`details.auto_deploy`）。`repo_url` に切り替えるときは先に `false` にする。`auto_deploy_branch` の書式は `default_branch` と同じ（違えば `details.auto_deploy_branch`）。
- アクセスがない間の休止（ARCHITECTURE 8.4）: `idle_sleep` が `true` なら、`idle_sleep_minutes` 分のあいだ Caddy を通るリクエストがなければ koroku がアプリのコンテナを止め（休止）、次のリクエストで起こす。既定は `false` と `30`。`idle_sleep_minutes` は 10〜1440 で、外れると `422 validation_failed`（`details.idle_sleep_minutes`）。`GET /api/system` の `idle_sleep.available` が `false` のホストで `false` から `true` にすると `422 validation_failed`（`details.idle_sleep`）。変えられるのは管理以上のロールで、再ログインは要らない。`sleeping_since` は休止した時刻で、起きていれば `null`（読み取り専用。`desired_state` は `running` のまま）。起動・停止は休止を解く。休止中のアプリの再起動は、起こすのと同じ。
- 公開サービスの無停止デプロイ（blue/green。ARCHITECTURE 7.2）: `blue_green` が `true` なら、デプロイは新しい版の公開サービスを動いている版と並べて起動し、確認が通ってから Caddy の転送先を切り替える。既定は `false`。`blue_green_drain_seconds` は切り替えのあと旧色を止めるまでの待ち時間（0〜300 秒、既定 10）で、外れると `422 validation_failed`（`details.blue_green_drain_seconds`）。変えられるのは管理以上のロールで、再ログインは要らない（本番で有効にするときの確認は画面のダイアログで行う）。設定の変更は次のデプロイから効く。初めて `true` にしたときに 2 つ目のポートを割り当て、`alt_host_port` に返す（それまでは `null`。無効にしても返さない）。空きがなければ `422 validation_failed`（`details.blue_green`）。アプリの作成（`POST /api/apps`）では `true` にできない（`details.blue_green`）。`web_color` はいま利用者のリクエストを受けている色（`blue` は `host_port`、`green` は `alt_host_port`。公開サービスが 7 章の形で動いていれば `null`。読み取り専用）。`blue_green_problems` は稼働中のリリースの Compose ファイルが有効にする条件を満たさない理由（ポリシー検査の違反と同じ形 `{"service", "rule": "blue_green", "message", "relaxable": false}` の配列。満たしていれば空配列。未デプロイか、検査を記録する前のリリースなら `null`）。`include` した別ファイルにある公開サービスは、有効にしてデプロイするまで分からない。
- 先に待つワークフロー（ARCHITECTURE 5.2）: `auto_deploy_workflow` はワークフローのファイルのパス（例 `.github/workflows/image.yml`）。空（既定）なら push の直後にデプロイする。設定すると push ではデプロイせず、そのワークフローの実行がこのブランチの最新のコミットで成功したとき（Webhook の `workflow_run`）にデプロイする。`.github/workflows/` の直下の `.yml` か `.yaml`（255 文字まで）でなければ `422 validation_failed`（`details.auto_deploy_workflow`）。前後の空白は除く。
- バックアップの設定: `backup_exclude_volumes`（バックアップから外す volume 名の配列。Compose ファイルに書いた名前）、`dump_hook_service` と `dump_hook_command`（ダンプフック。両方を指定するか、両方を空にする）、`backup_before_deploy`（真偽値）、`dump_interval_hours`（ダンプの間隔。`1`、`2`、`3`、`4`、`6`、`8`、`12`、`24` のどれかで、既定 `24`。日次の実行から数えた時刻にダンプだけを取る。ARCHITECTURE 10.8。ほかの値は `422 validation_failed`（`details.dump_interval_hours`））、`restore_drill_days`（定期のリストアの訓練の間隔の日数。`0`（しない）、`1`、`7`、`14`、`30` のどれかで、既定 `0`。ARCHITECTURE 10.12。ほかの値は `422 validation_failed`（`details.restore_drill_days`））、`pitr_service`（時点指定の復旧で WAL を退避する PostgreSQL のサービス名。空なら使わない。ARCHITECTURE 10.9。効くのは次のデプロイから。空にすると、その場で DB の設定を戻して再起動する）。本番アプリでダンプフックを今と違う値にするには、直近 10 分以内のログインが要る（`403 reauth_required`）。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps` | `{"apps": [アプリ, ...]}`（slug 順） |
| `POST /api/apps` | 作成。必須は `slug`、`web_port`、リポジトリ（`repo_full_name` か `repo_url`）。ほかは既定値あり。201 でアプリ。`slug` は英小文字で始まる英小文字・数字・ハイフン 40 文字以内で、作成後は変えられない。`env`（`[{"key": "...", "value": "..."}]`。`public` も付けられる）を付けると、環境変数もアプリと同じトランザクションで保存する（下記） |
| `GET /api/apps/{slug}` | アプリ |
| `PATCH /api/apps/{slug}` | 送ったフィールドだけ更新。200 でアプリ |
| `DELETE /api/apps/{slug}?volumes=true` | コンテナを止めて削除。`volumes=true` なら named volume も消す。204。オーナーだけ（レビューアプリは管理以上で、volume は常に消す）。レビューアプリが残っていれば `409 has_review_apps` |
| `POST /api/apps/{slug}/start`、`/stop`、`/restart` | 起動制御。完了まで待って 200 でアプリ。一度もデプロイしていなければ `409 not_deployed`、デプロイ中やほかの操作の実行中なら `409 busy`（削除も同じ）。起動時にリリースのファイルがポリシー検査を通らなくなっていたら `422 policy_violation`（`details` は違反の一覧。再デプロイで直る）。起動でイメージの取得がレジストリに拒否されたら `502 registry_denied`（アプリのコンテナレジストリの認証を確かめる） |
| `POST /api/apps/{slug}/wake` | 休止中のアプリを起こす（ARCHITECTURE 8.4）。起きるまで（コンテナの起動と HTTP の確認、最長 10 分）待って 200 でアプリ。休止中でなければ何もせず 200 でアプリ。起こせなければ `502 wake_failed`（理由はサーバーログ）。ロールはデプロイ以上 |
| `PUT /api/apps/{slug}/pin`、`DELETE /api/apps/{slug}/pin` | リクエストしたユーザーのピン留めを付ける・外す（ARCHITECTURE 9.1）。ボディなし。すでにその状態でも成功する。200 で `{"pinned": true}`（`DELETE` は `false`）。レビューアプリには `422 validation_failed`（`details.slug`） |
| `GET /api/apps/{slug}/services` | `{"services": [{"name": "web", "state": "running", "status": "Up 2 hours", "health": "healthy"}]}`。`health` はヘルスチェックがなければ空文字。各サービスに `memory_bytes`（現在の使用量）、`memory_limit_bytes`（上限。無制限なら 0）、`cpu_percent`（`docker stats` の CPU。1 コアを 100% とする値）も付く。止まっているサービスや、取得できないときは `null`。`memory_reservation_bytes` は稼働中のリリースがそのサービスに付けたメモリの予約（ARCHITECTURE 6.2。予約がなければ `null`。止まっていても出る）。`next_memory_reservation_bytes` は保存済みの設定で次のデプロイが付ける予約（予約しないなら `0`。稼働中のリリースが形を記録していないか、そのリリースにないサービスなら `null`）。blue/green のアプリ（ARCHITECTURE 7.2）の公開サービスの色の付いたコンテナは、`name` を公開サービスの名前にして `color`（`blue` / `green`）を付ける（ほかの行には `color` がない）。デプロイで 2 つの色が並んでいる間は、公開サービスの行が色ごとに 2 つある |

- 作成時の環境変数（ARCHITECTURE 9.8）: `POST /api/apps` の `env` は `PUT /api/apps/{slug}/env` の `vars` と同じ形と検査（key の形式、`KOROKU_` で始まらない、重複なし、500 件まで、値は 64 KiB まで）。不正なら `422 validation_failed`（`details.env`）で、アプリも作らない。直近 10 分以内のログインでなければ、`env` の有無によらず `403 reauth_required`（アプリは作らない）。`PATCH` では受け付けない（`400 invalid_json`）。

### メモリ使用量の履歴

`GET /api/apps/{slug}/memory?range=24h`: サービスごとのメモリ使用量の推移と、上限の目安（ARCHITECTURE 9.5）。`range` は `24h`（既定）/ `7d` / `14d`。ほかの値は `400 invalid_range`。

```json
{
  "range": "24h",
  "step_seconds": 300,
  "from": "2026-11-20T03:00:00Z",
  "to": "2026-11-21T03:00:00Z",
  "services": [
    {
      "name": "web",
      "limit_bytes": 536870912,
      "peak_bytes": 501219328,
      "restarts": 1,
      "points": [
        { "at": "2026-11-20T03:00:00Z", "max_bytes": 402653184, "avg_bytes": 380633088, "limit_bytes": 536870912 }
      ],
      "suggestion": {
        "basis_since": "2026-11-17T09:20:00Z",
        "basis_hours": 89.5,
        "peak_bytes": 501219328,
        "p95_bytes": 452984832,
        "ready": true,
        "limit_bytes": 805306368,
        "limit": "768m",
        "flag": "near_limit"
      }
    }
  ]
}
```

- `services` は期間内にデータがあるサービス（名前順）。記録がまだなければ空の配列。
- `points` は期間内の点を古い順に並べたもの。`step_seconds`（24h は 300、7d は 1800、14d は 3600）ごとにまとめ、`at` はその区切りの始まり。データのない区切り（停止中、koroku が止まっていた）は含めないので、UI は `step_seconds` より離れた点の間を線で結ばない。`max_bytes` は区切り内の最大、`avg_bytes` は平均、`limit_bytes` はその区切りの上限（上限がなければ `null`）。
- `limit_bytes`（サービス直下）は最後に記録した上限。`peak_bytes` と `restarts`（自動の再起動の回数）は表示期間内の値。
- `suggestion` は表示期間によらず、いまの上限になってからの直近 14 日（根拠）から求める。
  - `basis_since` は根拠の最初の区切り、`basis_hours` はデータのある時間の合計（5 分単位）。`peak_bytes` と `p95_bytes` は根拠の中の最大と、5 分ごとの最大の 95 パーセンタイル。
  - `ready` は根拠が 24 時間分以上あるか。`false` の間、`limit_bytes` と `limit` は `null`。
  - `limit_bytes` は根拠のピーク × 1.5 を 64MiB 単位に切り上げた値（128MiB 以上）。`limit` は同じ値を設定に書ける形にしたもの（`m` 単位）。
  - `flag` は `near_limit`（根拠のピークが上限の 90% 以上。`ready` によらず出す）、`generous`（根拠が 7 日分以上あり、ピークが上限の 30% 未満）、どちらでもなければ `null`。上限がなければ常に `null`。

### Compose の構成とコンテナ

管理 UI のリソースタブにある「構成」の API（ARCHITECTURE 9.10）。読み取り専用で、呼ばれたときに Docker に問い合わせる。`view` 以上と API トークンで使える。環境変数の値はどの応答にも入らない。

`GET /api/apps/{slug}/compose?deployment=<id>`: リリースの override と、重ねた結果。`deployment` を省くと稼働中のリリース。

```json
{
  "deployment_id": 42,
  "current_deployment_id": 42,
  "releases": [
    { "deployment_id": 42, "commit_sha": "...", "commit_message": "Fix the header", "finished_at": "...", "current": true },
    { "deployment_id": 41, "commit_sha": "...", "commit_message": "Add search", "finished_at": "...", "current": false }
  ],
  "compose_file": "compose.yaml",
  "files": ["compose.yaml", "koroku.override.yaml"],
  "override": "# Generated by koroku. ...\nservices:\n  \"web\":\n ...",
  "config": "name: koroku-blog\nservices:\n  web:\n    environment:\n      DATABASE_URL: \"[MASKED]\"\n ...",
  "config_error": ""
}
```

- `releases` はファイルを保持しているリリース（新しい順、最大 3 件）。ロールバックの記録は戻す先のデプロイとして出る。
- `override` は `koroku.override.yaml` の中身そのもの。`files` は `-f` に渡すファイル（リリースのディレクトリからの相対パス、順番どおり）。
- `config` は、デプロイと同じ `-p`・`-f`・`--env-file` で `docker compose config --format json --no-interpolate --no-env-resolution` を実行し、YAML の形にしたもの。`${VAR}` は書いたまま、`env_file` はパスのまま。各サービスの `environment` と `build.args` の値、トップレベルの `secrets` の `content` は `"[MASKED]"`（値のない `KEY` は `null` のまま）。アプリの変数の 8 文字以上の値は、どこに現れても `[MASKED]` になる。
- `config` が失敗したときは `config` が `null` で、`config_error` に理由（マスク済み）。
- 稼働中のリリースがない、またはそのファイルが残っていなければ `409 not_deployed`。指定したリリースのファイルが残っていなければ `409 release_unavailable`。`deployment` が正の整数でなければ `400 invalid_deployment`。

`GET /api/apps/{slug}/containers`: アプリのコンテナ（止まっているものを含み、ワンオフのコマンドのものを除く）と、稼働中のリリースとの違い。

```json
{
  "current_deployment_id": 42,
  "compared": true,
  "comparison_error": "",
  "containers": [
    {
      "name": "koroku-blog-web-1",
      "service": "web",
      "image": "koroku-blog-web:r42",
      "image_id": "sha256:...",
      "image_digest": null,
      "created_at": "2026-11-22T03:00:30Z",
      "deployment_id": 42,
      "matched_by": "image",
      "current": true,
      "state": "running",
      "health": "healthy",
      "exit_code": 0,
      "started_at": "2026-11-22T03:10:00Z",
      "finished_at": "2026-11-22T03:09:59Z",
      "restart_count": 1,
      "oom_killed": true,
      "memory_limit_bytes": 536870912,
      "memory_reservation_bytes": 268435456,
      "oom_score_adj": -400,
      "expected": { "memory_limit_bytes": 536870912, "memory_reservation_bytes": 268435456, "oom_score_adj": -400 },
      "ports": [{ "host_ip": "127.0.0.1", "host_port": "20001", "container_port": "3000/tcp" }],
      "mismatches": ["oom_killed", "restarted"]
    }
  ]
}
```

- 並びはサービス名、コンテナ名の順。コンテナがなければ空の配列。
- `current` は、コンテナのラベル `com.docker.compose.config-hash` が稼働中のリリースの `docker compose config --hash` と一致するか。`compared` が `false`（稼働中のリリースがない、ファイルがない、`config` が失敗した。理由は `comparison_error`）のときと、リリースにないサービスでは `null` か `false`。
- `deployment_id` はコンテナを作ったと思われるデプロイ。`matched_by` は `image`（リリースごとのイメージのタグ `:r<id>` から）か `created_at`（作成時刻より前に始まった最後のデプロイ。推定）。決められなければ `null` と空文字。
- `image_digest` はレジストリのダイジェスト（`RepoDigests` の最初）。ホストでビルドしたイメージでは `null`。
- メモリと `oom_score_adj` は Docker が付けている値（`HostConfig`）。0 は「なし」。`expected` は稼働中のリリースの値で、比べていないときとリリースにないサービスでは `null`。
- `started_at` と `finished_at` は、まだ起動・停止していなければ `null`。
- `mismatches` の値: `outdated`（設定が稼働中のリリースと違う）、`orphan`（リリースにないサービス。blue/green のアプリでデプロイの外に残った、`web_color` でない色のコンテナも）、`memory_limit`、`memory_reservation`、`oom_score_adj`（`expected` と違う）、`oom_killed`、`restarting`、`restarted`（`restart_count` が 1 以上）、`unhealthy`、`exited`（0 以外の終了コードで停止）。
- 環境変数（`Config.Env`）とラベルは返さない。

### 操作の記録

`GET /api/apps/{slug}/activity?limit=20&before=<id>`: アプリへの操作を誰がいつしたか（ARCHITECTURE 10.7）。新しい順。`view` 以上。`limit` は 1〜100（既定 20、外れたら `400 invalid_limit`）、`before` は前のページの `next_before`（正の整数でなければ `400 invalid_before`）。アプリごとに新しい 500 件だけが残る。

```json
{
  "entries": [
    {
      "id": 812,
      "at": "2026-11-21T03:00:00Z",
      "actor": { "id": 583231, "login": "octocat" },
      "action": "env.changed",
      "details": { "added": ["API_KEY"], "changed": [], "removed": [], "renamed": [{ "from": "MAIL_FROM", "to": "SMTP_FROM" }], "replaced": false }
    }
  ],
  "next_before": 812
}
```

- `actor` は操作したユーザー。koroku 自身なら `null`。login は操作した時点のもの。
- `next_before` は次のページがあるときだけ、このページの最後の `id`。なければ `null`。
- `details` は `action` ごとに次の形。値（環境変数の値、秘密の設定）は含まない。

| `action` | `details` |
| --- | --- |
| `app.created` | `{"environment", "env_added": [キー]}` |
| `app.settings_changed` | `{"changes": [{"field", "from", "to"}]}`。`field` は `PATCH /api/apps/{slug}` の項目名（`promote_from` は slug）。秘密の項目は `{"field", "secret": true}` |
| `app.started`、`app.stopped`、`app.restarted` | `{}` |
| `app.woken` | `{}`。休止中のアプリを `POST /api/apps/{slug}/wake` で起こした。リクエストで起きたときと、休止させたときは残さない |
| `env.changed` | `{"added", "changed", "removed": [キー], "renamed": [{"from", "to"}], "made_public", "made_secret": [キー], "replaced"}`。`made_public` と `made_secret` は、前からあって秘匿と公開を切り替えた変数（この項目のない古い記録もある）。`replaced` は一括置換（`PUT /api/apps/{slug}/env`） |
| `domain.added`、`domain.verified` | `{"hostname", "status"}`（操作のあとの状態） |
| `domain.primary` | `{"hostname", "is_primary"}` |
| `domain.forced` | `{"hostname", "force_active"}` |
| `domain.deleted` | `{"hostname"}` |
| `registry.set` | `{"registry", "username", "created", "token_replaced", "from": {"registry", "username"}}`。`from` は既存の認証のレジストリかユーザー名を変えたときだけ。トークンは記録しない（`token_replaced` は新しいトークンを保存したか）。同じレジストリとユーザー名をトークンなしで保存し直したものは残さない |
| `registry.removed` | `{"registry", "username"}` |
| `error_page.set` | `{"created", "bytes"}`。`created` は新しく設定したか、`bytes` は HTML の大きさ。同じ内容の保存し直しは残さない |
| `error_page.removed` | `{}` |
| `link.added`、`link.removed` | 呼ぶ側のアプリに `{"end": "caller", "name", "services"}`、相手のアプリに `{"end": "target"}`。もう一方のアプリの slug は書かない |
| `backup.restored`、`backup.downloaded` | `{"snapshot_id"}` |
| `db_copy.started` | `{"copy_id", "source", "source_kind"}`（受け側のアプリ） |
| `db_copy.sent` | `{"source_kind"}`（送り側のアプリ。受け側は書かない） |
| `db.restored` | `{"copy_id", "snapshot_id"}`（ダンプからの復旧を始めた） |
| `db.pitr_restored` | `{"restore_id", "target_time"}`（時点指定の復旧を始めた） |
| `pitr.prepared`、`pitr.failed` | `{"service"}`、`{"service", "error"}`（時点指定の復旧の準備が終わった・失敗した。koroku 自身が記録する） |
| `task_run.started` | `{"run_id", "task_name", "service", "command"}` |
| `tasks.changed` | `{"added", "changed", "removed": [タスク名], "reordered"}`。予定（`schedule`）の変更も `changed` に入る |
| `member.role_set` | `{"member": {"id", "login"}, "from", "to"}`（`from` はロールがなければ `""`） |
| `member.role_removed` | `{"member": {"id", "login"}, "from", "to": ""}` |
| `auto_deploy.skipped` | `{"workflow", "conclusion", "commit_sha", "branch", "run_url"}`。待つワークフロー（`auto_deploy_workflow`）の実行が成功しなかったので自動デプロイしなかった。`actor` は `null`（koroku 自身）。`run_url` は GitHub の実行の画面（https でなければ空） |
| `auto_deploy.dropped` | `{"commit_sha", "branch", "pusher", "workflow", "reason"}`。コマンドの実行中に預かった自動デプロイを、実行のあとで積めなかった。`reason` は `disk_full`、`auto_deploy_disabled`、`stopped`、`branch_changed`、`workflow_changed`。`workflow` は待たないアプリでは空。`actor` は `null`（koroku 自身） |

UI は知らない `action` をそのまま表示する。

## 環境変数

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/env` | 下の形（`vars` は key 順。値は平文で返るので、UI は `public` が `false` のものを既定でマスク表示する）。直近 10 分以内のログインでなければ、`public` が `false` の値を `null` にして `values_hidden: true` を返す。`manage` 未満のメンバーには、`public` によらず常に値を `null` にし、`values_hidden: true` と `values_forbidden: true` を返す（ARCHITECTURE 10.7） |
| `PUT /api/apps/{slug}/env` | `{"vars": [{"key": "...", "value": "..."}]}` で全件を置き換える。各変数には `"public": true` か `false` を付けられる（省くと、いまあるキーは今の区別のまま、新しいキーは `false`）。200 で保存後の一覧（`GET` と同じ形） |
| `PUT /api/apps/{slug}/env/{key}` | 1 件を追加または変更する。名前が `KOROKU_` で始まる変数は koroku が書くので保存できない（422、`KOROKU_COMMIT_SHA` と `KOROKU_COMMIT_SHORT` を koroku が env ファイルに足す。ARCHITECTURE 6 章）。本文は `{"value": "..."}`。名前を変えるときは `{"key": "NEW_KEY"}` を足す（`value` を省くと値はそのまま）。秘匿と公開を切り替えるときは `{"public": true}` か `false` を足す（省くと今の区別のまま、新しい変数は `false`。すでにある変数なら `value` を省ける）。名前の変更は 1 つのトランザクションで行う。200 で保存後の一覧。名前を変える元がなければ `404 env_var_not_found`、変えた先がすでにあれば `409 env_var_exists`。追加と、`public` を付けない変更で `value` がなければ 422 |
| `DELETE /api/apps/{slug}/env/{key}` | 1 件を削除する。200 で保存後の一覧。なければ `404 env_var_not_found` |

```json
{
  "vars": [
    {"key": "DATABASE_URL", "value": "postgres://...", "public": false, "pending": null},
    {"key": "MAIL_FROM", "value": "noreply@example.com", "public": true, "pending": "added"},
    {"key": "SECRET_KEY_BASE", "value": "...", "public": false, "pending": "changed"}
  ],
  "removed": ["OLD_FLAG"],
  "compared": true,
  "values_hidden": false,
  "values_forbidden": false
}
```

- 保存しただけでは反映されず、次のデプロイから効く。`pending` は稼働中のリリース（`current_deployment`）と比べた差で、`added` は稼働中にないキー、`changed` は値が違うキー、`null` は同じ。`removed` は削除したがまだ稼働中のリリースにあるキー（key 順）。
- 稼働中のリリースがないか、比べるための記録がない古いリリースが稼働中なら `compared: false` で、`pending` はすべて `null`、`removed` は空（ARCHITECTURE 9.2）。
- `public` は、値を隠さない変数の印（ARCHITECTURE 9.12）。ログでも値をマスクしない。切り替えてもデプロイは要らず、`pending` は変わらない。
- 変更系はすべて、直近 10 分以内のログインでなければ `403 reauth_required`。

key は英字かアンダースコアで始まる英数字とアンダースコア。重複は 422。

### コンテナレジストリの認証

アプリが private なイメージを取得するためのログイン（ARCHITECTURE 6.1）。アプリごとに 1 つ。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/registry-credential` | 下の形。トークンは返さない。設定していなければ `configured: false`、`registry` は既定の `ghcr.io`、`username` は空文字、`updated_at` は `null` |
| `PUT /api/apps/{slug}/registry-credential` | 本文 `{"registry": "ghcr.io", "username": "octo-bot", "token": "..."}` で設定する（前のものは置き換える）。`token` を空文字か省略にすると、`registry` と `username` が保存済みのものと同じときに限り、保存済みのトークンを残す。まだ保存していないときと、`registry` か `username` を保存済みのものから変えるときは `token` が要る（なければ `422 validation_failed`、`details.token`）。200 で `GET` と同じ形 |
| `DELETE /api/apps/{slug}/registry-credential` | 削除し、koroku が書いた Docker の設定ファイルも消す。200 で `GET` と同じ形（`configured: false`）。なければ `404 registry_credential_not_found` |

```json
{
  "configured": true,
  "registry": "ghcr.io",
  "username": "octo-bot",
  "updated_at": "2026-11-21T03:00:00Z"
}
```

- `registry` はホスト名（必要ならポート）。小文字にそろえ、`https://` やパスは受け付けない（422、`details.registry`）。Docker Hub は `docker.io`。
- `username` は空にできず、コロンと空白を含められない。`token` は空白を含められず、4096 バイトまで。エラーの本文にトークンは入れない。
- `PUT` と `DELETE` は、直近 10 分以内のログインでなければ `403 reauth_required`。
- 保存しただけでは何も起きず、次のデプロイ・ロールバック・起動から使う。

### アプリ間リンク

同じホストのほかのアプリの公開サービスを、決めた名前で呼べるようにする（ARCHITECTURE 6.4）。`{slug}` は呼ぶ側のアプリ。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/links` | 下の形。このアプリから呼ぶリンク（`calls`）と、このアプリを呼ぶリンク（`called_by`） |
| `POST /api/apps/{slug}/links` | オーナーだけ、再ログインが要る。本文 `{"name": "logs", "app": "monitor", "services": ["web", "worker"]}`。`services` を省くと公開サービス。201 で `GET` と同じ形。すぐに反映される |
| `DELETE /api/apps/{slug}/links/{id}` | オーナーだけ。200 で `GET` と同じ形。呼ぶ側のアプリからだけ消せる。なければ `404 link_not_found` |

```json
{
  "calls": [
    {
      "id": 1,
      "name": "logs",
      "app": { "slug": "monitor", "environment": "production" },
      "services": ["web", "worker"],
      "url": "http://logs:5080",
      "state": "connected",
      "created_at": "2026-12-24T03:00:00Z"
    }
  ],
  "called_by": []
}
```

- `app` はもう一方のアプリ。そのアプリにロールのないメンバーには `null`（`called_by` では `services` も空）。
- `url` は `calls` にだけある。
- `state` は `connected`、`target_stopped`（相手の公開サービスが動いていない）、`caller_stopped`（呼ぶ側のサービスが動いていない）、`disconnected`（動いているのにつながっていない。5 分以内にもう一度つなぐ）、`unknown`（Docker から読めない）。
- `POST` の `422 validation_failed` の `details` は `name`（形、重複）、`app`（ない、自分自身、休止する設定）、`services`（稼働中のリリースにない）。
- 稼働中のリリースの検査（ARCHITECTURE 6.4 の `link_service`、`link_name`）に当たると `422 link_refused`。`details` は `{"app", "violations"}` で、`app` は当たったほうのアプリ。
- 行は消したがネットワークを消せなかったときは `500 link_not_cut`。まだ届くかもしれず、5 分以内にもう一度試す。
- リンクの相手になっているアプリの `idle_sleep` を有効にする `PATCH` は `422 validation_failed`（`details.idle_sleep`）。

### エラーページ

アプリが停止しているとき、応答しないとき、休止から起動できなかったときに、ブラウザーに見せるページ（ARCHITECTURE 8.5）。アプリごとに 1 枚。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/error-page` | 下の形。設定していなければ `configured: false`、`html` は空文字、`updated_at` は `null` で、koroku の既定のページを見せる |
| `PUT /api/apps/{slug}/error-page` | 本文 `{"html": "<!doctype html>..."}` で設定する（前のものは置き換える）。200 で `GET` と同じ形。すぐに反映される |
| `DELETE /api/apps/{slug}/error-page` | 既定のページに戻す。200 で `GET` と同じ形（`configured: false`）。なければ `404 error_page_not_found` |

```json
{
  "available": true,
  "configured": true,
  "html": "<!doctype html>...",
  "updated_at": "2026-12-24T03:00:00Z"
}
```

- `html` は空にできず、65536 バイトまで（`422 validation_failed`、`details.html`）。改行は LF にそろえる。中身は検査せず、そのまま返す。CSS と画像は HTML の中に書く。
- `available` は、このホストでアプリごとのページを出せるか。Caddy を使わない（`[caddy] enabled = false`）か `error_pages_dir` が空なら `false` で、`PUT` は `503 not_configured`。
- 保存（か削除）はできたが、Caddy が読むファイルを書き換えられなかったときは `500 error_page_not_published`。5 分以内にもう一度試す。

### 必要な環境変数との照合

`GET /api/apps/{slug}/env/requirements?ref=main` か `?sha=<40 桁>`: リポジトリがそのコミットで必要とする変数と、保存済みの変数との照合（ARCHITECTURE 9.4）。どちらも省くとアプリの `default_branch`。値は扱わないので、再ログインから 10 分を過ぎていても応答する。Compose を koroku に書いたアプリ（ARCHITECTURE 6.3）で `env_source` が `compose` のときは、コミットによらず保存済みの本文と照合し、`ref` と `commit_sha` は空、`path` は `koroku.compose.yaml` になる。

```json
{
  "source": "compose",
  "status": "ok",
  "reason": "",
  "ref": "main",
  "commit_sha": "9fceb02d0ae598e95dc970b74767f19372d61af8",
  "path": "compose.yaml",
  "variables": [
    {"key": "SECRET_KEY_BASE", "required": true, "default": null, "description": "Rails secret", "set": true},
    {"key": "SMTP_HOST", "required": true, "default": null, "description": "", "set": false},
    {"key": "RAILS_LOG_LEVEL", "required": false, "default": "info", "description": "", "set": false}
  ],
  "unlisted": ["OLD_FLAG"]
}
```

- `source` はアプリの `env_source`。`off` なら `status: "off"` で、ほかは空。
- `status` は `ok` / `off` / `unavailable`。`unavailable` のとき `reason` は `file_not_found`、`repo_unavailable`（GitHub App からも認証なしでも読めない。private で App が未インストールなど）、`unsupported_repo`（`repo_url` が github.com 以外）、`ref_not_found`、`too_large`、`rate_limited`、`github_error` のいずれかで、`variables` と `unlisted` は空。読めなくても 200 で返す（UI は照合なしで画面を使えるようにする）。 GitHub App で読めないリポジトリは、認証なしの contents API（1 時間 60 回まで）で読む（ARCHITECTURE 9.4）。`not_configured` はもう返さない。
- `commit_sha` は照合したコミット（解決できなければ空文字）。`path` は読んだファイル（`compose` で自動検出したときは見つけた名前。見つからなければ空文字）。
- `variables` は key 順。`required` は必須か（`compose` では `${VAR:?}`・`${VAR?}`・既定値のない `${VAR}`、`dotenv` ではすべて）、`default` は Compose の既定値（`:-` / `-` の右辺。なければ `null`）、`description` は `:?` のメッセージか `.env.example` の直前のコメント（なければ空文字）、`set` は同じ名前の変数が保存されているか。
- `unlisted` は保存済みだが一覧にない key（key 順）。`compose` ではアプリのコードが直接読む変数も入るので、UI は `dotenv` のときだけ表示する。
- `ref` と `sha` の検証に失敗したら 422。アプリがなければ `404 app_not_found`。

## デプロイ

デプロイの形:

```json
{
  "id": 42,
  "app_slug": "blog",
  "ref": "main",
  "commit_sha": "9fceb02d0ae598e95dc970b74767f19372d61af8",
  "commit_message": "Fix login",
  "status": "succeeded",
  "error": "",
  "queued_at": "2026-11-18T03:00:00Z",
  "started_at": "2026-11-18T03:00:01Z",
  "finished_at": "2026-11-18T03:01:10Z",
  "source_deployment_id": null,
  "rollback_available": true,
  "promoted_from": null,
  "actor": {"id": 1, "login": "octo"},
  "trigger": "manual",
  "pusher": "",
  "containers_replaced": true,
  "web_color": "green",
  "switched_at": "2026-11-18T03:01:02Z"
}
```

`actor` はデプロイを始めたユーザー（ロールバックと昇格も同じ）。koroku 自身が始めたものと、記録する前の古いデプロイは `null`。`login` は始めた時点のもの。

`ref` は、そのコミットを出したブランチかタグの名前（ARCHITECTURE 7「デプロイできるコミット」）。`sha` だけで始めたデプロイでは照合したブランチ（アプリの追うブランチ）、昇格では昇格元のデプロイの `ref`、ロールバックの記録では `rollback` が入る。

`status` は `queued` / `running` / `succeeded` / `failed` / `canceled`。`source_deployment_id` は、ロールバック（ARCHITECTURE 7.1）の記録なら戻す先のデプロイの ID（`ref` は `rollback`）、通常のデプロイなら `null`。`rollback_available` は、そのデプロイのリリースへ再ビルドなしで戻せるか（成功していて、ファイルが残っている。ロールバックの記録なら戻す先について）。

`trigger` は何がデプロイを始めたか（ARCHITECTURE 5.2）。`manual`（管理 UI か API。ロールバックと昇格を含む）か `push`（GitHub への push による自動デプロイ。待つワークフローの成功で始まったものも `push`）。`pusher` は `push` のとき push した GitHub の login（ワークフローを待ったものは実行の `actor`）、それ以外は空文字。`push` のデプロイの `ref` は push されたブランチ名。

`containers_replaced` は、デプロイの実行が稼働中のコンテナに触れたか（起動の手順に入ったか。ARCHITECTURE 9.5）。成功したデプロイは `true`、起動より前に失敗したものは `false`。まだ終わっていないもの、実行の前に取り消されたもの、実行の途中で koroku が止まったもの、記録する前の古いデプロイは `null`。`true` の `failed` と `canceled` は、新しい版を一度起動してから直前のリリースへ戻している。

`web_color` はそのデプロイが起動した公開サービスの色（`blue` / `green`。ARCHITECTURE 7.2）。公開サービスを 7 章の形で起動したデプロイと、起動の前に終わったものは `null`。`switched_at` は利用者のリクエストをその色へ切り替えた時刻で、切り替えていない（並べる相手がなく全サービスを一度に起動した、切り替えの前に失敗した、切り替えたあと失敗して旧色に戻した）なら `null`。

`promoted_from` は昇格（ARCHITECTURE 9.7）で積んだデプロイのとき `{"deployment_id": 12, "app_slug": "blog-staging"}`、それ以外（ロールバックの記録を含む）と、昇格元のアプリを削除したあとは `null`。

**預かっている自動デプロイ**（`pending_auto_deploy`）: そのアプリでコマンドやタスクを実行中に push（かワークフローの成功）が届き、実行が終わってから積む自動デプロイ（ARCHITECTURE 5.2）。アプリごとに最大 1 件で、後から届いたものが置き換える。

```json
{
  "ref": "main",
  "commit_sha": "<40 桁>",
  "commit_message": "Fix the footer",
  "pusher": "octocat",
  "workflow": "",
  "received_at": "2026-11-18T03:00:00Z"
}
```

`workflow` は待ったワークフローのパス（待たないアプリでは空）。実行が終わると、ふつうの `push` のデプロイとして `deployments` に現れ、`pending_auto_deploy` は `null` に戻る。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/deployments?limit=50&finished_since=<RFC 3339>` | `{"deployments": [デプロイ, ...], "pending_auto_deploy": 預かっている自動デプロイ}`（新しい順、`limit` は 1〜200）。`finished_since` を付けると、その時刻以降に終わったデプロイだけを返す（終わっていないものは含まない。形が違えば `400 invalid_finished_since`）。メモリの履歴の期間内のデプロイを読むため（ARCHITECTURE 9.5）。`pending_auto_deploy` はコマンドの実行中に届いた push を預かっているときだけ（下記）、なければ `null` |
| `POST /api/apps/{slug}/deployments` | ボディ `{"ref": "main"}`（ブランチかタグの名前。その先頭をデプロイする）か `{"sha": "<40 桁>"}`、または両方（`ref` からたどれる `sha` をデプロイする）。202 でデプロイ。デプロイできるのは、`ref` のブランチかタグの先頭か、その祖先のコミットだけ（ARCHITECTURE 7「デプロイできるコミット」）。`sha` だけなら、アプリの追うブランチ（自動デプロイが有効なら `auto_deploy_branch`、それが空か自動デプロイが無効なら `default_branch`）と照合し、応答の `ref` にそのブランチが入る。`ref` に 40 桁の SHA を書いたものは `sha` として扱う。照合はデプロイの `fetch` の手順で行うので、たどれないコミットも 202 で受け付けたあと、何も取得せずに `failed` になる（`error` は `fetch source: commit <SHA の頭 8 桁> is not reachable from "<ref>": ...`、`ref` のブランチもタグもなければ `fetch source: the repository has no branch or tag named "<ref>" ...`）。fork からの pull request のコミット、force-push でブランチから外れたコミット、`pull/12/head` のような ref がこれに当たる。GitHub App で取得するアプリは、同じ手順で、`repo_full_name` がアプリのリポジトリ（`repo_id`）をいまも指すことも確かめる（ARCHITECTURE 5「リポジトリは ID で確かめる」）。名前が別のリポジトリを指していれば、何も取得せずに `failed` になる（`error` は `fetch source: <owner/name> is not the repository this app was set up with: GitHub has repository <ID> under that name, the app was set up with repository <ID>. ...`）。GitHub に問い合わせられず確かめられないときも `failed` になる（`fetch source: cannot confirm that <owner/name> is the repository this app was set up with: ...`）。保持しているリリースへ再ビルドなしで戻すときは `{"rollback_to": <デプロイの ID>}`（ほかのフィールドと同時には指定できない）。戻せなければ `422 release_unavailable`、別のアプリのデプロイなら `422 validation_failed`（`details.rollback_to`）。保持していない古い版へは、過去の `sha` を（そのデプロイの `ref` と一緒に）指定して再デプロイする。そのアプリでコマンドを実行中なら `409 busy`。昇格は `{"promote_from_deployment": <昇格元のデプロイ ID>}`（下記） |
| `GET /api/apps/{slug}/promotion` | 昇格の確認に出す差分（下記） |
| `GET /api/deployments/{id}` | デプロイ |
| `POST /api/deployments/{id}/cancel` | 202 でその時点のデプロイ。実行中のものは非同期に止まる。終了済みは `409 not_cancelable` |
| `GET /api/deployments/{id}/logs` | デプロイログの SSE（下記）。`?format=text` を付けると、その時点までの全文を `text/plain` で返す |

**ロールバックのログ**: `rollback_to` で作ったデプロイは `Queued rollback to deployment #<id> (<sha>).` で始まり、手順は `prepare` `validate` `start` `route` `check` `done`（取得、ビルド、pull はない）。blue/green のアプリで戻す先も blue/green の形なら、`start` からは下の blue/green の手順になる。

**手順の見出し行**: デプロイログのうち `==> ` で始まる行は手順の区切りで、`==> <RFC 3339 の時刻> <キー> <表題>` の形をしている（例: `==> 2026-11-18T03:00:01Z build Building images`）。キーは `fetch` `prepare` `validate` `reuse`（昇格でのイメージの再利用、下記） `build` `pull` `backup` `start` `route` `check` `done`、成功後の後片付けの `cleanup`、失敗時は `failed`（表題に最終状態と理由）と `rollback`。UI はこの行でログを手順に分け、次の見出しまでをその手順の所要時間とする。ビルドも pull も不要なアプリではその手順の行は出ない。

blue/green のアプリ（ARCHITECTURE 7.2）では、`start` 以降が `start`（表題 `Starting <新色> on port <ポート>`）→ `check`（新色のポート）→ `switch`（`Switching traffic from <旧色> to <新色>`。旧色が 7 章の形の公開サービスなら旧色はそのサービス名）→ `services`（`Recreating the other services`）→ `drain`（`Stopping <旧色>`）→ `done` になり、`route` はない。公開サービスが動いていない（初回、停止中、休止中）ときは `start`（`Starting <色> on port <ポート>`）→ `route` → `check` → `done` で、切り替えはない。

**失敗とロールバックの行**: 専用の API は持たず、UI は同じログから「旧版に戻ったか」を読み取る。次の行は UI が解釈するので、変えるときは `web/app/utils/deploy-steps.ts` と同時に直す。

| 行 | 意味 |
| --- | --- |
| `==> <時刻> failed Deployment failed: <理由>` / `Deployment canceled: <理由>` | 直前の手順で失敗（またはキャンセル）した。`start` より前なら稼働中のコンテナには触れていない |
| `Last output of the containers:` | `start` か `check` の手順で失敗したとき、その手順の末尾に入る。続く行は `docker compose logs --tail 30` の出力（`web-1  | ...`）。そのうちエラーらしい最後の 1 行（`error`・`exception`・`fatal`・`panic` を含み、字下げしたスタックの行と `from ...` を除く。`... aborted!` は次の行とつなげる）を、デプロイの `error` の末尾に ` (container output: web-1: ...)` として添える（200 文字まで。該当する行がなければ添えない）。`up` が失敗したときは、その前に Compose が最後に出した行（`service "migrate" didn't complete successfully: exit 1` など）も `: ...` として添える。読めなかったときは `Reading the container output failed: ...` |
| `==> <時刻> rollback Rolling back to deployment #<id>` | 直前の成功リリースへ戻し始めた |
| `Rolled back: deployment #<id> is running again.` | 戻し終えた |
| `Rollback failed: ...` / `Rollback is not possible: ...` | 戻せなかった |
| `==> <時刻> rollback No previous release; removing the failed containers` | 初回デプロイで戻す先がなく、起動しかけたコンテナを消した（失敗すると `Removing the containers failed: ...`） |
| `koroku is shutting down; the previous release is not restored automatically.` | `koroku` の停止と重なり、ロールバックを実行しなかった |
| `Not enough memory to run two <公開サービス> containers (<空き> available, <上限> needed).` | blue/green のデプロイが、新色を起動する前にメモリ不足で止まった（`start` の手順。デプロイの `error` も同じ文）。何も動かしていない |
| `Removing <新色のサービス>; the previous release keeps serving.` | blue/green のデプロイが `start`・`check`・`switch` で失敗し、新色を消した。旧色、DB、ワーカーには触れていないので、ロールバックはない |
| `==> <時刻> rollback Switching back and restoring the other services of deployment #<id>` | blue/green のデプロイが `services` で失敗し、旧色へ切り替え直してほかのサービスを稼働中のリリースに戻し始めた。戻せたら `Restored <サービス, ...> of deployment #<id>.`、戻せなければ `Restoring ... failed: ...` / `Restoring is not possible: ...` |

次の行は UI が解釈しない案内で、手順のログの末尾に入る。

| 行 | 意味 |
| --- | --- |
| `Recreating <サービス> because the app's env file changed (<変数の名前>, ...); requests may fail while it restarts.` | `start` の手順（blue/green のデプロイでは `services`）で、稼働中のリリースから env ファイルの変数（並べた名前のもの。値は書かない）が変わったため、コミットの変数を読まないサービス（DB など）も作り直す（ARCHITECTURE 6 章「コミットの変数を渡すサービス」） |
| `Services that do not receive the app's variables: <サービス, ...>` | `prepare` の手順で、アプリ設定（`env_excluded_services`）により env ファイルを渡さないサービス |
| `The setting that keeps the app's variables from <サービス, ...> has no effect: the Compose file defines no such service.` | `prepare` の手順で、`env_excluded_services` の名前が Compose ファイルにないため無視した |
| `Recreating <サービス> because it no longer receives the app's variables; ...` / `Recreating <サービス> because it receives the app's variables again; ...` | 起動の手順（1 行目と同じ）で、`env_excluded_services` を変えた最初のデプロイなので作り直す |
| `Recreating <サービス> because its Compose definition refers to a variable that changed (changed: <変数の名前>, ...); ...` | 起動の手順（1 行目と同じ）で、変数を渡さないサービスの Compose の定義が補間する変数が変わったため作り直す。並ぶのは変わった変数のすべて（値は書かない） |
| `Services that follow the commit: <サービス, ...>` | `prepare` の手順で、リポジトリの Compose の定義（補間した `image:` や `environment` など）がコミットの変数で変わるサービス（`env.release` を読むので毎回作り直す） |
| `Container registry credential: set for this app` | `prepare` の手順で、アプリのコンテナレジストリの認証（ARCHITECTURE 6.1）をこのデプロイで使うことを示す |
| `The registry refused access (unauthorized or denied). ...` | `build`・`pull`・`start` の手順が、レジストリにイメージの取得を拒否されて失敗した。認証を設定したアプリには、レジストリ・ユーザー名・トークンの期限と `read:packages` を確かめる案内が、設定していないアプリには設定を促す案内が続く。デプロイの `error` は `the registry refused access to an image; ...` で始まる |
| `The registry has no image with that tag. ...` | `build`・`pull`・`start` の手順が、レジストリにないタグを指して失敗した。CI がコミットごとにビルドするイメージなら、まだ push されていない。ワークフローが終わってからデプロイし直す案内、終わっているならこのコミットのタグを push したかを確かめる案内、自動デプロイなら「先に待つワークフロー」（ARCHITECTURE 5.2）を設定する案内が続く。デプロイの `error` は `the registry has no image with that tag yet; ...` で始まる |

最初の見出しより前の行（`Queued deployment of <sha>.` など）は受付の記録。`koroku` の再起動で中断されたデプロイには `failed` の見出しがなく、末尾に `Failed: ...` の行だけが付く。

### 昇格

staging アプリの稼働中のリリースを、組み合わせた本番アプリ（`promote_from`）へ出す（ARCHITECTURE 9.7）。

`POST /api/apps/{slug}/deployments` に `{"promote_from_deployment": 12}` を送ると、昇格元のデプロイの SHA を通常のデプロイとして積み、202 でデプロイ（`promoted_from` 付き）を返す。`ref`・`sha` と一緒には送れない（422）。昇格のデプロイの `ref` は昇格元のデプロイの `ref` で、通常のデプロイと同じく、コミットがそこからたどれなければ `fetch` の手順で失敗する（ARCHITECTURE 9.7）。本番アプリなので直近 10 分以内のログインが要る。

| エラー | 意味 |
| --- | --- |
| `409 promotion_unavailable` | 昇格できない。`details.reason` は `not_paired`、`not_production`、`source_not_staging`、`repository_mismatch`、`no_source_release`（下の `reason` と同じ） |
| `409 promotion_stale` | 指定したデプロイが、昇格元のアプリの今の稼働中リリースではない（確認のあとで staging が更新された）。UI は差分を読み直す |

`GET /api/apps/{slug}/promotion` は確認画面のための差分。何も変えない。値は扱わないので、再ログインから 10 分を過ぎていても応答する。

```json
{
  "status": "ready",
  "reason": "",
  "source_app": "blog-staging",
  "source_deployment": { "id": 12, "commit_sha": "...", "...": "デプロイの形" },
  "current_deployment": { "id": 9, "commit_sha": "...", "...": "デプロイの形" },
  "commits": {
    "status": "ok",
    "list": [{"sha": "...", "message": "Fix login", "author": "octo", "date": "2026-11-20T03:00:00Z"}]
  },
  "env": { "only_in_source": ["DEBUG_TOOLBAR"], "only_in_target": ["SENTRY_DSN"] },
  "images": {
    "status": "checked",
    "services": [
      {"service": "web", "reuse": false, "reason": "args_differ", "differing_args": ["ASSET_HOST"]},
      {"service": "worker", "reuse": true, "reason": "", "differing_args": []}
    ]
  }
}
```

- `status` は `ready` / `not_paired` / `unavailable`。`not_paired` は `promote_from` が空で、ほかの項目は空か `null`。`unavailable` のとき `reason` は `not_production`（このアプリが本番でない）、`source_not_staging`、`repository_mismatch`（組み合わせたあとで環境やリポジトリを変えた）、`no_source_release`（staging が一度も成功していない）で、`source_deployment` 以降は `null` か空。
- `source_deployment` は staging の稼働中リリース、`current_deployment` は本番の稼働中リリース（なければ `null`）。昇格の `POST` には `source_deployment.id` を送る。
- `commits.status` は `ok` か `unknown`。`ok` の `list` は staging の SHA から本番の SHA の手前までの新しい順（同じ SHA なら空）。GitHub App で読めない、本番にリリースがない、30 件さかのぼっても本番の SHA が見つからない、のいずれかなら `unknown` で `list` は空。UI は両方の SHA とメッセージだけを出す。
- `env` は片方にだけある環境変数のキー（key 順）。`only_in_source` は staging にだけ、`only_in_target` は本番にだけある。
- `images.status` は `checked` か `unavailable`（Docker で判定できなかったか、staging のリリースのファイルがもう残っていない。デプロイ時にもう一度判定する）。`services` は `build:` を持つサービスだけ（サービス名順。`image:` だけのサービスは常に pull）。`reason` は `args_differ`（`differing_args` に補間後の値が違った `build.args` のキー）、`build_differs`（引数以外のビルド定義が違う）、`not_built_in_source`、`image_missing`（staging のイメージがもうない）。`source_missing`（staging のリリースのファイルがもうない）はデプロイログの判定にだけ現れる。
- 昇格のデプロイログは、手順 5 で `==> <時刻> reuse Reusing images of <slug> deployment #<id>` の見出しのあと、サービスごとに `<service>: reusing <image>` か `<service>: building (<理由>)` の行を書く（理由の例 `build args differ: ASSET_HOST`）。ビルドに回ったサービスがあれば、続く `build` の手順でそれだけをビルドする。

**デプロイログの SSE**: ログ 1 行が 1 メッセージ（`data:` に行の文字列）。`id:` はその行までのバイト位置で、再接続時に `Last-Event-ID` として送ると続きから再開する。デプロイが終わりログを出し切ると `event: end`（`data:` は最終 `status`）を送って接続を閉じる。`EventSource` は自動で再接続するので、UI は `end` を受けたら `close()` する。SSE は開いている間も 15 秒ごとに権限を確かめ直し、セッションや API トークンが無効になるか、アプリのロールが足りなくなると、`end` を送らずに接続を閉じる（ARCHITECTURE 10.7）。再接続は、新しいリクエストと同じ `401` か `404` になる。コマンドの出力と DB のコピーのログの SSE も同じ。

## ワンオフのコマンドと登録タスク

ARCHITECTURE 9.6。稼働中のリリースのファイルで `docker compose run --rm --no-deps -T <service> sh -c '<command>'` を実行する。

blue/green のアプリ（ARCHITECTURE 7.2）では、公開サービスの名前（`web`）で実行する。色の付いたサービス（`web-blue`、`web-green`）は、タスクの登録でも実行でも `422 validation_failed`（`details.service`）。

登録タスクの形:

```json
{ "name": "マイグレーションの状態", "service": "web", "command": "bin/rails db:migrate:status" }
```

実行記録の形:

```json
{
  "id": 7,
  "app_slug": "blog",
  "task_name": "マイグレーションの状態",
  "service": "web",
  "command": "bin/rails db:migrate:status",
  "deployment_id": 42,
  "status": "succeeded",
  "exit_code": 0,
  "error": "",
  "started_at": "2026-11-21T03:00:00Z",
  "finished_at": "2026-11-21T03:00:04Z",
  "actor": {"id": 1, "login": "octo"}
}
```

- `task_name` はその場で入力したコマンドなら空文字。`deployment_id` は実行したリリース。
- `status` は `running` / `succeeded` / `failed` / `canceled`（`queued` はない）。`exit_code` はコマンドの終了コードで、終わる前やキャンセル・タイムアウト・起動できなかったときは `null`。
- `error` は失敗の理由（`exited with code 1`、`timed out after 30m0s`、`canceled by user`、`interrupted: koroku restarted while the command was running` など）。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/tasks` | `{"tasks": [登録タスク, ...]}`（登録順） |
| `PUT /api/apps/{slug}/tasks` | ボディ `{"tasks": [登録タスク, ...]}` で全件を置き換える。200 で保存後の一覧。名前は 1〜60 文字で重複不可、`service` はサービス名の書式、`command` は改行を含まない 1〜2000 文字、20 件まで。違反は `422 validation_failed`（`details` のキーは `tasks[0].name` の形）。本番アプリでは直近のログインが要る（`403 reauth_required`） |
| `GET /api/apps/{slug}/task-runs?limit=50` | `{"runs": [実行記録, ...]}`（新しい順、`limit` は 1〜200。アプリごとに新しい 50 件だけが残る） |
| `POST /api/apps/{slug}/task-runs` | 実行。ボディは `{"task": "<登録タスクの名前>"}` か `{"service": "web", "command": "..."}`（どちらか一方）。202 で実行記録（`status: "running"`）。本番アプリでは直近のログインが要る（`403 reauth_required`）。下の表のエラーがある |
| `GET /api/task-runs/{id}` | 実行記録。なければ `404 task_run_not_found` |
| `GET /api/task-runs/{id}/logs` | 出力の SSE。形はデプロイログの SSE と同じ（1 行 1 メッセージ、`id:` はバイト位置、終わると `event: end` で `data:` は最終 `status`）。`?format=text` で全文を `text/plain` |
| `POST /api/task-runs/{id}/cancel` | 202 でその時点の実行記録（止まるのは非同期）。終了済みは `409 not_cancelable` |

`POST /api/apps/{slug}/task-runs` のエラー:

| ステータス | `code` | 意味 |
| --- | --- | --- |
| 404 | `task_not_found` | その名前の登録タスクがない |
| 409 | `not_deployed` | 稼働中のリリースのファイルがない（一度もデプロイしていない） |
| 409 | `busy` | デプロイが `queued` か `running`、またはほかの操作・実行の最中 |
| 422 | `validation_failed` | `task` と `service`/`command` の両方か、どちらもない。`service` がリリースの Compose にない、コマンドが空・長すぎる・改行を含む |
| 422 | `policy_violation` | リリースのファイルがポリシー検査を通らなくなっている（再デプロイで直る） |

**ログの行**: 先頭に `$ <コマンド>`、続いて `Running in service <service> of deployment #<id>.`。終わりに `Exited with code <N>.`、`Timed out after <時間>.`、`Canceled.`、`Failed to run: <理由>` のどれか。コマンドの出力は秘匿の環境変数の値をマスクしてある。

アプリの実行中（`running` の記録がある間）は、そのアプリへの `POST /api/apps/{slug}/deployments` も `409 busy` になる。push での自動デプロイだけは断らずに預かり、実行が終わってから積む（`pending_auto_deploy`、ARCHITECTURE 5.2）。起動・停止・再起動・削除・リストアも同じ。

### 定期タスク

ARCHITECTURE 9.6「定期実行」。登録タスクに予定を書くと、koroku がその時刻に実行する。

登録タスクの形に次が加わる:

```json
{
  "name": "期限切れセッションの掃除",
  "service": "web",
  "command": "bin/rails runner 'SessionSweepJob.perform_now'",
  "schedule": "*/30 * * * *",
  "next_run_at": "2026-11-22T10:30:00Z",
  "last_skipped_at": "2026-11-22T10:00:00Z",
  "last_skip_reason": "overlap",
  "last_skip_detail": ""
}
```

- `schedule` は cron の 5 つの欄（分 時 日 月 曜日）。各欄は `*`、数、範囲 `a-b`、間隔 `*/n` と `a-b/n`、そのカンマ区切り。曜日の 0 と 7 は日曜。名前（`MON`）と `@daily` は使えない。空文字なら定期実行しない。`PUT` で書け、空白は 1 つにまとめて保存する。書式の誤り、範囲外の数、一度も来ない日付（`0 0 31 2 *`）は `422 validation_failed`（`details` のキーは `tasks[0].schedule`、値は理由の英文）。
- `next_run_at` は次の予定の時刻（予定がなければ `null`）。`last_skipped_at`、`last_skip_reason`、`last_skip_detail` は直近に見送った予定の時刻と理由（なければ `null` と空文字）。理由は `stopped`（アプリが停止中）、`not_deployed`、`overlap`（前の回が待ち行列か実行中）、`busy`（デプロイかほかの操作が 10 分以上続いた）、`error`（実行の前の検査に通らない。`last_skip_detail` にその文）。この 4 つは読み取り専用で、`PUT` では無視する。名前と予定を変えずに保存したタスクは、見送りの記録を保つ。
- `GET` と `PUT` の応答に `time_zone` が加わる（`{"tasks": [...], "time_zone": "Asia/Tokyo"}`）。予定を読むタイムゾーンで、`config.toml` の `timezone`。
- 実行記録に `trigger` が加わる。`manual`（管理 UI か API からの実行）か `scheduled`（予定による実行）。`scheduled` の `actor` は `null`。ログの 2 行目に `Scheduled run of task "<名前>" for <予定の時刻（RFC 3339）>.` が入る。
- 休止中のアプリの定期実行では、ログに `The app is asleep and stays asleep; starting only <サービス>.` と、終わりに `Stopped <サービス> again.` が入る。依存先を起動できなければ `failed`（`error` は `start <サービス> of the sleeping app: ...`、`exit_code` は `null`）。
- 定期実行は操作の記録（`activity`）に残らない。予定の変更は `tasks.changed` の `changed` に入る。

## GitHub の Webhook

`POST /webhooks/github` は GitHub App の Webhook の受け口で、push での自動デプロイと、ワークフローの成功を待つ自動デプロイ（ARCHITECTURE 5.2）に使う。管理 UI からは呼ばない。セッション、`Origin`、`Sec-Fetch-Site` の規則は適用せず、`[github] webhook_secret` による署名で認証する。

- ヘッダー: `X-Hub-Signature-256`（`sha256=<本文の HMAC-SHA256 の 16 進>`）、`X-GitHub-Event`、`X-GitHub-Delivery`。`Content-Type: application/json`（App の Webhook の既定）。
- `ping` は 200 で `{"result": "pong"}`。`push` と `workflow_run` 以外のイベント、タグ、ブランチの削除、どのアプリも追っていないブランチは 200 で `{"result": "ignored", "reason": "..."}`。
- `push` に応じたアプリがあれば `{"result": "deployed", "apps": [{"app": "blog-staging", "status": "queued", "deployment_id": 43}]}`。`status` は `queued`（デプロイを積んだ）、`duplicate`（同じ配送か同じ本文をすでに受けた）、`stopped`（停止中なので積まない）、`waiting_workflow`（`auto_deploy_workflow` を設定したアプリ。push では積まない）、`deferred`（そのアプリでコマンドを実行中なので預かった。実行が終わると積む。ARCHITECTURE 5.2）、`failed`（`error` は `disk_full`、`internal`）。`failed` が 1 つでもあれば応答は 503 で、GitHub から再配送すると失敗したアプリだけが積まれる。
- `workflow_run` は、`action` が `completed` でないもの、fork のコミットの実行、どのアプリも待っていないワークフロー・ブランチ・リポジトリは `ignored`。応じたアプリがあれば `push` と同じ形で、`status` はほかに `skipped`（実行が成功しなかった。`conclusion` に結論。操作の記録に `auto_deploy.skipped` を残す）と `stale`（ブランチの先頭がもう別のコミット）。ブランチの先頭を GitHub から読めなければ `failed`（`error` は `branch_unresolved`）で 503。

| ステータス | `code` | 意味 |
| --- | --- | --- |
| 400 | `bad_headers`、`bad_payload`、`unreadable_body` | イベント名か配送 ID がない、本文が push か workflow_run の形でない、`after` か `head_sha` が SHA でない |
| 401 | `bad_signature` | 署名がない、形が違う、一致しない |
| 403 | `webhook_disabled` | `webhook_secret` が未設定。すべての配送を断る |
| 413 | `body_too_large` | 本文が 5 MiB を超えた |
| 415 | `unsupported_media_type` | `application/json` でない |
| 429 | `rate_limited` | 1 分あたり 60 件を超えた。`Retry-After` あり |

`GET` などほかのメソッドと、`/webhooks/` の下のほかのパスは 404。

## GitHub リポジトリ

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/repos` | `{"repos": [{"id": 1, "full_name": "octo/blog", "private": true, "default_branch": "main"}]}`（GitHub App をインストールしたリポジトリ） |
| `GET /api/repos/{owner}/{repo}/branches` | `{"branches": [{"name": "main", "sha": "9fceb02..."}]}` |
| `GET /api/repos/{owner}/{repo}/commits?ref=main` | `{"commits": [{"sha": "9fceb02...", "message": "Fix login", "author": "octo", "date": "2026-11-18T03:00:00Z"}]}`（新しい順、30 件） |
| `GET /api/system/github` | GitHub App とそのインストール先。`{"configured": true, "app": {"slug": "koroku-octo", "html_url": "https://github.com/apps/koroku-octo", "settings_url": "https://github.com/settings/apps/koroku-octo", "install_url": "https://github.com/apps/koroku-octo/installations/new"}, "installations": [{"account": "octo", "account_id": 1001, "repository_selection": "selected", "used": true, "login_only": false}], "installation_account_ids": [], "installation_accounts": []}`。`account_id` はアカウントの数値 ID（`[github] installation_account_ids` に書く値）。`used` は koroku がそのインストール先のリポジトリを使うか、`login_only` は login（`installation_accounts`）だけで一致して使っているか（ARCHITECTURE 5 章）。`installation_account_ids` と `installation_accounts` は `config.toml` の値。App が未設定なら `configured: false`、`app: null` |
| `GET /api/repos/{owner}/{repo}/compose?ref=main&path=` | Compose ファイルの検出。App で読めない public リポジトリは認証なしで読む（App が未設定でも使える）。`{"files": ["compose.yaml"], "path": "compose.yaml", "services": [{"name": "web", "ports": [3000]}, {"name": "db", "ports": [5432]}]}`。`files` はリポジトリ直下で見つかった候補、`path` は読んだファイル（`path` 指定がなければ最初の候補）、`services` はそこから読み取れたサービス名とコンテナ側ポート（読み取れなければ空配列。UI は手入力にフォールバックする） |

GitHub 側の失敗は `404 repo_not_found`（リポジトリ・ref・ファイルがない、または GitHub App が未インストール）、`503 github_rate_limited`、`502 github_error`、GitHub App が未設定なら `503 not_configured`。

### 環境変数の初期値

`GET /api/repos/{owner}/{repo}/env-presets?ref=main&path=compose.yaml`: アプリの作成画面に並べる環境変数の初期値（ARCHITECTURE 9.8）。`ref` はブランチ（省くとリポジトリの既定のブランチ）、`path` は Compose ファイル（省くと直下から自動検出）。`compose_source=inline` を付けると、リポジトリの Compose ファイルを読まない（Compose を koroku に書くアプリ。ARCHITECTURE 6.3。`skipped` は空、`compose_path` は空になる）。

```json
{
  "status": "ok",
  "reason": "",
  "compose_path": "compose.yaml",
  "frameworks": ["rails"],
  "presets": [
    {"key": "RAILS_ENV", "value": "production", "generated": false, "framework": "rails", "file": "Gemfile", "match": "rails"},
    {"key": "SECRET_KEY_BASE", "value": "3f9c...", "generated": true, "framework": "rails", "file": "Gemfile", "match": "rails"},
    {"key": "RAILS_LOG_TO_STDOUT", "value": "true", "generated": false, "framework": "rails", "file": "config/environments/production.rb", "match": "RAILS_LOG_TO_STDOUT"}
  ],
  "skipped": [
    {"key": "RACK_ENV", "service": "web"}
  ]
}
```

- `frameworks` は判定したフレームワーク（`rails`、`rack`、`laravel`、`django`、`phoenix`、`elixir`、`node`）。`presets` は規則の順。`file` と `match` は判定の根拠（`match` が空なら、ファイルがあること自体が根拠）。
- `generated: true` の値は `crypto/rand` で生成した秘密で、呼ぶたびに変わる。応答は `Cache-Control: no-store`。保存はされない（作成の `env` で送ったときに保存される）。
- `skipped` は、規則には当たったが Compose ファイルの `environment:` が値を直接書いているので入れなかった変数と、そのサービス。
- `status` は `ok` / `unavailable`。`unavailable` のとき `reason` は `repo_unavailable`（GitHub App からも認証なしでも読めない。ブランチがない場合も）、`rate_limited`、`github_error`、`not_configured`（GitHub App も認証なしの読み取りもない）のいずれかで、ほかは空。読めなくても 200 で返す（作成画面は欄を出さない）。1 MiB を超えるファイルは読まずに、ないものとして判定する。
- `ref` か `path` の形が不正なら 422。

## 独自ドメイン

ドメインの形:

```json
{
  "id": 3,
  "hostname": "www.example.org",
  "status": "pending",
  "is_primary": false,
  "force_active": false,
  "last_checked_at": null,
  "last_error": "",
  "records": [
    { "type": "CNAME", "name": "www.example.org", "value": "blog.dev.example.com" },
    { "type": "A", "name": "www.example.org", "value": "203.0.113.10" }
  ]
}
```

`status` は `pending` / `active`。`records` は利用者が設定する DNS レコードの候補（サブドメインなら CNAME、apex なら A）。`last_error` は直近の検証で分かった理由（英語の短文）。 `config.toml` に `public_ip` がなければ `records` に A レコードは含まれない。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/domains` | `{"default_hostname": "blog.dev.example.com", "domains": [ドメイン, ...]}` |
| `POST /api/apps/{slug}/domains` | ボディ `{"hostname": "www.example.org"}`。201 でドメイン（直後に 1 回検証する）。重複は `409 hostname_taken`、ベースドメイン配下や不正な名前は 422。独自ドメインはアプリごとに 20 個まで（`pending` のものを含む）で、すでに 20 個あれば `422 too_many_domains`（`details.limit` が `20`）。削除すれば、また追加できる |
| `POST /api/apps/{slug}/domains/{id}/verify` | 再検証。200 でドメイン |
| `PATCH /api/apps/{slug}/domains/{id}` | ボディ `{"is_primary": true}` や `{"force_active": true}`。200 でドメイン。プライマリはアプリに 1 つで、`active` のドメインだけがなれる。`force_active`（DNS の検証を飛ばして `active` にする）を今と違う値にできるのはオーナーだけで、メンバーには `403 forbidden_role`（`details.required` が `owner`、`details.fields` が `["force_active"]`）を返し、同じリクエストの `is_primary` も適用しない |
| `DELETE /api/apps/{slug}/domains/{id}` | 204 |

## 実行ログ

ログ行の形: `{"service": "web", "time": "2026-11-18T03:00:00.123Z", "line": "Listening on 0.0.0.0:3000"}`

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/logs?service=&tail=200` | ライブ tail の SSE。1 メッセージの `data:` がログ行の JSON。`service` 省略で全サービス。接続はクライアントが閉じるまで続く。ただし 15 秒ごとに権限を確かめ直し、セッションや API トークンが無効になるか、アプリのロールがなくなると、サーバーが接続を閉じる（再接続は `401` か `404`。ARCHITECTURE 10.7） |
| `GET /api/apps/{slug}/logs/history?service=&from=&to=&q=&limit=1000` | ローカルに残る過去 14 日分の検索。`{"lines": [ログ行, ...], "truncated": false}`（古い順）。`from` / `to` は RFC 3339、`q` は部分一致 |
| `GET /api/apps/{slug}/logs/archives?service=` | 退避済みログの一覧。`{"archives": [{"key": "logs/blog/web/2026/11/18/04.log.gz", "service": "web", "hour": "2026-11-18T04:00:00+09:00", "size": 12345}]}`（新しい順） |
| `GET /api/apps/{slug}/logs/archives/url?key=` | ダウンロード用の presigned URL。`{"url": "https://..."}`（有効 15 分） |

`tail` は 1〜2000（既定 200）、`limit` は 1〜5000（既定 1000）。オブジェクトストレージが未設定なら、退避済みログの 2 つの API は `503 not_configured`。`key` がそのアプリのログでなければ 422。

過去ログの検索は、ライブ tail の `/logs` と別の `/logs/history` に置く。SSE と JSON を同じパスで出し分けると扱いにくいため。

## バックアップ

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/backups` | 全体の状況。`{"configured": true, "running": false, "last_success_at": "2026-11-18T18:00:40Z", "warning": false, "runs": [{"id": 12, "trigger": "scheduled", "status": "succeeded", "started_at": "...", "finished_at": "...", "error": ""}]}`。`warning` は 24 時間以上成功がないとき true。`problems` は直近の取得が成功しなかったアプリ（`[{"app": "shop", "status": "failed", "whole_run": false}]`。メンバーにはロールのあるアプリだけ）、`system_failed` は基盤の直近の取得が失敗したか（オーナーだけ。メンバーには `false`）。`drill_problems` は、全対象を戻した直近のリストアの訓練が成功しなかったアプリ（`[{"app": "shop", "status": "warning"}]`。`status` は `failed` / `warning`。ARCHITECTURE 10.12）。`next_run_at` は次回の定期実行の予定時刻（未設定なら `null`）。`trigger` は `scheduled` / `manual` / `pre_deploy`、`status` は `running` / `succeeded` / `failed`。日次の実行の間に取るダンプの実行（`trigger` が `interval`、ARCHITECTURE 10.8）は `runs` に入れない（各アプリの `backups/status` に出る） |
| `GET /api/apps/{slug}/backups/status` | そのアプリのバックアップの状況（ARCHITECTURE 10.2）。`{"configured": true, "last_success_at": "...", "warning": false, "last_run": {"id": 12, "trigger": "scheduled", "started_at": "...", "finished_at": "...", "status": "failed", "whole_run": false, "error": "", "targets": [{"kind": "dump", "target": "db", "status": "failed", "error": "..."}]}}`。`last_run` はそのアプリの対象を含む直近の実行で、`targets` はそのアプリの分だけ。`targets` の `error` は、ストレージのアクセスキーと、そのアプリの秘匿の環境変数の値をマスクしてある（ダンプフックの出力の末尾を含むため）。`status` は `succeeded` / `warning` / `failed`。`whole_run` は何も取る前に失敗した実行（`targets` は空）で、`error` はそのときの実行のメッセージ（オーナーにだけ。メンバーには空）。`last_success_at` はそのアプリの対象をすべて保存できた直近の時刻、`warning` はそれが 24 時間以上前（一度も実行に含まれていなければ `false`）。`last_run` は日次・手動・デプロイ前の実行で、そのあとに間隔のダンプ（`trigger` が `interval`）が取ったダンプの結果があれば、`targets` のダンプはそちらに置き換わる（間隔のダンプしかなければ、`last_run` はその実行）。`targets` の `finished_at` はその結果を出した実行の終了時刻、`duration_ms` はかかった時間（測っていなければ `0`）。`dump_warning` は、ダンプの間隔が 24 時間より短いアプリで、ダンプが間隔の 2 倍の時間保存されていないとき（停止中・休止中のアプリと、まだダンプのないアプリでは `false`）、`dump_slow` は直近のダンプが間隔の半分より長くかかったとき。未設定でも 200（`configured: false`） |
| `POST /api/backups` | 手動実行。202 で実行（`runs` の 1 件と同じ形）。実行中なら `409 busy` |
| `GET /api/apps/{slug}/backups` | そのアプリのスナップショット。`{"snapshots": [{"id": "4bba301e", "time": "2026-11-18T18:00:12Z", "kind": "volume", "target": "pgdata"}]}`。`kind` は `volume` / `dump`、`target` は volume 名かダンプフックのサービス名。`size_bytes` は restic が記録していればその処理量、なければ `null` |
| `POST /api/apps/{slug}/backups/restore` | ボディ `{"snapshot_id": "4bba301e"}`。volume のスナップショットをリストアする（アプリ停止 → 現在の中身を退避 → 復元 → 起動）。完了まで待って 200 で `{"restored": true}` |
| `GET /api/apps/{slug}/backups/{snapshot_id}/download` | ダンプのスナップショットをファイルとしてダウンロード（`Content-Disposition: attachment`） |

リストアの訓練（ARCHITECTURE 10.12）:

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/restore-drills` | `{"configured": true, "days": 7, "next_at": "2026-12-20T19:00:00Z", "overdue": false, "drills": [訓練, ...]}`。`drills` は新しい順の 20 件。`days` はアプリの `restore_drill_days`、`next_at` は次の定期の訓練の予定（定期の訓練がオフか、バックアップが未設定なら `null`）、`overdue` は全対象の訓練が間隔の 2 倍の間始まっていないとき。`next_at` と `overdue` は、スナップショットを 1 つ選んで試した訓練（`scope` が `snapshot`）を数えない。未設定でも 200（`configured: false`） |
| `POST /api/apps/{slug}/restore-drills` | ボディ `{}` か `{"snapshot_id": "4bba301e"}`。202 で訓練（バックグラウンドで進む）。`snapshot_id` を省くと、対象ごとの最新のスナップショットを戻す。管理以上 |
| `GET /api/apps/{slug}/restore-drills/{id}/log` | ログの SSE。形はデプロイログと同じ（見出しのキーは `check`、`volume`、`dump`、`done`、`failed`）。`?format=text` で全文。そのアプリの訓練でなければ `404 not_found` |

訓練の形: `{"id", "trigger", "scope", "status", "error", "started_at", "finished_at", "actor", "targets": [対象, ...]}`。`trigger` は `scheduled` / `manual`、`scope` は `all`（対象ごとの最新のスナップショット）/ `snapshot`（選んだスナップショット 1 つ）、`status` は `running` / `succeeded` / `warning` / `failed`、`error` は対象に進む前に失敗したときの理由（リポジトリを開けない、スナップショットの一覧を取れないなど。このとき `targets` は空。`koroku` の再起動で中断した訓練は `interrupted: koroku restarted while the drill was running`）、`actor` は手で始めた人（定期の訓練では `null`）。

対象の形: `{"kind", "target", "snapshot_id", "snapshot_time", "status", "check", "reason", "message", "bytes", "files", "duration_ms"}`。

- `kind` は `volume` / `dump`、`target` は volume 名かダンプフックのサービス名。
- `check` はどこまで確かめたか。`restored`（volume を書き出して検証した）/ `loaded`（隔離した環境でロードフックが流し込んだ）/ `read`（ダンプを読み出しただけ）/ 空（戻していない）。
- `reason` は、そのまま戻せなかったときの理由。`no_snapshot`（スナップショットがない。失敗）/ `stale`（最新のスナップショットが古い。警告）/ `disk`（ディスクの空きが足りず、volume は戻しておらず、ダンプは流し込まずに読み出しだけ。警告）/ `memory`（メモリが足りず読み出しだけ。警告）/ `no_load_hook`（ロードフックがなく読み出しだけ）/ `not_deployed`（いまのリリースがなく読み出しだけ）/ `unsupported`（ロードフックのサービスが `secrets` か `configs` を使い、隔離して起動できないので読み出しだけ。警告）/ `error`（戻すか流し込むのに失敗した）/ 空。`message` はその詳細（英語。秘匿の環境変数の値は伏せ字）。

`POST .../restore-drills` の断り方: リポジトリをほかのバックアップの操作が使っているか、`koroku` の起動の直後で、中断した訓練の後片付けが終わっていなければ `409 busy`、スナップショットがそのアプリの volume かダンプのものでなければ `404 snapshot_not_found`、まだ 1 回もバックアップを取っておらずリポジトリがなければ `409 no_backups`、volume もダンプフックもないアプリは `422 nothing_to_drill`、バックアップが未設定なら `503 not_configured`。

`GET /api/apps/{slug}/pitr`: そのアプリの時点指定の復旧（ARCHITECTURE 10.9）。閲覧以上で読める。

```json
{
  "service": "db",
  "state": "ready",
  "error": "",
  "warning": "",
  "earliest_at": "2026-11-21T18:02:11Z",
  "archived_until": "2026-11-28T02:00:04Z",
  "gaps": [{"from": "2026-11-25T01:00:00Z", "to": "2026-11-25T04:00:00Z", "reason": "mount_missing"}]
}
```

- `state` は `off`（使っていない）/ `unavailable`（バックアップが未設定）/ `waiting`（WAL の受け渡しを付けるデプロイを待っている）/ `preparing` / `ready` / `failed`（`error` に理由。直してデプロイし直すと、もう一度準備する）。
- `earliest_at` は戻せる最も古い時刻（残っている最も古いベースバックアップの終了時刻。メジャーバージョンが変わる前のものは数えない）。`archived_until` はバックアップへ退避した WAL の新しい端。それより新しい分はホストの中にだけある。
- `gaps` は戻せない区間。`to` が `null` なら続いている。`reason` は `mount_missing`（WAL の受け渡しのないリリースが動いていた）/ `dropped`（退避できずにホストの上限で捨てた）/ `version_changed`（PostgreSQL のメジャーバージョンが変わった。それより前は戻せない）。
- `warning` は、いまの受け渡しの外れや、PostgreSQL のアーカイブの失敗（`pg_stat_archiver`）の知らせ。

時点指定の復旧（ARCHITECTURE 10.9）:

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/pitr/restores` | 新しい順の 20 件。`{"restores": [復旧, ...]}` |
| `POST /api/apps/{slug}/pitr/restores` | ボディ `{"target_time": "2026-11-27T01:15:30Z", "confirm": "blog"}`（`target_time` は RFC 3339。`confirm` は本番アプリでだけ要る）。202 で復旧（バックグラウンドで進む）。管理以上、直近 10 分以内のログイン |
| `GET /api/apps/{slug}/pitr/restores/{id}` | 復旧。そのアプリのものでなければ `404 pitr_restore_not_found` |
| `GET /api/apps/{slug}/pitr/restores/{id}/logs` | ログの SSE。形はデプロイログと同じ。`?format=text` で全文 |

復旧の形: `{"id", "service", "target_time", "base_snapshot_id", "trash_path", "status", "error", "started_at", "finished_at", "actor"}`。`status` は `running` / `succeeded` / `failed`、`trash_path` は戻す前のデータを移したサーバー上の場所（7 日残る。手で戻す手順は `docs/OPERATIONS.md` の 10.6）。

`POST` の断り方:

| ステータス | `code` | 意味 |
| --- | --- | --- |
| 409 | `busy` | デプロイ中か、別の操作中 |
| 409 | `not_deployed` | 一度もデプロイされていない |
| 409 | `pitr_not_ready` | 準備が済んでいない（`GET .../pitr` の `state` が `ready` でない） |
| 422 | `pitr_off` | 時点指定の復旧を使っていない |
| 422 | `target_in_future` | 未来の時刻 |
| 422 | `target_out_of_range` | その時刻より前に終わったベースバックアップがない（いまの PostgreSQL のメジャーバージョンで、戻せない区間を挟まないもの） |
| 422 | `target_in_gap` | 戻せない区間の中の時刻 |
| 422 | `confirmation_mismatch` | 本番アプリで `confirm` が slug と違う |
| 503 | `not_configured` | バックアップが未設定 |

**ログの見出し行**: キーは `check` `stop` `move`（いまのデータの退避） `base`（ベースバックアップの展開） `wal`（WAL の取り出し） `recover` `cleanup`（回復の設定の削除） `start` `done`、失敗時は `failed`（表題は `Restore failed: <理由>`）。

`GET /api/apps/{slug}/volumes`: そのアプリの named volume の一覧（ARCHITECTURE 9.1）。バックアップの対象を選ぶために使う。

```json
{
  "volumes": [
    { "name": "pgdata", "excluded": true, "exists": true },
    { "name": "uploads", "excluded": false, "exists": true }
  ]
}
```

- `name` は Compose ファイルに書いた volume 名（`koroku-blog_pgdata` ではなく `pgdata`）。`backup_exclude_volumes` とスナップショットの `target` と同じ文字列。名前順。
- 一覧は、アプリの Compose プロジェクトの named volume のうち Docker に実在するもの（バックアップが取る volume と同じ列挙。`external` の volume は含まない）。`excluded` は `backup_exclude_volumes` に入っていれば true。
- `backup_exclude_volumes` にあるが実在しない名前も `exists: false`、`excluded: true` で含める（UI から対象へ戻せるように）。
- 一度もデプロイしていないアプリは volume がないので `{"volumes": []}`（除外リストに名前があれば、それだけが `exists: false` で並ぶ）。
- volume の大きさは返さない（求めるのが重いため）。
- バックアップが未設定でも応答する。アプリがなければ `404 app_not_found`、Docker に問い合わせられなければ `500 internal`。

バックアップが未設定（`[storage]` か restic のパスワードファイルがない）のとき、`GET /api/backups` は `configured: false` で応答し、`GET /api/apps/{slug}/volumes` と `GET /api/apps/{slug}/backups/status` は通常どおり応答し、それ以外は `503 not_configured`。そのアプリのものでないスナップショットや、種別が合わないスナップショット（volume のリストアにダンプを指定するなど）は `404 snapshot_not_found`。リストアはアプリを停止・起動するので、デプロイ中は `409 busy`。

## レビューアプリ

staging アプリ（親）の pull request ごとのアプリ（ARCHITECTURE 9.9）。パスの `{slug}` は親。

アプリの形の `review` は、レビューアプリなら次の形、ほかのアプリは `null`。

```json
{
  "parent": "blog-staging",
  "pr_number": 42,
  "pr_title": "Add search",
  "pr_url": "https://github.com/octo/blog/pull/42",
  "pr_state": "open",
  "head_branch": "search",
  "data_copy": "started",
  "data_copy_detail": "",
  "data_copy_status": "succeeded"
}
```

- `pr_state` は `open` / `closed` / `merged`（koroku が 10 分ごとに読み直す）。
- `data_copy` は親のデータのコピー: `""`（作成時にコピーしないと選んだ）/ `waiting`（最初のデプロイの成功を待っている）/ `started`（始めた。状態は `GET /api/apps/{slug}/db-copies`）/ `skipped`（`data_copy_detail` が `no_dump_hook` か `no_load_hook`）/ `failed`（`data_copy_detail` が `source_not_running`、`target_not_running`、`target_not_staging`、`parent_missing`、`error`）。
- `data_copy_status` は親からの直近の DB のコピー（やり直しを含む）の状態: `running` / `succeeded` / `failed`、なければ `""`。

アプリの形の `review_apps_allowed` と `review_apps`:

- `review_apps_allowed` は、この親でレビューアプリを作れるか（既定 `false`）。`PATCH /api/apps/{slug}` で変えられるのはオーナーだけ（管理のメンバーが今と違う値を送ると `403 forbidden_role`、`details.fields` に `review_apps_allowed`）。`true` にするのは直近 10 分以内のログインが要り（`403 reauth_required`）、親になれないアプリ（下の `not_review_parent` の条件）では `422 validation_failed`（`details.review_apps_allowed`）。`false` にしても、作ってあるレビューアプリはそのまま使える。この項目ができる前からレビューアプリを持っていた親は `true` で始まる。
- `review_apps` は、レビューアプリでないアプリなら `{"count", "failed", "deploying"}`（レビューアプリの数、そのうち直近のデプロイの失敗かデータのコピーの失敗があるもの、デプロイ中のもの）、レビューアプリなら `null`。コンテナの不調は数えない。
- `GET /api/apps` はレビューアプリも返す（管理 UI の一覧は行にせず、親の行に数を出す）。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/pull-requests` | 親のリポジトリの開いている pull request（新しく更新された順、100 件まで）。`{"pull_requests": [{"number", "title", "head_branch", "head_sha", "author", "url", "updated_at", "from_fork", "review_app"}]}`。`review_app` はその pull request のレビューアプリの slug か `null`。ロールは親の管理 |
| `GET /api/apps/{slug}/review-apps` | 親のレビューアプリ。`{"review_apps": [アプリ, ...]}`（番号の大きい順）。ロールは親の閲覧 |
| `POST /api/apps/{slug}/review-apps` | ボディ `{"pr_number": 42, "copy_data": true}`（`copy_data` は省略時 `true`）。201 でアプリに `dns_warning`（ホスト名がこのホストに解決されない）と、最初のデプロイを積めなかったときの `deploy_error` を足したもの。ロールは親の管理で、直近 10 分以内のログインと、親の `review_apps_allowed` が要る |

断り方:

| ステータス | `code` | 意味 |
| --- | --- | --- |
| 403 | `reauth_required` | 直近 10 分以内のログインが要る（作成） |
| 404 | `pull_request_not_found` | pull request がない |
| 409 | `review_apps_not_allowed` | 親でレビューアプリが許可されていない（`review_apps_allowed` が `false`。オーナーが許可する） |
| 409 | `review_app_exists` | その pull request のレビューアプリがある |
| 409 | `slug_taken`、`no_free_port` | slug（`-2` から `-9` まで試す）かホストのポートが空いていない |
| 422 | `not_review_parent` | 親になれない（`details.reason` が `not_staging`、`no_github_app`、`review_app`） |
| 422 | `pull_request_not_open` | pull request が閉じている |
| 422 | `pull_request_from_fork` | fork からの pull request |
| 422 | `validation_failed` | `pr_number` がない、head のブランチ名が扱えない |
| 502 | `github_permission_missing` | GitHub App に Pull requests: Read-only がない |
| 503 | `not_configured` | GitHub App が未設定 |

レビューアプリのロールは親のロールに従うので、`PUT /api/members/{id}/roles/{slug}` でレビューアプリを指すと `422 role_follows_parent`。

## DB のコピーとダンプからの復旧

本番アプリの DB を staging アプリへ流し込む（ARCHITECTURE 10.6）。パスの `{slug}` は受け側（staging）のアプリ。同じ仕組みで、アプリ自身のダンプのスナップショットをそのアプリへ流し込む（ダンプからの復旧。ARCHITECTURE 10.8）。記録とログはコピーと同じところに残る。

アプリの形に次の設定が加わる（`PATCH /api/apps/{slug}` で変える。ダンプフックと同じく、サービスとコマンドは両方を指定するか両方を空にする。コマンドは 1 行 1000 文字まで。本番アプリで今と違う値にするには、直近 10 分以内のログインが要る）。

- `load_hook_service`、`load_hook_command`: ロードフック。コマンドは `sh -c` でそのサービスのコンテナの中で動き、標準入力からダンプを読む。
- `post_load_service`、`post_load_command`: コピー後のコマンド（個人情報を消すなど）。ロードのあと、止めたサービスを起動する前に実行する。

コピーの形:

```json
{
  "id": 7,
  "target_app": "blog-staging",
  "source_app": "blog",
  "source_kind": "live",
  "status": "succeeded",
  "error": "",
  "bytes": 18350080,
  "backup_snapshot_id": "4bba301e5d2c7a90",
  "kind": "copy",
  "source_snapshot_id": "",
  "started_at": "2026-11-21T03:00:00Z",
  "finished_at": "2026-11-21T03:01:12Z",
  "actor": {"id": 1, "login": "octo"}
}
```

- `source_app` は送り側の slug（送り側を削除したあとも残る）。`source_kind` は `live`（稼働中の送り側でダンプフックを実行）/ `snapshot`（送り側の最新のダンプのスナップショット）。
- `status` は `running` / `succeeded` / `failed`。`bytes` は流したダンプの大きさ（実行中は 0）。`backup_snapshot_id` は流し込む前に取った受け側のダンプ（取らなかったら空文字）。
- `kind` は `copy`（ほかのアプリからのコピー）/ `restore`（ダンプからの復旧）。`restore` では `source_app` と `target_app` がそのアプリ、`source_kind` は `snapshot`、`source_snapshot_id` は流し込んだダンプのスナップショットの ID（`copy` では空文字）。

| メソッドとパス | 内容 |
| --- | --- |
| `GET /api/apps/{slug}/db-copies?limit=20` | そのアプリへのコピーの履歴。`{"copies": [コピー, ...]}`（新しい順、`limit` は 1〜100） |
| `POST /api/apps/{slug}/db-copies` | ボディ `{"source": "blog", "source_kind": "live", "confirm": "blog-staging"}`。202 でコピー（バックグラウンドで進む）。`source_kind` は省略時 `live` |
| `POST /api/apps/{slug}/db-restores` | ボディ `{"snapshot_id": "77aa00ff", "confirm": "blog"}`。202 でダンプからの復旧（`kind` が `restore` のコピー。バックグラウンドで進む）。`confirm` は本番アプリでだけ要り、アプリの slug と一致しなければ `422 confirmation_mismatch`。本番・staging のどちらにも使える |
| `GET /api/db-copies/{id}` | コピー。なければ `404 db_copy_not_found` |
| `GET /api/db-copies/{id}/logs` | コピーのログの SSE。形はデプロイログと同じ（`id:` はバイト位置、終わると `event: end` で最終 `status`）。`?format=text` で全文 |

`POST` の断り方:

| ステータス | `code` | 意味 |
| --- | --- | --- |
| 403 | `reauth_required` | 直近 10 分以内のログインが要る |
| 404 | `app_not_found`、`source_not_found` | 受け側か送り側のアプリがない |
| 409 | `busy` | 受け側か（`live` では）送り側がデプロイ中・操作中・コピー中 |
| 409 | `not_deployed` | 受け側が一度もデプロイされていない |
| 409 | `target_not_running` | 受け側が停止中 |
| 409 | `source_not_running` | `live` で送り側が稼働中でない |
| 409 | `no_dump_snapshot` | `snapshot` で送り側のダンプのスナップショットがない |
| 422 | `target_not_staging` | 受け側が本番アプリ |
| 422 | `confirmation_mismatch` | `confirm` が受け側の slug と違う |
| 422 | `source_dump_hook_missing` | 送り側にダンプフックがない |
| 422 | `target_load_hook_missing` | 受け側にロードフックがない |
| 422 | `validation_failed` | `source` が受け側と同じ、`source_kind` が不正など |
| 503 | `not_configured` | `snapshot` でバックアップが未設定 |

`POST .../db-restores` の断り方（上の表のほかに）:

| ステータス | `code` | 意味 |
| --- | --- | --- |
| 404 | `snapshot_not_found` | そのアプリのダンプのスナップショットでない |
| 422 | `snapshot_of_other_service` | いまのダンプフックとは別のサービスで取ったダンプ |
| 422 | `dump_hook_missing` | ダンプフックがない（戻す前のいまのデータを取れない） |
| 422 | `target_load_hook_missing` | ロードフックがない |

**ログの見出し行**: `==> <時刻> <キー> <表題>` の形で、キーは `check` `backup` `stop` `copy` `after` `start` `done`、失敗時は `failed`。ダンプからの復旧では `copy` と `after` の代わりに `load`（選んだダンプの流し込み）があり、流し込みに失敗すると `reload`（戻す前に取ったダンプの流し込み直し）が続く。`failed` の表題は、コピーが `Copy failed: <理由>`、復旧が `Restore failed: <理由>`。UI はデプロイログと同じ方法で手順に分ける。
