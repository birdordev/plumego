# Repository commands. Task implementation lives in internal/tools/task-workflow.
.DEFAULT_GOAL := help

ifeq ($(GATE_CACHE),local)
export GOCACHE := $(CURDIR)/.local/go-build
endif

BOUNDARY_CHECKS := dependency-rules cross-extension-deps agent-workflow module-manifests \
	reference-layout extension-maturity extension-beta-evidence public-entrypoints-sync
TASK_TARGETS := milestone check-spec check-plan check-verify check-card new-milestone \
	new-plan new-card new-verify run-card milestone-status
export M C N TITLE ID SLUG R TASK MODULE COVERAGE_FILE

.PHONY: help validate-diff validate-diff-dry bundle $(TASK_TARGETS) \
	gates go-gates check boundary-check api-check doc-check fmt fmt-check vet lint test test-race \
	reference-vet reference-test stable-coverage cli-check website-check-generated \
	upgrade-matrix upgrade-review compatibility compatibility-full website-gates website-sync setup-hooks tooling-test pre-push-check

help: ## Show available commands
	@awk 'BEGIN {FS = ":.*## "} /^## / {printf "\n%s\n", substr($$0, 4)} /^[a-z][a-z-]*:.*## / {printf "  %-25s %s\n", $$1, $$2}' Makefile

## Daily development
validate-diff: ## Select and run gates for the current diff
	@cd cmd/plumego && go run . agents validate-diff --dir ../..

validate-diff-dry: ## Preview the selected gates
	@cd cmd/plumego && go run . agents validate-diff --dir ../.. --dry-run

# Keep build caches and local experiments outside both formatting passes.
format_go = find . \( -path ./.local -o -path ./.git \) -prune -o -type f -name '*.go' ! -name '.*' -exec gofmt $(1) {} +

fmt: ## Format Go source files in place
	$(call format_go,-w)

fmt-check: ## Check Go formatting without changing files
	@set -e; files=$$($(call format_go,-l)); test -z "$$files" || { printf '%s\n' "$$files"; exit 1; }

vet: ## Run go vet on the root module
	$(call gate_go,$@) vet ./...

lint: ## Run golangci-lint v2 (zero findings required)
	golangci-lint run ./...

test: ## Run root module tests
	go test -timeout 20s ./...

test-race: ## Run root module race tests
	$(call gate_go,$@) test -race -timeout 60s ./...

## Quality gates
# Keep expensive stages serial even under make -j. Report failures before exiting.
define run_stages
@$(2)set --; for stage in $(1); do \
  start=$$(date +%s) || exit 1; status=0; \
  $(MAKE) -j1 $$stage || status=$$?; \
  end=$$(date +%s) || exit 1; \
  printf 'gate=%s seconds=%s status=%s\n' "$$stage" "$$((end-start))" "$$status"; \
  set -- "$$@" "$$stage:$$((end-start)):$$status"; \
  test "$$status" = 0 || break; \
done; \
node internal/tools/gate-history.mjs "$@" "$$@" || exit 1; \
exit "$$status"
endef

# Scope compiled tools to this check, including nested make calls. Standalone
# targets still build only the programs they use.
define prepare_check
mkdir -p .local || exit 1; \
PLUMEGO_CHECK_BIN=$$(mktemp -d .local/check.XXXXXX) || exit 1; \
export PLUMEGO_CHECK_BIN; trap 'rm -rf "$$PLUMEGO_CHECK_BIN"' EXIT;
endef

check: ## Run source, boundary, API, documentation, and tooling checks
	$(call run_stages,fmt-check tooling-test check-build boundary-check api-check doc-check quality-check,$(prepare_check))

gates: ## Run complete Go validation (lint and website are separate)
	$(call run_stages,go-gates cli-check)

go-gates: ## Run root and reference Go validation used by CI
	$(call run_stages,check vet reference-vet test-race reference-test stable-coverage)

pre-push-check: ## Run the same quick checks for every branch
	$(MAKE) -j1 fmt-check vet doc-check test

