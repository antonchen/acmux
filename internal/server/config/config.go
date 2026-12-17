// Package config loads the server's startup configuration.
package config

import (
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

//go:embed defaults.yaml
var defaults []byte

// Webhook configures the alert endpoint and optional JSON object.
type Webhook struct {
	URL  string
	Body map[string]any
}

// Config holds one immutable server configuration.
type Config struct {
	Listen         string
	Database       string
	LocalStorage   string `koanf:"local_storage"`
	APIToken       string `koanf:"api_token"`
	ClientToken    string `koanf:"client_token"`
	Webhook        Webhook
	IPOrderTimeout time.Duration `koanf:"ip_order_timeout"`
	Directories    map[string]string
	DomainProfiles map[string]string `koanf:"domain_profiles"`
	IPProfiles     map[string]string `koanf:"ip_profiles"`
	Scheduler      struct {
		DailyInterval    time.Duration `koanf:"daily_interval"`
		RetryJitter      time.Duration `koanf:"retry_jitter"`
		MaxAttempts      int           `koanf:"max_attempts"`
		PerCAConcurrency int           `koanf:"per_ca_concurrency"`
	}
	Renewal struct {
		BeforeDays int `koanf:"before_days"`
		ForceDays  int `koanf:"force_days"`
	}
	DNS struct {
		PropagationDelay time.Duration `koanf:"propagation_delay"`
		PollInterval     time.Duration `koanf:"poll_interval"`
		Timeout          time.Duration
		Resolvers        []string
	}
	Archive struct {
		Encryption string
		Password   string
	}
}

var overrides = map[string]string{
	"ACMUX_LISTEN":                       "listen",
	"ACMUX_DATABASE":                     "database",
	"ACMUX_API_TOKEN":                    "api_token",
	"ACMUX_CLIENT_TOKEN":                 "client_token",
	"ACMUX_IP_ORDER_TIMEOUT":             "ip_order_timeout",
	"ACMUX_ARCHIVE_ENCRYPTION":           "archive.encryption",
	"ACMUX_ARCHIVE_PASSWORD":             "archive.password",
	"ACMUX_SCHEDULER_DAILY_INTERVAL":     "scheduler.daily_interval",
	"ACMUX_SCHEDULER_RETRY_JITTER":       "scheduler.retry_jitter",
	"ACMUX_SCHEDULER_MAX_ATTEMPTS":       "scheduler.max_attempts",
	"ACMUX_SCHEDULER_PER_CA_CONCURRENCY": "scheduler.per_ca_concurrency",
	"ACMUX_RENEWAL_BEFORE_DAYS":          "renewal.before_days",
	"ACMUX_RENEWAL_FORCE_DAYS":           "renewal.force_days",
	"ACMUX_DNS_TIMEOUT":                  "dns.timeout",
}

// Load applies environment overrides after reading the selected YAML file.
func Load(path, dataDir string) (*Config, error) {
	k := koanf.New(".")
	values, err := yaml.Parser().Unmarshal(defaults)
	if err != nil {
		return nil, fmt.Errorf("parse defaults: %w", err)
	}
	for key, value := range values {
		if err := k.Set(key, value); err != nil {
			return nil, fmt.Errorf("set default %s: %w", key, err)
		}
	}
	if err := k.Set("database", filepath.Join(dataDir, "acmux.db")); err != nil {
		return nil, err
	}
	if err := k.Set("local_storage", filepath.Join(dataDir, "certs")); err != nil {
		return nil, err
	}
	if err := k.Load(file.Provider(path), yaml.Parser()); err != nil {
		return nil, errors.New("cannot read configuration or parse YAML")
	}
	var invalid error
	opts := env.Opt{Prefix: "ACMUX_", TransformFunc: func(name, value string) (string, any) {
		if name == "ACMUX_CONFIG" {
			return "", nil
		}
		key, ok := overrides[name]
		if !ok || value == "" {
			invalid = fmt.Errorf("unknown or empty environment variable %s", name)
			return "", nil
		}
		switch key {
		case "scheduler.max_attempts", "scheduler.per_ca_concurrency", "renewal.before_days", "renewal.force_days":
			n, err := strconv.Atoi(value)
			if err != nil {
				invalid = fmt.Errorf("%s requires an integer", name)
			}
			return key, n
		}
		return key, value
	}}
	if err := k.Load(env.Provider(".", opts), nil); err != nil {
		return nil, errors.New("cannot load environment")
	}
	if invalid != nil {
		return nil, invalid
	}
	// The JSON payload can contain empty strings, nulls and arbitrary field names.
	var body map[string]any
	if k.Exists("webhook.body") {
		var ok bool
		body, ok = k.Get("webhook.body").(map[string]any)
		if !ok {
			return nil, errors.New("webhook.body must be an object")
		}
		k.Delete("webhook.body")
	}
	for key, value := range k.All() {
		if value == nil || value == "" {
			return nil, fmt.Errorf("empty configuration field %s", key)
		}
		switch key {
		case "ip_order_timeout", "scheduler.daily_interval", "scheduler.retry_jitter", "dns.propagation_delay", "dns.poll_interval", "dns.timeout":
			if _, ok := value.(string); !ok {
				return nil, fmt.Errorf("%s requires a duration with units", key)
			}
		}
	}
	var c Config
	decoder := &mapstructure.DecoderConfig{ErrorUnused: true, DecodeHook: mapstructure.StringToTimeDurationHookFunc()}
	if err := k.UnmarshalWithConf("", &c, koanf.UnmarshalConf{DecoderConfig: decoder}); err != nil {
		return nil, errors.New("unknown configuration field or invalid type")
	}
	c.Webhook.Body = body
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

var safeName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]*$")

// ValidName reports whether name is a safe certificate or CA path component.
func ValidName(name string) bool { return safeName.MatchString(name) }

// ValidHTTPSURL reports whether raw is an HTTPS URL without user info or a fragment.
func ValidHTTPSURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func (c *Config) validate() error {
	if (c.Webhook.URL != "" || c.Webhook.Body != nil) && !ValidHTTPSURL(c.Webhook.URL) {
		return errors.New("webhook.url requires HTTPS")
	}
	if strings.TrimSpace(c.APIToken) == "" || c.APIToken == c.ClientToken || strings.TrimSpace(c.ClientToken) != c.ClientToken || strings.TrimSpace(c.APIToken) != c.APIToken {
		return errors.New("invalid api_token or client_token")
	}
	if _, err := net.ResolveTCPAddr("tcp", c.Listen); err != nil {
		return errors.New("invalid listen address")
	}
	if c.Database == "" || c.LocalStorage == "" {
		return errors.New("database and local_storage are required")
	}
	if c.Renewal.ForceDays <= 0 || c.Renewal.BeforeDays <= c.Renewal.ForceDays {
		return errors.New("invalid renewal window")
	}
	s := c.Scheduler
	if s.DailyInterval < time.Second || s.RetryJitter < 0 || s.RetryJitter >= s.DailyInterval || s.MaxAttempts < 1 || s.PerCAConcurrency < 1 {
		return errors.New("invalid scheduler settings")
	}
	if c.IPOrderTimeout <= 0 || c.DNS.PropagationDelay < 0 || c.DNS.PollInterval <= 0 || c.DNS.Timeout <= 0 || len(c.DNS.Resolvers) == 0 {
		return errors.New("invalid ip_order_timeout or dns settings")
	}
	for _, r := range c.DNS.Resolvers {
		if _, err := net.ResolveUDPAddr("udp", r); err != nil {
			return errors.New("invalid dns.resolvers address")
		}
	}
	for name, raw := range c.Directories {
		if !ValidName(name) || !ValidHTTPSURL(raw) {
			return errors.New("invalid directories name or HTTPS URL")
		}
		u, err := url.Parse(raw)
		if err != nil {
			return errors.New("invalid directory URL")
		}
		u.Host = strings.TrimSuffix(strings.ToLower(u.Host), ":443")
		if u.Path == "" {
			u.Path = "/"
		}
		c.Directories[name] = u.String()
	}
	for _, profiles := range []map[string]string{c.DomainProfiles, c.IPProfiles} {
		for name := range profiles {
			if c.Directories[name] == "" {
				return errors.New("unknown profile directory")
			}
		}
	}
	if c.Archive.Encryption != "openssl" && c.Archive.Encryption != "age" {
		return errors.New("invalid archive.encryption")
	}
	if strings.ContainsAny(c.Archive.Password, "\r\n") {
		return errors.New("archive.password must be a single line")
	}
	return nil
}

// RequireArchive checks whether the validated configuration provides an archive password for remote storage.
func (c *Config) RequireArchive() error {
	if c.Archive.Password == "" {
		return errors.New("archive.password required for remote storage")
	}
	return nil
}
