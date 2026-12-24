# Run "make check" before every commit. CI runs the same target.

# Tool versions. Each version is installed into its own folder under bin/,
# so changing a version here installs the new one on the next run.
GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION   := v1.11.0

GOLANGCI_LINT := bin/golangci-lint-$(GOLANGCI_LINT_VERSION)/golangci-lint
GOVULNCHECK   := bin/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck

# Run recipes with bash and stop at the first failure, also inside a pipe.
# Plain sh would only notice when the last command of a pipe fails.
SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c

# The programs we put in containers. Each has a file in deploy/ too.
PROGRAMS := fakesnow collector-changes collector-owners
REGISTRY := ghcr.io/bayesianhimanshu/nidana
COMMIT   := $(shell git rev-parse --short HEAD)

# Which images to load and deploy. To pick others: make deploy TAG=<commit>
TAG := $(COMMIT)

# The machines that run pods.
NODES := w1 w2

# Every command that uses the cluster names this file, so KUBECONFIG in your
# shell has no effect. To override it: make deploy KUBECONFIG_FILE=<file>
KUBECONFIG_FILE := $(HOME)/.kube/nidana.conf
KUBECTL         := kubectl --kubeconfig $(KUBECONFIG_FILE)

.PHONY: check fmt vet lint test vuln build dev images load deploy forward undeploy tools clean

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

# Build an image of each program, tagged with the current commit. Refuse if
# there are uncommitted or untracked files, so a tag always matches its code.
images:
	@if [ -n "$$(git status --porcelain)" ]; then \
		echo "Commit or remove these changes first, so the tag matches the code:"; \
		git status --short; \
		exit 1; \
	fi
	@for program in $(PROGRAMS); do \
		echo "Building $(REGISTRY)/$$program:$(COMMIT)"; \
		nerdctl build -f Containerfile --build-arg PROGRAM=$$program -t $(REGISTRY)/$$program:$(COMMIT) .; \
	done

# Copy the images to each node. k8s.io is where Kubernetes looks for images.
load:
	@for node in $(NODES); do \
		echo "Loading tag $(TAG) on $$node"; \
		nerdctl save $(foreach program,$(PROGRAMS),$(REGISTRY)/$(program):$(TAG)) \
			| multipass exec $$node -- sudo ctr -n k8s.io images import -; \
	done

# Apply deploy/ with the real tag in place of GIT_COMMIT, then wait for each
# program to be ready. If one is not ready in time, show why and fail.
deploy:
	@echo "Deploying tag $(TAG)"
	kubectl kustomize deploy | sed 's/:GIT_COMMIT$$/:$(TAG)/' | $(KUBECTL) apply -f -
	@for program in $(PROGRAMS); do \
		$(KUBECTL) -n nidana rollout status deployment/$$program --timeout=120s || { \
			echo; echo "$$program is not ready. Pods in nidana:"; \
			$(KUBECTL) -n nidana get pods -o wide; \
			echo; echo "Recent events in nidana, newest last:"; \
			$(KUBECTL) -n nidana events | tail -n 20; \
			exit 1; \
		}; \
	done

# Make both collectors in the cluster reachable from this machine.
forward:
	@scripts/forward.sh $(KUBECONFIG_FILE)

# Delete the nidana namespace and everything in it, and nothing else.
undeploy:
	$(KUBECTL) delete namespace nidana --ignore-not-found

tools: $(GOLANGCI_LINT) $(GOVULNCHECK)

$(GOLANGCI_LINT):
	GOBIN=$(CURDIR)/$(dir $@) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK):
	GOBIN=$(CURDIR)/$(dir $@) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# Removes only the locally installed tools and what "make dev" built.
clean:
	rm -rf ./bin
