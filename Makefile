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

.PHONY: all build test vet fmt-check deps dev-keys rules-validate rules-test bundle-dev snapshot scan-smoke rename-test ci clean eval eval-live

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

ci: fmt-check vet test rules-validate rules-test bundle-dev snapshot scan-smoke rename-test

clean:
	rm -rf bin dist $(SNAPSHOT_DIR)/bundle.json $(SNAPSHOT_DIR)/bundle.json.sig $(SNAPSHOT_DIR)/trust.pub.json
