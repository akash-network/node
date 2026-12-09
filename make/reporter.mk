AKT_REPORTER      := $(AKASH_DEVCACHE_BIN)/akt-reporter
AKT_REPORTER_PKGS := ./operator/... ./cmd/akt-reporter/...

# Set GORELEASER to pin the binary, for example $(AKASH_DEVCACHE)/tools/bin/goreleaser (CI uses v2.17.1).
GORELEASER        ?= goreleaser

.PHONY: akt-reporter
akt-reporter: $(AKASH_DEVCACHE)
	CGO_ENABLED=0 GOWORK=off $(GO_BUILD) -trimpath -o $(AKT_REPORTER) ./cmd/akt-reporter

.PHONY: test-reporter
test-reporter:
	GOWORK=off $(GO_VET) $(AKT_REPORTER_PKGS)
	GOWORK=off CGO_ENABLED=1 $(GO_TEST) -race $(AKT_REPORTER_PKGS)

# The repository's tags are prefixed (relayer/v*, reporter/v*), which GoReleaser cannot read as a version.
# REPORTER_TAG names the version of the snapshot archives and images, as GORELEASER_CURRENT_TAG does in a release.
REPORTER_TAG      ?= v0.0.0

.PHONY: reporter-snapshot
reporter-snapshot:
	GORELEASER_CURRENT_TAG=$(REPORTER_TAG) $(GORELEASER) release --snapshot --clean -f .goreleaser-reporter.yaml

# Needs the contracts/solana development setup; see contracts/solana/docs/reporter.md.
.PHONY: reporter-goldens
reporter-goldens:
	cd contracts/solana && npx tsx reporter/goldens.ts

# Service-dependent tests provision disposable dependencies and reject skipped/missing tests.
.PHONY: test-reporter-integration test-reporter-perf test-reporter-solana test-reporter-e2e
test-reporter-integration:
	python3 -B tests/e2e/reporter/kms.py

test-reporter-perf:
	bash tests/e2e/reporter/perf.sh

test-reporter-solana:
	bash contracts/solana/scripts/test-sink.sh

# Uses the existing Solana development setup; the accelerated node is a separate test binary.
test-reporter-e2e: akt-reporter
	$(MAKE) bins AKASH="$(AKASH_DEVCACHE_BIN)/akash-reporter-e2e" BUILD_TAGS="$(BUILD_TAGS) sinkdev"
	AKASH="$(AKASH_DEVCACHE_BIN)/akash-reporter-e2e" REPORTER_GO_BIN="$(AKT_REPORTER)" bash tests/e2e/reporter/stack.sh

.PHONY: reporter-e2e-setup
reporter-e2e-setup:
	bash tests/e2e/reporter/prepare.sh

# Run sequentially: the chain suites share the development toolchain and ports.
.PHONY: test-reporter-all
test-reporter-all:
	$(MAKE) test-reporter
	$(MAKE) test-reporter-integration
	$(MAKE) test-reporter-perf
	$(MAKE) test-reporter-solana
	$(MAKE) test-reporter-e2e
