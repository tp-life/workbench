package webui

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandlerServesGzippedFiles(t *testing.T) {
	const js = "console.log('workbench')"
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(js))
	_ = zw.Close()
	h := Handler(fstest.MapFS{
		"index.html":       {Data: []byte("<html>app</html>")},
		"assets/a-1.js.gz": {Data: gz.Bytes()},
		"assets/plain.css": {Data: []byte("a{}")},
	})
	get := func(path, accept string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct {
		accept string
		packed bool
	}{{"gzip, deflate, br", true}, {"br;q=1, gzip;q=0.5", true}, {"", false}, {"gzip;q=0, br", false}} {
		rec := get("/assets/a-1.js", tc.accept)
		body := io.Reader(rec.Body)
		if got := rec.Header().Get("Content-Encoding") == "gzip"; got != tc.packed {
			t.Fatalf("%q: gzip = %v, want %v", tc.accept, got, tc.packed)
		}
		if tc.packed {
			zr, err := gzip.NewReader(body)
			if err != nil {
				t.Fatal(err)
			}
			body = zr
		}
		if b, _ := io.ReadAll(body); rec.Code != http.StatusOK || string(b) != js {
			t.Fatalf("%q: %d %q", tc.accept, rec.Code, b)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Fatalf("content type %q", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") || rec.Header().Get("Vary") == "" {
			t.Fatalf("cache headers: %v", rec.Header())
		}
	}
	if rec := get("/assets/plain.css", "gzip"); rec.Body.String() != "a{}" || rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("plain file: %q %v", rec.Body.String(), rec.Header())
	}
	if rec := get("/notes", "gzip"); !strings.Contains(rec.Body.String(), "app") {
		t.Fatalf("spa fallback: %q", rec.Body.String())
	}
}
