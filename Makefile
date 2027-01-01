# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

# All names and URLs come from branding.yaml. Do not hard-code them here.
brand = $(shell awk '/^$(1):/{sub(/^[^:]*: */,""); sub(/ +\#.*/,""); print}' branding.yaml)

PRODUCT      := $(call brand,product_name)
DISPLAY      := $(call brand,display_name)
BINARY       := $(call brand,binary_name)
ENV_PREFIX   := $(call brand,env_prefix)
CONFIG_DIR   := $(call brand,config_dir)
RULES_URL    := $(call brand,rules_registry_url)
DOCS_URL     := $(call brand,docs_url)
CLOUD_URL    := $(call brand,cloud_url)
# CI must not call a model provider: it has to be deterministic, free and
# runnable offline. A developer's own .env in engine/ would otherwise turn
# model assist on for every scan below, because the engine reads .env from
# the working directory. Model behaviour is covered by `make eval` against
# recorded answers, and by `make eval-live` when you ask for it explicitly.
NO_MODEL     := $(ENV_PREFIX)LLM_ENABLED=false
# Tests and CI never send anything to Tomosu cloud: every command these
# targets run (the binary, go test, the scripts) sees DO_NOT_TRACK=1 (no
# learning signals or identity) and <PREFIX>SIGNALS_ON_EXIT=0 (no upload at
# the end of a scan), even though `make build` puts the cloud address in.
# They are set only for the commands make runs, never in your shell.
export DO_NOT_TRACK := 1
$(ENV_PREFIX)SIGNALS_ON_EXIT := 0
export $(ENV_PREFIX)SIGNALS_ON_EXIT
VERSION      ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT       ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)

PKG := github.com/tomosuai/tomosu/engine/internal/brand
LDFLAGS := -s -w \
  -X '$(PKG).ProductName=$(PRODUCT)' -X '$(PKG).DisplayName=$(DISPLAY)' \
  -X '$(PKG).BinaryName=$(BINARY)' -X '$(PKG).EnvPrefix=$(ENV_PREFIX)' \
  -X '$(PKG).ConfigDir=$(CONFIG_DIR)' -X '$(PKG).RulesRegistryURL=$(RULES_URL)' \
  -X '$(PKG).DocsURL=$(DOCS_URL)' -X '$(PKG).CloudURL=$(CLOUD_URL)' -X '$(PKG).Version=$(VERSION)' -X '$(PKG).Commit=$(COMMIT)' \
  -X '$(PKG).ContainerRegistry=$(call brand,container_registry)' -X '$(PKG).Org=$(call brand,org)' -X '$(PKG).Repo=$(call brand,repo)'

.PHONY: all build test vet fmt-check deps tidy-check third-party-licenses dev-keys rules-validate rules-release snapshot-signed snapshot-release rules-test rules-eval evals demo-e2e rules-pro-stage rules-pro-test check-no-pro-in-snapshot bundle-dev snapshot scan-smoke rename-test ci clean eval eval-live

all: build

deps:            ## download the modules pinned in engine/go.sum and check them
	cd engine && go mod download && go mod verify

# go.mod and go.sum are committed: after changing a dependency, run
# `cd engine && go mod tidy` and commit both. CI fails if they are not tidy.
tidy-check:
	@cd engine && go mod tidy -diff || { echo "engine/go.mod or go.sum is not tidy: run 'cd engine && go mod tidy' and commit both"; exit 1; }

# Known vulnerabilities (vuln.go.dev) in the Go standard library and the
# modules, reported when our code can reach them. Not part of `ci`: it needs
# the network and its answer changes as advisories are published, while `ci`
# is deterministic and offline. The CI workflow runs it as its own step.
# govulncheck is built with the toolchain that builds the engine (go.mod's
# toolchain line): one built with an older Go cannot load a newer standard library.
GOVULNCHECK_VERSION := v1.10.0
.PHONY: vulncheck
vulncheck:       ## govulncheck ./... in engine/ (needs network)
	cd engine && GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

