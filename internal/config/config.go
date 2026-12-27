// Package config loads the strict YAML configuration for ghetc-connector.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"

	"github.com/nananek/ghetc-connector/internal/forge"
)

const (
	DefaultConfigPath      = "/etc/ghetc-connector/config.yml"
	DefaultListenAddr      = ":8080"
	DefaultStateDir        = "/var/lib/ghetc-connector"
	DefaultDiscordBaseURL  = "https://discord.com/api/v10"
	DefaultApprovalTimeout = 600
	DefaultMaxPending      = 32
	MinApprovalTimeoutSec  = 60
	MaxApprovalTimeoutSec  = 3600
)

type Config struct {
	ListenAddr         string                    `yaml:"listen_addr"`
	PublicURL          string                    `yaml:"public_url"`
	StateDir           string                    `yaml:"state_dir"`
	ApprovalTimeoutSec int                       `yaml:"approval_timeout_sec"`
	MaxPending         int                       `yaml:"max_pending"`
	Web                WebConfig                 `yaml:"web"`
	Discord            DiscordConfig             `yaml:"discord"`
	Remote             map[string]ProviderConfig `yaml:"remote"`
}

type WebConfig struct {
	Username     string `yaml:"username"`
	PasswordHash string `yaml:"password_hash"`
}

type DiscordConfig struct {
	BaseURL        string `yaml:"host"`
	Token          string `yaml:"token"`
	ChannelID      ID     `yaml:"channel_id"`
	AllowedUserIDs []ID   `yaml:"allowed_user_ids"`
}

func (d DiscordConfig) Enabled() bool {
	return d.Token != "" || d.ChannelID != ""
}

type ProviderConfig struct {
	Name         string   `yaml:"name"`
	Type         string   `yaml:"type"`
	URL          string   `yaml:"url"`
	Token        string   `yaml:"token"`
	AllowedRepos []string `yaml:"allowed_repos"`

	// BaseURL is the provider API endpoint derived from URL.
	BaseURL string `yaml:"-"`
}

// ID accepts a string or integer YAML scalar and stores its text form.
type ID string

func (id *ID) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode || (node.Tag != "!!str" && node.Tag != "!!int") {
		return fmt.Errorf("must be a string or integer")
	}
	*id = ID(node.Value)
	return nil
}

func (id ID) String() string { return string(id) }

var idRE = regexp.MustCompile(`^[0-9]{1,25}$`)

func defaults() *Config {
	return &Config{
		ListenAddr:         DefaultListenAddr,
		StateDir:           DefaultStateDir,
		ApprovalTimeoutSec: DefaultApprovalTimeout,
		MaxPending:         DefaultMaxPending,
		Discord: DiscordConfig{
			BaseURL: DefaultDiscordBaseURL,
		},
		Remote: map[string]ProviderConfig{},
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
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("config must contain exactly one YAML document")
		}
		return nil, fmt.Errorf("invalid YAML: %w", err)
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
	publicURL, err := normalizePublicURL(c.PublicURL)
	if err != nil {
		return err
	}
	c.PublicURL = publicURL
	if c.StateDir == "" || !filepath.IsAbs(c.StateDir) {
		return fmt.Errorf("state_dir must be an absolute path")
	}
	if c.ApprovalTimeoutSec < MinApprovalTimeoutSec || c.ApprovalTimeoutSec > MaxApprovalTimeoutSec {
		return fmt.Errorf("approval_timeout_sec must be between %d and %d", MinApprovalTimeoutSec, MaxApprovalTimeoutSec)
	}
	if c.MaxPending < 1 || c.MaxPending > 256 {
		return fmt.Errorf("max_pending must be between 1 and 256")
	}
	if err := c.Web.validate(); err != nil {
		return err
	}
	if err := c.Discord.validate(); err != nil {
		return err
	}
	if len(c.Remote) == 0 {
		return fmt.Errorf("remote must contain at least one provider")
	}
	for name, p := range c.Remote {
		if err := forge.ValidateProviderName(name); err != nil {
			return fmt.Errorf("remote.%s: %w", name, err)
		}
		if p.Type != "github" && p.Type != "gitea" {
			return fmt.Errorf("remote.%s.type must be github or gitea", name)
		}
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			p.Name = name
		}
		if err := validateDisplayName(fmt.Sprintf("remote.%s.name", name), p.Name); err != nil {
			return err
		}
		token, err := normalizeToken(fmt.Sprintf("remote.%s.token", name), p.Token, 1)
		if err != nil {
			return err
		}
		p.Token = token
		p.URL = strings.TrimSpace(p.URL)
		baseURL, err := providerAPIBaseURL(name, p.Type, p.URL)
		if err != nil {
			return err
		}
		p.BaseURL = baseURL
		p.AllowedRepos = append([]string(nil), p.AllowedRepos...)
		for i, repo := range p.AllowedRepos {
			if err := forge.ValidateRepo(strings.TrimSpace(repo)); err != nil {
				return fmt.Errorf("remote.%s.allowed_repos[%d]: %w", name, i, err)
			}
			p.AllowedRepos[i] = strings.TrimSpace(repo)
		}
		c.Remote[name] = p
	}
	return nil
}

