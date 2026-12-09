// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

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
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

// S3 is an Amazon S3 or S3-compatible bucket, signed with AWS Signature
// Version 4.
type S3 struct {
	Bucket    string
	Prefix    string
	Region    string
	Endpoint  string // scheme://host[:port]; empty means AWS
	PathStyle bool   // bucket in the path, as MinIO and most compatibles want
	Client    *http.Client
	creds     credSource
	label     string
	now       func() time.Time
}

// Credentials are an access key pair and optional session token.
type Credentials struct {
	AccessKey, SecretKey, SessionToken string
	Expires                            time.Time
}

type credSource interface {
	Get(ctx context.Context) (Credentials, error)
}

type staticCreds Credentials

func (c staticCreds) Get(context.Context) (Credentials, error) { return Credentials(c), nil }

func newS3FromURL(u *url.URL, env Env) (Store, error) {
	q := u.Query()
	s := &S3{
		Bucket:    u.Host,
		Prefix:    strings.Trim(u.Path, "/"),
		Region:    first(q.Get("region"), env("AWS_REGION"), env("AWS_DEFAULT_REGION"), "us-east-1"),
		Endpoint:  strings.TrimRight(first(q.Get("endpoint"), env("AWS_ENDPOINT_URL_S3"), env("AWS_ENDPOINT_URL")), "/"),
		PathStyle: q.Get("path_style") == "true" || (q.Get("path_style") == "" && first(q.Get("endpoint"), env("AWS_ENDPOINT_URL_S3"), env("AWS_ENDPOINT_URL")) != ""),
		label:     "s3://" + u.Host + u.Path,
	}
	if s.Bucket == "" {
		return nil, errors.New("s3:// location has no bucket")
	}
	creds, err := awsCreds(env, s.Region)
	if err != nil {
		return nil, err
	}
	s.creds = creds
	return s, nil
}

func newGCSFromURL(u *url.URL, env Env) (Store, error) {
	q := u.Query()
	s := &S3{
		Bucket:    u.Host,
		Prefix:    strings.Trim(u.Path, "/"),
		Region:    "auto",
		Endpoint:  strings.TrimRight(first(q.Get("endpoint"), "https://storage.googleapis.com"), "/"),
		PathStyle: true,
		label:     "gs://" + u.Host + u.Path,
	}
	if s.Bucket == "" {
		return nil, errors.New("gs:// location has no bucket")
	}
	ak, sk := first(env("GCS_HMAC_ACCESS_ID"), env("AWS_ACCESS_KEY_ID")), first(env("GCS_HMAC_SECRET"), env("AWS_SECRET_ACCESS_KEY"))
	if ak == "" || sk == "" {
		return nil, errors.New("gs:// needs an HMAC key: set GCS_HMAC_ACCESS_ID and GCS_HMAC_SECRET")
	}
	s.creds = staticCreds{AccessKey: ak, SecretKey: sk}
	return s, nil
}

// awsCreds reads static keys from the environment, or exchanges a
// Kubernetes/CI web identity token (AWS_WEB_IDENTITY_TOKEN_FILE and
// AWS_ROLE_ARN, as IRSA and EKS Pod Identity set them) for temporary keys.
func awsCreds(env Env, region string) (credSource, error) {
	if ak, sk := env("AWS_ACCESS_KEY_ID"), env("AWS_SECRET_ACCESS_KEY"); ak != "" && sk != "" {
		return staticCreds{AccessKey: ak, SecretKey: sk, SessionToken: env("AWS_SESSION_TOKEN")}, nil
	}
	if tf, role := env("AWS_WEB_IDENTITY_TOKEN_FILE"), env("AWS_ROLE_ARN"); tf != "" && role != "" {
		return &webIdentity{tokenFile: tf, role: role, session: first(env("AWS_ROLE_SESSION_NAME"), "code-index"),
			endpoint: first(env("AWS_ENDPOINT_URL_STS"), "https://sts."+region+".amazonaws.com")}, nil
	}
	return nil, errors.New("s3:// needs credentials: set AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, or use workload identity (AWS_WEB_IDENTITY_TOKEN_FILE and AWS_ROLE_ARN)")
}

type webIdentity struct {
	tokenFile, role, session, endpoint string
	client                             *http.Client
	mu                                 sync.Mutex
	cur                                Credentials
}

