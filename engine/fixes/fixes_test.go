// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/python"
	"github.com/tomosuai/tomosu/engine/rules"
)

func check(t *testing.T, id string) *rules.Check {
	t.Helper()
	set, err := rules.LoadPaths("../../rules")
	if err != nil {
		t.Fatal(err)
	}
	c := set.Checks[id]
	if c == nil || c.Remediation.Fix == nil {
		t.Fatalf("%s has no fix template", id)
	}
	cp := *c
	cp.Status = rules.StatusActive
	return &cp
}

// fix indexes src, finds the first site c matches and generates its fix.
func fix(t *testing.T, c *rules.Check, src string) (*Applied, error) {
	t.Helper()
	ix := python.New()
	f, err := ix.Index("app.py", []byte(src))
	ix.Close()
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	for i := range f.Sites {
		s := &f.Sites[i]
		if c.Detect.Target != s.Kind {
			continue
		}
		if m, err := ev.Eval(context.Background(), c, rules.Facts{Site: s.Facts, Code: f.Facts}); err == nil && m.Matched {
			return Generate(context.Background(), ev, c, &f, []byte(src), s)
		}
	}
	t.Fatalf("%s does not flag:\n%s", c.ID, src)
	return nil, nil
}

func refuses(t *testing.T, err error, why string) {
	t.Helper()
	var na fixspec.NotApplicable
	if !errors.As(err, &na) || !strings.Contains(na.Reason, why) {
		t.Fatalf("want refusal %q, got %v", why, err)
	}
}

func TestTimeoutOnChainedCallGoesToTheRightCall(t *testing.T) {
	a, err := fix(t, check(t, "01.external-call-timeouts"), "import requests\n\n\ndef f(u):\n    return requests.get(u).json()\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(a.NewSource), "requests.get(u, timeout=(3.05, 10)).json()") {
		t.Fatalf("got:\n%s", a.NewSource)
	}
}

func TestTimeoutOnCallWithNoArguments(t *testing.T) {
	c := check(t, "01.external-call-timeouts")
	src := "import urllib.request\n\n\ndef f(req):\n    return urllib.request.urlopen(req)\n"
	a, err := fix(t, c, src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(a.NewSource), "urlopen(req, timeout=10)") {
		t.Fatalf("got:\n%s", a.NewSource)
	}
}

func TestTimeoutAlreadyNoneIsNotRewritten(t *testing.T) {
	_, err := fix(t, check(t, "01.external-call-timeouts"), "import requests\n\n\ndef f(u):\n    return requests.get(u, timeout=None)\n")
	refuses(t, err, "already passed")
}

func TestBackoffNeedsALoopCounter(t *testing.T) {
	src := "import requests\n\n\ndef f(u):\n    while True:\n        try:\n            requests.get(u, timeout=1)\n            break\n        except requests.ConnectionError:\n            pass\n"
	_, err := fix(t, check(t, "01.retry-backoff"), src)
	refuses(t, err, "counter")
}

func TestImportClashIsRefused(t *testing.T) {
	// `time` is bound to something else, so `import time` would shadow it.
	src := "from datetime import time\n\nimport requests\n\n\ndef f(u):\n    for attempt in range(3):\n        try:\n            return requests.get(u, timeout=1)\n        except requests.ConnectionError:\n            continue\n"
	_, err := fix(t, check(t, "01.retry-backoff"), src)
	refuses(t, err, `"time" is already imported`)
}

func TestExistingImportIsReused(t *testing.T) {
	src := "import random\nimport time\n\nimport requests\n\n\ndef f(u):\n    for attempt in range(3):\n        try:\n            return requests.get(u, timeout=1)\n        except requests.ConnectionError:\n            continue\n"
	a, err := fix(t, check(t, "01.retry-backoff"), src)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(a.NewSource), "import time") != 1 || strings.Count(string(a.NewSource), "import random") != 1 {
		t.Fatalf("imports duplicated:\n%s", a.NewSource)
	}
}

func TestIdempotencyHeadersAlreadyPassedIsRefused(t *testing.T) {
	src := "import requests\n\n\ndef f(u, body, auth):\n    for attempt in range(3):\n        try:\n            return requests.post(u, json=body, headers={'Authorization': auth}, timeout=5)\n        except requests.ConnectionError:\n            continue\n"
	_, err := fix(t, check(t, "22.retry-repeats-one-time-action"), src)
	refuses(t, err, "already passed")
}

func TestOneLineHandlerIsRefused(t *testing.T) {
	src := "import requests\n\n\ndef f(u):\n    try:\n        requests.head(u, timeout=1)\n    except Exception: pass\n"
	_, err := fix(t, check(t, "27.failure-branch-no-signal"), src)
	refuses(t, err, "one line")
}

func TestPatchAndEditsDescribeTheChange(t *testing.T) {
	src := "import logging\n\nimport requests\n\nlog = logging.getLogger(__name__)\n\n\ndef f(u):\n    try:\n        requests.post(u, timeout=1)\n    except Exception:\n        pass\n"
	a, err := fix(t, check(t, "27.failure-branch-no-signal"), src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.Fix.Patch, "+        log.exception(\"f failed; continuing without it\")") || !strings.HasPrefix(a.Fix.Patch, "--- a/app.py\n+++ b/app.py\n@@ -9,4 +9,5 @@\n") {
		t.Fatalf("patch:\n%s", a.Fix.Patch)
	}
	if len(a.Fix.Edits) != 1 || a.Fix.Edits[0].Line != 12 || a.Fix.Edits[0].Col != 1 {
		t.Fatalf("edits %+v", a.Fix.Edits)
	}
	if a.Fix.Before != "        pass" || !strings.HasPrefix(a.Fix.After, "        log.exception(") {
		t.Fatalf("before %q after %q", a.Fix.Before, a.Fix.After)
	}
}

func TestSourceThatDiffersFromTheIndexIsNotFixed(t *testing.T) {
	c := check(t, "27.failure-branch-no-signal")
	src := "import requests\n\n\ndef f(u):\n    try:\n        requests.post(u, timeout=1)\n    except Exception:\n        pass\n"
	ix := python.New()
	f, _ := ix.Index("app.py", []byte(src))
	ix.Close()
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	site := &indexer.Site{}
	for i := range f.Sites {
		if f.Sites[i].Kind == indexer.SiteExcept {
			site = &f.Sites[i]
		}
	}
	_, err := Generate(context.Background(), ev, c, &f, []byte(src+"# edited\n"), site)
	refuses(t, err, "differs from the indexed version")
}

func TestUnsafeEditsAreRejected(t *testing.T) {
	if isSubsequence([]byte("abc"), []byte("ac")) {
		t.Fatal("a deletion must not pass the additive-only check")
	}
	if !isSubsequence([]byte("abc"), []byte("aXbYc")) {
		t.Fatal("insertions must pass")
	}
	if _, err := Apply([]byte("abc"), []fixspec.Edit{{Offset: 2, Text: "x"}, {Offset: 1, Text: "y"}}); err == nil {
		t.Fatal("out-of-order edits must be rejected")
	}
}

func TestMarkerForLanguages(t *testing.T) {
	if MarkerFor("python", "x.y") != Marker("x.y") {
		t.Fatal("python marker must stay the same")
	}
	for _, l := range []string{"javascript", "typescript", "go", "rust"} {
		if m := MarkerFor(l, "x.y"); !strings.HasPrefix(m, " // ") || !strings.HasSuffix(m, ": x.y") {
			t.Fatalf("%s marker = %q", l, m)
		}
	}
}