compatibility: ## Check archive contracts, reference upgrades and both template versions
	node internal/tools/compatibility.mjs repository

compatibility-full: ## Include disposable SQL databases and standalone apps under CASES
	node internal/tools/compatibility.mjs full "$(CASES)"

upgrade-review: ## Review the latest application batch against current commits and Go version
	node internal/tools/upgrade-matrix.mjs "$(CASES)" "$(HISTORY)" --review

upgrade-matrix: ## Verify independent committed applications: CASES=<directory> HISTORY=<file.jsonl>
	node internal/tools/upgrade-matrix.mjs "$(CASES)" "$(HISTORY)"

# Preserve JSON on stdout and keep failed comparisons available for review.
define save_report
mkdir -p .local/$(2) && ( \
	report=".local/$(2)/$@.json"; code=0; \
	output=$$(mktemp "$$report.XXXXXX") || exit 1; \
	trap 'rm -f "$$output"' EXIT; \
	$(1) > "$$output" || code=$$?; \
	cat "$$output" || exit 1; \
	if [ -s "$$output" ]; then mv "$$output" "$$report" || exit 1; fi; \
	exit "$$code"; \
)
endef

.PHONY: performance performance-tail
performance: ## Compare this checkout with BASE_DIR and emit JSON
	@$(call save_report,node internal/tools/performance.mjs "$$BASE_DIR",benchmarks)

