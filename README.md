# ghetc-connector

GitHub と Gitea の操作を MCP ツールとして AI エージェントに公開するコネクタです。設定は YAML で完結し、MCP 用トークンの発行と操作の承認は認証付きの Web コンソールから行えます。Discord が使える場合は承認依頼を Discord にも投稿します。

## 主な機能

- GitHub REST API と Gitea API を共通の MCP ツールとして提供します。複数のプロバイダーを名前付きで設定できます。
- Git スマート HTTP プロキシを提供します。MCP トークンで認証して clone / fetch / push でき、読み取りは自由、push は承認必須です。
- 設定ファイル `config.yml` にプロバイダー・Discord・Web の設定とトークンをまとめて書きます。個別のシークレットファイルは使いません。
- Web コンソールはユーザー名とパスワードでログインします。パスワードは bcrypt のハッシュだけを保存し、平文は保存しません。
- Web コンソールから MCP 用の Bearer トークンを発行・失効できます。発行したトークンの値は一度だけ表示し、サーバーには SHA-256 ハッシュだけを保存します。
- 変更系のツールは、承認されるまで GitHub / Gitea へ何も送信しません。承認依頼は Discord と Web の承認コンソールの両方から確認でき、どちらかで承認・拒否・質問を選べます。
- Discord が未設定の場合や投稿に失敗した場合も、Web の承認コンソールから依頼を処理できます。
- デフォルトブランチへの直接 push・削除・force-push のような危険な操作は、承認画面を出す前に拒否します。Pull Request のマージ、タグ、リリースは通常の操作として扱います。
- 承認の依頼・結果・実行結果、トークンの発行・失効を JSON Lines の監査ログに記録します。
- Docker Compose で本体と Tailscale サイドカーを起動し、Tailscale 内の HTTPS エンドポイントとして公開する構成を用意しています。

## 構成

```
ブラウザ / MCP クライアント
      │ HTTPS (Tailscale 内)
      ▼
tailscale サイドカー (tailscale serve)
      │ プライベートな compose ネットワーク
      ▼
ghetc-connector :8080
      ├── /healthz   ヘルスチェック (認証なし)
      ├── /mcp       MCP Streamable HTTP (Bearer トークン)
      ├── /git/...   Git スマート HTTP プロキシ (MCP トークン)
      ├── /login     ログイン画面
      ├── /          MCP トークンの発行・失効
      ├── /approvals 承認コンソール
      ├── GitHub API / Gitea API
      ├── Discord API (設定時のみ。承認カードの投稿・更新)
      └── /var/lib/ghetc-connector/
            ├── audit.jsonl      監査ログ
            └── mcp_tokens.json  発行済みトークンのハッシュ
```

`ghetc-connector` サービスはホストへポートを公開しません。外部からの接続は Tailscale サイドカー経由の HTTPS だけです。`deploy/tailscale/serve.json` では Funnel を無効にしています。

MCP の HTTP ハンドラはステートレスに動作し、`Mcp-Session-Id` を使いません。Web のログインセッションはメモリに保持し、有効期限は 12 時間です。サーバーを再起動するとログインし直しになります。

## 既成イメージ(GHCR)

`main` への push と `v*` タグの push で、GitHub Actions が `ghcr.io/nananek/ghetc-connector` をビルドして GHCR に push します。手動実行(`workflow_dispatch`)もできます。

```sh
docker pull ghcr.io/nananek/ghetc-connector:latest
```

`main` では `latest`・`main`・`sha-<commit>`、`v*` タグではタグ名と `sha-<commit>` が付きます。ローカルの `compose.yaml` は引き続きソースからビルドします。GHCR パッケージの公開範囲は GitHub の Packages 設定で変更してください。

## 必要なもの

- Docker と Docker Compose
- Tailscale の auth key(サイドカー用)
- GitHub / Gitea のアクセストークン
- 変更操作の承認に Discord を使う場合: Discord Bot のトークンと、承認カードを投稿するチャンネルの ID
- ローカルでビルド・テストする場合: Go 1.26 以上

