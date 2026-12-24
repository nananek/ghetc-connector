# ghetc-connector

GitHub と Gitea の操作を MCP ツールとして AI エージェントに公開するコネクタです。参照系の操作はそのまま実行し、Issue・Pull Request・ワークフローを変更する操作は Discord の承認カードで人が承認してから実行します。

## 主な機能

- GitHub REST API と Gitea API を共通の MCP ツールとして提供します。複数のプロバイダーを名前付きで設定できます。
- 認証済みの MCP クライアントだけが `/mcp` に接続できるよう、Bearer トークンで保護します。
- 変更系のツールは呼び出しをブロックし、Discord チャンネルに承認カードを投稿します。承認されるまで GitHub / Gitea へは何も送信しません。
- 承認カードでは「承認」「拒否」「質問」を選べます。質問や修正指示が返った場合、操作は実行されず、その内容がツールの結果としてエージェントに返ります。
- 承認の依頼・結果・実行結果を JSON Lines の監査ログに記録します。
- Docker Compose で本体と Tailscale サイドカーを起動し、Tailscale 内の HTTPS エンドポイントとして公開する構成を用意しています。

## 構成

```
MCP クライアント
      │ HTTPS + Bearer トークン (Tailscale 内)
      ▼
tailscale サイドカー (tailscale serve)
      │ プライベートな compose ネットワーク
      ▼
ghetc-connector :8080 ── /mcp     MCP Streamable HTTP
      │                  /healthz ヘルスチェック
      ├── GitHub API / Gitea API
      ├── Discord API (承認カードの投稿・更新)
      └── /var/lib/ghetc-connector/audit.jsonl (監査ログ)
```

`ghetc-connector` サービスはホストへポートを公開しません。外部からの接続は Tailscale サイドカー経由の HTTPS だけです。`deploy/tailscale/serve.json` では Funnel を無効にしています。

MCP の HTTP ハンドラはステートレスに動作し、`Mcp-Session-Id` を使いません。コンテナの再起動や Tailscale 経由の接続でも状態を持ちません。

## 必要なもの

- Docker と Docker Compose
- Tailscale の auth key(サイドカー用)
- GitHub / Gitea のアクセストークン
- 変更系ツールを使う場合: Discord Bot のトークンと、承認カードを投稿するチャンネルの ID
- ローカルでビルド・テストする場合: Go 1.25 以上

## セットアップ

### 1. シークレットを配置する

`compose.yaml` は `secrets/` 配下のファイルをコンテナの `/run/secrets/` へ読み込みます。次のファイルを作成してください。

| ファイル | 用途 |
| --- | --- |
| `secrets/mcp_bearer_token` | MCP クライアントが使う Bearer トークン。32 文字以上 |
| `secrets/github_token` | GitHub のアクセストークン |
| `secrets/gitea_token` | Gitea のアクセストークン |
| `secrets/discord_bot_token` | Discord Bot のトークン |

各ファイルは値を 1 つだけ書き、前後の空白と改行は読み込み時に取り除かれます。値に空白や制御文字を含めることはできません。

### 2. 設定ファイルを作成する

`config/config.example.json` を `config/config.json` にコピーし、使用するプロバイダーや Discord の設定を書き換えます。

```sh
cp config/config.example.json config/config.json
```

`config.json` は未知のフィールドを拒否する厳密な JSON です。設定ファイルの場所は `GHETC_CONFIG` 環境変数、または `serve --config PATH` で指定します。Compose では `/etc/ghetc-connector/config.json` をマウントします。

設定項目は次のとおりです。

| 項目 | 既定値 | 説明 |
| --- | --- | --- |
| `listen_addr` | `:8080` | HTTP の待ち受けアドレス(`host:port` または `:port`) |
| `bearer_token_file` | `/run/secrets/mcp_bearer_token` | Bearer トークンを書いたファイルの絶対パス |
| `state_dir` | `/var/lib/ghetc-connector` | 監査ログを置くディレクトリの絶対パス |
| `approval_timeout_sec` | `600` | 承認の期限(秒)。60〜3600 |
| `max_pending` | `32` | 同時に承認待ちにできる依頼の上限。1〜256 |
| `discord.base_url` | `https://discord.com/api/v10` | Discord 互換 REST API のベース URL。パスが空の場合は `/api/v10` を補います |
| `discord.token_file` | 空 | Discord Bot トークンのファイルの絶対パス |
| `discord.channel_id` | 空 | 承認カードを投稿するチャンネルの数値 ID |
| `discord.allowed_user_ids` | `[]` | 承認操作を許可するユーザー ID の配列。空の場合はチャンネル内の全ユーザーが操作できます |
| `providers.<name>.type` | 必須 | `github` または `gitea` |
| `providers.<name>.base_url` | GitHub は `https://api.github.com` | API のベース URL。Gitea では必須です(例: `https://gitea.example.com/api/v1`) |
| `providers.<name>.token_file` | 必須 | プロバイダーのトークンのファイルの絶対パス |
| `providers.<name>.allowed_repos` | `[]` | 操作を許可する `owner/name` 形式のリポジトリ一覧。空の場合はトークンがアクセスできるリポジトリを制限しません |

