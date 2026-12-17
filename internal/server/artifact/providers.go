package artifact

import (
	"regexp"
	"strings"
)

// Provider describes the editable choices for one storage provider.
type Provider struct {
	Type             string `json:"type"`
	Name             string `json:"name"`
	RegionMode       string `json:"region_mode"`
	RegionHint       string `json:"region_hint"`
	EndpointRequired bool   `json:"endpoint_required"`
	PathStyleDefault bool   `json:"path_style_default"`
	PathStyleLocked  bool   `json:"path_style_locked"`
	host             string
}

var providers = []Provider{
	{Type: "s3", Name: "AWS / Generic", RegionMode: "required", RegionHint: "us-east-1"},
	{Type: "b2", Name: "Backblaze B2", RegionMode: "required", RegionHint: "us-west-004", host: "s3.{r}.backblazeb2.com", PathStyleDefault: true},
	{Type: "us3", Name: "UCloud US3", RegionMode: "required", RegionHint: "s3-cn-bj", host: "{r}.ufileos.com", PathStyleDefault: true},
	{Type: "cos", Name: "Tencent Cloud COS", RegionMode: "required", RegionHint: "ap-nanjing", host: "cos.{r}.myqcloud.com"},
	{Type: "kodo", Name: "Qiniu Kodo", RegionMode: "required", RegionHint: "cn-east-1", host: "s3-{r}.qiniucs.com", PathStyleDefault: true},
	{Type: "r2", Name: "Cloudflare R2", RegionMode: "fixed", RegionHint: "auto", EndpointRequired: true, PathStyleDefault: true},
	{Type: "spaces", Name: "DigitalOcean Spaces", RegionMode: "required", RegionHint: "nyc1", host: "{r}.digitaloceanspaces.com", PathStyleDefault: true},
	{Type: "bos", Name: "Baidu Cloud BOS", RegionMode: "required", RegionHint: "bj", host: "s3.{r}.bcebos.com"},
	{Type: "oss", Name: "Alibaba Cloud OSS", RegionMode: "required", RegionHint: "cn-hangzhou", host: "oss-{r}.aliyuncs.com", PathStyleLocked: true},
	{Type: "minio", Name: "MinIO", RegionMode: "optional", RegionHint: "us-east-1", EndpointRequired: true, PathStyleDefault: true},
	{Type: "obs", Name: "Huawei Cloud OBS", RegionMode: "required", RegionHint: "cn-north-1", host: "obs.{r}.myhuaweicloud.com", PathStyleLocked: true},
	{Type: "tos", Name: "Volcengine TOS", RegionMode: "required", RegionHint: "cn-beijing", host: "tos-s3-{r}.volces.com", PathStyleLocked: true},
	{Type: "upyun", Name: "UpYun", RegionMode: "fixed", RegionHint: "none", host: "s3.api.upyun.com", PathStyleDefault: true},
}

// Providers returns the available services in display order.
func Providers() []Provider { return providers }

// Connection preserves the operator's overrides separately from resolved defaults.
type Connection struct {
	Type           string `json:"type"`
	Endpoint       string `json:"endpoint"`
	Region         string `json:"region"`
	ForcePathStyle *bool  `json:"force_path_style"`
	Bucket         string `json:"bucket"`
	Prefix         string `json:"prefix"`
	AccessKeyID    string `json:"access_key_id"`
}

type Effective struct {
	Endpoint       string `json:"endpoint"`
	Region         string `json:"region"`
	ForcePathStyle bool   `json:"force_path_style"`
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Resolve normalizes the input and derives the SDK settings without persisting defaults.
func (c *Connection) Resolve() (Effective, bool) {
	c.Region = strings.TrimSpace(c.Region)
	c.Prefix = strings.Trim(c.Prefix, "/")
	if strings.TrimSpace(c.Bucket) == "" || strings.TrimSpace(c.AccessKeyID) == "" {
		return Effective{}, false
	}
	for _, p := range providers {
		if p.Type != c.Type {
			continue
		}
		e := Effective{Endpoint: c.Endpoint, Region: c.Region, ForcePathStyle: p.PathStyleDefault}
		if p.RegionMode == "fixed" {
			if c.Region != "" && c.Region != p.RegionHint {
				return Effective{}, false
			}
			c.Region = ""
		}
		if e.Region == "" {
			if p.RegionMode == "required" {
				return Effective{}, false
			}
			e.Region = p.RegionHint
		}
		if e.Endpoint == "" {
			if p.EndpointRequired || !label.MatchString(e.Region) {
				return Effective{}, false
			}
			if p.host != "" {
				e.Endpoint = "https://" + strings.Replace(p.host, "{r}", e.Region, 1)
			}
		}
		if c.ForcePathStyle != nil {
			e.ForcePathStyle = *c.ForcePathStyle
		}
		if p.PathStyleLocked {
			if e.ForcePathStyle || !label.MatchString(c.Bucket) || len(c.Bucket) < 3 {
				return Effective{}, false
			}
			c.ForcePathStyle = nil
		}
		return e, true
	}
	return Effective{}, false
}

func (c Connection) Target(e Effective, secret string) Storage {
	return Storage{Endpoint: e.Endpoint, Region: e.Region, ForcePathStyle: e.ForcePathStyle, Bucket: c.Bucket, Prefix: c.Prefix, AccessKeyID: c.AccessKeyID, SecretAccessKey: secret}
}
