package objstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// AWS documentation example "GET Object" (sig-v4-header-based-auth).
func TestSignMatchesAWSExample(t *testing.T) {
	c, err := New(Config{Endpoint: "https://s3.amazonaws.com", Bucket: "examplebucket", Region: "us-east-1",
		AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"})
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }
	req, _ := http.NewRequest(http.MethodGet, c.ObjectURL("test.txt"), nil)
	req.Header.Set("Range", "bytes=0-9")
	c.Sign(req, nil)
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestURLs(t *testing.T) {
	c, _ := New(Config{Endpoint: "cos.ap-shanghai.myqcloud.com", Bucket: "img-125", AccessKey: "a", SecretKey: "b"})
	if u := c.ObjectURL("notes/2026/a b.png"); u != "https://img-125.cos.ap-shanghai.myqcloud.com/notes/2026/a%20b.png" {
		t.Fatal(u)
	}
	c, _ = New(Config{Endpoint: "https://acc.r2.cloudflarestorage.com", Bucket: "img", AccessKey: "a", SecretKey: "b", PathStyle: true, PublicBase: "img.example.com/"})
	if u := c.ObjectURL("x.png"); u != "https://acc.r2.cloudflarestorage.com/img/x.png" {
		t.Fatal(u)
	}
	if u := c.PublicURL("x.png"); u != "https://img.example.com/x.png" {
		t.Fatal(u)
	}
}

func TestPutAgainstServer(t *testing.T) {
	var got struct{ method, path, ctype, acl, body, auth string }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.path, got.ctype, got.acl, got.body, got.auth = r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("x-amz-acl"), string(b), r.Header.Get("Authorization")
		if strings.Contains(r.URL.Path, "deny") {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		}
	}))
	defer srv.Close()
	c, _ := New(Config{Endpoint: srv.URL, Bucket: "b", AccessKey: "a", SecretKey: "s", PathStyle: true, PublicACL: true})
	if err := c.Put(context.Background(), "n/x.png", []byte("PNG"), "image/png"); err != nil {
		t.Fatal(err)
	}
	if got.method != "PUT" || got.path != "/b/n/x.png" || got.ctype != "image/png" || got.acl != "public-read" || got.body != "PNG" || !strings.Contains(got.auth, "SignedHeaders=cache-control;content-type;host;x-amz-acl;x-amz-content-sha256;x-amz-date") {
		t.Fatalf("%+v", got)
	}
	err := c.Put(context.Background(), "deny.png", []byte("x"), "image/png")
	if err == nil || !strings.Contains(err.Error(), "AccessDenied · Access Denied") {
		t.Fatalf("error should summarise S3 XML: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGetHeadListDeletePrivate(t *testing.T) {
	objects := map[string][]byte{}
	var seenACL bool
	var listCalls int

	c, err := New(Config{
		Endpoint:  "https://acc.r2.cloudflarestorage.com",
		Bucket:    "sync-priv",
		Region:    "auto",
		AccessKey: "ak",
		SecretKey: "sk",
		PathStyle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") == "" || r.Header.Get("x-amz-date") == "" {
				t.Fatalf("missing SigV4 headers on %s %s", r.Method, r.URL)
			}
			if r.Header.Get("x-amz-acl") != "" {
				seenACL = true
			}
			if r.URL.Query().Get("list-type") == "2" {
				listCalls++
				if r.URL.Query().Get("continuation-token") == "" {
					xmlBody := `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult>
  <IsTruncated>true</IsTruncated>
  <NextContinuationToken>tok-2</NextContinuationToken>
  <Contents>
    <Key>dashbord-sync/sync/notes/logs/devA/00000001.enc</Key>
    <LastModified>2026-12-01T10:00:00.000Z</LastModified>
    <ETag>"etag1"</ETag>
    <Size>128</Size>
  </Contents>
</ListBucketResult>`
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(xmlBody))}, nil
				}
				xmlBody := `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult>
  <IsTruncated>false</IsTruncated>
  <Contents>
    <Key>dashbord-sync/sync/notes/logs/devA/00000002.enc</Key>
    <LastModified>2026-12-01T10:05:00.000Z</LastModified>
    <ETag>"etag2"</ETag>
    <Size>256</Size>
  </Contents>
</ListBucketResult>`
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(xmlBody))}, nil
			}
			key := strings.TrimPrefix(r.URL.Path, "/sync-priv/")
			switch r.Method {
			case http.MethodPut:
				b, _ := io.ReadAll(r.Body)
				objects[key] = b
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			case http.MethodGet:
				b, ok := objects[key]
				if !ok {
					return &http.Response{StatusCode: 404, Status: "404 Not Found", Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}, nil
			case http.MethodHead:
				b, ok := objects[key]
				if !ok {
					return &http.Response{StatusCode: 404, Status: "404 Not Found", Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				h := http.Header{}
				h.Set("ETag", `"abc"`)
				h.Set("Last-Modified", "Tue, 01 Dec 2026 10:00:00 GMT")
				return &http.Response{StatusCode: 200, ContentLength: int64(len(b)), Header: h, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			case http.MethodDelete:
				delete(objects, key)
				return &http.Response{StatusCode: 204, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			default:
				return &http.Response{StatusCode: 405, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}
		}),
	})

	ctx := context.Background()
	if err := c.PutPrivate(ctx, "dashbord-sync/meta.json", []byte(`{"version":1}`), "application/json"); err != nil {
		t.Fatal(err)
	}
	if seenACL {
		t.Fatal("PutPrivate must never set x-amz-acl")
	}
	got, err := c.Get(ctx, "dashbord-sync/meta.json")
	if err != nil || string(got) != `{"version":1}` {
		t.Fatalf("Get: %v %q", err, string(got))
	}
	info, err := c.Head(ctx, "dashbord-sync/meta.json")
	if err != nil || info.Size != 13 || info.ETag != "abc" {
		t.Fatalf("Head: %v %+v", err, info)
	}
	if _, err := c.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	list, err := c.List(ctx, "dashbord-sync/sync/notes/logs/", "")
	if err != nil || len(list) != 2 || listCalls != 2 || list[1].Size != 256 {
		t.Fatalf("List: err=%v calls=%d items=%+v", err, listCalls, list)
	}
	if err := c.Delete(ctx, "dashbord-sync/meta.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Head(ctx, "dashbord-sync/meta.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