`discord.token_file` と `discord.channel_id` は両方設定するか、両方空にします。両方空の場合、変更系ツールは MCP サーバーに登録されず、参照系ツールだけが使えます。`discord.allowed_user_ids` は Discord の設定を有効にしたときだけ指定できます。

### 3. 環境変数を設定する

`.env.example` を `.env` にコピーし、値を埋めます。

```sh
cp .env.example .env
```

| 変数 | 説明 |
| --- | --- |
| `TS_AUTHKEY` | Tailscale サイドカーの auth key(必須) |
| `TS_HOSTNAME` | Tailscale ノード名(既定: `ghetc-connector`) |
| `GHETC_VERSION` | イメージのタグとビルド時のバージョン表記(既定: `dev`) |

### 4. 起動する

```sh
docker compose up -d --build
```

`tailscale` は `ghetc-connector` のヘルスチェックが通ってから起動します。Tailscale 内から次の URL で接続できます。

```
https://<TS_HOSTNAME>.<tailnet>.ts.net/mcp
```

ヘルスチェックは認証不要で `GET /healthz` に応答します。

## MCP クライアントへの接続

MCP クライアントにストリーム可能な HTTP のエンドポイントとして登録し、`Authorization: Bearer <mcp_bearer_token>` ヘッダーを付けます。設定ファイルの書き方はクライアントによって異なります。一般的な形式の例を示します。

```json
{
  "mcpServers": {
    "ghetc-connector": {
      "type": "http",
      "url": "https://ghetc-connector.example.ts.net/mcp",
      "headers": {
        "Authorization": "Bearer <mcp_bearer_token の値>"
      }
    }
  }
}
```

`provider` には `config.json` の `providers` に付けた名前を指定します。`repo` は `owner/name` 形式です。

## MCP ツール

### 参照系(承認不要)

| ツール | 説明 |
| --- | --- |
| `list_repositories` | トークンで参照できるリポジトリを一覧表示します。部分一致フィルターとページングに対応します。`provider` を省略すると全プロバイダーを検索します |
| `get_repository` | 1 つのリポジトリのメタデータを取得します |
| `list_issues` | Issue を一覧表示します。Pull Request は除外されます。state とラベルで絞り込めます |
| `get_issue` | Issue の本文・ラベル・担当者・コメント数を取得します |
| `list_issue_comments` | Issue または Pull Request のコメントを一覧表示します |
| `list_pull_requests` | Pull Request を一覧表示します。一覧には本文を含みません |
| `get_pull_request` | Pull Request の本文・ブランチ・マージ可否・マージ済み状態を取得します |
| `list_pull_request_files` | Pull Request の変更ファイルと差分を一覧表示します。1 ファイルの差分は 16 KiB で打ち切ります |
| `list_pull_request_reviews` | Pull Request のレビューを一覧表示します |
| `list_branches` | ブランチと先頭コミットの SHA を一覧表示します |
| `get_file` | リポジトリ内の UTF-8 テキストファイルを読み取ります。256 KiB を超えるファイルとバイナリファイルは拒否します |
| `list_commits` | ref 上のコミットを一覧表示します。パスで絞り込めます |
| `list_workflow_runs` | GitHub Actions / Gitea Actions のワークフロー実行を一覧表示します。ブランチ・イベント・状態で絞り込めます |
| `get_workflow_run` | ワークフロー実行の詳細とジョブ・ステップを取得します |
| `get_workflow_run_logs` | ジョブまたは実行のログを取得します。`job_id` を省略すると失敗したジョブ(最大 5 件)のログを優先し、なければ実行全体のログを返します。末尾 512 KiB までを返します |

### 変更系(Discord の承認が必要)

以下のツールは Discord が設定されている場合だけ登録されます。呼び出すと人が判断するまで待機し、承認されたときだけ GitHub / Gitea の API を呼び出します。

