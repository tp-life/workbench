package objstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CompletedPart identifies one uploaded part in an S3 multipart upload.
type CompletedPart struct {
	PartNumber int
	ETag       string
}

// ListDelimitedResult is one page of a delimiter-grouped ListObjectsV2 response.
type ListDelimitedResult struct {
	Prefixes  []string
	Objects   []ObjectInfo
	NextToken string
	Truncated bool
}

// ConfigCopy returns a sanitized copy of the client config (without SecretKey).
func (c *Client) Bucket() string { return c.cfg.Bucket }

// awsEscapeURI performs AWS SigV4 URI encoding (unreserved: A-Z a-z 0-9 - _ . ~).
func awsEscapeURI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') ||
			ch == '-' || ch == '_' || ch == '.' || ch == '~' {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func canonicalQueryAWS(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		ek := awsEscapeURI(k)
		for _, v := range vs {
			parts = append(parts, ek+"="+awsEscapeURI(v))
		}
	}
	return strings.Join(parts, "&")
}

// PresignGet builds an AWS SigV4 query-string presigned GET URL for private object playback or sharing.
func (c *Client) PresignGet(key string, expires time.Duration, responseDisposition string) (string, error) {
	return c.presign(http.MethodGet, key, expires, responseDisposition)
}

// PresignPut builds an AWS SigV4 query-string presigned PUT URL.
func (c *Client) PresignPut(key string, expires time.Duration) (string, error) {
	return c.presign(http.MethodPut, key, expires, "")
}

func (c *Client) presign(method, key string, expires time.Duration, responseDisposition string) (string, error) {
	sec := int64(expires.Seconds())
	if sec < 1 {
		sec = 900
	}
	if sec > 604800 {
		sec = 604800
	}
	u, err := url.Parse(c.ObjectURL(key))
	if err != nil {
		return "", err
	}
	t := c.now().UTC()
	amzDate := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	scope := day + "/" + c.cfg.Region + "/s3/aws4_request"

	q := u.Query()
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", c.cfg.AccessKey+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.FormatInt(sec, 10))
	q.Set("X-Amz-SignedHeaders", "host")
	if responseDisposition != "" {
		q.Set("response-content-disposition", responseDisposition)
	}

	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	cq := canonicalQueryAWS(q)
	canonical := strings.Join([]string{
		method,
		path,
		cq,
		"host:" + u.Host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	cs := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(cs[:])

	k := hmacSHA256([]byte("AWS4"+c.cfg.SecretKey), day)
	k = hmacSHA256(k, c.cfg.Region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))

	u.RawQuery = cq + "&X-Amz-Signature=" + sig
	return u.String(), nil
}

// signWithPayloadHash signs req using a precomputed hex payload hash (or "UNSIGNED-PAYLOAD").
func (c *Client) signWithPayloadHash(req *http.Request, payloadHash string) {
	t := c.now().UTC()
	amzDate := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	host := req.URL.Host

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
	canonical := strings.Join([]string{
		req.Method,
		path,
		canonicalQueryAWS(req.URL.Query()),
		ch.String(),
		signed,
		payloadHash,
	}, "\n")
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

// PutStream uploads a ReadSeeker without buffering the full object in memory and returns its ETag.
func (c *Client) PutStream(ctx context.Context, key string, body io.ReadSeeker, size int64, contentType string, public bool) (string, error) {
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(h, body)
	if err != nil {
		return "", err
	}
	if size <= 0 {
		size = n
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	payloadHash := hex.EncodeToString(h.Sum(nil))

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.ObjectURL(key), body)
	if err != nil {
		return "", err
	}
	if ra, ok := body.(io.ReaderAt); ok {
		// Lets the upload start over on the direct network when the proxy fails.
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(io.NewSectionReader(ra, 0, size)), nil }
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)
	if public {
		req.Header.Set("Cache-Control", "public, max-age=31536000, immutable")
		if c.cfg.PublicACL {
			req.Header.Set("x-amz-acl", "public-read")
		}
	}
	req.ContentLength = size
	c.signWithPayloadHash(req, payloadHash)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("对象存储返回 %s: %s", resp.Status, summarizeError(msg))
	}
	return strings.Trim(resp.Header.Get("ETag"), `"`), nil
}

