// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

import (
	"errors"
	"testing"
)

// The fix's own change is taken out of the code as it is now, even when
// other lines changed since; a change next to the fix is a conflict.
func TestReverseApply(t *testing.T) {
	before := "import requests\n\n\ndef charge(a):\n    r = requests.post(URL, json=a)\n    return r.json()\n"
	after := "import requests\n\n\ndef charge(a):\n    r = requests.post(URL, json=a, timeout=(3.05, 10))  # tomosu: 01.external-call-timeouts\n    return r.json()\n"
	now := "import logging\nimport requests\n\n\ndef charge(a):\n    r = requests.post(URL, json=a, timeout=(3.05, 10))  # tomosu: 01.external-call-timeouts\n    return r.json()\n\n\ndef refund(a):\n    pass\n"
	got, err := ReverseApply([]byte(before), []byte(after), []byte(now))
	if err != nil {
		t.Fatal(err)
	}
	want := "import logging\nimport requests\n\n\ndef charge(a):\n    r = requests.post(URL, json=a)\n    return r.json()\n\n\ndef refund(a):\n    pass\n"
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	// Added lines are removed.
	b2 := "def f():\n    x = 1\n    return x\n"
	a2 := "def f():\n    x = 1\n    log.info('x')  # tomosu: 27\n    return x\n"
	if got, err := ReverseApply([]byte(b2), []byte(a2), []byte(a2)); err != nil || string(got) != b2 {
		t.Errorf("added lines: %q %v", got, err)
	}
	// The line around the fix was edited since: conflict.
	edited := "import requests\n\n\ndef charge(a, b):\n    r = requests.post(URL, json=a, timeout=(3.05, 10))  # tomosu: 01.external-call-timeouts\n    return r.json()\n"
	if _, err := ReverseApply([]byte(before), []byte(after), []byte(edited)); !errors.Is(err, ErrRevertConflict) {
		t.Errorf("edited context: %v", err)
	}
}
