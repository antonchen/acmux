package artifact

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type capturePut func(*http.Request) (*http.Response, error)

func (f capturePut) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderSignedRequests(t *testing.T) {
	for _, tc := range []struct {
		kind, region, endpoint, host, signing string
		path                                  bool
	}{
		{"s3", "eu-west-1", "", "s3.eu-west-1.amazonaws.com", "eu-west-1", false},
		{"b2", "us-west-004", "", "s3.us-west-004.backblazeb2.com", "us-west-004", true},
		{"us3", "s3-cn-bj", "", "s3-cn-bj.ufileos.com", "s3-cn-bj", true},
		{"cos", "ap-nanjing", "", "cos.ap-nanjing.myqcloud.com", "ap-nanjing", false},
		{"kodo", "cn-east-1", "", "s3-cn-east-1.qiniucs.com", "cn-east-1", true},
		{"r2", "", "https://account.eu.r2.cloudflarestorage.com", "account.eu.r2.cloudflarestorage.com", "auto", true},
		{"spaces", "nyc1", "", "nyc1.digitaloceanspaces.com", "nyc1", true},
		{"bos", "bj", "", "s3.bj.bcebos.com", "bj", false},
		{"oss", "cn-hangzhou", "", "oss-cn-hangzhou.aliyuncs.com", "cn-hangzhou", false},
		{"minio", "", "https://storage.example.org", "storage.example.org", "us-east-1", true},
		{"obs", "cn-north-1", "", "obs.cn-north-1.myhuaweicloud.com", "cn-north-1", false},
		{"tos", "cn-beijing", "", "tos-s3-cn-beijing.volces.com", "cn-beijing", false},
		{"upyun", "", "", "s3.api.upyun.com", "none", true},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			c := Connection{Type: tc.kind, Region: tc.region, Endpoint: tc.endpoint, Bucket: "certs", AccessKeyID: rand.Text()}
			effective, ok := c.Resolve()
			if !ok {
				t.Fatal("rejected provider input")
			}
			opts := c.Target(effective, rand.Text()).options()
			opts.HTTPClient = capturePut(func(r *http.Request) (*http.Response, error) {
				host, path := "certs."+tc.host, "/probe"
				if tc.path {
					host, path = tc.host, "/certs/probe"
				}
				if r.URL.Host != host || r.URL.Path != path || !strings.Contains(r.Header.Get("Authorization"), "/"+tc.signing+"/s3/aws4_request") {
					t.Errorf("unexpected destination or signing region for %s", r.URL)
				}
				return httptest.NewRecorder().Result(), nil
			})
			key := "probe"
			if _, err := s3.New(opts).PutObject(t.Context(), &s3.PutObjectInput{Bucket: &c.Bucket, Key: &key}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
