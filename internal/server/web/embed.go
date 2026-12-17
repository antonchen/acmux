// Package web serves the embedded management console.
package web

import (
	"bytes"
	"compress/gzip"
	"embed"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed dist
var files embed.FS

// Register serves the application shell only on known page routes.
func Register(mux *http.ServeMux) error {
	for _, route := range []string{"/{$}", "/certs", "/ca-accounts", "/dns-accounts", "/publish", "/storages", "/settings"} {
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, files, "dist/index.html")
		})
	}
	assets, err := files.ReadDir("dist/assets")
	if err != nil {
		return err
	}
	for _, asset := range assets {
		name := asset.Name()
		data, err := files.ReadFile("dist/assets/" + name)
		if err != nil {
			return err
		}
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := writer.Write(data); err != nil {
			return err
		}
		if err := writer.Close(); err != nil {
			return err
		}
		// Vite includes a content hash in each asset filename.
		mux.HandleFunc("GET /assets/"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Add("Vary", "Accept-Encoding")
			body := data
			if compressed.Len() < len(data) && acceptsGzip(r.Header.Get("Accept-Encoding")) {
				w.Header().Set("Content-Encoding", "gzip")
				body = compressed.Bytes()
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
		})
	}
	return nil
}

func acceptsGzip(header string) bool {
	for encoding := range strings.SplitSeq(header, ",") {
		name, params, _ := strings.Cut(encoding, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if params == "" {
			return true
		}
		key, value, _ := strings.Cut(params, "=")
		quality, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && quality > 0 && quality <= 1
	}
	return false
}