// GetStream fetches key as a streaming HTTP response (optional Range header). Caller must close Body.
func (c *Client) GetStream(ctx context.Context, key, rangeHeader string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.ObjectURL(key), nil)
	if err != nil {
		return nil, err
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	c.Sign(req, nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接对象存储失败: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("对象存储返回 %s: %s", resp.Status, summarizeError(msg))
	}
	return resp, nil
}

type initiateMultipartUploadResult struct {
	UploadId string `xml:"UploadId"`
}

// CreateMultipartUpload initiates an S3 multipart upload and returns the UploadId.
func (c *Client) CreateMultipartUpload(ctx context.Context, key, contentType string, public bool) (string, error) {
	u, err := url.Parse(c.ObjectURL(key))
	if err != nil {
		return "", err
	}
	u.RawQuery = "uploads="
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return "", err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)
	if public {
		req.Header.Set("Cache-Control", "public, max-age=31536000, immutable")
		if c.cfg.PublicACL {
			req.Header.Set("x-amz-acl", "public-read")
		}
	}
	c.signWithPayloadHash(req, hex.EncodeToString(sha256Empty()))
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("初始化分片上传失败 (%s): %s", resp.Status, summarizeError(body))
	}
	var out initiateMultipartUploadResult
	if err := xml.Unmarshal(body, &out); err != nil || out.UploadId == "" {
		return "", fmt.Errorf("解析分片上传 UploadId 失败: %w", err)
	}
	return out.UploadId, nil
}

// UploadPart uploads one part (1-based partNumber) and returns its ETag.
func (c *Client) UploadPart(ctx context.Context, key, uploadID string, partNumber int, data []byte) (string, error) {
	u, err := url.Parse(c.ObjectURL(key))
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("partNumber", strconv.Itoa(partNumber))
	q.Set("uploadId", uploadID)
	u.RawQuery = canonicalQueryAWS(q)

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.ContentLength = int64(len(data))
	sum := sha256.Sum256(data)
	c.signWithPayloadHash(req, hex.EncodeToString(sum[:]))
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("上传分片 %d 失败 (%s): %s", partNumber, resp.Status, summarizeError(msg))
	}
	return strings.Trim(resp.Header.Get("ETag"), `"`), nil
}

type completeMultipartXML struct {
	XMLName xml.Name           `xml:"CompleteMultipartUpload"`
	Parts   []completePartItem `xml:"Part"`
}

type completePartItem struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

type completeMultipartResult struct {
	ETag string `xml:"ETag"`
}

// CompleteMultipartUpload finalizes an S3 multipart upload and returns the object's ETag.
func (c *Client) CompleteMultipartUpload(ctx context.Context, key, uploadID string, parts []CompletedPart) (string, error) {
	sorted := append([]CompletedPart(nil), parts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].PartNumber < sorted[j].PartNumber })
	payload := completeMultipartXML{Parts: make([]completePartItem, len(sorted))}
	for i, p := range sorted {
		etag := strings.Trim(p.ETag, `"`)
		payload.Parts[i] = completePartItem{PartNumber: p.PartNumber, ETag: `"` + etag + `"`}
	}
	raw, err := xml.Marshal(payload)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(c.ObjectURL(key))
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("uploadId", uploadID)
	u.RawQuery = canonicalQueryAWS(q)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/xml")
	req.ContentLength = int64(len(raw))
	sum := sha256.Sum256(raw)
	c.signWithPayloadHash(req, hex.EncodeToString(sum[:]))

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("合并分片失败 (%s): %s", resp.Status, summarizeError(body))
	}
	var out completeMultipartResult
	_ = xml.Unmarshal(body, &out)
	return strings.Trim(out.ETag, `"`), nil
}

// AbortMultipartUpload cancels an unfinished multipart upload so storage does not retain orphan parts.
func (c *Client) AbortMultipartUpload(ctx context.Context, key, uploadID string) error {
	u, err := url.Parse(c.ObjectURL(key))
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("uploadId", uploadID)
	u.RawQuery = canonicalQueryAWS(q)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return err
	}
	c.signWithPayloadHash(req, hex.EncodeToString(sha256Empty()))
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode/100 == 2 {
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Errorf("中止分片上传失败 (%s): %s", resp.Status, summarizeError(msg))
}

