# All names and URLs come from branding.yaml (CLAUDE.md §22). Do not hard-code them here.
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
VERSION      ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT       ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)

PKG := github.com/tomosuai/tomosu/engine/internal/brand
LDFLAGS := -s -w \
  -X '$(PKG).ProductName=$(PRODUCT)' -X '$(PKG).DisplayName=$(DISPLAY)' \
  -X '$(PKG).BinaryName=$(BINARY)' -X '$(PKG).EnvPrefix=$(ENV_PREFIX)' \
  -X '$(PKG).ConfigDir=$(CONFIG_DIR)' -X '$(PKG).RulesRegistryURL=$(RULES_URL)' \
  -X '$(PKG).DocsURL=$(DOCS_URL)' -X '$(PKG).CloudURL=$(CLOUD_URL)' -X '$(PKG).Version=$(VERSION)' -X '$(PKG).Commit=$(COMMIT)' \
  -X '$(PKG).ContainerRegistry=$(call brand,container_registry)' -X '$(PKG).Org=$(call brand,org)' -X '$(PKG).Repo=$(call brand,repo)'

.PHONY: all build test vet fmt-check deps dev-keys rules-validate rules-test rules-pro-stage rules-pro-test check-no-pro-in-snapshot build-pro bundle-dev snapshot scan-smoke rename-test ci clean eval eval-live

all: build

deps:            ## resolve modules and write go.sum (verified against sum.golang.org)
	cd engine && go mod tidy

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

# Pro rules are NOT in this repository (it is open source): they are the YAML files in the Tomosu cloud backend/pro-rules/rules (the
# private backend repository), which Tomosu cloud sends to signed-in engines encrypted (CLAUDE.md §23). There is no bundle
# to build. This target only CHECKS them (validate + run their examples) before you deploy, by staging them with the public
# catalogue (categories and runtime signals) they refer to. Nothing here ever reads a Pro rule from this repository.
#   make rules-pro-test PRO_RULES_DIR=/path/to/the Tomosu cloud backend/pro-rules/rules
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

# The Pro program (tomosu-pro): runs the Pro rules on the user's computer with no call to Tomosu cloud. The Pro rules are
# inside it, each encrypted under its own key; the keys come from Tomosu cloud to a signed-in Pro account (the cloud API notes).
# The pack (rules.enc, ciphertext only) is made by the private backend: `cd the Tomosu cloud backend && npm run pro:pack`.
#   make build-pro PRO_PACK=/path/to/rules.enc
# It writes pro/<binary_name>-pro_<os>_<arch> INSIDE THIS REPOSITORY (commit it), and a copy at bin/<binary_name>-pro. An engine
# built from this repository finds it by itself (next to bin/, in pro/). Other systems: run the same command on that system (the code needs a C compiler, so it cannot be cross-built).
PRO_OS   := $(shell cd engine && go env GOOS)
PRO_ARCH := $(shell cd engine && go env GOARCH)
PRO_EXT  := $(if $(filter windows,$(PRO_OS)),.exe,)
PRO_FILE := pro/$(BINARY)-pro_$(PRO_OS)_$(PRO_ARCH)$(PRO_EXT)
build-pro:
	@test -n "$(PRO_PACK)" -a -f "$(PRO_PACK)" || { echo "set PRO_PACK to the rules.enc made by the backend (npm run pro:pack)"; exit 1; }
	mkdir -p pro bin
	cp engine/cmd/tomosu-pro/pack/rules.enc engine/cmd/tomosu-pro/pack/rules.enc.keep
	cp engine/cmd/tomosu-pro/pack/prompts.enc engine/cmd/tomosu-pro/pack/prompts.enc.keep
	cp "$(PRO_PACK)" engine/cmd/tomosu-pro/pack/rules.enc
	@if [ -f "$(dir $(PRO_PACK))prompts.enc" ]; then cp "$(dir $(PRO_PACK))prompts.enc" engine/cmd/tomosu-pro/pack/prompts.enc; else echo "note: no prompts.enc next to $(PRO_PACK): the program keeps the open prompts"; fi
	cd engine && go build -trimpath -ldflags "-s -w -X main.Version=$(VERSION)" -o ../$(PRO_FILE) ./cmd/tomosu-pro; rc=$$?; \
	  mv cmd/tomosu-pro/pack/rules.enc.keep cmd/tomosu-pro/pack/rules.enc; mv cmd/tomosu-pro/pack/prompts.enc.keep cmd/tomosu-pro/pack/prompts.enc; exit $$rc
	cp $(PRO_FILE) bin/$(BINARY)-pro$(PRO_EXT)
	@echo "built $(PRO_FILE) (commit it) and bin/$(BINARY)-pro$(PRO_EXT)"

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

scan-smoke: snapshot  ## the built binary finds the planted issues in the check examples using its embedded rules
	cd engine && $(NO_MODEL) ../bin/$(BINARY) scan ../rules/v1/relpatterndetectors --include-tests --exit-code > /dev/null; test $$? -eq 1
	cd engine && $(NO_MODEL) ../bin/$(BINARY) scan ../rules/v1/relpatterndetectors --include-tests --format sarif --out ../dist/examples.sarif

rename-test:     ## prove a rename is a one-step change
	scripts/test-rename.sh

# Model-assist benchmark with recorded answers (also part of `test`).
eval:
	cd engine && go test -count=1 -run 'TestEvalBench' -v ./cmd/engine/

# The same benchmark against your own model (.env or TOMOSU_LLM_*).
eval-live: build
	bench/llm/eval-live.sh

ci: fmt-check vet test rules-validate rules-test bundle-dev snapshot check-no-pro-in-snapshot scan-smoke rename-test

clean:
	rm -rf bin dist $(SNAPSHOT_DIR)/bundle.json $(SNAPSHOT_DIR)/bundle.json.sig $(SNAPSHOT_DIR)/trust.pub.json
