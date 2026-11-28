# `make test` runs every check that CI runs, with the same commands, so
# a change that passes here passes there.

.PHONY: test
test: test-go

# The coverage gate measures on its own run, on a pinned toolchain. Go
# 1.27.0 split a basic block into one profile row for each run of code
# inside it, and repeated the block's statement count on every row. Every
# reader sums those rows, `go tool cover` included, so a block counted
# once more for each comment inside it. Go 1.27.2 and later still split
# the rows but count each block's statements once, which is what the
# floor in .testcoverage.yml is set against. Move this pin to the newest
# toolchain that counts each block once.
#
# go-test-coverage is a tool dependency in go.mod, so the gate needs
# nothing installed except the Go toolchain.
COVERAGE_TOOLCHAIN := go1.27.3

# A package with no test file writes no rows to the profile, so the gate
# does not measure it and cannot fail it. This lists such packages, and
# test-go fails on the first one.
UNTESTED_PACKAGES := go list -f '{{if not (or .TestGoFiles .XTestGoFiles)}}{{.ImportPath}}{{end}}' ./...

# The alert rules' tests run on a pinned promtool, which Prometheus
# ships only inside its release archive. The archive is checked against
# its published sha256 and unpacked into .cache/, so each machine
# downloads it once. api_rules_test.go reads PROMTOOL.
PROMTOOL_VERSION := 3.15.1
PROMTOOL_SHA256 := 6a726885328ad9efebbf36e876ce2fb6225468a71fd1e7ce3ba666d5f4d97a84
PROMTOOL_ARCHIVE := prometheus-$(PROMTOOL_VERSION).linux-amd64
PROMTOOL := .cache/$(PROMTOOL_ARCHIVE)/promtool

$(PROMTOOL):
	mkdir -p .cache
	curl -fsSL -o .cache/$(PROMTOOL_ARCHIVE).tar.gz \
		https://github.com/prometheus/prometheus/releases/download/v$(PROMTOOL_VERSION)/$(PROMTOOL_ARCHIVE).tar.gz
	echo "$(PROMTOOL_SHA256)  .cache/$(PROMTOOL_ARCHIVE).tar.gz" | sha256sum -c -
	tar -xzf .cache/$(PROMTOOL_ARCHIVE).tar.gz -C .cache $(PROMTOOL_ARCHIVE)/promtool
	rm .cache/$(PROMTOOL_ARCHIVE).tar.gz

.PHONY: test-go
test-go: $(PROMTOOL)
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	test -z "$$($(UNTESTED_PACKAGES))" || { echo 'packages with no test file:'; $(UNTESTED_PACKAGES); exit 1; }
	go vet ./...
	PROMTOOL=$(abspath $(PROMTOOL)) go test -race ./...
	GOTOOLCHAIN=$(COVERAGE_TOOLCHAIN) go test -coverprofile=coverage.out ./...
	GOTOOLCHAIN=$(COVERAGE_TOOLCHAIN) go tool go-test-coverage --config=.testcoverage.yml

# The report draws the profile that the gate measured as one HTML page.
# `test` does not depend on it, because the gate decides whether a
# change passes, and the report only shows what the tests reached.
.PHONY: coverage-report
coverage-report: coverage.out
	GOTOOLCHAIN=$(COVERAGE_TOOLCHAIN) go tool cover -html=coverage.out -o coverage.html

coverage.out:
	$(MAKE) test-go

# e2e is not part of test: it needs Docker and kubectl, and it stands
# up its own Kubernetes cluster in a container, which the coverage gate
# above does not. It runs as its own job in CI. See e2e/run.sh for what it proves.
#
# The timeout bounds the whole run from outside it: run.sh's own
# assertions each carry their own, shorter timeout, but this is the
# backstop if one of them cannot fail on its own.
.PHONY: e2e
e2e:
	timeout 10m bash e2e/run.sh
