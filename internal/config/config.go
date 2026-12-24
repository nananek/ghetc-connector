// Package config loads the strict JSON configuration for ghetc-connector.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/nananek/ghetc-connector/internal/forge"
)

const (
	DefaultConfigPath      = "/etc/ghetc-connector/config.json"
	DefaultListenAddr      = ":8080"
	DefaultBearerTokenFile = "/run/secrets/mcp_bearer_token"
	DefaultStateDir        = "/var/lib/ghetc-connector"
	DefaultDiscordBaseURL  = "https://discord.com/api/v10"
	DefaultApprovalTimeout = 600
	DefaultMaxPending      = 32
	MinApprovalTimeoutSec  = 60
	MaxApprovalTimeoutSec  = 3600
	MinBearerTokenLength   = 32
)

type Config struct {
	ListenAddr         string                    `json:"listen_addr"`
	BearerTokenFile    string                    `json:"bearer_token_file"`
	StateDir           string                    `json:"state_dir"`
	ApprovalTimeoutSec int                       `json:"approval_timeout_sec"`
	MaxPending         int                       `json:"max_pending"`
	Discord            DiscordConfig             `json:"discord"`
	Providers          map[string]ProviderConfig `json:"providers"`
}

type DiscordConfig struct {
	BaseURL        string   `json:"base_url"`
	TokenFile      string   `json:"token_file"`
	ChannelID      string   `json:"channel_id"`
	AllowedUserIDs []string `json:"allowed_user_ids"`
}

func (d DiscordConfig) Enabled() bool {
	return d.TokenFile != "" || d.ChannelID != ""
}

type ProviderConfig struct {
	Type         string   `json:"type"`
	BaseURL      string   `json:"base_url"`
	TokenFile    string   `json:"token_file"`
	AllowedRepos []string `json:"allowed_repos"`
}

var snowflakeRE = regexp.MustCompile(`^[0-9]{5,25}$`)

func defaults() *Config {
	return &Config{
		ListenAddr:         DefaultListenAddr,
		BearerTokenFile:    DefaultBearerTokenFile,
		StateDir:           DefaultStateDir,
		ApprovalTimeoutSec: DefaultApprovalTimeout,
		MaxPending:         DefaultMaxPending,
		Discord: DiscordConfig{
			BaseURL: DefaultDiscordBaseURL,
		},
		Providers: map[string]ProviderConfig{},
	}
}

func DefaultPath() string {
	if p := strings.TrimSpace(os.Getenv("GHETC_CONFIG")); p != "" {
		return p
	}
	return DefaultConfigPath
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func Parse(data []byte) (*Config, error) {
	cfg := defaults()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("config must contain exactly one JSON object")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) Validate() error {
	c.ListenAddr = strings.TrimSpace(c.ListenAddr)
	if c.ListenAddr == "" {
		c.ListenAddr = DefaultListenAddr
	}
	if !strings.Contains(c.ListenAddr, ":") {
		return fmt.Errorf("listen_addr must be host:port or :port")
	}
	if c.BearerTokenFile == "" || !filepath.IsAbs(c.BearerTokenFile) {
		return fmt.Errorf("bearer_token_file must be an absolute path")
	}
	if c.StateDir == "" || !filepath.IsAbs(c.StateDir) {
		return fmt.Errorf("state_dir must be an absolute path")
	}
	if c.ApprovalTimeoutSec < MinApprovalTimeoutSec || c.ApprovalTimeoutSec > MaxApprovalTimeoutSec {
		return fmt.Errorf("approval_timeout_sec must be between %d and %d", MinApprovalTimeoutSec, MaxApprovalTimeoutSec)
	}
	if c.MaxPending < 1 || c.MaxPending > 256 {
		return fmt.Errorf("max_pending must be between 1 and 256")
	}
	if err := c.Discord.validate(); err != nil {
		return err
	}
	if len(c.Providers) == 0 {
		return fmt.Errorf("providers must contain at least one provider")
	}
	for name, p := range c.Providers {
		if err := forge.ValidateProviderName(name); err != nil {
			return fmt.Errorf("providers.%s: %w", name, err)
		}
		if p.Type != "github" && p.Type != "gitea" {
			return fmt.Errorf("providers.%s.type must be github or gitea", name)
		}
		if p.BaseURL == "" {
			if p.Type == "gitea" {
				return fmt.Errorf("providers.%s.base_url is required for gitea", name)
			}
			c.Providers[name] = ProviderConfig{Type: p.Type, BaseURL: "https://api.github.com", TokenFile: p.TokenFile, AllowedRepos: p.AllowedRepos}
			p = c.Providers[name]
		}
		u, err := url.Parse(p.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("providers.%s.base_url must be an http(s) URL without userinfo, query, or fragment", name)
		}
		if p.TokenFile == "" || !filepath.IsAbs(p.TokenFile) {
			return fmt.Errorf("providers.%s.token_file must be an absolute path", name)
		}
		for _, repo := range p.AllowedRepos {
			if err := forge.ValidateRepo(repo); err != nil {
				return fmt.Errorf("providers.%s.allowed_repos: %w", name, err)
			}
		}
	}
	return nil
}

func (d *DiscordConfig) validate() error {
	d.BaseURL = strings.TrimSpace(d.BaseURL)
	if d.BaseURL == "" {
		d.BaseURL = DefaultDiscordBaseURL
	}
	if !d.Enabled() {
		if d.TokenFile != "" || d.ChannelID != "" {
			return fmt.Errorf("discord.token_file and discord.channel_id must both be set or both be empty")
		}
		if len(d.AllowedUserIDs) > 0 {
			return fmt.Errorf("discord.allowed_user_ids requires discord to be enabled")
		}
		return nil
	}
	if d.TokenFile == "" || !filepath.IsAbs(d.TokenFile) {
		return fmt.Errorf("discord.token_file must be an absolute path when Discord is enabled")
	}
	if !snowflakeRE.MatchString(d.ChannelID) {
		return fmt.Errorf("discord.channel_id must be a numeric Discord channel ID")
	}
	u, err := url.Parse(d.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("discord.base_url must be an http(s) URL without userinfo, query, or fragment")
	}
	seen := make(map[string]struct{}, len(d.AllowedUserIDs))
	for _, id := range d.AllowedUserIDs {
		if !snowflakeRE.MatchString(id) {
			return fmt.Errorf("discord.allowed_user_ids contains a non-numeric ID")
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("discord.allowed_user_ids contains a duplicate ID")
		}
		seen[id] = struct{}{}
	}
	return nil
}

// ReadSecretFile reads a single secret, trimming surrounding whitespace and
// rejecting empty values or embedded control characters.
func ReadSecretFile(path, label string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", label, err)
	}
	s := strings.TrimSpace(string(data))
	if s == "" {
		return "", fmt.Errorf("%s is empty", label)
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("%s contains whitespace or control characters", label)
		}
	}
	return s, nil
}

// ReadBearerToken loads and checks the MCP bearer token.
func ReadBearerToken(path string) (string, error) {
	token, err := ReadSecretFile(path, "bearer token")
	if err != nil {
		return "", err
	}
	if len(token) < MinBearerTokenLength {
		return "", fmt.Errorf("bearer token must be at least %d characters", MinBearerTokenLength)
	}
	return token, nil
}