func (w *WebConfig) validate() error {
	w.Username = strings.TrimSpace(w.Username)
	if w.Username == "" || len(w.Username) > 100 {
		return fmt.Errorf("web.username must be 1 to 100 characters")
	}
	for _, r := range w.Username {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("web.username contains whitespace or control characters")
		}
	}
	w.PasswordHash = strings.TrimSpace(w.PasswordHash)
	if w.PasswordHash == "" {
		return fmt.Errorf("web.password_hash is required")
	}
	if len(w.PasswordHash) != 60 {
		return fmt.Errorf("web.password_hash must be a bcrypt hash")
	}
	if _, err := bcrypt.Cost([]byte(w.PasswordHash)); err != nil {
		return fmt.Errorf("web.password_hash must be a bcrypt hash")
	}
	return nil
}

func (d *DiscordConfig) validate() error {
	d.BaseURL = strings.TrimSpace(d.BaseURL)
	if d.BaseURL == "" {
		d.BaseURL = DefaultDiscordBaseURL
	}
	if !d.Enabled() {
		if d.Token != "" || d.ChannelID != "" {
			return fmt.Errorf("discord.token and discord.channel_id must both be set or both be empty")
		}
		if len(d.AllowedUserIDs) > 0 {
			return fmt.Errorf("discord.allowed_user_ids requires discord to be enabled")
		}
		return nil
	}
	if d.Token == "" {
		return fmt.Errorf("discord.token and discord.channel_id must both be set or both be empty")
	}
	if d.ChannelID == "" {
		return fmt.Errorf("discord.token and discord.channel_id must both be set or both be empty")
	}
	token, err := normalizeToken("discord.token", d.Token, 1)
	if err != nil {
		return err
	}
	d.Token = token
	if !idRE.MatchString(d.ChannelID.String()) {
		return fmt.Errorf("discord.channel_id must be a numeric Discord channel ID")
	}
	u, err := url.Parse(d.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("discord.host must be an http(s) URL without userinfo, query, or fragment")
	}
	seen := make(map[string]struct{}, len(d.AllowedUserIDs))
	for _, raw := range d.AllowedUserIDs {
		id := raw.String()
		if !idRE.MatchString(id) {
			return fmt.Errorf("discord.allowed_user_ids contains a non-numeric ID")
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("discord.allowed_user_ids contains a duplicate ID")
		}
		seen[id] = struct{}{}
	}
	return nil
}

func normalizePublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.Contains(raw, "#") {
		return "", fmt.Errorf("public_url must be an http(s) URL without userinfo, query, or fragment")
	}
	u.RawPath = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

func normalizeToken(field, value string, minLen int) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if len(value) < minLen {
		return "", fmt.Errorf("%s must be at least %d characters", field, minLen)
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("%s contains whitespace or control characters", field)
		}
	}
	return value, nil
}

func validateDisplayName(field, value string) error {
	if value == "" || len([]rune(value)) > 100 {
		return fmt.Errorf("%s must be 1 to 100 characters", field)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains a control character", field)
		}
	}
	return nil
}

func providerAPIBaseURL(name, kind, raw string) (string, error) {
	if raw == "" {
		if kind == "github" {
			return "https://api.github.com", nil
		}
		return "", fmt.Errorf("remote.%s.url is required for gitea", name)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("remote.%s.url must be an http(s) URL without userinfo, query, or fragment", name)
	}
	u.RawPath = ""
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		switch kind {
		case "github":
			if strings.EqualFold(u.Host, "github.com") {
				return "https://api.github.com", nil
			}
			if strings.EqualFold(u.Host, "api.github.com") {
				return u.Scheme + "://" + u.Host, nil
			}
			return u.Scheme + "://" + u.Host + "/api/v3", nil
		case "gitea":
			return u.Scheme + "://" + u.Host + "/api/v1", nil
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}
