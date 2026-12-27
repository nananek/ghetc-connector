package config

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func testPasswordHash(t *testing.T) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func baseYAML(hash string, extra string) string {
	return fmt.Sprintf(`
listen_addr: ":8080"
state_dir: "/var/lib/ghetc"
web:
  username: admin
  password_hash: %q
remote:
  github:
    name: GitHub
    url: https://github.com
    token: ghp_test
    type: github
%s
`, hash, extra)
}

func TestParseDefaultsAndValidation(t *testing.T) {
	cfg, err := Parse([]byte(baseYAML(testPasswordHash(t), "")))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != ":8080" || cfg.ApprovalTimeoutSec != 600 || cfg.MaxPending != 32 {
		t.Fatalf("defaults = %+v", cfg)
	}
	gh := cfg.Remote["github"]
	if gh.Name != "GitHub" || gh.BaseURL != "https://api.github.com" || gh.URL != "https://github.com" {
		t.Fatalf("github config = %+v", gh)
	}
	if cfg.Discord.BaseURL != DefaultDiscordBaseURL || cfg.Discord.Enabled() {
		t.Fatalf("discord defaults = %+v", cfg.Discord)
	}
	if cfg.PublicURL != "" {
		t.Fatalf("public_url default = %q, want empty", cfg.PublicURL)
	}

	withDiscord := baseYAML(testPasswordHash(t), `
discord:
  token: discord_test
  channel_id: 123
  host: https://discord.example.test/
  allowed_user_ids: [123456789012345678, "223456789012345678"]
`)
	cfg, err = Parse([]byte(withDiscord))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Discord.Enabled() || cfg.Discord.ChannelID.String() != "123" {
		t.Fatalf("discord = %+v", cfg.Discord)
	}
	if cfg.Discord.BaseURL != "https://discord.example.test/" {
		t.Fatalf("discord host = %q", cfg.Discord.BaseURL)
	}
	if len(cfg.Discord.AllowedUserIDs) != 2 || cfg.Discord.AllowedUserIDs[0].String() != "123456789012345678" {
		t.Fatalf("allowed users = %+v", cfg.Discord.AllowedUserIDs)
	}
}

