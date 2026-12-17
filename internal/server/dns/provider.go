// Package dns manages DNS-01 record sets and propagation checks.
package dns

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/libdns/alidns"
	"github.com/libdns/cloudflare"
	"github.com/libdns/digitalocean"
	"github.com/libdns/libdns"
	"github.com/libdns/linode"
	"github.com/libdns/namecheap"
	"github.com/libdns/namedotcom"
	"github.com/libdns/namesilo"
	"github.com/libdns/ovh"
	"github.com/libdns/route53"
	"github.com/libdns/tencentcloud"
	"github.com/libdns/vultr/v2"
)

// CredentialField describes a required field without exposing its value.
type CredentialField struct {
	Key    string `json:"key"`
	Secret bool   `json:"secret"`
}

// ProviderInfo describes the credentials accepted for a DNS provider.
type ProviderInfo struct {
	Name   string            `json:"name"`
	Fields []CredentialField `json:"fields"`
}

var providerFields = map[string][]CredentialField{
	"aliyun":       {{Key: "access_key"}, {Key: "secret", Secret: true}},
	"route53":      {{Key: "access_key"}, {Key: "secret", Secret: true}},
	"tencentcloud": {{Key: "access_key"}, {Key: "secret", Secret: true}},
	"cloudflare":   {{Key: "api_token", Secret: true}},
	"digitalocean": {{Key: "api_token", Secret: true}},
	"linode":       {{Key: "api_token", Secret: true}},
	"namesilo":     {{Key: "api_token", Secret: true}},
	"vultr":        {{Key: "api_token", Secret: true}},
	"namecheap":    {{Key: "user"}, {Key: "api_key", Secret: true}},
	"namedotcom":   {{Key: "user"}, {Key: "api_key", Secret: true}},
	"ovh": {
		{Key: "application_key"}, {Key: "application_secret", Secret: true},
		{Key: "consumer_key", Secret: true}, {Key: "endpoint"},
	},
}

// Providers returns the credential fields for supported providers in name order.
func Providers() []ProviderInfo {
	items := make([]ProviderInfo, 0, len(providerFields))
	for _, name := range slices.Sorted(maps.Keys(providerFields)) {
		items = append(items, ProviderInfo{Name: name, Fields: slices.Clone(providerFields[name])})
	}
	return items
}

// Fields returns the credential schema for one provider.
func Fields(provider string) []CredentialField {
	return slices.Clone(providerFields[provider])
}

// Account selects a provider and its credentials.
type Account struct {
	Name        string            `json:"name"`
	Provider    string            `json:"provider"`
	Credentials map[string]string `json:"credentials"`
}

// Valid checks the exact credential fields accepted by the selected provider.
func (a Account) Valid() bool {
	if strings.TrimSpace(a.Name) == "" {
		return false
	}
	fields, ok := providerFields[a.Provider]
	if !ok || len(fields) != len(a.Credentials) {
		return false
	}
	for _, field := range fields {
		if strings.TrimSpace(a.Credentials[field.Key]) == "" {
			return false
		}
	}
	return true
}

// Provider exposes only operations needed to maintain challenge values.
type Provider interface {
	libdns.RecordGetter
	libdns.RecordAppender
	libdns.RecordDeleter
}

func supportsRecordSets(p Provider) bool {
	// These setters update a single matching record or require an existing ID.
	switch p.(type) {
	case *cloudflare.Provider, *digitalocean.Provider, *namesilo.Provider, *tencentcloud.Provider, *vultr.Provider:
		return false
	}
	return true
}

// Connect creates a provider for a validated account.
func (a Account) Connect() (Provider, error) {
	c := a.Credentials
	switch a.Provider {
	case "aliyun":
		return &alidns.Provider{CredentialInfo: alidns.CredentialInfo{AccessKeyID: c["access_key"], AccessKeySecret: c["secret"]}}, nil
	case "route53":
		return &route53.Provider{AccessKeyId: c["access_key"], SecretAccessKey: c["secret"]}, nil
	case "tencentcloud":
		return &tencentcloud.Provider{SecretId: c["access_key"], SecretKey: c["secret"]}, nil
	case "namecheap":
		return &namecheap.Provider{User: c["user"], APIKey: c["api_key"]}, nil
	case "namedotcom":
		return &namedotcom.Provider{User: c["user"], Token: c["api_key"]}, nil
	case "ovh":
		return &ovh.Provider{Endpoint: c["endpoint"], ApplicationKey: c["application_key"], ApplicationSecret: c["application_secret"], ConsumerKey: c["consumer_key"]}, nil
	case "cloudflare":
		return &cloudflare.Provider{APIToken: c["api_token"]}, nil
	case "digitalocean":
		return &digitalocean.Provider{APIToken: c["api_token"]}, nil
	case "linode":
		return &linode.Provider{APIToken: c["api_token"]}, nil
	case "namesilo":
		return &namesilo.Provider{APIToken: c["api_token"]}, nil
	case "vultr":
		return &vultr.Provider{APIToken: c["api_token"]}, nil
	default:
		return nil, errors.New("unsupported DNS provider")
	}
}