## セットアップ

### 1. 環境変数を設定する

`.env.example` を `.env` にコピーし、値を埋めます。

```sh
cp .env.example .env
```

| 変数 | 説明 |
| --- | --- |
| `TS_AUTHKEY` | Tailscale サイドカーの auth key(必須) |
| `TS_HOSTNAME` | Tailscale ノード名(既定: `ghetc-connector`) |
| `GHETC_VERSION` | イメージのタグとビルド時のバージョン表記(既定: `dev`) |

### 2. 設定ファイルを作成する

`config/config.example.yml` を `config/config.yml` にコピーし、使用するプロバイダーや Web・Discord の設定を書き換えます。

```sh
cp config/config.example.yml config/config.yml
```

`config.yml` は未知のフィールドや複数の YAML ドキュメントを拒否する厳密な設定です。設定ファイルの場所は `GHETC_CONFIG` 環境変数、または `serve --config PATH` で指定します。Compose では `/etc/ghetc-connector/config.yml` を読み取り専用でマウントします。

#### ログインパスワードのハッシュを生成する

`web.password_hash` には平文パスワードを書かず、bcrypt ハッシュを設定します。イメージをビルドしたあと、次のコマンドでハッシュを生成して貼り付けます。

```sh
docker compose build ghetc-connector
read -rs PASSWORD
printf '%s\n' "$PASSWORD" | docker compose run --rm --no-deps -T ghetc-connector hash-password
```

`hash-password` は標準入力から 1 行読み取り、bcrypt ハッシュを標準出力へ出します。パスワードは 72 バイト以内にしてください。

#### 設定項目

トップレベル:

| 項目 | 既定値 | 説明 |
| --- | --- | --- |
| `listen_addr` | `:8080` | HTTP の待ち受けアドレス(`host:port` または `:port`) |
| `public_url` | 空 | 任意。`get_git_remote_url` が返す Git URL のベース URL(例: `https://ghetc.example.com`)。設定時は `<public_url>/git/<provider>/<owner>/<repo>.git` を返し、未設定時はリクエストの Host / プロトコルから組み立てます。`http` または `https` の絶対 URL で、userinfo・query・fragment を含まない形式に限ります。末尾のスラッシュは正規化されます |
| `state_dir` | `/var/lib/ghetc-connector` | 監査ログとトークン保管ファイルを置くディレクトリの絶対パス |
| `approval_timeout_sec` | `600` | 承認の期限(秒)。60〜3600 |
| `max_pending` | `32` | 同時に承認待ちにできる依頼の上限。1〜256 |

`web`:

| 項目 | 説明 |
| --- | --- |
| `web.username` | Web コンソールにログインするユーザー名。空白や制御文字を含まない 1〜100 文字 |
| `web.password_hash` | パスワードの bcrypt ハッシュ。平文は書かない |

`remote.<name>`(Web と MCP の `provider` には `<name>` を指定します):

| 項目 | 既定値 | 説明 |
| --- | --- | --- |
| `remote.<name>.name` | `<name>` | 承認画面に表示するプロバイダー名 |
| `remote.<name>.type` | 必須 | `github` または `gitea` |
| `remote.<name>.url` | GitHub は `https://api.github.com` | サービスのベース URL。GitHub で `https://github.com` を指定すると API の URL は `https://api.github.com` になります。GitHub Enterprise のホストは `.../api/v3`、パスのない Gitea の URL は `.../api/v1` を補います |
| `remote.<name>.token` | 必須 | プロバイダーのアクセストークン |
| `remote.<name>.allowed_repos` | `[]` | 操作を許可する `owner/name` 形式のリポジトリ一覧。空の場合はトークンがアクセスできるリポジトリを制限しません |

`discord`(省略可能):

| 項目 | 既定値 | 説明 |
| --- | --- | --- |
| `discord.token` | 空 | Discord Bot トークン |
| `discord.channel_id` | 空 | 承認カードを投稿するチャンネルの数値 ID(文字列または整数) |
| `discord.host` | `https://discord.com/api/v10` | Discord 互換 REST API のホスト。パスが空の場合は `/api/v10` を補います |
| `discord.allowed_user_ids` | `[]` | 承認操作を許可するユーザー ID の配列。空の場合はチャンネル内の全ユーザーが操作できます |