// CopyObject copies an object inside the same S3 service (e.g. same bucket or same endpoint).
func (c *Client) CopyObject(ctx context.Context, srcBucket, srcKey, dstKey string, public bool) error {
	if srcBucket == "" {
		srcBucket = c.cfg.Bucket
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.ObjectURL(dstKey), nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-amz-copy-source", "/"+srcBucket+"/"+escapeKey(srcKey))
	if public && c.cfg.PublicACL {
		req.Header.Set("x-amz-acl", "public-read")
	}
	c.signWithPayloadHash(req, hex.EncodeToString(sha256Empty()))
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("对象复制失败 (%s): %s", resp.Status, summarizeError(msg))
	}
	return nil
}

type listDelimitedXML struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int64  `xml:"Size"`
	} `xml:"Contents"`
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
}

// ListDelimited lists one page of objects and virtual subdirectories under prefix.
func (c *Client) ListDelimited(ctx context.Context, prefix, delimiter, token string, maxKeys int) (ListDelimitedResult, error) {
	u, err := url.Parse(c.bucketURL())
	if err != nil {
		return ListDelimitedResult{}, err
	}
	q := u.Query()
	q.Set("list-type", "2")
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if delimiter != "" {
		q.Set("delimiter", delimiter)
	}
	if token != "" {
		q.Set("continuation-token", token)
	}
	if maxKeys > 0 {
		q.Set("max-keys", strconv.Itoa(maxKeys))
	}
	u.RawQuery = canonicalQueryAWS(q)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ListDelimitedResult{}, err
	}
	c.signWithPayloadHash(req, hex.EncodeToString(sha256Empty()))
	resp, err := c.http.Do(req)
	if err != nil {
		return ListDelimitedResult{}, fmt.Errorf("连接对象存储失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ListDelimitedResult{}, err
	}
	if resp.StatusCode/100 != 2 {
		return ListDelimitedResult{}, fmt.Errorf("对象存储返回 %s: %s", resp.Status, summarizeError(body))
	}
	var page listDelimitedXML
	if err := xml.Unmarshal(body, &page); err != nil {
		return ListDelimitedResult{}, fmt.Errorf("解析对象列表失败: %w", err)
	}
	out := ListDelimitedResult{
		NextToken: page.NextContinuationToken,
		Truncated: page.IsTruncated,
	}
	for _, cp := range page.CommonPrefixes {
		if cp.Prefix != "" {
			out.Prefixes = append(out.Prefixes, cp.Prefix)
		}
	}
	for _, item := range page.Contents {
		lm, _ := time.Parse(time.RFC3339Nano, item.LastModified)
		if lm.IsZero() {
			lm, _ = time.Parse(time.RFC3339, item.LastModified)
		}
		out.Objects = append(out.Objects, ObjectInfo{
			Key:          item.Key,
			Size:         item.Size,
			LastModified: lm.UTC(),
			ETag:         strings.Trim(item.ETag, `"`),
		})
	}
	return out, nil
}

// TestConnection verifies bucket list access, and optionally verifies write+delete access under probePrefix.
func (c *Client) TestConnection(ctx context.Context, checkWrite bool, probePrefix string) error {
	if _, err := c.ListDelimited(ctx, probePrefix, "/", "", 1); err != nil {
		return fmt.Errorf("列举对象失败: %w", err)
	}
	if !checkWrite {
		return nil
	}
	p := strings.TrimLeft(probePrefix, "/")
	if p != "" && !strings.HasSuffix(p, "/") {
		p += "/"
	}
	key := fmt.Sprintf("%s.dashbord-probe-%d", p, c.now().UnixNano())
	if err := c.PutPrivate(ctx, key, []byte("ok"), "text/plain"); err != nil {
		return fmt.Errorf("写入测试失败: %w", err)
	}
	if err := c.Delete(ctx, key); err != nil {
		return fmt.Errorf("清理测试对象失败: %w", err)
	}
	return nil
}

func sha256Empty() []byte {
	s := sha256.Sum256(nil)
	return s[:]
}
