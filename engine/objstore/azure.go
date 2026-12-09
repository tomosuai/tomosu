// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package objstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

// Azure is an Azure Blob Storage container, authorised with a SAS token or
// the account's shared key (AZURE_STORAGE_SAS_TOKEN or AZURE_STORAGE_KEY).
type Azure struct {
	Account   string
	Container string
	Prefix    string
	Endpoint  string // scheme://host[:port][/account]; empty means https://<account>.blob.core.windows.net
	Client    *http.Client
	key       []byte
	sas       string
	label     string
	now       func() time.Time
}

const azureVersion = "2021-08-06"

func newAzureFromURL(u *url.URL, env Env) (Store, error) {
	parts := strings.SplitN(strings.Trim(u.Path, "/"), "/", 2)
	if u.Host == "" || parts[0] == "" {
		return nil, errors.New("azblob:// location needs an account and a container: azblob://account/container/prefix")
	}
	a := &Azure{Account: u.Host, Container: parts[0], Endpoint: strings.TrimRight(u.Query().Get("endpoint"), "/"),
		label: "azblob://" + u.Host + u.Path}
	if len(parts) == 2 {
		a.Prefix = strings.Trim(parts[1], "/")
	}
	if sas := env("AZURE_STORAGE_SAS_TOKEN"); sas != "" {
		a.sas = strings.TrimPrefix(sas, "?")
	} else if k := env("AZURE_STORAGE_KEY"); k != "" {
		key, err := base64.StdEncoding.DecodeString(k)
		if err != nil {
			return nil, errors.New("AZURE_STORAGE_KEY is not base64")
		}
		a.key = key
	} else {
		return nil, errors.New("azblob:// needs credentials: set AZURE_STORAGE_SAS_TOKEN or AZURE_STORAGE_KEY")
	}
	return a, nil
}

func (a *Azure) String() string { return a.label }

func (a *Azure) client() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	return safehttp.Guard(&http.Client{Timeout: 5 * time.Minute})
}

func (a *Azure) base() string {
	if a.Endpoint != "" {
		return a.Endpoint
	}
	return "https://" + a.Account + ".blob.core.windows.net"
}

func (a *Azure) do(ctx context.Context, method, blob string, q url.Values, body []byte, hdr http.Header) (*http.Response, error) {
	u, err := url.Parse(a.base())
	if err != nil {
		return nil, err
	}
	p := strings.TrimRight(u.Path, "/") + "/" + a.Container
	if blob != "" {
		p += "/" + blob
	}
	u.Path = p
	u.RawPath = s3Escape(p)
	if q == nil {
		q = url.Values{}
	}
	raw := q.Encode()
	if a.sas != "" {
		if raw != "" {
			raw += "&"
		}
		raw += a.sas
	}
	u.RawQuery = raw
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(len(body))
	for k, v := range hdr {
		req.Header[k] = v
	}
	now := time.Now
	if a.now != nil {
		now = a.now
	}
	req.Header.Set("x-ms-date", now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", azureVersion)
	if a.key != nil {
		a.signSharedKey(req, q)
	}
	return a.client().Do(req)
}

// signSharedKey implements the Blob service Shared Key scheme.
func (a *Azure) signSharedKey(req *http.Request, q url.Values) {
	h := req.Header
	length := ""
	if req.ContentLength > 0 {
		length = strconv.FormatInt(req.ContentLength, 10)
	}
	var ms []string
	for k := range h {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-ms-") {
			ms = append(ms, lk)
		}
	}
	sort.Strings(ms)
	var canonHeaders strings.Builder
	for _, k := range ms {
		canonHeaders.WriteString(k + ":" + strings.TrimSpace(h.Get(k)) + "\n")
	}
	// The canonical resource is /<account><path>. With an emulator the path
	// itself starts with the account, so it appears twice, as Azure expects.
	res := "/" + a.Account + req.URL.EscapedPath()
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, strings.ToLower(k))
	}
	sort.Strings(keys)
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		res += "\n" + k + ":" + strings.Join(vs, ",")
	}
	sts := strings.Join([]string{
		req.Method, h.Get("Content-Encoding"), h.Get("Content-Language"), length, h.Get("Content-MD5"),
		h.Get("Content-Type"), "", h.Get("If-Modified-Since"), h.Get("If-Match"), h.Get("If-None-Match"),
		h.Get("If-Unmodified-Since"), h.Get("Range"),
	}, "\n") + "\n" + canonHeaders.String() + res
	m := hmac.New(sha256.New, a.key)
	m.Write([]byte(sts))
	h.Set("Authorization", "SharedKey "+a.Account+":"+base64.StdEncoding.EncodeToString(m.Sum(nil)))
}