| ツール | 説明 |
| --- | --- |
| `create_issue` | Issue を作成します |
| `update_issue` | Issue または Pull Request のタイトル・本文・状態・ラベル・担当者を更新します。指定した項目だけを送り、ラベルと担当者は空配列で消去できます |
| `add_comment` | Issue または Pull Request にコメントを投稿します |
| `create_pull_request` | Pull Request を作成します。Draft は GitHub でのみ使えます |
| `submit_pull_request_review` | Pull Request のレビューを `approve`・`request_changes`・`comment` で投稿します |
| `merge_pull_request` | Pull Request を `merge`・`squash`・`rebase` でマージします |
| `trigger_workflow` | `workflow_dispatch` でワークフローを実行します |
| `rerun_workflow_run` | ワークフロー実行の全ジョブ、または失敗したジョブだけを再実行します |
| `cancel_workflow_run` | 実行中のワークフローをキャンセルします |

### 承認の流れ

1. エージェントが変更系ツールを呼び出します。
2. コネクタが内容を検証し、承認待ちの依頼として登録します。上限(`max_pending`)を超えている場合は待たずにエラーを返します。
3. Discord チャンネルに操作内容の埋め込みと「承認」「拒否」「質問」ボタンが投稿されます。
4. 許可されたユーザーがボタンを押します。
   - **承認**: 操作を実行し、その結果をツールの戻り値として返します。
   - **拒否**: 操作は実行せず、拒否された旨をエラーで返します。
   - **質問**: 入力した内容をエージェントに返します。操作は実行しません。エージェントは内容を見て引数を修正し、新しい承認依頼を出し直します。
5. 期限切れ、またはサーバー停止時は操作を実行せず、タイムアウトまたはキャンセルとしてエージェントに返します。

承認カードには「操作」「対象(プロバイダー / リポジトリ)」と、操作ごとの入力内容が表示されます。長い本文はフィールドに分割して表示されます。操作内容は Discord の埋め込みサイズに収まるよう長さを制限しているため、制限を超える入力は承認依頼の前に拒否されます。

## CLI

コンテナのエントリポイントは `ghetc-connector` です。

```sh
ghetc-connector serve [--config PATH]
ghetc-connector healthcheck [--url URL]
ghetc-connector version
```

- `serve`: サーバーを起動します。`--config` を省略すると `GHETC_CONFIG`、それも空なら `/etc/ghetc-connector/config.json` を使います。
- `healthcheck`: 指定した URL(既定: `http://127.0.0.1:8080/healthz`)が HTTP 200 を返すか確認します。Compose のヘルスチェックで使います。
- `version`: ビルド時に `-ldflags` で埋め込んだバージョンを表示します。

## 監査ログとデータ

監査ログは `state_dir/audit.jsonl` に JSON Lines 形式で追記されます。ログには次の記録が含まれます。

- `approval_request`: 承認依頼の作成(操作、プロバイダー、リポジトリ、入力フィールド、期限)
- `approval_resolved`: 承認・拒否・質問・期限切れ・キャンセルと、判断したユーザー ID
- `action_result`: 承認後の実行結果(成功/失敗、所要時間、エラー)

ログは 10 MiB を超えるとローテーションし、過去 5 世代のバックアップを保持します(`audit.jsonl.1`〜`audit.jsonl.5`)。トークンは記録しません。Compose では `connector-state` ボリュームを `/var/lib/ghetc-connector` にマウントします。

## セキュリティ上の前提

- `/mcp` は Bearer トークンを必須とし、SHA-256 に変換した値の定数時間比較で検証します。`/healthz` は認証なしで応答します。
- プロバイダーの `allowed_repos` は、一覧取得とすべての操作の両方で検査します。
- `allowed_user_ids` が空のとき、`channel_id` のチャンネルで操作できるユーザーを制限しません。承認者を限定する場合は設定してください。
- 設定ファイルとトークンファイルは読み取り専用でマウントし、コンテナは `read_only` と非 root ユーザーで動作します。
- `config.json` とシークレットは `.gitignore` の対象です。リポジトリにはコミットしないでください。
- 変更系ツールの実行は、承認依頼の作成時ではなく承認後に行われます。拒否・質問・期限切れ・キャンセルの場合は実行しません。

## 開発

```sh
go test ./...
go build ./cmd/ghetc-connector
```

主なディレクトリは次のとおりです。

| パス | 内容 |
| --- | --- |
| `cmd/ghetc-connector` | エントリポイントとサブコマンド |
| `internal/config` | 設定の読み込みと検証 |
| `internal/forge` | GitHub / Gitea API クライアントとプロバイダー共通インターフェース |
| `internal/mcpserver` | MCP ツールの登録と入力検証 |
| `internal/approval` | 承認待ちキューと期限管理 |
| `internal/discord` | Discord REST クライアント、Gateway 接続、承認カード、操作の処理 |
| `internal/audit` | ローテーション付き監査ログ |
| `internal/httpserver` | Bearer 認証、`/mcp` と `/healthz` の HTTP ハンドラ |
| `deploy/tailscale` | Tailscale serve の設定 |
