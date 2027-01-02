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

# The programs we put in containers. Nidana's are in cmd/, and each has a file
# in deploy/. The shop's are in shop/, and each has a file in shop/deploy/. The
# shop's customers are apart, in shop/traffic/.
NIDANA_PROGRAMS := fakesnow collector-changes collector-owners collector-metrics collector-logs
SHOP_PROGRAMS   := storefront catalog checkout payments inventory
PACKAGES        := $(addprefix cmd/,$(NIDANA_PROGRAMS)) $(addprefix shop/,$(SHOP_PROGRAMS) traffic)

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

.PHONY: check fmt vet lint test vuln build dev proxy-logs dev-shop dev-traffic images load fault-image deploy deploy-shop deploy-monitoring deploy-traffic check-prometheus forward forward-shop forward-monitoring undeploy undeploy-shop undeploy-monitoring undeploy-traffic shop-secret tools clean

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

# The shop's database tests need a real Postgres. This starts one in a container
# and removes it again, or uses the one in SHOP_TEST_DATABASE_URL if you set it.
test:
	@scripts/with-postgres.sh go test -race ./...

vuln: $(GOVULNCHECK)
	$(GOVULNCHECK) ./...

build:
	go build ./...

# Start fakesnow and the collectors on this machine. Ctrl+C stops them all.
dev:
	@scripts/dev.sh

# Let the collector-logs of "make dev" read the shop's logs in the cluster, from
# another terminal. It lets nothing else through. Ctrl+C stops it.
proxy-logs:
	@scripts/proxy-logs.sh $(KUBECONFIG_FILE)

# Start the shop on this machine, with a Postgres in a container. It can run
# beside "make dev" and "make check".
dev-shop:
	@scripts/dev-shop.sh

# Send steady traffic to "make dev-shop", from another terminal. It refuses to
# send any to the cluster through "make forward-shop".
dev-traffic:
	@scripts/dev-traffic.sh

# Build an image of each program, tagged with the current commit. Refuse if
# there are uncommitted or untracked files, so a tag always matches its code.
images:
	@if [ -n "$$(git status --porcelain)" ]; then \
		echo "Commit or remove these changes first, so the tag matches the code:"; \
		git status --short; \
		exit 1; \
	fi
	@for package in $(PACKAGES); do \
		image=$(REGISTRY)/$$(basename $$package):$(COMMIT); \
		echo "Building $$image"; \
		nerdctl build -f Containerfile --build-arg PACKAGE=$$package -t $$image .; \
	done

# Copy the images to each node and import them there.
load:
	@scripts/load.sh "$(NODES)" $(foreach package,$(PACKAGES),$(REGISTRY)/$(notdir $(package)):$(TAG))

# Build the image of a fault from the commit that its service runs in the cluster now
# plus a patch, and copy it to the nodes. This does not plant it. INJECTOR_DIR is
# where the injector keeps its files; name another one there with -dir.
FAULT        := checkout-discount
INJECTOR_DIR := $(HOME)/.nidana-truth
fault-image:
	@scripts/fault-image.sh $(KUBECONFIG_FILE) "$(NODES)" $(REGISTRY) $(INJECTOR_DIR) $(FAULT)

# Deploy Nidana, or the shop. Each has its own namespace, and each target
# touches only its own.
deploy:
	@scripts/deploy.sh $(KUBECONFIG_FILE) nidana deploy $(TAG) $(addprefix deployment/,$(NIDANA_PROGRAMS))

deploy-shop:
	@scripts/shop-secret.sh check $(KUBECONFIG_FILE)
	@scripts/deploy.sh $(KUBECONFIG_FILE) shop shop/deploy $(TAG) statefulset/shop-postgres $(addprefix deployment/,$(SHOP_PROGRAMS))

# Prometheus, which the nodes pull from Docker Hub. It finds the shop's pods with
# rights that deploy-shop gives it, so it does not matter which one is first.
deploy-monitoring: check-prometheus
	@scripts/deploy.sh $(KUBECONFIG_FILE) monitoring monitoring none deployment/prometheus

# Customers for the shop, at a steady rate. Without them it has nothing to do.
deploy-traffic:
	@scripts/deploy.sh $(KUBECONFIG_FILE) traffic shop/traffic/deploy $(TAG) deployment/traffic

# Check Prometheus' configuration, without the cluster.
check-prometheus:
	@scripts/check-prometheus.sh

# Make up the passwords for the shop's Postgres and store them in the cluster.
# Run it once, before the first "make deploy-shop".
shop-secret:
	@scripts/shop-secret.sh create $(KUBECONFIG_FILE)

# Make the collectors in the cluster reachable from this machine.
forward:
	@scripts/forward.sh $(KUBECONFIG_FILE) nidana collector-changes:8081 collector-owners:8082 collector-metrics:8083 collector-logs:8084

# The same for the shop's storefront. "make dev-shop" uses the same port.
forward-shop:
	@scripts/forward.sh $(KUBECONFIG_FILE) shop storefront:8090

# And for Prometheus, which has a web page: http://127.0.0.1:9090
forward-monitoring:
	@scripts/forward.sh $(KUBECONFIG_FILE) monitoring prometheus:9090

# Delete one namespace and everything in it, and nothing else.
undeploy:
	$(KUBECTL) delete namespace nidana --ignore-not-found

# For the shop, that includes the database, with all stock and charges.
undeploy-shop:
	@echo "This also deletes the shop's database: all stock, reservations and charges, and the passwords."
	$(KUBECTL) delete namespace shop --ignore-not-found

undeploy-monitoring:
	@echo "This also deletes all metrics that Prometheus has collected."
	$(KUBECTL) delete namespace monitoring --ignore-not-found

undeploy-traffic:
	$(KUBECTL) delete namespace traffic --ignore-not-found

tools: $(GOLANGCI_LINT) $(GOVULNCHECK)

$(GOLANGCI_LINT):
	GOBIN=$(CURDIR)/$(dir $@) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK):
	GOBIN=$(CURDIR)/$(dir $@) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# Removes only the locally installed tools and what the "make dev" targets built.
clean:
	rm -rf ./bin