func (w *webIdentity) Get(ctx context.Context) (Credentials, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cur.AccessKey != "" && time.Until(w.cur.Expires) > 5*time.Minute {
		return w.cur, nil
	}
	tok, err := os.ReadFile(w.tokenFile)
	if err != nil {
		return Credentials{}, fmt.Errorf("web identity token: %w", err)
	}
	q := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {w.role},
		"RoleSessionName": {w.session}, "WebIdentityToken": {strings.TrimSpace(string(tok))}, "DurationSeconds": {"3600"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.endpoint, strings.NewReader(q.Encode()))
	if err != nil {
		return Credentials{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := w.client
	if c == nil {
		c = safehttp.Guard(nil)
	}
	resp, err := c.Do(req)
	if err != nil {
		return Credentials{}, fmt.Errorf("web identity: %w", err)
	}
	defer resp.Body.Close()
	body, _ := readLimited(resp.Body, 1<<20)
	if resp.StatusCode != http.StatusOK {
		return Credentials{}, fmt.Errorf("%w: web identity exchange returned %d", ErrAuth, resp.StatusCode)
	}
	var out struct {
		Result struct {
			Credentials struct {
				AccessKeyId, SecretAccessKey, SessionToken string
				Expiration                                 time.Time
			}
		} `xml:"AssumeRoleWithWebIdentityResult"`
	}
	if err := xml.Unmarshal(body, &out); err != nil {
		return Credentials{}, fmt.Errorf("web identity response: %w", err)
	}
	c2 := out.Result.Credentials
	w.cur = Credentials{AccessKey: c2.AccessKeyId, SecretKey: c2.SecretAccessKey, SessionToken: c2.SessionToken, Expires: c2.Expiration}
	return w.cur, nil
}

func (s *S3) String() string { return s.label }

func (s *S3) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return safehttp.Guard(&http.Client{Timeout: 5 * time.Minute})
}

// url builds the request URL for an object key (already prefixed), or the
// bucket when key is empty.
func (s *S3) url(key string, q url.Values) *url.URL {
	u := &url.URL{Scheme: "https"}
	if s.Endpoint != "" {
		e, err := url.Parse(s.Endpoint)
		if err == nil {
			u.Scheme, u.Host = e.Scheme, e.Host
		}
	} else {
		u.Host = "s3." + s.Region + ".amazonaws.com"
	}
	path := "/"
	if s.PathStyle {
		path += s.Bucket + "/"
	} else {
		u.Host = s.Bucket + "." + u.Host
	}
	path += key
	u.Path = path
	u.RawPath = s3Escape(path)
	if q != nil {
		u.RawQuery = canonicalQuery(q)
	}
	return u
}

func (s *S3) do(ctx context.Context, method, key string, q url.Values, body []byte, hdr http.Header) (*http.Response, error) {
	creds, err := s.creds.Get(ctx)
	if err != nil {
		return nil, err
	}
	u := s.url(key, q)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(len(body))
	for k, v := range hdr {
		req.Header[k] = v
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	signV4(req, body, creds, s.Region, "s3", now().UTC())
	return s.client().Do(req)
}

func (s *S3) check(resp *http.Response, what string) error {
	if resp.StatusCode/100 == 2 {
		return nil
	}
	b, _ := readLimited(resp.Body, 64<<10)
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	_ = xml.Unmarshal(b, &e)
	switch {
	case resp.StatusCode == http.StatusNotFound && (e.Code == "" || e.Code == "NoSuchKey"):
		return ErrNotExist
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%w: %s %s: %d %s %s", ErrAuth, what, s.label, resp.StatusCode, e.Code, e.Message)
	}
	return fmt.Errorf("%s %s: HTTP %d %s %s", what, s.label, resp.StatusCode, e.Code, e.Message)
}

func (s *S3) Put(ctx context.Context, key string, data []byte, contentType string) error {
	k, err := cleanKey(key)
	if err != nil {
		return err
	}
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	resp, err := s.do(ctx, http.MethodPut, joinPrefix(s.Prefix, k), nil, data, h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return s.check(resp, "put "+k)
}

func (s *S3) Get(ctx context.Context, key string, max int64) ([]byte, error) {
	k, err := cleanKey(key)
	if err != nil {
		return nil, err
	}
	resp, err := s.do(ctx, http.MethodGet, joinPrefix(s.Prefix, k), nil, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := s.check(resp, "get "+k); err != nil {
		return nil, err
	}
	return readLimited(resp.Body, max)
}

func (s *S3) Stat(ctx context.Context, key string) (Object, error) {
	k, err := cleanKey(key)
	if err != nil {
		return Object{}, err
	}
	resp, err := s.do(ctx, http.MethodHead, joinPrefix(s.Prefix, k), nil, nil, nil)
	if err != nil {
		return Object{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Object{}, ErrNotExist
	}
	if err := s.check(resp, "stat "+k); err != nil {
		return Object{}, err
	}
	mod, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return Object{Key: k, Size: resp.ContentLength, ETag: strings.Trim(resp.Header.Get("ETag"), `"`), Modified: mod}, nil
}

func (s *S3) List(ctx context.Context, prefix string) ([]Object, error) {
	full := joinPrefix(s.Prefix, prefix)
	if prefix == "" && s.Prefix != "" {
		full = strings.Trim(s.Prefix, "/") + "/"
	}
	var out []Object
	token := ""
	for page := 0; page < 10000; page++ {
		q := url.Values{"list-type": {"2"}, "prefix": {full}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		resp, err := s.do(ctx, http.MethodGet, "", q, nil, nil)
		if err != nil {
			return nil, err
		}
		body, rerr := readLimited(resp.Body, 64<<20)
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			resp.Body = io.NopCloser(bytes.NewReader(body))
			return nil, s.check(resp, "list")
		}
		if rerr != nil {
			return nil, rerr
		}
		var r struct {
			Contents []struct {
				Key          string
				Size         int64
				ETag         string
				LastModified time.Time
			}
			IsTruncated           bool
			NextContinuationToken string
		}
		if err := xml.Unmarshal(body, &r); err != nil {
			return nil, fmt.Errorf("list %s: %w", s.label, err)
		}
		for _, c := range r.Contents {
			key := c.Key
			if s.Prefix != "" {
				key = strings.TrimPrefix(key, strings.Trim(s.Prefix, "/")+"/")
			}
			out = append(out, Object{Key: key, Size: c.Size, ETag: strings.Trim(c.ETag, `"`), Modified: c.LastModified})
		}
		if !r.IsTruncated || r.NextContinuationToken == "" {
			break
		}
		token = r.NextContinuationToken
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	k, err := cleanKey(key)
	if err != nil {
		return err
	}
	resp, err := s.do(ctx, http.MethodDelete, joinPrefix(s.Prefix, k), nil, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := s.check(resp, "delete "+k); err != nil && !errors.Is(err, ErrNotExist) {
		return err
	}
	return nil
}

// --- Signature Version 4 ---

func signV4(req *http.Request, body []byte, c Credentials, region, service string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payload)
	if c.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", c.SessionToken)
	}
	host := req.URL.Host
	req.Host = host
	names := []string{"host"}
	vals := map[string]string{"host": host}
	for k, v := range req.Header {
		lk := strings.ToLower(k)
		if lk == "authorization" || lk == "user-agent" || lk == "content-length" {
			continue
		}
		names = append(names, lk)
		vals[lk] = strings.Join(trimAll(v), ",")
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, n := range names {
		ch.WriteString(n + ":" + vals[n] + "\n")
	}
	signed := strings.Join(names, ";")
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	creq := strings.Join([]string{req.Method, path, canonicalQuery(req.URL.Query()), ch.String(), signed, payload}, "\n")
	scope := date + "/" + region + "/" + service + "/aws4_request"
	h := sha256.Sum256([]byte(creq))
	sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(h[:])
	k := hmacSHA256([]byte("AWS4"+c.SecretKey), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, sts))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

func trimAll(v []string) []string {
	out := make([]string, len(v))
	for i, s := range v {
		out[i] = strings.Join(strings.Fields(s), " ")
	}
	return out
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// canonicalQuery sorts and strictly escapes query parameters.
func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, awsEscape(k)+"="+awsEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// awsEscape is RFC 3986 escaping: everything but unreserved characters.
func awsEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// s3Escape escapes a path, keeping slashes.
func s3Escape(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = awsEscape(s)
	}
	return strings.Join(parts, "/")
}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
