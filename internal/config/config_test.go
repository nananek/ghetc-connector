package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func minimalJSON(extra string) string {
	return `{
  "bearer_token_file": "/run/secrets/bearer",
  "state_dir": "/var/lib/ghetc",
  "providers": {
    "github": {"type": "github", "token_file": "/run/secrets/github"}
  }` + extra + `
}`
}

func TestParseDefaultsAndValidation(t *testing.T) {
	cfg, err := Parse([]byte(minimalJSON(``)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != ":8080" || cfg.ApprovalTimeoutSec != 600 || cfg.MaxPending != 32 {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.Providers["github"].BaseURL != "https://api.github.com" {
		t.Fatalf("github base URL = %q", cfg.Providers["github"].BaseURL)
	}
	if cfg.Discord.BaseURL != DefaultDiscordBaseURL || cfg.Discord.Enabled() {
		t.Fatalf("discord defaults = %+v", cfg.Discord)
	}

	validDiscord := `,"discord":{"token_file":"/run/secrets/discord","channel_id":"123456789012345678","allowed_user_ids":["123456789012345678"]}`
	cfg, err = Parse([]byte(minimalJSON(validDiscord)))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Discord.Enabled() {
		t.Fatal("discord should be enabled")
	}
}

func TestParseRejectsInvalidConfig(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{"unknown field", minimalJSON(`,"extra":1`)},
		{"no providers", `{"bearer_token_file":"/b","state_dir":"/s","providers":{}}`},
		{"relative token", `{"bearer_token_file":"token","state_dir":"/s","providers":{"github":{"type":"github","token_file":"/t"}}}`},
		{"relative state", `{"bearer_token_file":"/b","state_dir":"state","providers":{"github":{"type":"github","token_file":"/t"}}}`},
		{"bad type", `{"bearer_token_file":"/b","state_dir":"/s","providers":{"x":{"type":"gitlab","token_file":"/t"}}}`},
		{"gitea without base", `{"bearer_token_file":"/b","state_dir":"/s","providers":{"x":{"type":"gitea","token_file":"/t"}}}`},
		{"bad provider name", `{"bearer_token_file":"/b","state_dir":"/s","providers":{"GitHub":{"type":"github","token_file":"/t"}}}`},
		{"timeout too low", `{"bearer_token_file":"/b","state_dir":"/s","approval_timeout_sec":30,"providers":{"github":{"type":"github","token_file":"/t"}}}`},
		{"discord token only", minimalJSON(`,"discord":{"token_file":"/run/secrets/discord"}`)},
		{"discord channel only", minimalJSON(`,"discord":{"channel_id":"123456789012345678"}`)},
		{"discord non-numeric channel", minimalJSON(`,"discord":{"token_file":"/run/secrets/discord","channel_id":"general"}`)},
		{"discord bad user", minimalJSON(`,"discord":{"token_file":"/run/secrets/discord","channel_id":"123456789012345678","allowed_user_ids":["abc"]}`)},
		{"discord users without discord", minimalJSON(`,"discord":{"allowed_user_ids":["123456789012345678"]}`)},
		{"bad repo", minimalJSON(`,"x":{"type":"github","token_file":"/t","allowed_repos":["bad"]}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.json)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestReadBearerToken(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	token := strings.Repeat("a", MinBearerTokenLength)
	got, err := ReadBearerToken(write("ok", token+"\n"))
	if err != nil || got != token {
		t.Fatalf("token = %q, err = %v", got, err)
	}
	if _, err := ReadBearerToken(write("short", "short\n")); err == nil {
		t.Fatal("short token accepted")
	}
	if _, err := ReadBearerToken(write("space", token+" extra")); err == nil {
		t.Fatal("token with whitespace accepted")
	}
	if _, err := ReadBearerToken(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing token file accepted")
	}
}
