// Package objstore uploads objects to S3-compatible storage (AWS S3, Cloudflare R2, Tencent COS,
// Aliyun OSS, Qiniu Kodo, MinIO) with AWS Signature V4 — no SDK, just PUT / DELETE.
package objstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound is returned by Get or Head when the object does not exist (HTTP 404).
var ErrNotFound = errors.New("object not found")

// ObjectInfo describes one object in a bucket.
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
	ETag         string
}

// Config addresses one bucket.
type Config struct {
	Endpoint  string // https://cos.ap-shanghai.myqcloud.com (scheme optional, https assumed)
	Region    string // ap-shanghai, auto (R2), us-east-1 ...
	Bucket    string
	AccessKey string
	SecretKey string
	PathStyle bool // https://endpoint/bucket/key instead of https://bucket.endpoint/key
	PublicACL bool
	// PublicBase is the URL prefix objects are read from; empty = the object URL itself.
	PublicBase string
}

// Client is safe for concurrent use.
type Client struct {
	cfg  Config
	http *http.Client
	now  func() time.Time
}

func New(cfg Config) (*Client, error) {
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if cfg.Endpoint != "" && !strings.Contains(cfg.Endpoint, "://") {
		cfg.Endpoint = "https://" + cfg.Endpoint
	}
	cfg.Bucket = strings.TrimSpace(cfg.Bucket)
	cfg.Region = strings.TrimSpace(cfg.Region)
	switch {
	case cfg.Endpoint == "":
		return nil, errors.New("请填写 Endpoint")
	case cfg.Bucket == "":
		return nil, errors.New("请填写 Bucket")
	case cfg.AccessKey == "" || cfg.SecretKey == "":
		return nil, errors.New("请填写 AccessKey 和 SecretKey")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if _, err := url.Parse(cfg.Endpoint); err != nil {
		return nil, fmt.Errorf("Endpoint 无效: %w", err)
	}
	return &Client{cfg: cfg, http: &http.Client{Transport: sharedTransport}, now: time.Now}, nil
}

// escapeKey URI-encodes every path segment of an object key (S3 canonical form).
func escapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(url.PathEscape(p), "+", "%2B")
	}
	return strings.Join(parts, "/")
}

// SetHTTPClient overrides the underlying HTTP client (useful for tests or custom transports).
func (c *Client) SetHTTPClient(hc *http.Client) {
	if hc != nil {
		c.http = hc
	}
}

// bucketURL returns the bucket root URL (without trailing object key).
func (c *Client) bucketURL() string {
	u, _ := url.Parse(c.cfg.Endpoint)
	if c.cfg.PathStyle {
		return fmt.Sprintf("%s://%s/%s", u.Scheme, u.Host, c.cfg.Bucket)
	}
	return fmt.Sprintf("%s://%s.%s/", u.Scheme, c.cfg.Bucket, u.Host)
}

// ObjectURL is where the object lives on the storage endpoint.
func (c *Client) ObjectURL(key string) string {
	u, _ := url.Parse(c.cfg.Endpoint)
	if c.cfg.PathStyle {
		return fmt.Sprintf("%s://%s/%s/%s", u.Scheme, u.Host, c.cfg.Bucket, escapeKey(key))
	}
	return fmt.Sprintf("%s://%s.%s/%s", u.Scheme, c.cfg.Bucket, u.Host, escapeKey(key))
}

// PublicURL is the URL to embed in notes.
func (c *Client) PublicURL(key string) string {
	if b := strings.TrimRight(strings.TrimSpace(c.cfg.PublicBase), "/"); b != "" {
		if !strings.Contains(b, "://") {
			b = "https://" + b
		}
		return b + "/" + escapeKey(key)
	}
	return c.ObjectURL(key)
}

// Put uploads body under key (for public assets such as note images).
func (c *Client) Put(ctx context.Context, key string, body []byte, contentType string) error {
	h := http.Header{}
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	if c.cfg.PublicACL {
		h.Set("x-amz-acl", "public-read")
	}
	return c.do(ctx, http.MethodPut, key, body, h)
}

// PutPrivate uploads a private object under key without public-read ACL or public caching headers.
func (c *Client) PutPrivate(ctx context.Context, key string, body []byte, contentType string) error {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	return c.do(ctx, http.MethodPut, key, body, h)
}

// Get downloads the full body of key, returning ErrNotFound on HTTP 404.
func (c *Client) Get(ctx context.Context, key string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.ObjectURL(key), nil)
	if err != nil {
		return nil, err
	}
	c.Sign(req, nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("对象存储返回 %s: %s", resp.Status, summarizeError(msg))
	}
	return io.ReadAll(resp.Body)
}

