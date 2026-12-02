SHELL := /bin/zsh
.DEFAULT_GOAL := help

DESKTOP_DIR := desktop
FRONTEND_DIR := $(DESKTOP_DIR)/frontend
BIN_DIR := $(DESKTOP_DIR)/build/bin
APP_BUNDLE := $(BIN_DIR)/Trace Agent.app
APP_BIN := $(APP_BUNDLE)/Contents/MacOS/trace-agent
BUNDLE_ID := org.0xmhha.trace-agent

GO ?= go
NPM ?= npm
CODESIGN ?= codesign

TOOLS := trace-emit trace-usage trace-hook

.PHONY: help all build frontend-deps frontend tools app package native-smoke \
	run preview test test-go test-desktop test-e2e check clean

help: ## Show available make targets
	@printf "Trace Agent build system\n\n"
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

all: build ## Build frontend, CLI tools, and macOS desktop app

build: frontend tools app ## Fast local build (frontend + CLI tools + Trace Agent.app)

frontend-deps: ## Install frontend dependencies cleanly via npm ci
	$(NPM) --prefix $(FRONTEND_DIR) ci

frontend: ## Build frontend bundle (installs dependencies if missing)
	@if [ ! -d "$(FRONTEND_DIR)/node_modules" ]; then $(NPM) --prefix $(FRONTEND_DIR) ci; fi
	$(NPM) --prefix $(FRONTEND_DIR) run build

tools: ## Build CLI tools (trace-emit, trace-usage, trace-hook) into desktop/build/bin
	mkdir -p $(BIN_DIR)
	$(GO) build -trimpath -o $(BIN_DIR)/trace-emit ./cmd/trace-emit
	$(GO) build -trimpath -o $(BIN_DIR)/trace-usage ./cmd/trace-usage
	$(GO) build -trimpath -o $(BIN_DIR)/trace-hook ./cmd/trace-hook

app: frontend ## Build and ad-hoc sign desktop/build/bin/Trace Agent.app
	mkdir -p "$(APP_BUNDLE)/Contents/MacOS"
	cp $(DESKTOP_DIR)/build/darwin/Info.plist "$(APP_BUNDLE)/Contents/Info.plist"
	cd $(DESKTOP_DIR) && CGO_ENABLED=1 $(GO) build -tags desktop,production -trimpath -o "build/bin/Trace Agent.app/Contents/MacOS/trace-agent" .
	$(CODESIGN) --force --sign - --identifier $(BUNDLE_ID) "$(APP_BUNDLE)"
	$(CODESIGN) --verify --strict "$(APP_BUNDLE)"

package: ## Clean CI package build (npm ci + Trace Agent.app + macOS zip)
	$(MAKE) -C $(DESKTOP_DIR) package tools

native-smoke: ## Run macOS native persistence & lifecycle smoke test
	$(MAKE) -C $(DESKTOP_DIR) native-smoke

run: app ## Build (fast) and launch Trace Agent.app
	open "$(APP_BUNDLE)"

preview: ## Start Vite dev server for standalone UI preview (usage-preview.html)
	@if [ ! -d "$(FRONTEND_DIR)/node_modules" ]; then $(NPM) --prefix $(FRONTEND_DIR) ci; fi
	$(NPM) --prefix $(FRONTEND_DIR) run dev

test: test-go test-desktop ## Run root and desktop Go unit tests

test-go: ## Run Go unit tests with race detector
	$(GO) test -race -count=1 ./cmd/... ./internal/...

test-desktop: frontend ## Build frontend and run desktop Go tests
	cd $(DESKTOP_DIR) && $(GO) test -race -count=1 ./...

test-e2e: frontend ## Run Playwright Chromium end-to-end IA & Usage tests
	cd $(DESKTOP_DIR) && TRACE_IA_BROWSER=1 $(GO) test -v -count=1 -run '^TestDesktop(IA|UsageIA)$$' .

check: frontend ## Run desktop Makefile check suite
	$(MAKE) -C $(DESKTOP_DIR) check

clean: ## Remove generated binaries, app bundle, zip archive, and frontend dist
	rm -rf "$(APP_BUNDLE)" $(BIN_DIR)/Trace-Agent-macOS.zip $(FRONTEND_DIR)/dist
	@for bin in $(TOOLS); do rm -f "$(BIN_DIR)/$$bin"; done
