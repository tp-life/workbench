package objstore

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// AWS official SigV4 query-string presigned URL example ("GET Object", 86400s).
func TestPresignGetMatchesAWSExample(t *testing.T) {
	c, err := New(Config{
		Endpoint:  "https://s3.amazonaws.com",
		Bucket:    "examplebucket",
		Region:    "us-east-1",
		AccessKey: "AKIAIOSFODNN7EXAMPLE",
		SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
	})
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }
	got, err := c.PresignGet("test.txt", 86400*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	wantSig := "aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	if !strings.HasSuffix(got, "&X-Amz-Signature="+wantSig) {
		t.Fatalf("presign signature mismatch:\ngot:  %s\nwant suffix: %s", got, wantSig)
	}
}

func TestMultipartCopyAndDelimitedList(t *testing.T) {
	var seenUploadInit, seenPart1, seenPart2, seenComplete, seenAbort, seenCopy bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			seenUploadInit = true
			_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>up-123</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && q.Get("uploadId") == "up-123":
			body, _ := io.ReadAll(r.Body)
			if q.Get("partNumber") == "1" && string(body) == "hello" {
				seenPart1 = true
				w.Header().Set("ETag", `"e1"`)
			} else if q.Get("partNumber") == "2" && string(body) == "world" {
				seenPart2 = true
				w.Header().Set("ETag", `"e2"`)
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && q.Get("uploadId") == "up-123":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "<PartNumber>1</PartNumber>") && strings.Contains(string(body), "<PartNumber>2</PartNumber>") {
				seenComplete = true
			}
			_, _ = io.WriteString(w, `<CompleteMultipartUploadResult><ETag>"final-etag"</ETag></CompleteMultipartUploadResult>`)
		case r.Method == http.MethodDelete && q.Get("uploadId") == "up-abort":
			seenAbort = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.Header.Get("x-amz-copy-source") != "":
			seenCopy = r.Header.Get("x-amz-copy-source") == "/b/src/a.mp4"
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && q.Get("list-type") == "2":
			_, _ = io.WriteString(w, `<ListBucketResult>
  <IsTruncated>false</IsTruncated>
  <CommonPrefixes><Prefix>assets/2026/</Prefix></CommonPrefixes>
  <Contents>
    <Key>assets/cover.png</Key>
    <LastModified>2026-12-11T00:00:00Z</LastModified>
    <ETag>"et-cover"</ETag>
    <Size>2048</Size>
  </Contents>
</ListBucketResult>`)
		case r.Method == http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("ETag", `"stream-etag"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Endpoint: srv.URL, Bucket: "b", AccessKey: "ak", SecretKey: "sk", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	uid, err := c.CreateMultipartUpload(ctx, "video/a.mp4", "video/mp4", false)
	if err != nil || uid != "up-123" || !seenUploadInit {
		t.Fatalf("init multipart: uid=%q err=%v", uid, err)
	}
	e1, err := c.UploadPart(ctx, "video/a.mp4", uid, 1, []byte("hello"))
	if err != nil || e1 != "e1" || !seenPart1 {
		t.Fatalf("part 1: %q %v", e1, err)
	}
	e2, err := c.UploadPart(ctx, "video/a.mp4", uid, 2, []byte("world"))
	if err != nil || e2 != "e2" || !seenPart2 {
		t.Fatalf("part 2: %q %v", e2, err)
	}
	finalETag, err := c.CompleteMultipartUpload(ctx, "video/a.mp4", uid, []CompletedPart{{PartNumber: 2, ETag: e2}, {PartNumber: 1, ETag: e1}})
	if err != nil || finalETag != "final-etag" || !seenComplete {
		t.Fatalf("complete: %q %v", finalETag, err)
	}
	if err := c.AbortMultipartUpload(ctx, "video/a.mp4", "up-abort"); err != nil || !seenAbort {
		t.Fatalf("abort: %v", err)
	}
	if err := c.CopyObject(ctx, "b", "src/a.mp4", "dst/a.mp4", false); err != nil || !seenCopy {
		t.Fatalf("copy: %v", err)
	}
	streamETag, err := c.PutStream(ctx, "video/stream.bin", bytes.NewReader([]byte("abc")), 3, "application/octet-stream", false)
	if err != nil || streamETag != "stream-etag" {
		t.Fatalf("putstream: %q %v", streamETag, err)
	}
	res, err := c.ListDelimited(ctx, "assets/", "/", "", 50)
	if err != nil || len(res.Prefixes) != 1 || res.Prefixes[0] != "assets/2026/" || len(res.Objects) != 1 || res.Objects[0].Key != "assets/cover.png" {
		t.Fatalf("list delimited: %+v err=%v", res, err)
	}
	if err := c.TestConnection(ctx, true, "assets/"); err != nil {
		t.Fatalf("test connection: %v", err)
	}
}