`discord.token` と `discord.channel_id` は両方設定するか、両方空にします。両方空の場合、Discord への投稿は行いませんが、Web の承認コンソールは常に使えるため、変更系ツールはそのまま利用できます。`discord.allowed_user_ids` は Discord を有効にしたときだけ指定できます。

### 3. 起動する

```sh
docker compose up -d --build
```

`tailscale` は `ghetc-connector` のヘルスチェックが通ってから起動します。Tailscale 内から次の URL で Web コンソールと MCP エンドポイントに接続できます。

```
Web コンソール: https://<TS_HOSTNAME>.<tailnet>.ts.net/
MCP エンドポイント: https://<TS_HOSTNAME>.<tailnet>.ts.net/mcp
ヘルスチェック: https://<TS_HOSTNAME>.<tailnet>.ts.net/healthz
```

## Web コンソール

### ログイン

ブラウザでトップページを開くと `/login` に移動します。`config.yml` の `web.username` と、`web.password_hash` の元にしたパスワードでログインします。

セッション Cookie は `HttpOnly`・`Secure`・`SameSite=Lax` で、フォームの CSRF トークンも検証します。同じクライアントから 5 分以内に 5 回ログインに失敗すると、しばらく `429 Too Many Requests` と `Retry-After` を返して試行を制限します。HTTPS の Tailscale エンドポイント経由で利用してください。

### MCP トークンの発行と失効

ログイン後のトップページ(`/`)で MCP クライアント用の Bearer トークンを管理します。

1. 「トークンを発行」に用途やクライアント名を入力して発行します。
2. 生成された `ghetc_...` トークンが一度だけ表示されます。値をコピーして MCP クライアントに設定します。
3. ページを再読み込みすると値は表示されず、発行済み一覧には名前・プレフィックス・発行日時だけが出ます。
4. 不要になったトークンは「失効」で無効にします。

トークンの値はサーバーに保存せず、SHA-256 ハッシュだけを `state_dir/mcp_tokens.json` に保存します。トークンを失効すると、そのトークンを使った `/mcp` へのアクセスは即座に拒否されます。

### 承認コンソール

`/approvals` に、承認待ちの変更依頼が一覧表示されます。各依頼には操作名、プロバイダー、リポジトリ、入力内容、受け付け時刻、期限が表示されます。

- **承認**: 操作を実行します。
- **拒否**: 操作を実行せず、拒否された旨をエージェントに返します。
- **質問を返す**: 入力した質問や修正指示をエージェントに返します。操作は実行されません。エージェントは内容を見て引数を修正し、新しい承認依頼を出し直します。

承認コンソールは Discord を設定していない場合も、Discord への投稿が失敗した場合も利用できます。ページは自動更新しないため、新しい依頼を確認するときは再読み込みしてください。承認待ちの依頼は期限切れ、サーバー停止、または Discord 側での判断でも一覧から消えます。

## MCP クライアントへの接続

Web コンソールで発行したトークンを使い、MCP クライアントにストリーム可能な HTTP のエンドポイントとして登録します。設定ファイルの書き方はクライアントによって異なります。一般的な形式の例を示します。

```json
{
  "mcpServers": {
    "ghetc-connector": {
      "type": "http",
      "url": "https://ghetc-connector.example.ts.net/mcp",
      "headers": {
        "Authorization": "Bearer <Web コンソールで発行したトークン>"
      }
    }
  }
}
```

`provider` には `config.yml` の `remote` に付けた名前を指定します。`repo` は `owner/name` 形式です。

## MCP ツール

### 参照系(承認不要)

