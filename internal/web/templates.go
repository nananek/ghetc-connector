package web

import "html/template"

var pageTemplates = template.Must(template.New("pages").Parse(`
{{define "styles"}}
<style>
:root {
  --bg: #f6f2ea;
  --surface: #ffffff;
  --ink: #1f1d1a;
  --muted: #5f5a52;
  --border: #d8d0c1;
  --accent: #2f5d50;
  --accent-hover: #25493f;
  --danger: #a33d32;
  --danger-hover: #822f27;
  --notice-bg: #eef4f1;
  --notice-border: #b8cfc5;
  --error-bg: #fbeeea;
  --error-border: #d9a69d;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  background: var(--bg);
  color: var(--ink);
  font-family: system-ui, -apple-system, "Segoe UI", "Noto Sans JP", sans-serif;
  font-size: 16px;
  line-height: 1.7;
}
a { color: var(--accent); }
.skip-link {
  position: fixed;
  inset-block-start: -100px;
  inset-inline-start: 8px;
  z-index: 10;
  padding: 8px 12px;
  background: var(--surface);
  border: 1px solid var(--accent);
  border-radius: 6px;
}
.skip-link:focus-visible { inset-block-start: 8px; }
.visually-hidden:where(:not(:focus-within, :active)) {
  position: absolute !important;
  clip-path: inset(50%) !important;
  overflow: hidden !important;
  width: 1px !important;
  height: 1px !important;
  margin: -1px !important;
  padding: 0 !important;
  border: 0 !important;
  white-space: nowrap !important;
}
code, .token-value { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 14px; }
.shell { width: min(100% - 32px, 960px); margin: 0 auto; padding: 32px 0 64px; }
.shell.narrow { width: min(100% - 32px, 440px); padding-top: 64px; }
.topbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 16px 24px;
  padding: 16px 0 24px;
  border-bottom: 1px solid var(--border);
  margin-bottom: 32px;
}
.brand { font-size: 20px; font-weight: 700; color: var(--ink); text-decoration: none; }
.topbar nav { display: flex; flex-wrap: wrap; gap: 16px; }
.topbar nav a { text-decoration: none; padding: 4px 0; border-bottom: 2px solid transparent; }
.topbar nav a[aria-current="page"] { border-bottom-color: var(--accent); font-weight: 600; }
.count { display: inline-block; min-width: 24px; padding: 0 6px; border-radius: 999px; background: var(--accent); color: #fff; font-size: 14px; text-align: center; }
.logout-form { margin-left: auto; }
h1 { margin: 0 0 8px; font-size: 32px; line-height: 1.3; }
h2 { margin: 0 0 16px; font-size: 24px; line-height: 1.4; }
h3 { margin: 0; font-size: 20px; line-height: 1.4; }
p { margin: 0 0 16px; }
.lead { color: var(--muted); max-width: 65ch; }
.panel {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 24px;
  margin-bottom: 24px;
}
.panel.notice { background: var(--notice-bg); border-color: var(--notice-border); }
.panel.error { background: var(--error-bg); border-color: var(--error-border); }
.form-stack { display: grid; gap: 8px; }
.inline-form { display: flex; flex-wrap: wrap; align-items: end; gap: 12px; }
.inline-form .field { flex: 1 1 240px; }
.field { display: grid; gap: 4px; }
label { font-weight: 600; }
input[type="text"], input[type="password"], textarea {
  width: 100%;
  min-height: 44px;
  padding: 8px 12px;
  border: 1px solid #8c8375;
  border-radius: 6px;
  background: #fff;
  color: var(--ink);
  font: inherit;
  font-size: max(1rem, 1em);
}
textarea { min-height: 104px; resize: vertical; }
input:focus-visible, textarea:focus-visible, button:focus-visible, a:focus-visible, .table-wrap:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
button {
  min-height: 44px;
  padding: 8px 16px;
  border: 1px solid transparent;
  border-radius: 6px;
  font: inherit;
  font-weight: 600;
  cursor: pointer;
}
button.primary { background: var(--accent); color: #fff; }
button.primary:hover { background: var(--accent-hover); }
button.danger { background: var(--surface); color: var(--danger); border-color: var(--danger); }
button.danger:hover { background: var(--danger); color: #fff; }
button.secondary { background: var(--surface); color: var(--ink); border-color: var(--border); }
button.secondary:hover { background: var(--bg); }
button.link-button { min-height: 36px; padding: 4px 8px; background: transparent; color: var(--accent); border: 0; }
button.link-button:hover { text-decoration: underline; }
button:active { transform: translateY(1px); }
button:disabled { opacity: 0.55; cursor: not-allowed; }
.table-wrap { width: 100%; overflow: auto; container-type: inline-size; }
table { width: 100%; border-collapse: collapse; }
th, td { padding: 12px 8px; border-bottom: 1px solid var(--border); text-align: left; vertical-align: top; }
th { font-size: 14px; color: var(--muted); }
td { overflow-wrap: anywhere; }
@container (width < 600px) {
  table, thead, tbody, tr, th, td { display: block; }
  thead { display: none; }
  tr { border: 1px solid var(--border); border-radius: 6px; padding: 8px 12px; margin-block-end: 12px; }
  th, td { border: 0; padding: 4px 0; }
  td::before { content: attr(data-label) ": "; font-weight: 600; color: var(--muted); }
}
.meta { color: var(--muted); font-size: 14px; }
.token-value { display: block; padding: 12px; background: var(--surface); border: 1px solid var(--notice-border); border-radius: 6px; overflow-wrap: anywhere; }
.approval { border: 1px solid var(--border); border-radius: 8px; padding: 20px; margin-bottom: 20px; background: var(--surface); }
.approval-header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; margin-bottom: 8px; }
.badge { padding: 2px 10px; border-radius: 999px; background: var(--notice-bg); border: 1px solid var(--notice-border); color: var(--accent); font-size: 14px; font-weight: 600; }
.target { font-weight: 600; margin-bottom: 16px; overflow-wrap: anywhere; }
.fields { margin: 0 0 16px; }
.field-row { padding: 12px 0; border-top: 1px solid var(--border); }
.field-row dt { font-weight: 600; margin-bottom: 4px; }
.field-row dd { margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; max-height: 360px; overflow-y: auto; }
.actions { display: grid; gap: 12px; margin-top: 16px; }
.button-row { display: flex; flex-wrap: wrap; gap: 12px; }
.question-form { display: grid; gap: 8px; }
.empty { color: var(--muted); margin: 0; }
.error-text { color: var(--danger); font-weight: 600; }
@media (pointer: coarse) {
  button, input, textarea { min-height: 48px; }
}
@media (max-width: 600px) {
  .shell { padding-top: 24px; }
  h1 { font-size: 28px; }
  .panel, .approval { padding: 16px; }
  .logout-form { margin-left: 0; }
}
@media (prefers-reduced-motion: reduce) {
  button:active { transform: none; }
}
</style>
{{end}}

{{define "nav"}}
<a class="skip-link" href="#main-content">本文へ移動</a>
<header class="topbar">
  <a class="brand" href="/">ghetc-connector</a>
  <nav aria-label="メインメニュー">
    <a href="/"{{if eq .Active "tokens"}} aria-current="page"{{end}}>MCP トークン</a>
    <a href="/approvals"{{if eq .Active "approvals"}} aria-current="page"{{end}}>承認コンソール{{if .PendingCount}} <span class="count">{{.PendingCount}}</span>{{end}}</a>
  </nav>
  <form method="post" action="/logout" class="logout-form" aria-label="ログアウト">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <button type="submit" class="link-button">ログアウト</button>
  </form>
</header>
{{end}}

{{define "login"}}
<!doctype html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>ログイン - ghetc-connector</title>
  {{template "styles"}}
</head>
<body>
  <main class="shell narrow">
    <h1>ghetc-connector</h1>
    <section class="panel" aria-labelledby="login-heading">
      <h2 id="login-heading">ログイン</h2>
      {{if .Error}}<p class="error-text" role="alert">{{.Error}}</p>{{end}}
      <form method="post" action="/login" class="form-stack" aria-labelledby="login-heading">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <div class="field">
          <label for="username">ユーザー名</label>
          <input id="username" name="username" type="text" autocomplete="username" autocorrect="off" autocapitalize="none" spellcheck="false" enterkeyhint="next" required value="{{.Username}}">
        </div>
        <div class="field">
          <label for="password">パスワード</label>
          <input id="password" name="password" type="password" autocomplete="current-password" enterkeyhint="done" required>
        </div>
        <button type="submit" class="primary">ログイン</button>
      </form>
    </section>
  </main>
</body>
</html>
{{end}}

{{define "tokens"}}
<!doctype html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>MCP トークン - ghetc-connector</title>
  {{template "styles"}}
</head>
<body>
  <main class="shell" id="main-content" tabindex="-1">
    {{template "nav" .}}
    <h1>MCP トークン</h1>
    <p class="lead">MCP クライアントで使う Bearer トークンを発行・失効します。トークンの値は発行時に一度だけ表示されます。</p>

    {{if .Message}}<section class="panel notice" role="status"><p>{{.Message}}</p></section>{{end}}
    {{if .Error}}<section class="panel error" role="alert"><p class="error-text">{{.Error}}</p></section>{{end}}

    {{if .NewToken}}
    <section class="panel notice" role="status">
      <h2>新しいトークンを発行しました</h2>
      <p>この値は再表示できません。コピーして安全な場所に保管してください。</p>
      <p class="token-value"><code>{{.NewToken}}</code></p>
      <p class="meta">名前: {{.NewName}}</p>
    </section>
    {{end}}

    <section class="panel" aria-labelledby="issue-token-heading">
      <h2 id="issue-token-heading">トークンを発行</h2>
      <form method="post" action="/tokens" class="inline-form" aria-labelledby="issue-token-heading">
        <input type="hidden" name="csrf_token" value="{{.CSRF}}">
        <div class="field">
          <label for="name">用途やクライアント名</label>
          <input id="name" name="name" type="text" maxlength="100" autocomplete="off" spellcheck="false" required placeholder="例: Claude Desktop">
        </div>
        <button type="submit" class="primary">発行</button>
      </form>
    </section>

    <section class="panel" aria-labelledby="issued-tokens-heading">
      <h2 id="issued-tokens-heading">発行済みトークン</h2>
      {{if .Tokens}}
      <div class="table-wrap" role="region" aria-labelledby="token-table-caption" tabindex="0">
        <table>
          <caption class="visually-hidden" id="token-table-caption">発行済みトークン一覧</caption>
          <thead>
            <tr><th scope="col">名前</th><th scope="col">プレフィックス</th><th scope="col">発行日時</th><th scope="col">操作</th></tr>
          </thead>
          <tbody>
            {{range .Tokens}}
            <tr>
              <td data-label="名前">{{.Name}}</td>
              <td data-label="プレフィックス"><code>{{.Prefix}}…</code></td>
              <td data-label="発行日時"><time datetime="{{.CreatedAtISO}}">{{.CreatedAt}}</time></td>
              <td data-label="操作">
                <form method="post" action="/tokens/revoke" aria-label="{{.Name}} のトークンを失効">
                  <input type="hidden" name="csrf_token" value="{{$.CSRF}}">
                  <input type="hidden" name="id" value="{{.ID}}">
                  <button type="submit" class="danger">失効</button>
                </form>
              </td>
            </tr>
            {{end}}
          </tbody>
        </table>
      </div>
      {{else}}
      <p class="empty">まだトークンはありません。</p>
      {{end}}
    </section>
  </main>
</body>
</html>
{{end}}

{{define "approvals"}}
<!doctype html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>承認コンソール - ghetc-connector</title>
  {{template "styles"}}
</head>
<body>
  <main class="shell" id="main-content" tabindex="-1">
    {{template "nav" .}}
    <h1>承認コンソール</h1>
    <p class="lead">エージェントから届いた変更依頼を確認します。承認するまで GitHub / Gitea の操作は実行されません。</p>

    {{if .Message}}<section class="panel notice" role="status"><p>{{.Message}}</p></section>{{end}}
    {{if .Error}}<section class="panel error" role="alert"><p class="error-text">{{.Error}}</p></section>{{end}}

    <section class="panel">
      <h2>承認待ち{{if .Approvals}} <span class="count">{{.PendingCount}}</span>{{end}}</h2>
      {{if .Approvals}}
      <p class="meta">ページを再読み込みすると最新の状態に更新されます。</p>
      {{range .Approvals}}
      <article class="approval">
        <div class="approval-header">
          <h3>{{.ActionLabel}}</h3>
          <span class="badge">承認待ち</span>
        </div>
        <p class="target">{{.ProviderLabel}} / {{.Repository}}</p>
        <dl class="fields">
          {{range .Fields}}
          <div class="field-row">
            <dt>{{.Name}}</dt>
            <dd>{{.Value}}</dd>
          </div>
          {{end}}
        </dl>
        <p class="meta">受け付け: <time datetime="{{.ReceivedAtISO}}">{{.ReceivedAt}}</time> ・ 期限: <time datetime="{{.ExpiresAtISO}}">{{.ExpiresAt}}</time></p>
        <div class="actions">
          <form method="post" action="/approvals/decide" class="button-row" aria-label="{{.ActionLabel}} を承認または拒否">
            <input type="hidden" name="csrf_token" value="{{$.CSRF}}">
            <input type="hidden" name="id" value="{{.ID}}">
            <button type="submit" name="decision" value="approve" class="primary">承認</button>
            <button type="submit" name="decision" value="deny" class="danger">拒否</button>
          </form>
          <form method="post" action="/approvals/decide" class="question-form" aria-labelledby="question-label-{{.ID}}">
            <input type="hidden" name="csrf_token" value="{{$.CSRF}}">
            <input type="hidden" name="id" value="{{.ID}}">
            <input type="hidden" name="decision" value="question">
            <label id="question-label-{{.ID}}" for="question-{{.ID}}">質問・修正指示(実行はされません)</label>
            <textarea id="question-{{.ID}}" name="text" maxlength="4000" required></textarea>
            <div><button type="submit" class="secondary">質問を返す</button></div>
          </form>
        </div>
      </article>
      {{end}}
      {{else}}
      <p class="empty">承認待ちの依頼はありません。</p>
      {{end}}
    </section>
  </main>
</body>
</html>
{{end}}
`))
