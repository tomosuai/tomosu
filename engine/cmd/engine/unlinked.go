// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"fmt"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// unlinkedReason says, for a runtime finding that could not be tied to code,
// exactly what is missing: no index for the service, no index for the
// release it runs, or nothing in the data pointing at a function.
func unlinkedReason(code *codestore.Store, service, version string) string {
	if code == nil {
		return "no code index folder is configured (run.index_dir)"
	}
	res := code.Resolve(service, version)
	switch {
	case res.Entry == nil:
		return res.Reason
	case res.Match == "latest" && version != "":
		return fmt.Sprintf("release %s of %s has no code index (the newest index, %s, was tried and nothing matched). Build one in CI with `%s index --version %s` for every deploy",
			version, service, short(res.Entry.Commit), brand.BinaryName, version)
	case res.Match == "latest":
		return fmt.Sprintf("%s sends no service.version, so the newest index was tried and nothing matched; set service.version to the deployed commit", service)
	default:
		return fmt.Sprintf("nothing in the production data for this signal points at a function in the index of %s (%s); add http.route or code.* attributes to the spans", service, short(res.Entry.Commit))
	}
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	if commit == "" {
		return "no commit recorded"
	}
	return commit
}