| ツール | 説明 |
| --- | --- |
| `list_repositories` | トークンで参照できるリポジトリを一覧表示します。部分一致フィルターとページングに対応します。`provider` を省略すると全プロバイダーを検索します |
| `get_repository` | 1 つのリポジトリのメタデータを取得します |
| `get_git_remote_url` | プロキシ経由で clone / fetch / push するための Git URL(`<base>/git/<provider>/<owner>/<repo>.git`)を返します。`public_url` が設定されていればそれをベースにし、未設定ならリクエストの Host / プロトコルから組み立てます |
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

### 変更系(人の承認が必要)

以下のツールは呼び出すと承認依頼を作成し、人が判断するまで待機します。承認されたときだけ GitHub / Gitea の API を呼び出します。承認依頼は Discord(設定時)と Web の承認コンソールに表示されます。

| ツール | 説明 |
| --- | --- |
| `create_issue` | Issue を作成します |
| `update_issue` | Issue または Pull Request のタイトル・本文・状態・ラベル・担当者を更新します。指定した項目だけを送り、ラベルと担当者は空配列で消去できます |
| `add_comment` | Issue または Pull Request にコメントを投稿します |
| `create_pull_request` | Pull Request を作成します。Draft は GitHub でのみ使えます |
| `submit_pull_request_review` | Pull Request のレビューを `approve`・`request_changes`・`comment` で投稿します |
| `merge_pull_request` | Pull Request を `merge`・`squash`・`rebase` でマージします |
| `fork_repository` | リポジトリを認証ユーザーまたは指定した organization へフォークします。`name` でフォーク先のリポジトリ名、`organization` でフォーク先の organization を指定できます |
| `trigger_workflow` | `workflow_dispatch` でワークフローを実行します |
| `rerun_workflow_run` | ワークフロー実行の全ジョブ、または失敗したジョブだけを再実行します |
| `cancel_workflow_run` | 実行中のワークフローをキャンセルします |

`fork_repository` はフォーク元の `owner/name` が `allowed_repos` に含まれている必要があります。`allowed_repos` を設定している場合はフォーク先も許可リストに含まれている必要があります。フォーク先は `organization` 指定時は `<organization>/<name>`、未指定時はプロバイダー API（`GET /user`）で取得した認証ユーザーの login を使って `<login>/<name>` とし、`name` を省略した場合はフォーク元と同じリポジトリ名になります。認証ユーザーの取得に失敗した場合やフォーク先が許可リスト外の場合は、承認依頼を作成する前にエラーで拒否します。`allowed_repos` が空の場合も `organization` と `name` を省略でき、認証ユーザー配下・フォーク元と同じ名前になります（この場合は認証ユーザーの取得を行いません）。承認画面にはフォーク元とフォーク先（organization と name）が表示されます。

### Git スマート HTTP プロキシ

`/git/{provider}/{owner}/{repo}.git/...` で Git のスマート HTTP プロトコル(v1 / v2)をプロバイダーの Git URL へ中継します。サーバー内で git コマンドは実行しません。

- エンドポイント:
  - `GET /git/{provider}/{owner}/{repo}.git/info/refs?service=git-upload-pack`
  - `GET /git/{provider}/{owner}/{repo}.git/info/refs?service=git-receive-pack`
  - `POST /git/{provider}/{owner}/{repo}.git/git-upload-pack`
  - `POST /git/{provider}/{owner}/{repo}.git/git-receive-pack`
- 認証: `/mcp` と同じ MCP トークンを使います。
  - `Authorization: Bearer <MCP トークン>`
  - Basic 認証(ユーザー名は任意、パスワード欄に MCP トークン)
  - 無効なトークンは 401 を返します。`allowed_repos` の検査も行います。
- 読み取り: `info/refs` の広告と `git-upload-pack` は承認なしで中継します。
- 書き込み: `POST git-receive-pack` は承認必須です。pkt-line の ref 更新コマンドを解析し、対象 ref と更新内容を承認画面に表示します。承認されるまでリクエスト本文を転送せず、拒否・質問・期限切れ・キャンセル時は理由を返して転送しません。デフォルトブランチへの直接 push・削除は既存の branchpolicy により承認前に拒否します。
- 上限: `git-receive-pack` のリクエスト本文は 16 MiB までです。超過時は 413 を返します。
- 上流認証: 設定のプロバイダートークンをサーバー側で付与し、クライアントの `Authorization` は上流へ転送しません。トークンはログ・エラー・監査ログ・URL に含めません。

