# SPDX-License-Identifier: AGPL-3.0-only
# Copyright The Muster Authors

.DEFAULT_GOAL := help

GO ?= go
PNPM ?= pnpm
MODULE := github.com/muster-io/muster
BIN := bin
TOOLS := $(BIN)/tools

# Tools are built with the project's toolchain (go.mod), not the one their own go.mod asks for, so that they
# understand this module's Go version. The file name carries the tool version, so a version bump re-installs it.
# Renovate updates each version through the comment above it.
GO_TOOLCHAIN := $(shell $(GO) env GOVERSION)
GOLANGCI_LINT_PKG := github.com/golangci/golangci-lint/v2/cmd/golangci-lint
# renovate: datasource=go depName=github.com/golangci/golangci-lint/v2
GOLANGCI_LINT_VERSION := v2.16.0
GOLANGCI_LINT := $(TOOLS)/golangci-lint-$(GOLANGCI_LINT_VERSION)
GO_TEST_COVERAGE_PKG := github.com/vladopajic/go-test-coverage/v2
# renovate: datasource=go depName=github.com/vladopajic/go-test-coverage/v2
GO_TEST_COVERAGE_VERSION := v2.23.1
GO_TEST_COVERAGE := $(TOOLS)/go-test-coverage-$(GO_TEST_COVERAGE_VERSION)
GO_LICENSES_PKG := github.com/google/go-licenses/v2
# renovate: datasource=go depName=github.com/google/go-licenses/v2
GO_LICENSES_VERSION := v2.0.1
GO_LICENSES := $(TOOLS)/go-licenses-$(GO_LICENSES_VERSION)
GOVULNCHECK_PKG := golang.org/x/vuln/cmd/govulncheck
# renovate: datasource=go depName=golang.org/x/vuln
GOVULNCHECK_VERSION := v1.11.0
GOVULNCHECK := $(TOOLS)/govulncheck-$(GOVULNCHECK_VERSION)
GREMLINS_PKG := github.com/go-gremlins/gremlins/cmd/gremlins
# renovate: datasource=go depName=github.com/go-gremlins/gremlins
GREMLINS_VERSION := v0.10.2
GREMLINS := $(TOOLS)/gremlins-$(GREMLINS_VERSION)
HELM_PKG := helm.sh/helm/v4/cmd/helm
# renovate: datasource=go depName=helm.sh/helm/v4
HELM_VERSION := v4.3.3
HELM := $(TOOLS)/helm-$(HELM_VERSION)
KUBECONFORM_PKG := github.com/yannh/kubeconform/cmd/kubeconform
# renovate: datasource=go depName=github.com/yannh/kubeconform
KUBECONFORM_VERSION := v0.8.0
KUBECONFORM := $(TOOLS)/kubeconform-$(KUBECONFORM_VERSION)
SQLC_PKG := github.com/sqlc-dev/sqlc/cmd/sqlc
# renovate: datasource=go depName=github.com/sqlc-dev/sqlc
SQLC_VERSION := v1.32.0
SQLC := $(TOOLS)/sqlc-$(SQLC_VERSION)
PROMTOOL_PKG := github.com/prometheus/prometheus/cmd/promtool
# renovate: datasource=go depName=github.com/prometheus/prometheus
PROMTOOL_VERSION := v0.317.0
PROMTOOL := $(TOOLS)/promtool-$(PROMTOOL_VERSION)
# release.yml pushes the Artifact Hub metadata of the chart with oras, and builds it with make like helm.
ORAS_PKG := oras.land/oras/cmd/oras
# renovate: datasource=go depName=oras.land/oras
ORAS_VERSION := v1.5.0
ORAS := $(TOOLS)/oras-$(ORAS_VERSION)
# The tools above, as their install rules name them; make licenses reports their licences.
INSTALLED_TOOLS := $(GOLANGCI_LINT_PKG)@$(GOLANGCI_LINT_VERSION) $(GO_TEST_COVERAGE_PKG)@$(GO_TEST_COVERAGE_VERSION) \
	$(GO_LICENSES_PKG)@$(GO_LICENSES_VERSION) $(GOVULNCHECK_PKG)@$(GOVULNCHECK_VERSION) \
	$(GREMLINS_PKG)@$(GREMLINS_VERSION) $(HELM_PKG)@$(HELM_VERSION) $(KUBECONFORM_PKG)@$(KUBECONFORM_VERSION) \
	$(SQLC_PKG)@$(SQLC_VERSION) $(PROMTOOL_PKG)@$(PROMTOOL_VERSION) $(ORAS_PKG)@$(ORAS_VERSION)

VERSION ?= 0.0.0-dev
COMMIT ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X $(MODULE)/internal/buildinfo.Version=$(VERSION) -X $(MODULE)/internal/buildinfo.Commit=$(COMMIT)

COVER_PROFILE := $(BIN)/cover.out

# TEST_SHARD=i/n runs only shard i of n of the tests, chosen by scripts/ci/test-shard.sh; CI splits e2e-go and
# test-integration this way. The shell of the recipe computes the -run pattern from the go list arguments $(1), so that
# make echoes the command and not the pattern of some 25 KB, and stops when the script fails.
TEST_SHARD ?=
SHARD_PATTERN = $(if $(TEST_SHARD),pattern=$$(GO=$(GO) scripts/ci/test-shard.sh $(TEST_SHARD) $(1)) && )
SHARD_RUN = $(if $(TEST_SHARD), -run "$$pattern")

# Stands for the installed SPA dependencies: pnpm keeps its install state in this file, and the rule touches it.
WEB_DEPS := web/node_modules/.modules.yaml

