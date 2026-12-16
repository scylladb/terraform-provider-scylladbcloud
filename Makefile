GOPATH?=$(shell go env GOPATH)
GOLANGCI_LINT_VERSION:=v2.15.0
GOLANGCI_LINT_INSTALL_SHA:=25c5369a93aacb8cccea0d46e1569ca4a194564d
GOLANGCI_LINT:=$(GOPATH)/bin/golangci-lint-$(GOLANGCI_LINT_VERSION)

build:
	CGO_ENABLED=0 go build -o terraform-provider-scylladbcloud .

fmt:
	go tool gofumpt -w -l .

generate:
	go generate ./...

lint: $(GOLANGCI_LINT)
	go tool gofumpt -l -d -e .
	$(GOLANGCI_LINT) run ./...
	go vet ./...
	terraform fmt -check -recursive -diff internal/provider/testdata

test: run?=.*
test: pkgs?=./...
test:
	go test -timeout=1m -race -run="$(value run)" $(pkgs)

# The unit tests with a coverage profile in coverage.out, for Codecov.
cover:
	go test -timeout=2m -race -covermode=atomic -coverprofile=coverage.out ./...

# gotestsum runs go test -json, so it prints each test when it ends, also when
# go test tests many packages. The GOTESTSUM_FORMAT and GOTESTSUM_JSONFILE
# environment variables set its output format and a file for all the events.
GOTESTSUM := go tool gotestsum --

# The full set, for releases. With -parallel=3 it takes about one hour, and a
# timeout stops the test binary before it can destroy its clusters. TEST_RUN
# gives the run filter to go test as data, not as shell text. The debug logs
# are off: set TF_LOG, TF_ACC_LOG and TF_LOG_PATH_MASK in the environment to
# get them, see CONTRIBUTING.md. skip is a filter for the tests to leave out.
testacc: run?=.*
testacc: skip?=
testacc: pkgs?=./...
testacc: export TEST_RUN = $(value run)
testacc: export TEST_SKIP = $(value skip)
testacc:
	TF_ACC=1 $(GOTESTSUM) -timeout=120m -parallel=3 -race -run="$$TEST_RUN" -skip="$$TEST_SKIP" $(pkgs)

# The smoke set for pull requests: the acceptance tests that do not call
# acctest.SkipIfShort. It takes about 30 minutes. The timeout leaves room
# for the destroy checks.
testacc-short: run?=.*
testacc-short: pkgs?=./...
testacc-short: export TEST_RUN = $(value run)
testacc-short:
	TF_ACC=1 $(GOTESTSUM) -short -timeout=90m -parallel=3 -race -run="$$TEST_RUN" $(pkgs)

# Deletes the clusters that acceptance runs left behind: every cluster whose
# name starts with tf-acc-test-, in the account of SCYLLADB_CLOUD_TOKEN.
sweep:
	go test -v -timeout=30m ./internal/provider/ -sweep=all

# Plans a release without building it: version, notes and checks.
# Example: make release-preview BUMP=patch SUMMARY="Maintenance release."
BUMP ?= auto
release-preview: export BUMP := $(BUMP)
release-preview: export SUMMARY := $(SUMMARY)
release-preview:
	./scripts/release-plan.sh

list-testacc:
	@find . -name '*.go' -print0 | xargs -0 grep -Eoh "func TestAcc\w*" | sed 's/func //'

# Install golangci-lint following https://golangci-lint.run/docs/welcome/install/local/.
# go tool is not recommended.
# Pin to specific commit SHA aligned with the requested version.
# The install.sh script performs checksum verification of the downloaded binary.
# The version is in the file name, so a version change installs the new binary.
# The temporary directory keeps any other golangci-lint in $(GOPATH)/bin as it is.
$(GOLANGCI_LINT):
	tmp=$$(mktemp -d) && \
	curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_LINT_INSTALL_SHA)/install.sh | sh -s -- -b $$tmp $(GOLANGCI_LINT_VERSION) && \
	mkdir -p $(dir $@) && \
	mv $$tmp/golangci-lint $@ && \
	rmdir $$tmp

.PHONY: build fmt generate lint test cover testacc testacc-short sweep release-preview list-testacc
