// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package errcheck_test

import (
	"reflect"
	"sort"
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
	_ "github.com/tomosuai/tomosu/engine/indexer/golang"
	_ "github.com/tomosuai/tomosu/engine/indexer/javascript"
	_ "github.com/tomosuai/tomosu/engine/indexer/python"
	_ "github.com/tomosuai/tomosu/engine/indexer/rust"
)

func checks(t *testing.T, lang, path, src, fn string) []string {
	t.Helper()
	ix, err := indexer.New(lang)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	f, err := ix.Index(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteFunction && s.Facts["name"] == fn {
			var out []string
			for _, v := range s.Facts["error_checks"].([]any) {
				out = append(out, v.(string))
			}
			sort.Strings(out)
			// Every other site in the function carries the same list.
			for _, c := range f.Sites {
				if c.Kind != indexer.SiteFunction && c.Line > s.Line && c.Line <= s.EndLine {
					if got := c.Facts["fn_error_checks"]; !reflect.DeepEqual(got, s.Facts["error_checks"]) {
						t.Errorf("%s site at line %d: fn_error_checks %v, want %v", c.Kind, c.Line, got, s.Facts["error_checks"])
					}
				}
			}
			return out
		}
	}
	t.Fatalf("no function %s", fn)
	return nil
}

func want(t *testing.T, got []string, w ...string) {
	t.Helper()
	sort.Strings(w)
	if !reflect.DeepEqual(got, w) {
		t.Errorf("error_checks = %v, want %v", got, w)
	}
}

func TestPython(t *testing.T) {
	src := `
import errno
import grpc
import requests
from http import HTTPStatus
from psycopg import errors


def fetch(url):
    """Retries on 503 and 429."""
    resp = requests.get(url, timeout=5)
    if resp.status_code == 429:
        return None
    if resp.status_code in (502, 503):
        raise RuntimeError("upstream")
    if resp.status_code >= 500:
        raise RuntimeError("server")
    if resp.status_code == HTTPStatus.NOT_FOUND:
        return {}
    resp.raise_for_status()
    return resp.json()


def rpc(stub, req):
    try:
        return stub.Get(req)
    except grpc.RpcError as e:
        if e.code() == grpc.StatusCode.UNAVAILABLE:
            return None
        raise


def write(conn, row):
    try:
        conn.execute("INSERT INTO t VALUES (%s)", (row,))
    except errors.SerializationFailure:
        return False
    except ConnectionResetError:
        return False
    except OSError as e:
        if e.errno == errno.ENOSPC:
            return False
        raise


def plain(x):
    total = 500
    return x + total
`
	want(t, checks(t, "python", "svc/app.py", src, "fetch"), "http:429", "http:502", "http:503", "http:5xx", "http:404", "http:raise_for_status")
	want(t, checks(t, "python", "svc/app.py", src, "rpc"), "grpc:UNAVAILABLE", "type:RpcError")
	want(t, checks(t, "python", "svc/app.py", src, "write"), "sqlstate:40001", "type:SerializationFailure",
		"errno:ECONNRESET", "type:ConnectionResetError", "errno:ENOSPC", "type:OSError")
	want(t, checks(t, "python", "svc/app.py", src, "plain"))
}

func TestJavaScript(t *testing.T) {
	src := `
import OpenAI from "openai";

export async function call(client, body) {
  try {
    const res = await fetch("https://api.example.invalid", { method: "POST", body });
    switch (res.status) {
      case 429:
      case 503:
        return null;
    }
    if (res.status === 404) return {};
    return await res.json();
  } catch (err) {
    if (err instanceof OpenAI.RateLimitError) return null;
    if (err.code === "ECONNRESET") return null;
    throw err;
  }
}
`
	want(t, checks(t, "javascript", "src/call.js", src, "call"), "http:429", "http:503", "http:404", "type:RateLimitError", "errno:ECONNRESET")
}