Git からの利用例:

```sh
# Bearer ヘッダーで認証する
git -c http.extraHeader="Authorization: Bearer <MCP トークン>" \
  clone https://<ghetc-host>/git/github/<owner>/<repo>.git

# Basic 認証(Basic のパスワード欄に MCP トークン、ユーザー名は任意)
git clone https://git:<MCP トークン>@<ghetc-host>/git/github/<owner>/<repo>.git
```

push は `git push` を実行すると承認待ちになり、Discord または Web の承認コンソールで承認されると上流へ転送されます。`get_git_remote_url` ツールで同じプロキシ URL を取得できます。`config.yml` に `public_url`(例: `https://ghetc.example.com`)を設定すると、MCP クライアントが `Host: localhost` を送る場合でも `public_url` ベースの URL を返します。未設定の場合はリクエストの Host / プロトコルから組み立てます。トークンを URL に含めると `.git/config` に残るため、必要に応じて credential helper や `http.extraHeader` を使ってください。

### 承認の流れ

1. エージェントが変更系ツールを呼び出します。
2. コネクタが内容を検証し、承認待ちの依頼として登録します。上限(`max_pending`)を超えている場合は待たずにエラーを返します。デフォルトブランチへの直接 push・削除・force-push に当たる操作は、この段階で拒否し、承認依頼を作りません。
3. Discord が設定されていれば、操作内容の埋め込みとボタンが投稿されます。同時に Web の承認コンソールにも表示されます。
4. 許可されたユーザーが Discord または Web で判断します。
   - **承認**: 操作を実行し、その結果をツールの戻り値として返します。
   - **拒否**: 操作は実行せず、拒否された旨をエラーで返します。
   - **質問**: 入力した内容をエージェントに返します。操作は実行しません。エージェントは内容を見て引数を修正し、新しい承認依頼を出し直します。
5. 期限切れ、またはサーバー停止時は操作を実行せず、タイムアウトまたはキャンセルとしてエージェントに返します。

承認画面には「操作」「対象(プロバイダー / リポジトリ)」と、操作ごとの入力内容が表示されます。Issue や Pull Request を対象とする操作では、現在のタイトルとリンクも表示します。長い本文はフィールドに分割して表示されます。操作内容は Discord の埋め込みサイズに収まるよう長さを制限しているため、制限を超える入力は承認依頼の前に拒否されます。

## CLI

コンテナのエントリポイントは `ghetc-connector` です。

```sh
ghetc-connector serve [--config PATH]
ghetc-connector healthcheck [--url URL]
ghetc-connector hash-password < password.txt
ghetc-connector version
```

- `serve`: サーバーを起動します。`--config` を省略すると `GHETC_CONFIG`、それも空なら `/etc/ghetc-connector/config.yml` を使います。
- `healthcheck`: 指定した URL(既定: `http://127.0.0.1:8080/healthz`)が HTTP 200 を返すか確認します。Compose のヘルスチェックで使います。
- `hash-password`: 標準入力から 1 行読み取り、bcrypt ハッシュを出力します。設定ファイル用のパスワードハッシュ生成に使います。
- `version`: ビルド時に `-ldflags` で埋め込んだバージョンを表示します。

## 監査ログとデータ

すべての状態は `state_dir` に置きます。

- `audit.jsonl`: JSON Lines 形式の監査ログ。次の記録を含みます。
  - `approval_request`: 承認依頼の作成(操作、プロバイダー、リポジトリ、入力フィールド、期限)
  - `approval_resolved`: 承認・拒否・質問・期限切れ・キャンセルと、判断したユーザー ID(Discord のユーザー ID または `web:<username>`)
  - `action_result`: 承認後の実行結果(成功/失敗、所要時間、エラー)
  - `token_issued` / `token_revoked`: MCP トークンの発行・失効(トークンの値は含めません)
