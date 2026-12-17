// Package client manages local IP certificates and HTTP-01 challenges.
package client

import (
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"acmux/internal/protocol"
)

// Config contains client-only settings for one invocation.
type Config struct {
	Server       struct{ Endpoint, Token string }
	Poll         time.Duration `yaml:"poll_interval"`
	Timeout      time.Duration `yaml:"run_timeout"`
	HookTimeout  time.Duration `yaml:"hook_timeout"`
	Certificates []certificate
}

type certificate struct {
	Name    string
	Account string       `yaml:"ca_account"`
	IPs     []netip.Addr `yaml:"ips"`
	KeyType string       `yaml:"key_type"`
	Days    *int         `yaml:"renew_before_days"`
	Webroot string       `yaml:"http_webroot"`
	Dir     string       `yaml:"cert_dir"`
	Hooks   map[string][][]string
}

// Load validates the entire configuration before writing local material.
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := &Config{Poll: 5 * time.Second, Timeout: 20 * time.Minute, HookTimeout: 30 * time.Second}
	d := yaml.NewDecoder(f)
	d.KnownFields(true)
	if d.Decode(c) != nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid client YAML")
	}
	u, err := url.Parse(c.Server.Endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(c.Server.Token) == "" {
		return nil, errors.New("invalid server endpoint or token")
	}
	c.Server.Endpoint = strings.TrimRight(c.Server.Endpoint, "/")
	if c.Poll <= 0 || c.Timeout <= 0 || c.HookTimeout <= 0 || len(c.Certificates) == 0 {
		return nil, errors.New("invalid timing or empty certificates")
	}
	names, dirs := map[string]bool{}, map[string]bool{}
	for i := range c.Certificates {
		v := &c.Certificates[i]
		v.Dir = filepath.Clean(v.Dir)
		v.Webroot = filepath.Clean(v.Webroot)
		if v.Name == "" || names[v.Name] || dirs[v.Dir] || v.Account == "" || len(v.IPs) == 0 || !filepath.IsAbs(v.Dir) || !filepath.IsAbs(v.Webroot) {
			return nil, errors.New("invalid certificate name, account, addresses or directories")
		}
		names[v.Name] = true
		dirs[v.Dir] = true
		for _, other := range c.Certificates {
			if rel, err := filepath.Rel(other.Webroot, v.Dir); err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return nil, errors.New("cert_dir inside public webroot")
			}
		}
		if v.Days == nil {
			days := 1
			v.Days = &days
		}
		if *v.Days <= 0 {
			return nil, errors.New("invalid renew_before_days")
		}
		switch v.KeyType {
		case "":
			v.KeyType = "EC384"
		case "EC384", "EC256", "RSA2048", "RSA4096":
		default:
			return nil, errors.New("invalid key_type")
		}
		for n, addr := range v.IPs {
			if !protocol.PublicIP(addr) {
				return nil, errors.New("ips requires public addresses")
			}
			v.IPs[n] = addr.Unmap()
		}
		slices.SortFunc(v.IPs, netip.Addr.Compare)
		v.IPs = slices.Compact(v.IPs)
		for hook, commands := range v.Hooks {
			switch hook {
			case "pre_challenge", "post_challenge", "pre_install", "post_install", "on_failure":
			default:
				return nil, errors.New("unknown hook")
			}
			for _, cmd := range commands {
				if len(cmd) == 0 || cmd[0] == "" {
					return nil, errors.New("empty hook command")
				}
			}
		}
	}
	return c, nil
}