performance-tail: ## Compare fixed-rate HTTP latency and GC with BASE_DIR and emit JSON
	@set -eu; : "$${BASE_DIR:?Supply the baseline checkout directory}"; \
	export GOMAXPROCS=4 GOWORK=off GOPROXY=off; \
	probe="$$PWD/internal/tools/testdata/performance/tail"; \
	tmp=$$(mktemp -d "$${TMPDIR:-/tmp}/plumego-tail.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT; \
	go -C "$$BASE_DIR" build -o "$$tmp/base" "$$probe/main.go"; \
	go build -o "$$tmp/candidate" "$$probe/main.go"; \
	$(call save_report,node "$$probe/compare.mjs" "$$tmp/base" "$$tmp/candidate" -observed -rate 800 -limit 512 -n 10000,benchmarks)

tooling-test: ## Test repository command orchestration in isolation
	go test ./internal/tools/testdata/performance/tail
	node --test --test-concurrency=2 internal/tools/gate-history.test.mjs internal/tools/mixed-soak.test.mjs internal/tools/performance.test.mjs internal/tools/testdata/performance/tail/compare.test.mjs internal/tools/agent-usage.test.mjs internal/tools/agent-calibration.test.mjs internal/tools/local-module.test.mjs internal/tools/upgrade-matrix.test.mjs internal/tools/compatibility.test.mjs internal/tools/release-plan.test.mjs internal/tools/task-workflow-test.mjs internal/tools/agent-benchmark.test.mjs internal/tools/trial-feedback.test.mjs \
		reference/with-scheduler/release-gate.test.mjs reference/with-scheduler/certify-capacity.test.mjs

# Optional per-command timings. Default gates launch Go directly.
gate_go = $(if $(filter 1,$(GATE_TIMING)),node "$(CURDIR)/internal/tools/gate-timing.mjs" "$(1)",go)
check_tool = $(if $(PLUMEGO_CHECK_BIN),"$(PLUMEGO_CHECK_BIN)/$(notdir $(1))",go run ./internal/$(1))

.PHONY: check-build
check-build:
	@test -n "$(PLUMEGO_CHECK_BIN)" || { echo "Run make check to build the shared tools." >&2; exit 1; }
	@$(call gate_go,check-build) build -o "$(PLUMEGO_CHECK_BIN)/" \
		$(addprefix ./internal/checks/,$(BOUNDARY_CHECKS) deprecation-inventory extension-api-snapshot quality-report) ./internal/tools/doc-snippets

boundary-check: ## Validate repository boundaries and manifests
ifeq ($(GATE_TIMING),1)
	@$(call gate_go,boundary-check) $(BOUNDARY_CHECKS) deprecation-inventory
else
	@set -eu; bin="$(PLUMEGO_CHECK_BIN)"; \
	if [ -z "$$bin" ]; then \
	  mkdir -p .local; bin=$$(mktemp -d .local/boundary.XXXXXX); \
	  trap 'rm -rf "$$bin"' EXIT; \
	  go build -o "$$bin/" $(addprefix ./internal/checks/,$(BOUNDARY_CHECKS) deprecation-inventory); \
	fi; \
	for check in $(BOUNDARY_CHECKS); do "$$bin/$$check"; done; \
	"$$bin/deprecation-inventory" -strict
endif

api-check: ## Compare stable module API snapshots
	$(call check_tool,checks/extension-api-snapshot) -check-stable

doc-check: ## Compile and run documentation snippets
	$(call check_tool,tools/doc-snippets)

reference-vet: ## Run go vet for standalone reference modules
reference-test: ## Test standalone reference modules
reference-vet reference-test:
	@node internal/tools/gate-timing.mjs $@ $(wildcard reference/*/go.mod)

stable-coverage: ## Require 90% stable coverage; optionally save COVERAGE_FILE=<path>
	@set -e; tmp=$$(mktemp -d "$${TMPDIR:-/tmp}/plumego-coverage.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT; \
	$(call gate_go,$@) test -coverprofile="$$tmp/stable.cover" ./core ./router ./middleware/... ./contract ./security/... ./store/... ./health ./log ./metrics >"$$tmp/test.log" 2>&1 || { cat "$$tmp/test.log"; exit 1; }; \
	go tool cover -func="$$tmp/stable.cover" >"$$tmp/coverage.txt"; \
	total=$$(awk '/^total:/ {gsub("%","",$$3); print $$3}' "$$tmp/coverage.txt"); \
	echo "Stable-module total coverage: $$total%"; \
	awk -v total="$$total" 'BEGIN {if (total == "" || total+0 < 90) exit 1}' || { cat "$$tmp/test.log"; exit 1; }; \
	if [ -n "$$COVERAGE_FILE" ]; then cp "$$tmp/stable.cover" "$$COVERAGE_FILE"; fi

# Derive the exclusion and the individual runs from one list.
CLI_SCENARIOS := GeneratedCanonicalProjectStableWorkflow GeneratedRESTProjectStrictWorkflow GenerateSpecWritesJSONAndYAML
CLI_SCENARIO_GATES := $(addprefix cli-scenario-,$(CLI_SCENARIOS))
space := $(subst ,, )
CLI_SERVICE_TESTS := ^TestCLI_($(subst $(space),|,$(CLI_SCENARIOS)))$$
.PHONY: cli-vet cli-unit cli-command $(CLI_SCENARIO_GATES)

cli-check: ## Run CLI vet and timed race-test groups
	$(call run_stages,cli-vet cli-unit cli-command $(CLI_SCENARIO_GATES))

cli-vet:
	cd cmd/plumego && $(call gate_go,$@) vet ./...

cli-unit:
	cd cmd/plumego && $(call gate_go,$@) test -race -timeout 60s -skip '^TestCLI_' ./...

cli-command:
	cd cmd/plumego && $(call gate_go,$@) test -race -timeout 60s -run '^TestCLI_' -skip '$(CLI_SERVICE_TESTS)' ./...

$(CLI_SCENARIO_GATES): cli-scenario-%:
	cd cmd/plumego && $(call gate_go,$@) test -race -timeout 60s -run '^TestCLI_$*$$' ./commands

## Documentation website
website-sync: ## Regenerate website data (does not stage files)
	cd website && pnpm sync

website-check-generated: ## Fail if regeneration changes website data
	@set -e; tmp=$$(mktemp -d "$${TMPDIR:-/tmp}/plumego-website.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT; \
	git diff HEAD -- website/src/generated >"$$tmp/before"; \
	$(MAKE) website-sync; \
	git diff HEAD -- website/src/generated >"$$tmp/after"; \
	cmp -s "$$tmp/before" "$$tmp/after" || { echo "Website data is stale. Run make website-sync and commit the generated files."; exit 1; }

website-gates: ## Check generated data, validate, and build the website
	cd website && pnpm translations:check
	$(MAKE) website-check-generated
	cd website && pnpm check:site
	cd website && pnpm build:site

## Task artifacts
bundle: ## Generate an execution bundle: TASK=<recipe> MODULE=<path>
	@test -n "$$TASK" && test -n "$$MODULE" || { echo "TASK and MODULE are required."; exit 1; }
	@mkdir -p .local
	@cd cmd/plumego && go run . agents bundle --task "$$TASK" --module "$$MODULE" --dir ../.. --output ../../.local/agent-bundle.yaml
	@echo "Bundle written to .local/agent-bundle.yaml"

milestone: ## Launch a milestone: M=active/M-001-slug
check-spec: ## Validate a milestone: M=active/M-001-slug
check-plan: ## Validate a milestone plan: M=active/M-001-slug
check-verify: ## Validate a milestone report: M=active/M-001-slug
check-card: ## Validate a card: C=active/0001-slug[.md]
new-milestone: ## Create a milestone: N=001 TITLE="My feature"
new-plan: ## Create a milestone plan: M=active/M-001-slug
new-verify: ## Create a milestone report: M=active/M-001-slug
new-card: ## Create a card: ID=0001 SLUG=name M=M-001 R=fix-bug
run-card: ## Validate, bundle, and launch a card: C=active/0001-slug[.md]
milestone-status: ## Show milestone checkpoints: M=active/M-001-slug

$(TASK_TARGETS):
	@bash internal/tools/task-workflow $@

## Local setup
setup-hooks: ## Install the local pre-push hook
	@hook=$$(git rev-parse --git-path hooks/pre-push); \
	cp .githooks/pre-push "$$hook" && chmod +x "$$hook"
	@echo "Installed pre-push hook (make pre-push-check)."

.PHONY: quality-check quality-report quality-history
quality-history: ## Summarize local quality, gate duration and benchmark history
	@node internal/tools/gate-history.mjs

quality-check: ## Reject new complexity and enforce extension limits
	@$(MAKE) quality-report QUALITY_FLAGS="-check -waits specs/extension-test-waits.json"

quality-report: ## Write advisory Go review candidates to .local/quality/quality-report.json
	@$(call save_report,$(call check_tool,checks/quality-report) $(QUALITY_FLAGS) -baseline specs/extension-complexity.json core router contract middleware security store health log metrics cmd/plumego x,quality) > /dev/null

.PHONY: extension-soak
SOAK_DURATION ?= 5m
SOAK_TIMEOUT ?= 10m
extension-soak: ## Measure retained heap and goroutines across extension lifecycle cycles
	go test -count=1 -timeout "$(SOAK_TIMEOUT)" -v ./internal/tools/extension-soak -args -soak="$(SOAK_DURATION)"

.PHONY: mixed-regression
mixed-regression: ## Compare a complete hour of SQL traffic against the reviewed baseline
	@set -eu; mkdir -p .local/quality; \
	log=$$(mktemp .local/quality/mixed.XXXXXX); \
	trap 'rm -f "$$log"' EXIT; \
	$(MAKE) --no-print-directory -s mixed-soak MIXED_DURATION=1h >"$$log" 2>&1 || { cat "$$log"; exit 1; }; \
	cat "$$log"; \
	node internal/tools/mixed-soak.mjs "$$log"

.PHONY: mixed-soak
MIXED_DURATION ?= 1h
MIXED_TIMEOUT ?= 65m
mixed-soak: ## Exercise real HTTP and on-disk SQLite transactions with bounded concurrency
	go -C reference/with-sql test -count=1 -run '^TestMixedSoak$$' -timeout "$(MIXED_TIMEOUT)" -v . -args -mixed-duration="$(MIXED_DURATION)"

.PHONY: doc-consumer
doc-consumer: ## Check current examples against the HEAD module archive without replace
	go run ./internal/tools/doc-snippets -archive