// Head fetches metadata for key, returning ErrNotFound on HTTP 404.
func (c *Client) Head(ctx context.Context, key string) (ObjectInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.ObjectURL(key), nil)
	if err != nil {
		return ObjectInfo{}, err
	}
	c.Sign(req, nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return ObjectInfo{}, fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ObjectInfo{}, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		return ObjectInfo{}, fmt.Errorf("对象存储返回 %s", resp.Status)
	}
	info := ObjectInfo{
		Key:  key,
		ETag: strings.Trim(resp.Header.Get("ETag"), `"`),
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		info.Size, _ = strconv.ParseInt(cl, 10, 64)
	} else if resp.ContentLength >= 0 {
		info.Size = resp.ContentLength
	}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil {
			info.LastModified = t.UTC()
		}
	}
	return info, nil
}

type listBucketResult struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int64  `xml:"Size"`
	} `xml:"Contents"`
}

// List enumerates all objects matching prefix (optionally starting strictly after startAfter)
// using S3 ListObjectsV2 pagination.
func (c *Client) List(ctx context.Context, prefix, startAfter string) ([]ObjectInfo, error) {
	var out []ObjectInfo
	token := ""
	base := c.bucketURL()
	for {
		u, err := url.Parse(base)
		if err != nil {
			return nil, err
		}
		q := u.Query()
		q.Set("list-type", "2")
		if prefix != "" {
			q.Set("prefix", prefix)
		}
		if startAfter != "" && token == "" {
			q.Set("start-after", startAfter)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u.RawQuery = q.Encode()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		c.Sign(req, nil)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("连接对象存储失败: %w", err)
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("对象存储返回 %s: %s", resp.Status, summarizeError(body))
		}
		var page listBucketResult
		if err := xml.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("解析对象列表失败: %w", err)
		}
		for _, item := range page.Contents {
			lm, _ := time.Parse(time.RFC3339Nano, item.LastModified)
			if lm.IsZero() {
				lm, _ = time.Parse(time.RFC3339, item.LastModified)
			}
			out = append(out, ObjectInfo{
				Key:          item.Key,
				Size:         item.Size,
				LastModified: lm.UTC(),
				ETag:         strings.Trim(item.ETag, `"`),
			})
		}
		if !page.IsTruncated || page.NextContinuationToken == "" {
			break
		}
		token = page.NextContinuationToken
	}
	return out, nil
}

// Delete removes key. Deleting a non-existent key is treated as success (idempotent S3 behavior).
func (c *Client) Delete(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.ObjectURL(key), nil)
	if err != nil {
		return err
	}
	c.Sign(req, nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode/100 == 2 {
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Errorf("对象存储返回 %s: %s", resp.Status, summarizeError(msg))
}

func (c *Client) do(ctx context.Context, method, key string, body []byte, h http.Header) error {
	req, err := http.NewRequestWithContext(ctx, method, c.ObjectURL(key), bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	req.ContentLength = int64(len(body))
	c.Sign(req, body)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("对象存储返回 %s: %s", resp.Status, summarizeError(msg))
	}
	return nil
}

// summarizeError pulls <Code> and <Message> out of an S3 XML error.
func summarizeError(b []byte) string {
	s := string(b)
	pick := func(tag string) string {
		i := strings.Index(s, "<"+tag+">")
		j := strings.Index(s, "</"+tag+">")
		if i < 0 || j < i {
			return ""
		}
		return s[i+len(tag)+2 : j]
	}
	if code := pick("Code"); code != "" {
		if m := pick("Message"); m != "" {
			return code + " · " + m
		}
		return code
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return strings.TrimSpace(s)
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// Sign adds AWS Signature V4 headers (Authorization, x-amz-date, x-amz-content-sha256).
func (c *Client) Sign(req *http.Request, body []byte) {
	t := c.now().UTC()
	amzDate := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payload)
	host := req.URL.Host

	// Canonical headers: host plus every header we set, lowercased and sorted.
	headers := map[string]string{"host": host}
	for k, v := range req.Header {
		headers[strings.ToLower(k)] = strings.TrimSpace(strings.Join(v, ","))
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")

	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonical := strings.Join([]string{req.Method, path, canonicalQuery(req.URL.Query()), ch.String(), signed, payload}, "\n")
	scope := day + "/" + c.cfg.Region + "/s3/aws4_request"
	cs := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(cs[:])

	k := hmacSHA256([]byte("AWS4"+c.cfg.SecretKey), day)
	k = hmacSHA256(k, c.cfg.Region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", c.cfg.AccessKey, scope, signed, sig))
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := q[k]
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, url.QueryEscape(k)+"="+strings.ReplaceAll(url.QueryEscape(v), "+", "%20"))
		}
	}
	return strings.Join(parts, "&")
}
