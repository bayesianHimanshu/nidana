# Run "make check" before every commit. CI runs the same target.

# Tool versions. Each version is installed into its own folder under bin/,
# so changing a version here installs the new one on the next run.
GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION   := v1.11.0

GOLANGCI_LINT := bin/golangci-lint-$(GOLANGCI_LINT_VERSION)/golangci-lint
GOVULNCHECK   := bin/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck

.PHONY: check fmt vet lint test vuln build dev tools clean

check: fmt vet lint test vuln build

# Report badly formatted files and fail. Never rewrite them.
fmt:
	@files=$$(gofmt -l .); \
	if [ -n "$$files" ]; then \
		echo "These files are not gofmt-formatted (fix with: gofmt -w <file>):"; \
		echo "$$files"; \
		exit 1; \
	fi

vet:
	go vet ./...

lint: $(GOLANGCI_LINT)
	$(GOLANGCI_LINT) run ./...

test:
	go test -race ./...

vuln: $(GOVULNCHECK)
	$(GOVULNCHECK) ./...

build:
	go build ./...

# Start fakesnow and both collectors on this machine. Ctrl+C stops them all.
dev:
	@scripts/dev.sh

tools: $(GOLANGCI_LINT) $(GOVULNCHECK)

$(GOLANGCI_LINT):
	GOBIN=$(CURDIR)/$(dir $@) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK):
	GOBIN=$(CURDIR)/$(dir $@) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# Removes only the locally installed tools and what "make dev" built.
clean:
	rm -rf ./bin