func (a *Azure) check(resp *http.Response, what string) error {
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
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotExist
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%w: %s %s: %d %s", ErrAuth, what, a.label, resp.StatusCode, e.Code)
	}
	return fmt.Errorf("%s %s: HTTP %d %s", what, a.label, resp.StatusCode, e.Code)
}

func (a *Azure) Put(ctx context.Context, key string, data []byte, contentType string) error {
	k, err := cleanKey(key)
	if err != nil {
		return err
	}
	h := http.Header{"X-Ms-Blob-Type": {"BlockBlob"}}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	resp, err := a.do(ctx, http.MethodPut, joinPrefix(a.Prefix, k), nil, data, h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return a.check(resp, "put "+k)
}

func (a *Azure) Get(ctx context.Context, key string, max int64) ([]byte, error) {
	k, err := cleanKey(key)
	if err != nil {
		return nil, err
	}
	resp, err := a.do(ctx, http.MethodGet, joinPrefix(a.Prefix, k), nil, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := a.check(resp, "get "+k); err != nil {
		return nil, err
	}
	return readLimited(resp.Body, max)
}

func (a *Azure) Stat(ctx context.Context, key string) (Object, error) {
	k, err := cleanKey(key)
	if err != nil {
		return Object{}, err
	}
	resp, err := a.do(ctx, http.MethodHead, joinPrefix(a.Prefix, k), nil, nil, nil)
	if err != nil {
		return Object{}, err
	}
	defer resp.Body.Close()
	if err := a.check(resp, "stat "+k); err != nil {
		return Object{}, err
	}
	mod, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return Object{Key: k, Size: resp.ContentLength, ETag: strings.Trim(resp.Header.Get("ETag"), `"`), Modified: mod}, nil
}

func (a *Azure) List(ctx context.Context, prefix string) ([]Object, error) {
	full := joinPrefix(a.Prefix, prefix)
	if prefix == "" && a.Prefix != "" {
		full = a.Prefix + "/"
	}
	var out []Object
	marker := ""
	for page := 0; page < 10000; page++ {
		q := url.Values{"restype": {"container"}, "comp": {"list"}, "prefix": {full}}
		if marker != "" {
			q.Set("marker", marker)
		}
		resp, err := a.do(ctx, http.MethodGet, "", q, nil, nil)
		if err != nil {
			return nil, err
		}
		if err := a.check(resp, "list"); err != nil {
			resp.Body.Close()
			return nil, err
		}
		body, rerr := readLimited(resp.Body, 64<<20)
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		var r struct {
			Blobs struct {
				Blob []struct {
					Name       string
					Properties struct {
						LastModified  string `xml:"Last-Modified"`
						Etag          string `xml:"Etag"`
						ContentLength int64  `xml:"Content-Length"`
					}
				}
			}
			NextMarker string
		}
		if err := xml.Unmarshal(body, &r); err != nil {
			return nil, fmt.Errorf("list %s: %w", a.label, err)
		}
		for _, b := range r.Blobs.Blob {
			key := b.Name
			if a.Prefix != "" {
				key = strings.TrimPrefix(key, a.Prefix+"/")
			}
			mod, _ := http.ParseTime(b.Properties.LastModified)
			out = append(out, Object{Key: key, Size: b.Properties.ContentLength, ETag: strings.Trim(b.Properties.Etag, `"`), Modified: mod})
		}
		if r.NextMarker == "" {
			break
		}
		marker = r.NextMarker
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (a *Azure) Delete(ctx context.Context, key string) error {
	k, err := cleanKey(key)
	if err != nil {
		return err
	}
	resp, err := a.do(ctx, http.MethodDelete, joinPrefix(a.Prefix, k), nil, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := a.check(resp, "delete "+k); err != nil && !errors.Is(err, ErrNotExist) {
		return err
	}
	return nil
}
