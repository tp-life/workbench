// Package webui serves either a distribution's custom frontend fs.FS or the kernel's built-in
// Blank Host SPA (embedded under dist/), supporting pre-gzipped assets transparently.
package webui

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
)

//go:embed all:dist
var defaultDistFS embed.FS

func Handler(customFS fs.FS) http.Handler {
	if customFS != nil {
		return serveFS(customFS)
	}
	sub, err := fs.Sub(defaultDistFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	return serveFS(sub)
}

func serveFS(sub fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := strings.TrimPrefix(r.URL.Path, "/")
		if clean == "" {
			clean = "index.html"
		}
		if f, err := sub.Open(clean); err == nil {
			_ = f.Close()
			setCacheHeaders(w, clean)
			fileServer.ServeHTTP(w, r)
			return
		}
		if gz, err := fs.ReadFile(sub, clean+".gz"); err == nil {
			setCacheHeaders(w, clean)
			serveGzipped(w, r, clean, gz)
			return
		}
		indexBytes, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "Workbench frontend bundle not found.", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexBytes)
	})
}

func setCacheHeaders(w http.ResponseWriter, p string) {
	switch {
	case strings.HasPrefix(p, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case p == "index.html" || p == "sw.js" || p == "manifest.webmanifest":
		w.Header().Set("Cache-Control", "no-cache")
	}
	if strings.HasSuffix(p, ".webmanifest") {
		w.Header().Set("Content-Type", "application/manifest+json")
	}
}

func serveGzipped(w http.ResponseWriter, r *http.Request, name string, gz []byte) {
	ctype := mime.TypeByExtension(path.Ext(name))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Add("Vary", "Accept-Encoding")
	if acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(gz)))
		_, _ = w.Write(gz)
		return
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		http.Error(w, "corrupt embedded asset", http.StatusInternalServerError)
		return
	}
	_, _ = io.Copy(w, zr)
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		name, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimSpace(params), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
			return true
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		return err != nil || q > 0
	}
	return false
}