# The output of make generate, checked in; sqlc writes one dbgen directory per package with a query.sql.
GENERATED := internal/organization/emoji.gen.go internal/api/gen internal/bridge/gen pkg/apiclient web/src/api/gen web/src/routeTree.gen.ts docs/reference \
	$(patsubst %/query.sql,%/dbgen,$(wildcard internal/*/query.sql))

# The licences shipped artifacts may depend on (ADR-0001).
SHIPPED_LICENSES := MIT,MIT-0,BSD-2-Clause,BSD-3-Clause,Apache-2.0,ISC,0BSD,Unlicense,CC0-1.0,MPL-2.0
# Modules whose licence go-licenses cannot classify, checked by hand: oapi-codegen/nullable is Apache-2.0, but its
# LICENSE file holds only the short Apache notice. Re-check an entry when its version changes.
LICENSES_CHECKED_BY_HAND := github.com/oapi-codegen/nullable

# The core packages of the mutation report; those that do not exist yet are skipped.
MUTATION_PKGS ?= internal/groups internal/routing internal/delivery internal/timers
MUTATION_DIR := $(BIN)/mutation
# MUTATION_SHARD=i/n mutates only shard i of n of each package's own files, chosen by scripts/ci/mutation-shard.sh; the
# nightly workflow splits the largest packages so.
MUTATION_SHARD ?=

# make helm-check renders the chart for this Kubernetes version and validates it against its schemas; the Gateway API,
# ServiceMonitor, PrometheusRule, VMRule, GrafanaDashboard, ExternalSecret and SealedSecret schemas come from a pinned
# commit of the CRDs catalog.
# It also packages the chart with a release appVersion, as release.yml does with the tag, to check its runbook_urls.
CHART := deploy/helm/muster
HELM_CHECK_VALUES := $(sort $(wildcard $(CHART)/ci/*-values.yaml))
HELM_CHECK_KUBE_VERSION := 1.33.0
HELM_CHECK_SECRET_ERROR := the master keys are never generated: create a Secret and set existingSecret
HELM_CHECK_DASHBOARD_ERROR := dashboard.grafanaDashboard.enabled needs dashboard.configMap.enabled
HELM_CHECK_RELEASE_APP := v1.4.2
KUBECONFORM_FLAGS := -strict -summary -kubernetes-version $(HELM_CHECK_KUBE_VERSION) -schema-location default \
	-schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/4c8dc296d32b06d15ccde9668ff136c951f4d539/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json'

# The documentation toolchain (Zensical, pinned with hashes in docs/requirements.txt) lives in a virtual environment
# under bin/, made with Python 3.11 or newer and re-made when the requirements change. make docs renders the API
# reference from api/openapi.yaml and the Bridge protocol reference from api/bridge.yaml into docs/, where git ignores
# them, so that the site carries them.
PYTHON ?= python3
DOCS_VENV := $(BIN)/docs-venv
DOCS_DEPS := $(DOCS_VENV)/.installed
ZENSICAL := $(DOCS_VENV)/bin/zensical
API_REFERENCE := docs/reference/api/spec/index.html
BRIDGE_REFERENCE := docs/reference/bridge/spec/index.html
# The version whose URLs the links of llms.txt and the full text name: latest, or the minor the docs workflow publishes.
DOCS_VERSION ?= latest

# The third-party scripts of the site, served from the site itself so that a page loads nothing from another host but
# GitHub (NFR-7): Mermaid, which the theme otherwise loads from unpkg.com on a page with a diagram, and Redoc, which the
# API and Bridge protocol references otherwise load from cdn.redocly.com, each with its licence. make docs fetches every
# file once into bin/docs-vendor/, named by its SHA-256, which it checks, and copies it under docs/assets/vendor/, where
# git ignores it. MERMAID_VERSION stays on the major the theme asks for (mermaid@11); REDOC_VERSION is the Redoc that
# the Redocly CLI of web/package.json links, and docs-api fails when the CLI links another.
MERMAID_VERSION := 11.17.2
REDOC_VERSION := 2.5.4
DOCS_VENDOR := docs/assets/vendor
DOCS_VENDOR_CACHE := $(BIN)/docs-vendor
SHA256SUM ?= $(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo shasum -a 256)
define DOCS_VENDOR_FILES
mermaid/mermaid.min.js https://cdn.jsdelivr.net/npm/mermaid@$(MERMAID_VERSION)/dist/mermaid.min.js 581ed7d74bd9048d0e3a91363927d72ef22942d7722546b27f7cc29e35390eb8
mermaid/LICENSE https://cdn.jsdelivr.net/npm/mermaid@$(MERMAID_VERSION)/LICENSE ec9fb67dcb25eccc416ed56e1aab819222c805a2a4bfe4cb19e7556bf2ffde80
redoc/redoc.standalone.js https://cdn.jsdelivr.net/npm/redoc@$(REDOC_VERSION)/bundles/redoc.standalone.js dcaf76612bc4a3fbcc923a8966dee2f6146a5f32e5ce1b6f02dd60cbbf89500b
redoc/redoc.standalone.js.LICENSE.txt https://cdn.jsdelivr.net/npm/redoc@$(REDOC_VERSION)/bundles/redoc.standalone.js.LICENSE.txt eed602ec32e00b2b9df1984fbcc26a687b1b3193ec01961389c4b8439e6edf73
redoc/LICENSE https://cdn.jsdelivr.net/npm/redoc@$(REDOC_VERSION)/LICENSE d3026d549cf68ab7355bcfa85877bf8f845b3334a7efbfdc63936432fb34ff0e
endef
export DOCS_VENDOR_FILES
# A script or a stylesheet of a built page that comes from another host.
REMOTE_ASSET_RE := <script[^>]* src="(https?:)?//|<link[^>]* rel="(stylesheet|preconnect)"[^>]* href="(https?:)?//
REMOTE_ASSET_RE := $(REMOTE_ASSET_RE)|<link[^>]* href="(https?:)?//[^"]*"[^>]* rel="(stylesheet|preconnect)"

# make compose-check needs the Docker CLI with the compose plugin, not a running daemon; make dev-db and make dev
# need the daemon too.
DOCKER ?= docker
DEV_COMPOSE := deploy/dev/docker-compose.yml

# The Go end-to-end suite runs one replica; E2E_REPLICAS=2 adds muster dev --replica beside muster dev.
E2E_REPLICAS ?= 1
# E2E_WEB_SHARD=i/n runs only shard i of n of the Playwright specs (playwright test --shard), which Playwright splits by
# spec file into parts with about as many tests each; CI splits e2e-web this way.
E2E_WEB_SHARD ?=
# Flags of `playwright install chromium`, such as --with-deps on a CI runner that lacks the browser's libraries.
PLAYWRIGHT_INSTALL_FLAGS ?=
# make docs-screenshots: the official Playwright image of the version of @playwright/test in web/package.json, pinned
# by digest, whose system fonts every run shares; GUIDES names the specs of web/e2e/screenshots/ to run, such as
# GUIDES="telegram first-alert", every spec when empty.
PLAYWRIGHT_IMAGE := mcr.microsoft.com/playwright:v1.63.0-noble@sha256:eff16c30e6f3f4af0a03fa4b706120d5e9b0891c344a27d64559aff5900a4a27
GUIDES ?=
# Flags of the load test, such as LOAD_TEST_FLAGS="-rate 50 -duration 1m".
LOAD_TEST_FLAGS ?=
# make quickstart-check: the image the compose example runs and the Git ref its download reads, in place of the release
# image and the release tag that Quick start names, such as MUSTER_IMAGE=ghcr.io/muster-io/muster:edge
# QUICKSTART_REF=master. Left empty, the page is checked exactly as written.
MUSTER_IMAGE ?=
QUICKSTART_REF ?=

.PHONY: help fmt lint lint-arch test test-race test-web test-integration generate generate-check build licenses \
	vulncheck mutation helm-check rules-test compose-check quickstart-check dev-db dev e2e e2e-go e2e-web upgrade-check load-test ci clean \
	web-browsers docs docs-serve docs-check docs-api docs-vendor demo docs-screenshots docs-screenshots-environment

help: ## List the targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-z0-9-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

fmt: $(GOLANGCI_LINT) $(WEB_DEPS) ## Format Go code (gofmt, goimports) and the SPA (oxfmt)
	$(GOLANGCI_LINT) fmt
	$(PNPM) --dir web run fmt

# lint:i18n fails when the translation files and the keys of the code differ, or a key lacks a text in English or
# Russian (Russian plural forms included).
lint: $(GOLANGCI_LINT) $(WEB_DEPS) ## Check licence headers, the Go module lists of Renovate, Go code, the spec (Redocly), the SPA (tsc, oxlint, oxfmt) and translations
	$(GO) run ./internal/tools/licensecheck
	$(GO) run ./internal/tools/renovatecheck
	$(GOLANGCI_LINT) run ./...
	$(PNPM) --dir web run lint:spec
	$(PNPM) --dir web run typecheck
	$(PNPM) --dir web run lint
	$(PNPM) --dir web run fmt:check
	$(PNPM) --dir web run lint:i18n

# Rules 1-4 on the tree, the fixtures of all eight rules with the rule 5 probes, then rules 6-8 on the tree. Every
# step runs even when an earlier one fails, so one run names every broken rule.
lint-arch: $(GOLANGCI_LINT) ## Run the architecture lints
	@failed=0; \
	for step in "$(GO) run -tags lint ./cmd/muster-archlint" \
		"GOLANGCI_LINT=$(abspath $(GOLANGCI_LINT)) $(GO) test -tags lint -count=1 ./internal/archlint/..." \
		"$(GOLANGCI_LINT) run --enable-only=depguard,forbidigo ./..."; do \
		echo "$$step"; sh -c "$$step" || failed=1; \
	done; \
	exit $$failed

test: $(GO_TEST_COVERAGE) test-web ## Run unit tests with the coverage gate, and the SPA's component tests
	@mkdir -p $(BIN)
	$(GO) test -coverprofile=$(COVER_PROFILE) -covermode=atomic ./...
	$(GO_TEST_COVERAGE) --config=.testcoverage.yml

test-race: $(GO_TEST_COVERAGE) test-web ## Run unit tests with the race detector and the coverage gate, and the SPA's tests
	@mkdir -p $(BIN)
	$(GO) test -race -timeout 20m -coverprofile=$(COVER_PROFILE) -covermode=atomic ./...
	$(GO_TEST_COVERAGE) --config=.testcoverage.yml

# Vitest in browser mode: the SPA's component tests in Chromium.
test-web: $(WEB_DEPS) web-browsers ## Run the SPA's component tests (Vitest in Chromium)
	$(PNPM) --dir web run test

# The Chromium of the pinned Playwright, in Playwright's cache; a no-op when it is there.
web-browsers: $(WEB_DEPS)
	$(PNPM) --dir web exec playwright install $(PLAYWRIGHT_INSTALL_FLAGS) chromium

# The tests with the integration tag, on PostgreSQL 14 and 17 in containers that testcontainers starts from pinned
# images (internal/db/dbtest); they need a running Docker daemon. The unit tests run with them. TEST_SHARD=i/n runs
# shard i of n of them, as the CI jobs test-integration (i/3) do.
test-integration: ## Run the integration tests on PostgreSQL 14 and 17 (needs Docker); TEST_SHARD=i/n runs shard i of n
	$(call SHARD_PATTERN,-tags integration ./...)$(GO) test -tags integration -count=1 -timeout 15m$(SHARD_RUN) ./...

# The Go outputs and the reference pages are removed first, as orval cleans its own, so that a file the generators no
# longer write goes away.
generate: $(WEB_DEPS) $(SQLC) ## Run every code generator
	rm -f internal/api/gen/*.gen.go internal/bridge/gen/*.gen.go pkg/apiclient/*.gen.go internal/*/dbgen/*.go
	node internal/tools/emoji.mjs
	$(SQLC) generate -f sqlc.yaml
	$(GO) tool oapi-codegen -config api/codegen-server.yaml api/openapi.yaml
	$(GO) tool oapi-codegen -config api/codegen-client.yaml api/openapi.yaml
	$(GO) tool oapi-codegen -config api/codegen-bridge.yaml api/bridge.yaml
	$(PNPM) --dir web run generate
	rm -f docs/reference/*.md
	$(GO) run ./internal/tools/refgen -out docs/reference

# Copies the generated paths aside, regenerates and compares file by file, so that changed, added and removed files
# are all named, whatever the state of git.
generate-check: ## Fail when generated files are not current, naming them; leaves the regenerated output in the tree
	@snap=$$(mktemp -d) || exit 1; \
	trap 'rm -rf "$$snap"' EXIT; \
	for p in $(GENERATED); do \
		if [ -e "$$p" ]; then mkdir -p "$$snap/$$(dirname "$$p")" && cp -R "$$p" "$$snap/$$p" || exit 1; fi; \
	done; \
	$(MAKE) --no-print-directory generate || exit 1; \
	stale=$$( { (cd "$$snap" && find $(GENERATED) -type f 2>/dev/null); find $(GENERATED) -type f 2>/dev/null; } | \
		sort -u | while IFS= read -r f; do cmp -s "$$snap/$$f" "$$f" || echo "$$f"; done ); \
	if [ -n "$$stale" ]; then \
		echo "stale generated files:"; echo "$$stale" | sed 's/^/  /'; \
		echo "run make generate and commit the result"; \
		exit 1; \
	fi; \
	echo "generated files are current"

build: $(WEB_DEPS) ## Build the SPA, then bin/muster with the version and commit
	$(PNPM) --dir web run build
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/muster ./cmd/muster

# Shipped artifacts block: the Go binary (Muster's own module is AGPL and skipped) and the SPA's production
# dependencies, after the tests of the SPA's licence script. Every step runs even when an earlier one fails.
# The Go build tools are only reported, classified by the SPA's licence script: the tool directives of go.mod, and the
# tools this Makefile installs, which go install builds outside go.mod, so they are resolved in a throwaway module
# with the project's toolchain. The packages of the documentation toolchain are reported with the licences of their
# metadata. A failure in a report is shown and never fails the target.
licenses: $(GO_LICENSES) $(WEB_DEPS) ## Check dependency licences: shipped artifacts block; build tools and the docs toolchain are reported
	@failed=0; \
	for step in "$(GO_LICENSES) check ./cmd/muster --ignore $(MODULE) $(addprefix --ignore ,$(LICENSES_CHECKED_BY_HAND)) --allowed_licenses=$(SHIPPED_LICENSES)" \
		"$(PNPM) --dir web run test:scripts" \
		"$(PNPM) --dir web run licenses"; do \
		echo "$$step"; sh -c "$$step" || failed=1; \
	done; \
	echo "Go build tools (go.mod's tool directives and the tools this Makefile installs), reported only:"; \
	if tmp=$$(mktemp -d); then \
		trap 'rm -rf "$$tmp"' EXIT; \
		$(GO_LICENSES) report $$($(GO) list tool) >"$$tmp/go-mod.csv" 2>"$$tmp/go-mod.log" || \
			{ echo "the report of go.mod's tools failed:"; cat "$$tmp/go-mod.log"; }; \
		( mkdir "$$tmp/mod" && cd "$$tmp/mod" && export GOTOOLCHAIN=$(GO_TOOLCHAIN) && \
			$(GO) mod init muster-build-tools && $(GO) get -tool $(INSTALLED_TOOLS) && \
			$(abspath $(GO_LICENSES)) report $$($(GO) list tool) ) >"$$tmp/installed.csv" 2>"$$tmp/installed.log" || \
			{ echo "the report of the installed tools failed:"; cat "$$tmp/installed.log"; }; \
		node web/scripts/check-licenses.mjs --go-tools "$$tmp/go-mod.csv" "$$tmp/installed.csv" || \
			echo "the classification of the Go build tools failed"; \
		echo "Documentation toolchain ($(DOCS_VENV), from docs/requirements.txt), reported only:"; \
		if $(MAKE) --no-print-directory $(DOCS_DEPS) >"$$tmp/docs-venv.log" 2>&1; then \
			$(DOCS_VENV)/bin/python -I -c "$$DOCS_LICENSES_PY" || echo "the report of the documentation toolchain failed"; \
		else \
			echo "the documentation toolchain could not be installed:"; cat "$$tmp/docs-venv.log"; \
		fi; \
	else \
		echo "cannot create a temporary directory, the build tools are not reported"; \
	fi; \
	exit $$failed

# Prints each package of the documentation toolchain with its licence: the License-Expression of its metadata, else
# its licence classifiers, else the first line of its License field.
define DOCS_LICENSES_PY
import importlib.metadata as md
rows = []
for d in md.distributions():
    m = d.metadata
    classifiers = [c.split(" :: ")[-1] for c in m.get_all("Classifier") or [] if c.startswith("License :: ")]
    licence = m.get("License-Expression") or ", ".join(classifiers) or (m.get("License") or "").strip().split("\n")[0]
    rows.append((m["Name"].lower(), d.version, licence or "unknown"))
for name, version, licence in sorted(rows):
    print(f"  {name} {version}: {licence}")
print(f"documentation toolchain: {len(rows)} packages, reported only (ADR-0001)")
endef
export DOCS_LICENSES_PY

vulncheck: $(GOVULNCHECK) ## Find vulnerable code that is called (govulncheck) and high SPA advisories (pnpm audit)
	@failed=0; \
	for step in "$(GOVULNCHECK) ./..." "$(PNPM) --dir web audit --prod --audit-level high"; do \
		echo "$$step"; sh -c "$$step" || failed=1; \
	done; \
	exit $$failed

# One JSON report and one log per package and a summary.txt in $(MUTATION_DIR). There are no thresholds: only failing
# tests or a gremlins error fail the target. A mutant's timeout is a multiple of the duration of gremlins' coverage run,
# so the same run goes first as a warm-up that compiles the package and its tests: the run gremlins times then measures
# the tests and the link, and a mutant gets the same timeout on a fresh runner as with a warm build cache. -count=1
# keeps both runs out of the test cache, which would shrink the timeout to almost nothing.
# With MUTATION_SHARD the file names get the suffix -i-of-n, so that shards never share one, and gremlins gets three
# --exclude-files. A list on the command line replaces the exclude-files of .gremlins.yaml, as a flag that is set wins
# over the configuration file, so '/' (any file in a subdirectory) and '\.gen\.go$' stand in for it: the generated code
# of the core packages lives in their dbgen/ and gen/ subdirectories. The third pattern is the files of the other
# shards. The only hand-written code in a subdirectory, the test helpers of internal/delivery/deliverytest, is mutated
# only without MUTATION_SHARD.
mutation: $(GREMLINS) ## Run mutation testing over the core packages, report only
	@rm -rf $(MUTATION_DIR); mkdir -p $(MUTATION_DIR); \
	summary=$(MUTATION_DIR)/summary.txt; : >$$summary; failed=0; ran=0; \
	for pkg in $(MUTATION_PKGS); do \
		if [ ! -d "$$pkg" ]; then echo "$$pkg: does not exist yet, skipped" >>$$summary; continue; fi; \
		ran=1; name=$$(echo "$$pkg" | tr / -); label=$$pkg; set --; \
		if [ -n "$(MUTATION_SHARD)" ]; then \
			name=$$name-$(subst /,-of-,$(MUTATION_SHARD)); label="$$pkg (shard $(MUTATION_SHARD))"; \
			if ! exclude=$$(scripts/ci/mutation-shard.sh $(MUTATION_SHARD) $$pkg); then \
				failed=1; echo "$$label: scripts/ci/mutation-shard.sh failed" >>$$summary; continue; \
			fi; \
			set -- --exclude-files '/' --exclude-files '\.gen\.go$$' --exclude-files "$$exclude"; \
		fi; \
		echo "$(GO) test -cover -coverprofile=$(MUTATION_DIR)/$$name.warmup.cover ./$$pkg/..."; \
		if ! GOFLAGS="$(GOFLAGS) -count=1" $(GO) test -cover -coverprofile=$(MUTATION_DIR)/$$name.warmup.cover \
			./$$pkg/... >$(MUTATION_DIR)/$$name.warmup.log 2>&1; then \
			failed=1; echo "$$label: the tests fail, see $(MUTATION_DIR)/$$name.warmup.log" >>$$summary; continue; \
		fi; \
		echo "$(GREMLINS) unleash --config .gremlins.yaml$${1+ $$*} --output $(MUTATION_DIR)/$$name.json ./$$pkg"; \
		if GOFLAGS="$(GOFLAGS) -count=1" $(GREMLINS) unleash --config .gremlins.yaml "$$@" \
			--output $(abspath $(MUTATION_DIR))/$$name.json \
			$(CURDIR)/$$pkg >$(MUTATION_DIR)/$$name.log 2>&1; then \
			echo "$$label:" >>$$summary; \
			grep -E '^(Killed|Timed out|Test efficacy|Mutator coverage):' $(MUTATION_DIR)/$$name.log | \
				sed 's/^/  /' >>$$summary; \
		else \
			failed=1; echo "$$label: gremlins failed, see $(MUTATION_DIR)/$$name.log" >>$$summary; \
		fi; \
	done; \
	if [ $$ran -eq 0 ]; then echo "no core package exists yet, nothing to mutate" >>$$summary; fi; \
	cat $$summary; \
	exit $$failed

# Lints and renders the chart with the default values plus an existingSecret and with each values file of ci/, and
# validates every rendering with kubeconform. The default values render no rule and no dashboard; chartcheck checks the
# rules and the dashboard of the all-options rendering, and of the chart packaged with a release appVersion, against
# reference.md and the metric catalogue. The CloudNativePG values read the database URL, or the password, from the
# Secret muster-db-app, the password through a volume of its own in both containers, and the master keys from
# existingSecret. The default values render no extra object; the extra-objects values render their ExternalSecret and
# SealedSecret through tpl, each a document of its own, with the names and keys of the values, and keep the one escaped
# {{ of the ExternalSecret's template as it is, although toYaml breaks its long line inside the escape. Rendering
# without existingSecret must fail with the master keys message, and a GrafanaDashboard without its ConfigMap with its
# own. Every step runs even when an earlier one fails.
helm-check: $(HELM) $(KUBECONFORM) ## Lint, render and validate the chart; check its rules, dashboard and extra objects; check the existingSecret error
	@tmp=$$(mktemp -d) || exit 1; \
	trap 'rm -rf "$$tmp"' EXIT; \
	failed=0; \
	for values in "--set existingSecret=muster" $(foreach f,$(HELM_CHECK_VALUES),"-f $(f)"); do \
		echo "helm lint, helm template and kubeconform with $$values"; \
		$(HELM) lint --strict --kube-version $(HELM_CHECK_KUBE_VERSION) $$values $(CHART) || \
			{ echo "helm lint failed with $$values"; failed=1; }; \
		if $(HELM) template muster $(CHART) --kube-version $(HELM_CHECK_KUBE_VERSION) $$values >"$$tmp/chart.yaml"; then \
			$(KUBECONFORM) $(KUBECONFORM_FLAGS) "$$tmp/chart.yaml" || { echo "kubeconform failed with $$values"; failed=1; }; \
		else \
			echo "helm template failed with $$values"; failed=1; \
		fi; \
	done; \
	echo "no rule and no dashboard with the default values"; \
	if $(HELM) template muster $(CHART) --set existingSecret=muster >"$$tmp/default.yaml"; then \
		if grep -qE '^kind: (PrometheusRule|VMRule|GrafanaDashboard)$$|muster\.json:' "$$tmp/default.yaml"; then \
			echo "the default values render a rule resource or the dashboard"; failed=1; \
		fi; \
	else \
		echo "helm template failed with the default values"; failed=1; \
	fi; \
	echo "the database Secret of the CloudNativePG values"; \
	if $(HELM) template muster $(CHART) -f $(CHART)/ci/cloudnativepg-values.yaml >"$$tmp/cnpg-url.yaml" && \
		$(HELM) template muster $(CHART) -f $(CHART)/ci/cloudnativepg-fields-values.yaml >"$$tmp/cnpg-fields.yaml"; then \
		grep -A3 -x ' *- name: MUSTER_DATABASE_URL' "$$tmp/cnpg-url.yaml" | grep -qx ' *name: muster-db-app' && \
		grep -qx ' *value: /etc/muster/database/password' "$$tmp/cnpg-fields.yaml" && \
		grep -A2 -x ' *- name: database' "$$tmp/cnpg-fields.yaml" | grep -qx ' *secretName: muster-db-app' && \
		test "$$(grep -cx ' *mountPath: /etc/muster/database' "$$tmp/cnpg-fields.yaml")" -eq 2 && \
		test "$$(grep -cx ' *- key: "password"' "$$tmp/cnpg-fields.yaml")" -eq 1 && \
		grep -qx ' *secretName: muster' "$$tmp/cnpg-url.yaml" && \
		grep -qx ' *secretName: muster' "$$tmp/cnpg-fields.yaml" || \
		{ echo "the CloudNativePG values do not read the database from muster-db-app and the master keys from muster"; \
			failed=1; }; \
	else \
		echo "helm template failed with the CloudNativePG values"; failed=1; \
	fi; \
	echo "the Pod volumes and the mounts shared by migrate and muster"; \
	if $(HELM) template muster $(CHART) -f $(CHART)/ci/extra-volumes-values.yaml >"$$tmp/volumes.yaml"; then \
		grep -qx ' *secretName: muster-db-app' "$$tmp/volumes.yaml" && \
		grep -qx ' *secretName: muster' "$$tmp/volumes.yaml" && \
		grep -A1 -x ' *- configMap:' "$$tmp/volumes.yaml" | grep -qx ' *name: postgres-ca' && \
		grep -qx ' *- emptyDir: {}' "$$tmp/volumes.yaml" && \
		test "$$(grep -cx ' *- mountPath: /etc/muster/postgres-ca' "$$tmp/volumes.yaml")" -eq 2 && \
		test "$$(grep -cx ' *- mountPath: /var/cache/muster' "$$tmp/volumes.yaml")" -eq 2 && \
		test "$$(grep -cx ' *subPath: work' "$$tmp/volumes.yaml")" -eq 2 || \
		{ echo "the extra volumes or their mounts are missing"; failed=1; }; \
	else \
		echo "helm template failed with the extra volumes"; failed=1; \
	fi; \
	echo "extraVolumesMounts and extraVolumeMounts render the same manifest"; \
	sed 's/^extraVolumeMounts:/extraVolumesMounts:/' $(CHART)/ci/extra-volumes-values.yaml >"$$tmp/legacy-values.yaml" && \
		$(HELM) template muster $(CHART) -f "$$tmp/legacy-values.yaml" >"$$tmp/legacy.yaml" && \
		cmp "$$tmp/volumes.yaml" "$$tmp/legacy.yaml" || \
		{ echo "the deprecated volume mounts changed the manifest"; failed=1; }; \
	if $(HELM) template muster $(CHART) -f $(CHART)/ci/extra-volumes-values.yaml -f "$$tmp/legacy-values.yaml" \
		>"$$tmp/conflict.yaml" 2>&1 || ! grep -q 'set only one of extraVolumeMounts and extraVolumesMounts' "$$tmp/conflict.yaml"; then \
		echo "expected a conflict between the two volume mount lists"; failed=1; \
	fi; \
	for invalid in 'extraVolumes[0].name=secrets' \
		'extraVolumeMounts[0].name=secrets' \
		'extraVolumesMounts[0].name=secrets' \
		'extraVolumeMounts[0].name=missing,extraVolumeMounts[0].mountPath=/other' \
		'extraVolumesMounts[0].name=missing,extraVolumesMounts[0].mountPath=/other' \
		'extraVolumeMounts[0].name=secrets,extraVolumeMounts[0].mountPath=/etc/muster/secrets' \
		'extraVolumeMounts[0].name=secrets,extraVolumeMounts[0].mountPath=/etc/muster/secrets/' \
		'extraVolumesMounts[0].name=secrets,extraVolumesMounts[0].mountPath=/etc/muster/secrets' \
		'extraVolumesMounts[0].name=secrets,extraVolumesMounts[0].mountPath=/etc/muster/secrets/'; do \
		if $(HELM) template muster $(CHART) --set existingSecret=muster --set "$$invalid" >"$$tmp/invalid.yaml" 2>&1; then \
			echo "the chart accepted $$invalid"; failed=1; \
		fi; \
	done; \
	echo "the extra objects of the extra-objects values, and none with the default values"; \
	if $(HELM) template muster $(CHART) -f $(CHART)/ci/extra-objects-values.yaml >"$$tmp/extra.yaml"; then \
		test -s "$$tmp/default.yaml" && \
		! grep -qx '# Source: muster/templates/extra-objects.yaml' "$$tmp/default.yaml" && \
		test "$$(grep -cx '# Source: muster/templates/extra-objects.yaml' "$$tmp/extra.yaml")" -eq 2 && \
		grep -A3 -x 'kind: ExternalSecret' "$$tmp/extra.yaml" | grep -qx "  name: 'muster'" && \
		grep -A1 -x '  target:' "$$tmp/extra.yaml" | grep -qx "    name: 'muster'" && \
		grep -qx "    secretKey: 'secret-keys'" "$$tmp/extra.yaml" && \
		grep -qx "    secretKey: 'bootstrap-password'" "$$tmp/extra.yaml" && \
		grep -A1 -xF "        'database-url': postgresql://muster_prod:{{ .password" "$$tmp/extra.yaml" | tail -n 1 | \
			grep -qxF '          | urlquery }}@db.example.org:5432/muster?sslmode=require' && \
		grep -A3 -x 'kind: SealedSecret' "$$tmp/extra.yaml" | grep -qx '  name: muster-sealed' && \
		test "$$(grep -cF '{{' "$$tmp/extra.yaml")" -eq 1 || \
		{ echo "the extra objects do not render as two documents with their values resolved and the escaped {{ kept"; \
			failed=1; }; \
	else \
		echo "helm template failed with the extra-objects values"; failed=1; \
	fi; \
	echo "chartcheck with the all-options values"; \
	if $(HELM) template muster $(CHART) --kube-version $(HELM_CHECK_KUBE_VERSION) \
		-f $(CHART)/ci/all-options-values.yaml >"$$tmp/all.yaml"; then \
		$(GO) run ./internal/tools/chartcheck -manifest "$$tmp/all.yaml" || failed=1; \
	else \
		echo "helm template failed with the all-options values"; failed=1; \
	fi; \
	echo "chartcheck with the all-options values and the appVersion $(HELM_CHECK_RELEASE_APP)"; \
	if $(HELM) package $(CHART) --version $(HELM_CHECK_RELEASE_APP:v%=%) --app-version $(HELM_CHECK_RELEASE_APP) \
		--destination "$$tmp/release" >/dev/null && \
		$(HELM) template muster "$$tmp/release/muster-$(HELM_CHECK_RELEASE_APP:v%=%).tgz" \
		--kube-version $(HELM_CHECK_KUBE_VERSION) -f $(CHART)/ci/all-options-values.yaml >"$$tmp/release.yaml"; then \
		$(GO) run ./internal/tools/chartcheck -manifest "$$tmp/release.yaml" || failed=1; \
	else \
		echo "packaging and rendering the chart with the appVersion $(HELM_CHECK_RELEASE_APP) failed"; failed=1; \
	fi; \
	echo "helm template without existingSecret"; \
	if out=$$($(HELM) template muster $(CHART) --set publicURL=https://muster.example.org 2>&1); then \
		echo "rendered without existingSecret"; failed=1; \
	elif echo "$$out" | grep -qF '$(HELM_CHECK_SECRET_ERROR)'; then \
		echo "fails as it should: $(HELM_CHECK_SECRET_ERROR)"; \
	else \
		echo "$$out"; echo "the error does not say: $(HELM_CHECK_SECRET_ERROR)"; failed=1; \
	fi; \
	echo "helm template with the GrafanaDashboard and without its ConfigMap"; \
	if out=$$($(HELM) template muster $(CHART) --set existingSecret=muster \
		--set dashboard.grafanaDashboard.enabled=true 2>&1); then \
		echo "rendered the GrafanaDashboard without its ConfigMap"; failed=1; \
	elif echo "$$out" | grep -qF '$(HELM_CHECK_DASHBOARD_ERROR)'; then \
		echo "fails as it should: $(HELM_CHECK_DASHBOARD_ERROR)"; \
	else \
		echo "$$out"; echo "the error does not say: $(HELM_CHECK_DASHBOARD_ERROR)"; failed=1; \
	fi; \
	echo "the annotations of each Ingress and HTTPRoute, over the shared ones"; \
	if $(HELM) template muster $(CHART) --set existingSecret=muster --set ingress.enabled=true \
		--set ingress.annotations.shared=yes --set ingress.annotations.both=shared \
		--set ingress.app.annotations.foo=bar --set ingress.ingest.annotations.both=own >"$$tmp/ing.yaml" && \
		$(HELM) template muster $(CHART) --set existingSecret=muster --set httpRoute.enabled=true \
		--set httpRoute.annotations.shared=yes --set httpRoute.annotations.both=shared \
		--set httpRoute.app.annotations.foo=bar --set httpRoute.ingest.annotations.both=own >"$$tmp/route.yaml" && \
		mkdir "$$tmp/ing" "$$tmp/route" && \
		awk -v d="$$tmp/ing/" '/^---$$/ {n++} {print > (d n)}' "$$tmp/ing.yaml" && \
		awk -v d="$$tmp/route/" '/^---$$/ {n++} {print > (d n)}' "$$tmp/route.yaml"; then \
		ok=1; \
		for kind in ing route; do \
			objs=$$(grep -lE '^kind: (Ingress|HTTPRoute)$$' "$$tmp/$$kind"/*); \
			app=$$(grep -lx '  name: muster-app' $$objs); ingest=$$(grep -lx '  name: muster-ingest' $$objs); \
			test -n "$$app" -a -n "$$ingest" || { ok=0; continue; }; \
			grep -qx '    shared: "yes"' "$$app" && grep -qx '    shared: "yes"' "$$ingest" && \
			grep -qx '    foo: bar' "$$app" && ! grep -q 'foo:' "$$ingest" || ok=0; \
		done; \
		grep -qx '    both: own' $$(grep -lx '  name: muster-ingest' $$(grep -l '^kind: HTTPRoute$$' "$$tmp/route"/*)) && \
		grep -qx '    both: shared' $$(grep -lx '  name: muster-app' $$(grep -l '^kind: HTTPRoute$$' "$$tmp/route"/*)) && \
		grep -qx '    both: own' $$(grep -lx '  name: muster-ingest' $$(grep -l '^kind: Ingress$$' "$$tmp/ing"/*)) && grep -qx '    both: shared' $$(grep -lx '  name: muster-app' $$(grep -l '^kind: Ingress$$' "$$tmp/ing"/*)) || ok=0; \
		test "$$ok" -eq 1 || { echo "the annotations are not merged per Ingress and HTTPRoute with the own keys winning"; failed=1; }; \
	else \
		echo "helm template failed with the annotations of the Ingresses"; failed=1; \
	fi; \
	echo "the image from its registry, from global.imageRegistry and from a full repository"; \
	app=$$(sed -n 's/^appVersion: "\(.*\)"$$/\1/p' $(CHART)/Chart.yaml); \
	check_image() { \
		$(HELM) template muster $(CHART) --set existingSecret=muster "$$@" >"$$tmp/image.yaml" || return 1; \
		test "$$(grep -cE '^ +image: ' "$$tmp/image.yaml")" -eq 2 && \
		test "$$(grep -cxF "          image: $$expected" "$$tmp/image.yaml")" -eq 2; \
	}; \
	expected="ghcr.io/muster-io/muster:$$app"; check_image || { echo "the default image is not $$expected"; failed=1; }; \
	expected="cr.example.org/muster-io/muster:$$app"; \
	check_image --set image.registry=cr.example.org || { echo "image.registry does not give $$expected"; failed=1; }; \
	check_image --set image.registry=other.example.org --set global.imageRegistry=cr.example.org || \
		{ echo "global.imageRegistry does not win over image.registry"; failed=1; }; \
	expected="nexus.example/muster-io/muster:$$app"; \
	check_image --set image.repository=nexus.example/muster-io/muster --set global.imageRegistry=cr.example.org || \
		{ echo "a full image.repository is not used as it is"; failed=1; }; \
	expected="cr.example.org/muster-io/muster:$$app"; check_image --set global.imageRegistry=cr.example.org/ || \
		{ echo "global.imageRegistry alone does not give $$expected"; failed=1; }; \
	expected="localhost/muster:$$app"; check_image --set image.repository=localhost/muster || \
		{ echo "a localhost image.repository is not used as it is"; failed=1; }; \
	expected="localhost:5000/muster:$$app"; check_image --set image.repository=localhost:5000/muster || \
		{ echo "an image.repository with a port is not used as it is"; failed=1; }; \
	expected="ghcr.io/muster:$$app"; check_image --set image.repository=muster || \
		{ echo "a bare image.repository is not a path under image.registry"; failed=1; }; \
	expected="docker.io/muster:$$app"; check_image --set image.repository=muster --set image.registry=docker.io || \
		{ echo "a bare image.repository does not follow image.registry"; failed=1; }; \
	exit $$failed

# Renders the chart with the PrometheusRule, extracts its rule group into a plain rule file with chartcheck, which also
# checks that every rule has its unit test and every test a rule, checks the file with promtool, which prints only on
# failure, and runs every unit test of $(RULE_TESTS) against it, one SUCCESS line per test file. promtool reads a test's
# rule_files next to the test, so the tests run from copies beside the extracted rules; $(RULE_TESTS) never holds a
# rules.yaml. RULES_TEST_FLAGS passes more values to helm template, such as a changed threshold.
RULE_TESTS := $(CHART)/tests/rules
RULES_TEST_FLAGS ?=
rules-test: $(HELM) $(PROMTOOL) ## Render the chart's alert rules and run their unit tests with promtool
	@tmp=$$(mktemp -d) || exit 1; \
	trap 'rm -rf "$$tmp"' EXIT; \
	$(HELM) template muster $(CHART) --set existingSecret=muster --set alerting.prometheusRule.enabled=true \
		$(RULES_TEST_FLAGS) >"$$tmp/chart.yaml" || exit 1; \
	$(GO) run ./internal/tools/chartcheck -manifest "$$tmp/chart.yaml" -extract-rules "$$tmp/rules.yaml" \
		-tests $(RULE_TESTS) || exit 1; \
	out=$$($(PROMTOOL) check rules "$$tmp/rules.yaml" 2>&1) || { echo "$$out"; exit 1; }; \
	cp $(RULE_TESTS)/*.yaml "$$tmp/" || exit 1; \
	$(PROMTOOL) test rules $(addprefix "$$tmp"/,$(notdir $(wildcard $(RULE_TESTS)/*.yaml)))

# Without a .env next to the compose file its variables are unset, which compose reports as warnings.
compose-check: ## Check the compose example with docker compose config, without and with .env.example
	$(DOCKER) compose -f deploy/compose/docker-compose.yml config --quiet
	$(DOCKER) compose -f deploy/compose/docker-compose.yml --env-file deploy/compose/.env.example config --quiet

# Runs the commands of docs/quick-start.md in an empty directory, waits for /health/ready and signs in as the bootstrap
# Admin, then removes the compose project with its volume. The project is named muster-quickstart-check, so a Quick
# start installation of the project muster on the same machine is never touched. It needs Docker with the compose
# plugin, curl and openssl, and port 8080 free. The nightly workflow runs it on a fresh runner.
quickstart-check: ## Run the commands of Quick start with Docker, wait for ready and sign in as the bootstrap Admin
	MUSTER_IMAGE="$(MUSTER_IMAGE)" QUICKSTART_REF="$(QUICKSTART_REF)" ./test/docs/quickstart.sh

dev-db: ## Start the development PostgreSQL on 127.0.0.1:55432
	$(DOCKER) compose -f $(DEV_COMPOSE) up -d --wait

dev: dev-db build ## Start the development PostgreSQL, build and run muster dev
	./$(BIN)/muster dev

# Each run gets a fresh database on the development PostgreSQL, which it drops at the end: the Go suite, then the
# Playwright specs of the SPA (web/e2e) on a muster dev of their own. make e2e runs both, the second even when the first
# fails; e2e-go and e2e-web run one each. Both use the fixed ports of muster dev, so one machine runs one at a time; CI
# runs them as jobs side by side, the Go suite in two shards and the Playwright specs in three.
E2E_GO = MUSTER_E2E_BINARY=$(abspath $(BIN)/muster) E2E_REPLICAS=$(E2E_REPLICAS) $(GO) test -tags e2e -count=1 -timeout 20m ./test/e2e/...
E2E_WEB = MUSTER_E2E_BINARY=$(abspath $(BIN)/muster) $(PNPM) --dir web run e2e

e2e: dev-db build web-browsers ## Run the end-to-end suites (Go, then Playwright); E2E_REPLICAS=2 for the Go suite
	@failed=0; \
	for step in "$(E2E_GO)" "$(E2E_WEB)"; do \
		echo "$$step"; sh -c "$$step" || failed=1; \
	done; \
	exit $$failed

e2e-go: dev-db build ## Run the Go end-to-end suite; E2E_REPLICAS=2 with two replicas, TEST_SHARD=i/n shard i of n
	$(call SHARD_PATTERN,-tags e2e ./test/e2e/...)$(E2E_GO)$(SHARD_RUN)

e2e-web: dev-db build web-browsers ## Run the Playwright specs of the SPA (web/e2e); E2E_WEB_SHARD=i/n shard i of n
	$(E2E_WEB)$(if $(E2E_WEB_SHARD), --shard=$(E2E_WEB_SHARD))

# Deliberately no build, dev-db, template, or shard. The binaries are inputs and
# the first replica expands an empty database only as far as its own release.
upgrade-check: ## Exercise PREVIOUS_MUSTER and CANDIDATE_MUSTER on disposable PostgreSQL 14 and 17 (needs Docker)
	@: "$${PREVIOUS_MUSTER:?supply the v0.2.5 or C-44 executable}" "$${CANDIDATE_MUSTER:?supply the candidate executable}"; \
	case "$$PREVIOUS_MUSTER" in /*) ;; *) export PREVIOUS_MUSTER="$$PWD/$$PREVIOUS_MUSTER";; esac; \
	case "$$CANDIDATE_MUSTER" in /*) ;; *) export CANDIDATE_MUSTER="$$PWD/$$CANDIDATE_MUSTER";; esac; \
	upgrade_commit=$$(git rev-parse --verify HEAD) || exit 1; \
	UPGRADE_CANDIDATE_REVISION="$$upgrade_commit" $(GO) test -tags e2e,integration -count=1 -timeout 15m -v ./test/upgrade

load-test: ## Run the load test against a running muster dev
	$(GO) run ./test/load $(LOAD_TEST_FLAGS)

# The README demo: web/e2e/demo.spec.ts alone on a muster dev of its own (the global setup of make e2e), recorded by
# Playwright as a 1280 x 720 video under bin/demo, then converted by ffmpeg into docs/assets/demo.gif, at most 30 seconds
# and 3 MB, with a palette of its own. It is run by hand when the UI changes and the GIF is checked in; never in CI.
DEMO_DIR := $(BIN)/demo
DEMO_GIF := docs/assets/demo.gif
DEMO_FILTER := fps=8,scale=960:-1:flags=lanczos,split[a][b];[a]palettegen=max_colors=96:stats_mode=diff[p];[b][p]paletteuse=dither=bayer:bayer_scale=5:diff_mode=rectangle

demo: dev-db build web-browsers ## Record the README demo into docs/assets/demo.gif (needs ffmpeg); run by hand, never in CI
	@command -v ffmpeg >/dev/null || { echo "make demo needs ffmpeg"; exit 1; }
	rm -rf $(DEMO_DIR)
	MUSTER_E2E_BINARY=$(abspath $(BIN)/muster) $(PNPM) --dir web exec playwright test --config playwright.demo.config.ts
	@video=$$(find $(DEMO_DIR) -name '*.webm' | head -n 1); \
	test -n "$$video" || { echo "no video under $(DEMO_DIR)"; exit 1; }; \
	mkdir -p $(dir $(DEMO_GIF)); \
	ffmpeg -loglevel error -y -t 30 -i "$$video" -vf "$(DEMO_FILTER)" -loop 0 $(DEMO_GIF); \
	size=$$(wc -c <$(DEMO_GIF)); \
	test $$size -le 3145728 || { echo "$(DEMO_GIF) is $$size bytes, more than 3 MB"; exit 1; }; \
	echo "$(DEMO_GIF): $$size bytes"

# The documentation screenshots (C-21.FR-10): the Playwright suite under web/e2e/screenshots/ with
# playwright.screenshots.config.ts, on a muster dev of its own with the fake servers (the global setup of make e2e). The
# system fonts the SPA uses differ between machines, so it runs only on Linux with Docker, inside PLAYWRIGHT_IMAGE, with
# the host's network (muster dev and the development PostgreSQL), the host's IPC namespace and an init process, as
# Playwright recommends for Chromium, the checkout at its own path and the caller's user id;
# docs-screenshots-environment, its only prerequisite, refuses anything else before dev-db and build run, also under -j. One Playwright run takes every spec but
# those that run alone, each in a run of its own after it: first each *.alone.spec.ts, whose images must not show what
# other specs made, such as the first alert's Alert Group #1, then each *.clock.spec.ts, as they move the development
# clock. GUIDES names a spec without .alone, .clock and .spec.ts. Each run starts a muster dev on a fresh database and
# keeps its test output in bin/docs-screenshots/results/<run>/: specs for the plain run, the spec's name without
# .spec.ts for a run of its own. The specs write under bin/docs-screenshots/images/<page path>/; only when every run
# passed does each page directory written replace its own under docs/assets/screenshots/, and, when GUIDES is empty,
# the page directories no spec wrote go. The images are committed by hand; the nightly job runs this without committing.
DOCS_SCREENSHOTS_DIR := $(BIN)/docs-screenshots
SCREENSHOTS_DIR := docs/assets/screenshots
DOCS_SCREENSHOTS_RUN = $(DOCKER) run --rm --init --ipc=host --network host --user "$$(id -u):$$(id -g)" \
	-v "$(CURDIR):$(CURDIR)" -w "$(CURDIR)/web" -e HOME=/tmp -e MUSTER_DOCS_SCREENSHOTS=1 -e MUSTER_E2E_BINARY=$(abspath $(BIN)/muster) \
	-e MUSTER_E2E_DATABASE_URL -e CI -e MUSTER_DOCS_SCREENSHOTS_RUN $(PLAYWRIGHT_IMAGE) ./node_modules/.bin/playwright test \
	--config playwright.screenshots.config.ts

docs-screenshots-environment:
	@if [ "$$(uname -s)" != Linux ] || ! command -v $(DOCKER) >/dev/null 2>&1 || ! $(DOCKER) info >/dev/null 2>&1; then \
		echo "make docs-screenshots runs only on Linux with Docker, in $(PLAYWRIGHT_IMAGE), so that fonts match; run it on the VM muster-lab or another Linux machine."; \
		exit 1; \
	fi
	@want=$$(sed -n 's|.*"@playwright/test": *"\([^"]*\)".*|\1|p' web/package.json); \
	case "$(PLAYWRIGHT_IMAGE)" in \
		*":v$$want-noble@sha256:"*) ;; \
		*) echo "PLAYWRIGHT_IMAGE is not the image of @playwright/test $$want of web/package.json: set its tag and digest"; \
			exit 1;; \
	esac

docs-screenshots: docs-screenshots-environment ## Take the documentation screenshots on muster dev in the Playwright image (Linux with Docker; run by hand; the nightly job runs it without committing)
	@$(MAKE) --no-print-directory dev-db build
	@specs=$$(cd web/e2e/screenshots && ls *.spec.ts); \
	if [ -n "$(GUIDES)" ]; then \
		chosen=; \
		for g in $$(echo "$(GUIDES)" | tr ',' ' '); do \
			found=$$(echo "$$specs" | grep -xE "$$g(\.alone|\.clock)?\.spec\.ts" || true); \
			test -n "$$found" || { echo "GUIDES names $$g, which is no spec of web/e2e/screenshots/"; exit 1; }; \
			chosen="$$chosen $$found"; \
		done; \
		specs=$$chosen; \
	fi; \
	plain=$$(printf '%s\n' $$specs | grep -vE '\.(alone|clock)\.spec\.ts$$' || true); \
	alone=$$(printf '%s\n' $$specs | grep '\.alone\.spec\.ts$$' || true); \
	clocks=$$(printf '%s\n' $$specs | grep '\.clock\.spec\.ts$$' || true); \
	rm -rf $(DOCS_SCREENSHOTS_DIR); \
	mkdir -p $(DOCS_SCREENSHOTS_DIR)/images; \
	failed=0; \
	if [ -n "$$plain" ]; then \
		echo "screenshots: $$plain" | tr '\n' ' '; echo; \
		MUSTER_DOCS_SCREENSHOTS_RUN=specs $(DOCS_SCREENSHOTS_RUN) $$(printf 'e2e/screenshots/%s ' $$plain) || failed=1; \
	fi; \
	for c in $$alone $$clocks; do \
		echo "screenshots, on a muster dev of its own: $$c"; \
		MUSTER_DOCS_SCREENSHOTS_RUN=$${c%.spec.ts} $(DOCS_SCREENSHOTS_RUN) "e2e/screenshots/$$c" || failed=1; \
	done; \
	if [ $$failed -ne 0 ]; then \
		echo "a screenshot spec failed: no image under $(SCREENSHOTS_DIR)/ changed; see $(DOCS_SCREENSHOTS_DIR)/"; \
		exit 1; \
	fi; \
	written=$$(cd $(DOCS_SCREENSHOTS_DIR)/images && find . -name '*.png' | sed -e 's|^\./||' -e 's|/[^/]*$$||' | sort -u); \
	test -n "$$written" || { echo "the specs wrote no screenshot"; exit 1; }; \
	for d in $$written; do \
		mkdir -p "$(SCREENSHOTS_DIR)/$$d"; \
		find "$(SCREENSHOTS_DIR)/$$d" -maxdepth 1 -name '*.png' -delete; \
		cp $(DOCS_SCREENSHOTS_DIR)/images/$$d/*.png "$(SCREENSHOTS_DIR)/$$d/"; \
	done; \
	if [ -z "$(GUIDES)" ]; then \
		for d in $$(cd $(SCREENSHOTS_DIR) && find . -name '*.png' | sed -e 's|^\./||' -e 's|/[^/]*$$||' | sort -u); do \
			echo "$$written" | grep -qxF "$$d" || find "$(SCREENSHOTS_DIR)/$$d" -maxdepth 1 -name '*.png' -delete; \
		done; \
		find $(SCREENSHOTS_DIR) -mindepth 1 -type d -empty -delete; \
	fi; \
	echo "$(SCREENSHOTS_DIR)/: $$(find $(SCREENSHOTS_DIR) -name '*.png' | wc -l) images, $$(echo "$$written" | wc -l) pages written"

# The API reference and the Bridge protocol reference, each rendered by the Redocly CLI that make lint runs;
# .redocly.yaml keeps its telemetry off, the environment its update check quiet, and --disableGoogleFont the page from
# loading fonts from Google (NFR-7). Each page then loads Redoc from docs-vendor's copy instead of cdn.redocly.com, with
# the CLI's integrity hash unchanged, and takes a Content-Security-Policy that allows images only from the site, so that
# Redoc's sidebar does not load the Redocly logo from cdn.redoc.ly; the logo hides itself when it cannot load. Both
# pages lie equally deep under docs/, so the same relative path reaches the vendored copy from either.
# $(call render-reference,<specification>,<page>) renders one of them.
define render-reference
@mkdir -p $(dir $(2))
REDOCLY_SUPPRESS_UPDATE_NOTICE=true $(PNPM) --dir web exec redocly build-docs ../$(1) \
	--config ../.redocly.yaml --disableGoogleFont --output ../$(2)
@cdn='<script src="https://cdn.redocly.com/redoc/v$(REDOC_VERSION)/bundles/redoc.standalone.js"'; \
grep -qF "$$cdn" $(2) || \
	{ echo "$(2) does not load Redoc $(REDOC_VERSION): update REDOC_VERSION and its SHA-256"; exit 1; }; \
sed -e "s|$$cdn|<script src=\"../../../assets/vendor/redoc/redoc.standalone.js\"|" \
	-e "s|<meta charset=\"utf8\" />|&<meta http-equiv=\"Content-Security-Policy\" content=\"img-src 'self' data:\">|" \
	$(2) >$(2).tmp && mv $(2).tmp $(2); \
grep -qF 'http-equiv="Content-Security-Policy"' $(2) || \
	{ echo "$(2): the Content-Security-Policy could not be added"; exit 1; }
endef

docs-api: $(WEB_DEPS)
	$(call render-reference,api/openapi.yaml,$(API_REFERENCE))
	$(call render-reference,api/bridge.yaml,$(BRIDGE_REFERENCE))

# Fetches each file of DOCS_VENDOR_FILES into the cache unless it is there, fails on a SHA-256 other than the pinned
# one, and copies it under docs/.
docs-vendor:
	@printf '%s\n' "$$DOCS_VENDOR_FILES" | while read -r file url sum; do \
		cached="$(DOCS_VENDOR_CACHE)/$$sum"; \
		if [ ! -f "$$cached" ]; then \
			mkdir -p $(DOCS_VENDOR_CACHE) && curl -fsSL --retry 3 -o "$$cached.tmp" "$$url" || exit 1; \
			got=$$($(SHA256SUM) "$$cached.tmp" | cut -d ' ' -f 1); \
			[ "$$got" = "$$sum" ] || { echo "$$url: SHA-256 $$got, expected $$sum"; rm -f "$$cached.tmp"; exit 1; }; \
			mv "$$cached.tmp" "$$cached"; \
		fi; \
		mkdir -p "$$(dirname "$(DOCS_VENDOR)/$$file")" && cp "$$cached" "$(DOCS_VENDOR)/$$file" || exit 1; \
	done

# Before the build, runbookcheck fails when the runbook pages under docs/operations/runbooks/ differ from the Internal
# alerts, the chart rules of reference.md and the rules of the chart rendered with its all-options values, when a
# rendered rule's runbook_url does not end in its page, or a page lacks one of its four sections; its commands are not
# echoed, so that its own lines come first. Zensical checks the links to pages and their anchors, but not those to other
# files and not the navigation, so after the build docslinkcheck fails, naming the key and the target, when a page or an
# anchor of web/src/lib/docs-links.json, the links of the web UI, is missing from the site; then the rendered references
# are checked, then that every page the nav of mkdocs.yml names exists under docs/ and that every page under docs/,
# except those exclude_docs names, is in the nav, and that no page loads a script or a stylesheet from another host and
# every page with a diagram loads Mermaid from the site. Last, llmsgen writes llms.txt from docs/llms.txt.tmpl, the
# full text (the guide llms-full-guide.txt, one llms-full-<section>.txt per top-level section of the nav and
# llms-full-home.txt for the pages outside any, and llms-full.txt, which lists them),
# the Markdown version of every page and the copied specifications into site/, with links into DOCS_VERSION, and checks
# them; it fails naming the file when the template names a page, an anchor, a phrase, a setting or an enum that its
# source no longer has, and when a file of the full text reaches 1 MiB.
docs: generate docs-api docs-vendor $(DOCS_DEPS) $(HELM) ## Generate, render the API and Bridge protocol references, build the site strictly into site/, check the web UI's documentation links against it and write its llms.txt for DOCS_VERSION
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
		$(HELM) template muster $(CHART) -f $(CHART)/ci/all-options-values.yaml >"$$tmp/chart.yaml" && \
		$(GO) run ./internal/tools/runbookcheck -manifest "$$tmp/chart.yaml"
	$(ZENSICAL) build --strict --config-file mkdocs.yml
	$(GO) run ./internal/tools/docslinkcheck -links web/src/lib/docs-links.json -site site
	@test -s site/$(API_REFERENCE:docs/%=%) || \
		{ echo "site/$(API_REFERENCE:docs/%=%) is missing: the API page links to it"; exit 1; }
	@test -s site/$(BRIDGE_REFERENCE:docs/%=%) || \
		{ echo "site/$(BRIDGE_REFERENCE:docs/%=%) is missing: the Bridge protocol page links to it"; exit 1; }
	@nav=$$(awk '/^nav:/ { n = 1; next } /^[^ #]/ { n = 0 } n' mkdocs.yml | grep -oE '[^ :]+\.md' | sort -u); \
	excluded=$$(awk '/^exclude_docs:/ { n = 1; next } /^[^ #]/ { n = 0 } n' mkdocs.yml | grep -oE '[^ ]+\.md'); \
	pages=$$(cd docs && find . -name '*.md' | sed 's|^\./||' | grep -vxF "$$excluded" | sort); \
	failed=0; \
	for p in $$nav; do \
		test -f "docs/$$p" || { echo "mkdocs.yml: the nav names docs/$$p, which does not exist"; failed=1; }; \
	done; \
	for p in $$pages; do \
		echo "$$nav" | grep -qxF "$$p" || { echo "docs/$$p is not in the nav of mkdocs.yml"; failed=1; }; \
	done; \
	exit $$failed
	@remote=$$(grep -rlE --include='*.html' '$(REMOTE_ASSET_RE)' site); \
	test -z "$$remote" || { echo "these pages load a script or a stylesheet from another host:"; echo "$$remote"; exit 1; }; \
	for f in $$(grep -rlF --include='*.html' 'class="mermaid"' site); do \
		grep -qF 'assets/vendor/mermaid/mermaid.min.js' "$$f" || { echo "$$f has a diagram but loads no Mermaid of the site"; exit 1; }; \
	done
	$(GO) run ./internal/tools/llmsgen -version $(DOCS_VERSION)

docs-serve: generate docs-api docs-vendor $(DOCS_DEPS) ## Build the site and serve it on localhost:8000, rebuilding on changes; llms.txt and the Markdown versions only make docs writes
	$(ZENSICAL) serve --config-file mkdocs.yml

# generate-check runs first and on its own, so that the generate step of docs cannot hide a stale page. tablecheck then
# fails on a table under docs/ that holds inline code longer than 24 characters, which does not fit a table column on a
# phone: such entries are laid out as a definition list, a block per entry. imagecheck fails, naming the page, the line
# and the image, on an image that does not exist, has no alternative text or comes from another site, and on a
# screenshot under docs/assets/screenshots/ that no page references.
docs-check: ## Fail on stale generated files, on long inline code in tables and on broken images, check the runbook pages, build the site strictly (broken links and anchors fail), check the web UI's documentation links and llms.txt
	$(MAKE) --no-print-directory generate-check
	$(GO) run ./internal/tools/tablecheck docs
	$(GO) run ./internal/tools/imagecheck docs
	$(MAKE) --no-print-directory docs

ci: lint lint-arch generate-check licenses test-race build ## Run the pull-request tier locally

clean: ## Remove build output and installed tools
	rm -rf $(BIN)

# Installs the SPA dependencies exactly as locked; every target that runs pnpm depends on it.
$(WEB_DEPS): web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml
	$(PNPM) --dir web install --frozen-lockfile
	@touch $@

# The documentation toolchain, installed exactly as pinned: only wheels whose hashes docs/requirements.txt lists.
$(DOCS_DEPS): docs/requirements.txt
	rm -rf $(DOCS_VENV)
	$(PYTHON) -m venv $(DOCS_VENV)
	$(DOCS_VENV)/bin/python -m pip install --quiet --disable-pip-version-check --require-hashes --only-binary=:all: \
		-r docs/requirements.txt
	@touch $@

# $(call go-install,<package>@<version>,<binary>) installs a tool as $@ with the project's toolchain. A failed install
# runs again after 10 and then 20 seconds, so that a transient error of the module proxy or the checksum database
# does not fail the build; checksums are still verified.
define go-install
@mkdir -p $(TOOLS)/.install-$(2)
for attempt in 1 2 3; do \
	GOTOOLCHAIN=$(GO_TOOLCHAIN) GOBIN=$(abspath $(TOOLS))/.install-$(2) $(GO) install $(1) && break; \
	if [ $$attempt -eq 3 ]; then exit 1; fi; \
	echo "go install $(1) failed, trying again in $$((attempt * 10)) seconds"; sleep $$((attempt * 10)); \
done
mv $(TOOLS)/.install-$(2)/$(2) $@
rmdir $(TOOLS)/.install-$(2)
endef

$(GOLANGCI_LINT):
	$(call go-install,$(GOLANGCI_LINT_PKG)@$(GOLANGCI_LINT_VERSION),golangci-lint)

$(GO_TEST_COVERAGE):
	$(call go-install,$(GO_TEST_COVERAGE_PKG)@$(GO_TEST_COVERAGE_VERSION),go-test-coverage)

$(GO_LICENSES):
	$(call go-install,$(GO_LICENSES_PKG)@$(GO_LICENSES_VERSION),go-licenses)

$(GOVULNCHECK):
	$(call go-install,$(GOVULNCHECK_PKG)@$(GOVULNCHECK_VERSION),govulncheck)

$(GREMLINS):
	$(call go-install,$(GREMLINS_PKG)@$(GREMLINS_VERSION),gremlins)

$(HELM):
	$(call go-install,$(HELM_PKG)@$(HELM_VERSION),helm)

$(KUBECONFORM):
	$(call go-install,$(KUBECONFORM_PKG)@$(KUBECONFORM_VERSION),kubeconform)

$(ORAS):
	$(call go-install,$(ORAS_PKG)@$(ORAS_VERSION),oras)

# Without cgo, sqlc parses SQL with the WebAssembly build of the PostgreSQL parser, so no C compiler is needed.
$(SQLC): export CGO_ENABLED := 0
$(SQLC):
	$(call go-install,$(SQLC_PKG)@$(SQLC_VERSION),sqlc)

# go install refuses promtool@version: the prometheus module's go.mod has replace directives. It is built the same way
# in a throwaway module, with the versions its go.mod requires and the checksums verified, retried like go-install.
$(PROMTOOL): export CGO_ENABLED := 0
$(PROMTOOL):
	@mkdir -p $(TOOLS)
	for attempt in 1 2 3; do \
		tmp=$$(mktemp -d) || exit 1; \
		( cd "$$tmp" && export GOTOOLCHAIN=$(GO_TOOLCHAIN) && $(GO) mod init muster-promtool && \
			$(GO) get $(PROMTOOL_PKG)@$(PROMTOOL_VERSION) && $(GO) build -o $(abspath $@) $(PROMTOOL_PKG) ); \
		status=$$?; rm -rf "$$tmp"; [ $$status -eq 0 ] && break; \
		if [ $$attempt -eq 3 ]; then exit 1; fi; \
		echo "building promtool failed, trying again in $$((attempt * 10)) seconds"; sleep $$((attempt * 10)); \
	done