# Licences of everything compiled into the binary that is not ours (Go
# modules, the C code they carry, the Go standard library), for release
# tarballs and the image. Generated, never committed.
third-party-licenses:  ## dist/THIRD_PARTY_LICENSES
	scripts/third-party-licenses.sh dist/THIRD_PARTY_LICENSES

build:           ## build bin/<binary_name>
	cd engine && go build -trimpath -ldflags "$(LDFLAGS)" -o ../bin/$(BINARY) ./cmd/engine

test:
	cd engine && go test ./...

vet:
	cd engine && go vet ./...

fmt-check:
	@out=$$(cd engine && gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

dev-keys: build  ## throwaway development signing key in .dev-keys/ (gitignored)
	./bin/$(BINARY) keys generate --out .dev-keys

rules-validate: build
	$(NO_MODEL) ./bin/$(BINARY) rules validate rules

rules-test: build
	$(NO_MODEL) ./bin/$(BINARY) rules test engine/ruletest/testdata rules

# Rule evals beyond each rule's own examples: every clean example scanned with
# every rule, every drop-in fix applied and rescanned, runtime examples checked
# against what the graph really gives (fast, part of ci).
rules-eval: build
	$(NO_MODEL) ./bin/$(BINARY) rules eval rules

# The same plus the corpus: every rule on pinned open-source repositories,
# compared with the snapshot and held to 80% labelled precision
# (bench/evals). Fetches the corpus on first use (about 2 GB, 25 repositories).
evals: build
	bench/evals/fetch.sh
	$(NO_MODEL) ./bin/$(BINARY) rules eval --corpus rules

# Production signals end to end: runs the demo services natively with
# OpenTelemetry, sends traffic for DEMO_MINUTES (default 5), and checks that
# every planted problem is found as Pre-merge + Runtime (bench/evals/demo-expected.yaml).
demo-e2e: build
	bench/evals/demo-e2e.sh

# Pro rules are NOT in this repository (it is open source): they are YAML files kept in a private repository, which
# Tomosu cloud sends to signed-in engines encrypted. There is no bundle
# to build. This target only CHECKS them (validate + run their examples) before you deploy, by staging them with the public
# catalogue (categories and runtime signals) they refer to. Nothing here ever reads a Pro rule from this repository.
#   make rules-pro-test PRO_RULES_DIR=/path/to/pro-rules
PRO_STAGE := dist/pro-src
rules-pro-stage:
	@test -n "$(PRO_RULES_DIR)" -a -d "$(PRO_RULES_DIR)" || { echo "set PRO_RULES_DIR to the private Pro rules folder (outside this repository)"; exit 1; }
	rm -rf $(PRO_STAGE) && mkdir -p $(PRO_STAGE)
	cp rules/v1/*.yaml $(PRO_STAGE)/
	cp -R $(PRO_RULES_DIR)/. $(PRO_STAGE)/

rules-pro-test: build rules-pro-stage  ## validate the private Pro rules and run their examples
	$(NO_MODEL) ./bin/$(BINARY) rules validate $(PRO_STAGE)
	$(NO_MODEL) ./bin/$(BINARY) rules test engine/ruletest/testdata $(PRO_STAGE)
	rm -rf $(PRO_STAGE)

check-no-pro-in-snapshot:  ## the open repo and binary must never carry Pro rules
	@if grep -q '"tier": "pro"' $(SNAPSHOT_DIR)/bundle.json; then echo "Pro rules found in the embedded snapshot"; exit 1; fi
	@if grep -rlE '^[[:space:]]*(- )?tier:[[:space:]]*pro[[:space:]]*$$' rules; then echo "tier: pro rules found under rules/ (they must stay out of this repository)"; exit 1; fi
	@if [ -d rules-pro ]; then echo "rules-pro/ must not exist in this repository"; exit 1; fi

bundle-dev: dev-keys rules-validate
	./bin/$(BINARY) rules bundle --channel dev --version dev-$(COMMIT) --key .dev-keys/signing.json
	./bin/$(BINARY) rules verify --pubkey .dev-keys/signing.pub.json dist/rules-dev-dev-$(COMMIT).json

SNAPSHOT_DIR := engine/internal/snapshot/data
snapshot: bundle-dev  ## embed the signed dev bundle in the binary so `scan` works with no setup
	cp dist/rules-dev-dev-$(COMMIT).json $(SNAPSHOT_DIR)/bundle.json
	cp dist/rules-dev-dev-$(COMMIT).json.sig $(SNAPSHOT_DIR)/bundle.json.sig
	cp .dev-keys/signing.pub.json $(SNAPSHOT_DIR)/trust.pub.json
	$(MAKE) build

# Release builds: the same, but the community channel signed with the release
# key (a GitHub Actions secret in CI) and checked against the committed public key.
#   make snapshot-release RELEASE_KEY=/path/to/signing.json VERSION=v0.1.0
# It runs in two halves, which the release workflow runs apart: rules-release signs the bundle
# (the only step that reads the key, in one job), and snapshot-signed embeds that same bundle in
# every binary and image, checking it against the committed public key first.
RELEASE_PUB ?= engine/internal/snapshot/release.pub.json
RELEASE_BUNDLE ?= dist/rules-community-$(VERSION).json
snapshot-release: rules-release snapshot-signed

rules-release: rules-validate  ## sign the community rules with RELEASE_KEY into RELEASE_BUNDLE (and .sig)
	@test -f "$(RELEASE_KEY)" || { echo "set RELEASE_KEY to the release signing key file (docs/development.md, Releases)"; exit 1; }
	@test -f "$(RELEASE_PUB)" || { echo "$(RELEASE_PUB) is missing (docs/development.md, Releases)"; exit 1; }
	./bin/$(BINARY) rules bundle --channel community --version $(VERSION) --key $(RELEASE_KEY) --out $(RELEASE_BUNDLE)
	./bin/$(BINARY) rules verify --pubkey $(RELEASE_PUB) $(RELEASE_BUNDLE)

snapshot-signed: build  ## embed RELEASE_BUNDLE, already signed, after checking it against RELEASE_PUB
	@test -f "$(RELEASE_PUB)" || { echo "$(RELEASE_PUB) is missing (docs/development.md, Releases)"; exit 1; }
	@test -f "$(RELEASE_BUNDLE)" && test -f "$(RELEASE_BUNDLE).sig" || { echo "$(RELEASE_BUNDLE) or its .sig is missing: run make rules-release first"; exit 1; }
	./bin/$(BINARY) rules verify --pubkey $(RELEASE_PUB) $(RELEASE_BUNDLE)
	cp $(RELEASE_BUNDLE) $(SNAPSHOT_DIR)/bundle.json
	cp $(RELEASE_BUNDLE).sig $(SNAPSHOT_DIR)/bundle.json.sig
	cp $(RELEASE_PUB) $(SNAPSHOT_DIR)/trust.pub.json
	$(MAKE) build check-no-pro-in-snapshot

# Its own data folder under dist/, so the scans never touch the operations
# log in your home folder.
scan-smoke: snapshot  ## the built binary finds the planted issues in the check examples using its embedded rules
	cd engine && $(NO_MODEL) ../bin/$(BINARY) scan ../rules/v1 --include-tests --data-dir ../dist/scan-smoke-data --exit-code > /dev/null; test $$? -eq 1
	cd engine && $(NO_MODEL) ../bin/$(BINARY) scan ../rules/v1 --include-tests --data-dir ../dist/scan-smoke-data --format sarif --out ../dist/examples.sarif

rename-test:     ## prove a rename is a one-step change
	scripts/test-rename.sh

# Model-assist benchmark with recorded answers (also part of `test`).
eval:
	cd engine && go test -count=1 -run 'TestEvalBench' -v ./cmd/engine/

# The same benchmark against your own model (.env or TOMOSU_LLM_*).
eval-live: build
	bench/llm/eval-live.sh

ci: tidy-check fmt-check vet test rules-validate rules-test rules-eval bundle-dev snapshot check-no-pro-in-snapshot scan-smoke third-party-licenses rename-test

clean:
	rm -rf bin dist $(SNAPSHOT_DIR)/bundle.json $(SNAPSHOT_DIR)/bundle.json.sig $(SNAPSHOT_DIR)/trust.pub.json