- `mcp_tokens.json`: 発行済みトークンの ID・名前・プレフィックス・SHA-256 ハッシュ・発行日時。ファイルは 0600 で作成します。

監査ログは 10 MiB を超えるとローテーションし、過去 5 世代のバックアップを保持します(`audit.jsonl.1`〜`audit.jsonl.5`)。トークンやパスワードは記録しません。Compose では `connector-state` ボリュームを `/var/lib/ghetc-connector` にマウントします。

## セキュリティ上の前提

- `/mcp` と `/git` は Web コンソールで発行した MCP トークンを必須とし、保存した SHA-256 ハッシュと照合します。`/healthz` は認証なしで応答します。`/git` は Bearer と Basic(パスワード欄にトークン)の両方を受け付けます。
- Web コンソールの全画面と操作はログイン必須です。ログイン試行とフォーム送信に CSRF 対策を行い、セッション Cookie は `HttpOnly`・`Secure`・`SameSite=Lax` です。
- Web のログインパスワードは bcrypt ハッシュだけを設定ファイルに書き、平文は保存しません。MCP トークンもハッシュだけを保存し、平文は発行時に一度だけ表示します。
- プロバイダーの `allowed_repos` は、一覧取得・すべての操作・`/git` プロキシの両方で検査します。`fork_repository` ではフォーク元に加えてフォーク先も検査し、`allowed_repos` 設定時は `organization` 未指定なら認証ユーザーの login をプロバイダー API で取得してフォーク先を解決します。解決できない場合や許可リスト外の場合は承認前に拒否します。
- デフォルトブランチへの直接 push・削除・force-push は承認依頼を作る前に拒否します。Pull Request のマージ、タグ、リリースは対象外です。
- `discord.allowed_user_ids` が空のとき、`channel_id` のチャンネルで操作できるユーザーを制限しません。承認者を限定する場合は設定してください。
- `config.yml` にはプロバイダーのトークンと Discord のトークンが入ります。リポジトリにはコミットせず、ホスト側のファイル権限で保護してください。
- 設定ファイルは読み取り専用でマウントし、コンテナは `read_only` と非 root ユーザーで動作します。
- 変更系ツールの実行は、承認依頼の作成時ではなく承認後に行われます。拒否・質問・期限切れ・キャンセルの場合は実行しません。

## 開発

```sh
go test ./...        # バックエンドテストと e2e テスト
go test -race ./...
go build ./cmd/ghetc-connector
```

`.github/workflows/ci.yml` で、push と Pull Request ごとにバックエンドテスト、e2e テスト、`go vet`、フォーマット検査、ビルドを実行します。e2e テストはテスト内でバイナリをビルドし、TLS リバースプロキシと偽の forge API を使って、ログイン・トークン発行・MCP 接続・Web 承認・拒否・質問・失効までを通しで確認します。

主なディレクトリは次のとおりです。

| パス | 内容 |
| --- | --- |
| `cmd/ghetc-connector` | エントリポイントとサブコマンド |
| `internal/config` | YAML 設定の読み込みと検証 |
| `internal/forge` | GitHub / Gitea API クライアント、プロバイダー共通インターフェース、デフォルトブランチへの直接書き込みガード |
| `internal/mcpserver` | MCP ツールの登録と入力検証 |
| `internal/approval` | 承認待ちキューと期限管理 |
| `internal/mcptoken` | MCP トークンの発行・失効とハッシュ保管 |
| `internal/web` | ログイン、MCP トークン管理、Web 承認コンソール |
| `internal/discord` | Discord REST クライアント、Gateway 接続、承認カード、操作の処理 |
| `internal/audit` | ローテーション付き監査ログ |
| `internal/httpserver` | Bearer 認証、`/mcp`・`/healthz`・Web コンソールの HTTP ハンドラ |
| `e2e` | 実バイナリを使ったエンドツーエンドテスト |
| `deploy/tailscale` | Tailscale serve の設定 |