func TestParsePublicURL(t *testing.T) {
	hash := testPasswordHash(t)
	valid := []struct {
		name  string
		input string
		want  string
	}{
		{"https without trailing slash", "https://ghetc.tail2c8c7.ts.net", "https://ghetc.tail2c8c7.ts.net"},
		{"https trailing slash normalized", "https://ghetc.tail2c8c7.ts.net/", "https://ghetc.tail2c8c7.ts.net"},
		{"http allowed", "http://ghetc.example.test", "http://ghetc.example.test"},
		{"path preserved and trailing slash normalized", "https://ghetc.example.test/ghetc/", "https://ghetc.example.test/ghetc"},
		{"trimmed whitespace", "  https://ghetc.example.test/  ", "https://ghetc.example.test"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(baseYAML(hash, fmt.Sprintf("public_url: %q\n", tc.input))))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.PublicURL != tc.want {
				t.Fatalf("PublicURL = %q, want %q", cfg.PublicURL, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"relative URL", "ghetc.example.test"},
		{"missing scheme", "//ghetc.example.test"},
		{"unsupported scheme", "ftp://ghetc.example.test"},
		{"missing host", "https:///ghetc"},
		{"userinfo", "https://user:pass@ghetc.example.test"},
		{"query", "https://ghetc.example.test/?a=1"},
		{"empty query", "https://ghetc.example.test/?"},
		{"fragment", "https://ghetc.example.test/#section"},
		{"empty fragment", "https://ghetc.example.test/#"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(baseYAML(hash, fmt.Sprintf("public_url: %q\n", tc.raw)))); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestParseProviderURLsAndDefaults(t *testing.T) {
	hash := testPasswordHash(t)
	cases := []struct {
		name    string
		remote  string
		type_   string
		wantURL string
	}{
		{
			name: "gitea root adds api path",
			remote: `  gitea:
    name: Gitea
    url: https://gitea.example.test/
    token: t
    type: gitea`,
			wantURL: "https://gitea.example.test/api/v1",
		},
		{
			name: "gitea explicit api path preserved",
			remote: `  gitea:
    url: https://gitea.example.test/custom/api/v1/
    token: t
    type: gitea`,
			wantURL: "https://gitea.example.test/custom/api/v1",
		},
		{
			name: "github enterprise adds v3",
			remote: `  github:
    url: https://ghe.example.test
    token: t
    type: github`,
			wantURL: "https://ghe.example.test/api/v3",
		},
		{
			name: "github default url",
			remote: `  github:
    token: t
    type: github`,
			wantURL: "https://api.github.com",
		},
		{
			name: "github explicit api host",
			remote: `  github:
    url: https://api.github.com/
    token: t
    type: github`,
			wantURL: "https://api.github.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			yaml := fmt.Sprintf(`
state_dir: /var/lib/ghetc
web:
  username: admin
  password_hash: %q
remote:
%s
`, hash, tc.remote)
			cfg, err := Parse([]byte(yaml))
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range cfg.Remote {
				if p.BaseURL != tc.wantURL {
					t.Fatalf("BaseURL = %q, want %q", p.BaseURL, tc.wantURL)
				}
				if p.Name == "" {
					t.Fatalf("default display name missing: %+v", p)
				}
			}
		})
	}
}

func TestParseRejectsInvalidConfig(t *testing.T) {
	hash := testPasswordHash(t)
	valid := baseYAML(hash, "")
	cases := []struct {
		name string
		yaml string
	}{
		{"unknown field", valid + "extra: 1\n"},
		{"unknown remote field", valid + "  extra: 1\n"},
		{"multiple documents", valid + "---\nlisten_addr: \":8081\"\n"},
		{"no remote", strings.Replace(valid, "remote:", "other:", 1)},
		{"empty remote", fmt.Sprintf("state_dir: /s\nweb:\n  username: admin\n  password_hash: %q\nremote: {}\n", hash)},
		{"relative state", strings.Replace(valid, `state_dir: "/var/lib/ghetc"`, `state_dir: "state"`, 1)},
		{"missing web username", strings.Replace(valid, "username: admin", "username: \"\"", 1)},
		{"missing web password hash", strings.Replace(valid, fmt.Sprintf("password_hash: %q", hash), `password_hash: ""`, 1)},
		{"plaintext web password", strings.Replace(valid, fmt.Sprintf("password_hash: %q", hash), `password_hash: "plaintext"`, 1)},
		{"bad type", strings.Replace(valid, "type: github", "type: gitlab", 1)},
		{"gitea without url", valid + "  gitea:\n    token: t\n    type: gitea\n"},
		{"bad provider name", strings.Replace(valid, "  github:", "  GitHub:", 1)},
		{"missing provider token", strings.Replace(valid, "    token: ghp_test\n", "", 1)},
		{"bad provider url", strings.Replace(valid, "https://github.com", "https://user@github.com", 1)},
		{"timeout too low", valid + "approval_timeout_sec: 30\n"},
		{"discord token only", valid + "discord:\n  token: t\n"},
		{"discord channel only", valid + "discord:\n  channel_id: 123\n"},
		{"discord non-numeric channel", valid + "discord:\n  token: t\n  channel_id: general\n"},
		{"discord bad user", valid + "discord:\n  token: t\n  channel_id: 123\n  allowed_user_ids: [abc]\n"},
		{"discord duplicate user", valid + "discord:\n  token: t\n  channel_id: 123\n  allowed_user_ids: [123, 123]\n"},
		{"discord users without discord", valid + "discord:\n  allowed_user_ids: [123]\n"},
		{"bad repo", valid + "    allowed_repos: [bad]\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.yaml)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