func TestGo(t *testing.T) {
	src := `package svc

import (
	"errors"
	"net/http"
	"syscall"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func Get(c *http.Client, url string) error {
	resp, err := c.Get(url)
	if errors.Is(err, syscall.ECONNRESET) {
		return nil
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusTooManyRequests, 503:
		return errors.New("busy")
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	return nil
}

func Call(err error) bool {
	return status.Code(err) == codes.Unavailable || errors.Is(err, ErrNotFound)
}

var ErrNotFound = errors.New("not found")
`
	want(t, checks(t, "go", "svc/get.go", src, "Get"), "errno:ECONNRESET", "http:429", "http:503", "http:404")
	want(t, checks(t, "go", "svc/get.go", src, "Call"), "grpc:UNAVAILABLE", "type:ErrNotFound")
}

func TestRust(t *testing.T) {
	src := `
use reqwest::StatusCode;
use std::io::ErrorKind;

async fn get(client: &reqwest::Client, url: &str) -> Option<String> {
    let resp = client.get(url).send().await.ok()?;
    match resp.status() {
        StatusCode::TOO_MANY_REQUESTS => return None,
        s if s.as_u16() == 503 => return None,
        _ => {}
    }
    resp.text().await.ok()
}

fn read(path: &str) -> std::io::Result<String> {
    match std::fs::read_to_string(path) {
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(String::new()),
        other => other,
    }
}
`
	want(t, checks(t, "rust", "src/lib.rs", src, "get"), "http:429", "http:503")
	want(t, checks(t, "rust", "src/lib.rs", src, "read"), "errno:ENOENT")
}

func TestRetryPoliciesAndStatusClasses(t *testing.T) {
	py := `
from tenacity import retry, retry_if_exception_type
from psycopg import errors


@retry(retry=retry_if_exception_type(errors.SerializationFailure))
def transfer(conn):
    conn.execute("UPDATE accounts SET balance = balance - 1")
`
	want(t, checks(t, "python", "svc/tx.py", py, "transfer"), "sqlstate:40001", "type:SerializationFailure")
	rs := `
async fn get(client: &reqwest::Client, url: &str) -> bool {
    let resp = client.get(url).send().await.unwrap();
    resp.status().is_success() || resp.status().is_server_error()
}
`
	want(t, checks(t, "rust", "src/get.rs", rs, "get"), "http:2xx", "http:5xx")
}

func TestFileLevelUnion(t *testing.T) {
	ix, _ := indexer.New("python")
	defer ix.Close()
	f, err := ix.Index("a.py", []byte("def a(r):\n    return r.status_code == 404\n\n\ndef b(e):\n    return isinstance(e, TimeoutError)\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := f.Facts["error_checks"].([]any)
	if len(got) != 3 || got[0] != "errno:ETIMEDOUT" || got[1] != "http:404" || got[2] != "type:TimeoutError" {
		t.Fatalf("file error_checks %v", got)
	}
}

// A Redis reply is told apart by its message's first word, so a prefix or
// substring check names it, in every language; other text names nothing.
func TestMessageChecks(t *testing.T) {
	js := `
export async function add(c, k) {
  try { await c.incr(k); } catch (err) {
    if (String(err.message).startsWith("TRYAGAIN")) return;
    if (err.message.includes("CLUSTERDOWN")) return;
    if (err.message.includes("not found")) return;
    throw err;
  }
}
`
	want(t, checks(t, "javascript", "a.js", js, "add"), "redis:TRYAGAIN", "redis:CLUSTERDOWN")
	py := `
def add(c, k):
    try:
        c.incr(k)
    except Exception as e:
        if str(e).startswith("MOVED"):
            return
        raise
`
	want(t, checks(t, "python", "a.py", py, "add"), "redis:MOVED", "type:Exception")
	goSrc := `package x

import "strings"

func Add(err error) bool {
	return strings.HasPrefix(err.Error(), "TRYAGAIN")
}
`
	want(t, checks(t, "go", "a.go", goSrc, "Add"), "redis:TRYAGAIN")
}
