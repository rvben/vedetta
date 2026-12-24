.PHONY: build build-capi build-hwaccel require-deploy-config build-deploy build-release verify-version run test test-js test-audio-bench test-cry-model test-browser vendor-web check-vendor test-race bench rtmdet-model rfdetr-model dfine-model coreml-model face-model lint lint-install vet vulncheck vulncheck-install clean fmt check check-deps generate check-generated docker-build docker-push docker-build-hwaccel docker-push-hwaccel deploy deploy-built test-deploy release-patch release-minor release-major

BINARY := vedetta
BUILD_DIR := ./build
DOCKER_IMAGE := ghcr.io/rvben/vedetta
# Overridable so the release workflow can inject the tag it is building. A
# runner checkout may not carry enough history for git describe to name the
# tag, and a build must never be published under a version it guessed.
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags="-X main.Version=$(VERSION)"

# Deployment identity is personal and machine-specific: a signing certificate
# names a developer account, and the host names a private machine. Neither
# belongs in a public repository, so both are read from an untracked
# Makefile.local. Copy deploy/Makefile.local.example to Makefile.local and fill
# in your own values; only the deploy targets read them, so every other target
# works without the file.
-include Makefile.local
CODESIGN_IDENTITY ?= UNSET
CODESIGN_IDENTIFIER ?= UNSET
DEPLOY_HOST ?= UNSET
DEPLOY_PORT ?= 5050
# Use the builder's patch level for native builds and standalone go installs.
# The go directive sets the minimum, and upd tracks the Docker image tag.
export GOTOOLCHAIN ?= go$(shell awk -F '[:-]' '/^FROM golang:/ {print $$2; exit}' Dockerfile)
DEPS_BIN := $(abspath $(BUILD_DIR)/dependency-tools/bin)
UV_VERSION := 0.13.15# upd: pypi uv
GOLANGCI_LINT_VERSION := v2.16.0# upd: go github.com/golangci/golangci-lint/v2
GOVULNCHECK_VERSION := v1.11.0# upd: go golang.org/x/vuln
OAPI_CODEGEN_VERSION := v2.9.0# upd: go github.com/oapi-codegen/oapi-codegen/v2
OAPI_CODEGEN := go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) --config oapi-codegen.yaml openapi.yaml
PYTHON_VERSION := 3.15
COREML_PYTHON_VERSION := 3.14
ONNXRUNTIME_VERSION := 1.32.0# upd: pypi onnxruntime
COREML_ONNX_MODEL ?= internal/detect/models/yolov8n.onnx
RFDETR_REVISION := eae21cee0687a91bcf9fa071605c48d7705d2d91
RFDETR_SOURCE ?=
DFINE_REVISION := 89df95b0e8575ff9879f13351bafe69bbe8e6823
DFINE_SOURCE ?=
PREPARE_MODEL := uv run --no-project --python $(COREML_PYTHON_VERSION) --with onnxruntime==$(ONNXRUNTIME_VERSION) --with onnx --with onnxsim --with numpy python

build:
	go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY) ./cmd/vedetta

# Fails before doing any work when Makefile.local is missing, so the error
# names the file to create instead of surfacing as a codesign or ssh failure
# further in.
require-deploy-config:
	@missing=""; \
	[ "$(CODESIGN_IDENTITY)" = "UNSET" ] && missing="$$missing CODESIGN_IDENTITY"; \
	[ "$(CODESIGN_IDENTIFIER)" = "UNSET" ] && missing="$$missing CODESIGN_IDENTIFIER"; \
	[ "$(DEPLOY_HOST)" = "UNSET" ] && missing="$$missing DEPLOY_HOST"; \
	if [ -n "$$missing" ]; then \
		echo "deploy needs:$$missing"; \
		echo "copy deploy/Makefile.local.example to Makefile.local and fill in your values"; \
		exit 1; \
	fi; \
	exit 0

build-deploy: require-deploy-config
	GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w -X main.Version=$(VERSION)" -o $(BUILD_DIR)/$(BINARY)-arm64 ./cmd/vedetta
	codesign --force --sign "$(CODESIGN_IDENTITY)" --identifier "$(CODESIGN_IDENTIFIER)" $(BUILD_DIR)/$(BINARY)-arm64

deploy: build-deploy

# Keep the signed build intact when retries or a separate verification step
# precede activation. The upload directory is private and on the target volume.
deploy deploy-built: require-deploy-config
	@set -eu; \
	binary="$(BUILD_DIR)/$(BINARY)-arm64"; \
	digest=$$(shasum -a 256 "$$binary"); \
	stage=$$(ssh "$(DEPLOY_HOST)" 'cd vedetta && umask 077 && mktemp -d .deploy.XXXXXXXX'); \
	case "$$stage" in *[!a-zA-Z0-9._-]*|'') echo "Invalid upload directory" >&2; exit 1;; esac; \
	scp "$$binary" "$(DEPLOY_HOST):vedetta/$$stage/candidate"; \
	ssh "$(DEPLOY_HOST)" "cd vedetta && /usr/bin/python3 - $$stage $${digest%% *} $(DEPLOY_PORT)" < deploy/activate.py

test-deploy:
	uv run --no-project --python $(PYTHON_VERSION) python -B -m unittest discover -s deploy -p 'test_*.py'

# Binaries attached to the GitHub release. They carry the same -X main.Version
# as every other build path, so a downloaded binary can name itself in a bug
# report and the update checker can compare it against the latest release.
build-release:
	GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY)-linux-amd64 ./cmd/vedetta
	GOOS=linux GOARCH=arm64 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY)-linux-arm64 ./cmd/vedetta
	go run ./cmd/vedetta licenses > $(BUILD_DIR)/THIRD_PARTY_NOTICES.txt

# Prove a build reports the version it was built with. A missing -X flag is
# invisible until a user reports "Version dev", and it disables the update
# checker for exactly the people it exists for, so the release gates on this.
# The check compares against the expected version rather than only rejecting
# "dev": matching a specific string cannot pass on a build that reports
# something else wrong, and the second clause keeps it from passing vacuously
# when VERSION itself degraded to "dev".
verify-version: build
	@reported=$$($(BUILD_DIR)/$(BINARY) --version); \
	if [ "$$reported" != "$(VERSION)" ]; then \
		echo "version check failed: binary reports '$$reported', expected '$(VERSION)'"; \
		exit 1; \
	fi; \
	if [ "$$reported" = "dev" ]; then \
		echo "version check failed: binary reports 'dev'"; \
		exit 1; \
	fi; \
	echo "version check passed: $$reported"

build-capi:
	go build -tags cgo_onnxruntime $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY) ./cmd/vedetta

# Opt-in Linux hardware decode (VA-API for Intel/AMD, NVDEC for NVIDIA). Both
# backends build against libavcodec/libavutil/libva development libraries only
# (see contrib/setup-hwaccel-ubuntu.sh); NVDEC loads the NVIDIA driver at runtime
# and needs no CUDA toolkit to compile.
build-hwaccel:
	CGO_ENABLED=1 go build -tags hwaccel $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY)-hwaccel ./cmd/vedetta

run: build
	$(BUILD_DIR)/$(BINARY) -config config.example.yml

test: test-js test-audio-bench
	go test ./...

# Evaluation logic needs no ML packages or model downloads in CI. uv supplies
# the interpreter, so the result does not depend on which python3 is on PATH.
test-audio-bench:
	uv run --no-project --python $(PYTHON_VERSION) python -m unittest discover -s tools/audiobench -p 'test_*.py'

# Explicit reference-model parity, and proof that a remembered constant window
# carries the model's own score; never downloads assets during normal checks.
test-cry-model:
	@test -n "$(VEDETTA_CRY_MODEL)" -a -n "$(VEDETTA_CRY_FIXTURES)" || (echo "Set VEDETTA_CRY_MODEL and VEDETTA_CRY_FIXTURES; see tools/audiobench/README.md"; exit 1)
	go test ./internal/cry -run 'TestReferenceParity|TestRememberedScoreIsTheModelScore' -count=1 -v

# Browser-side pure logic (no DOM) is extracted into standalone modules and
# unit-tested with the Node built-in test runner so it runs locally and in CI
# with no extra toolchain.
test-js:
	node --test internal/api/static/*.test.js

# Commit these files so a Go build needs neither Node nor the npm registry.
WEB_LIB := internal/api/static/lib
vendor-web:
	npm ci --ignore-scripts --no-audit --no-fund
	mkdir -p $(WEB_LIB)
	cp node_modules/hls.js/dist/hls.min.js $(WEB_LIB)/
	cp node_modules/htmx.org/dist/htmx.min.js $(WEB_LIB)/
	cp node_modules/hls.js/LICENSE $(WEB_LIB)/hls.LICENSE
	cp node_modules/htmx.org/LICENSE $(WEB_LIB)/htmx.LICENSE

# The required browser check must test the bytes selected by the lockfile.
check-vendor:
	@cmp node_modules/hls.js/dist/hls.min.js $(WEB_LIB)/hls.min.js && \
	cmp node_modules/htmx.org/dist/htmx.min.js $(WEB_LIB)/htmx.min.js && \
	cmp node_modules/hls.js/LICENSE $(WEB_LIB)/hls.LICENSE && \
	cmp node_modules/htmx.org/LICENSE $(WEB_LIB)/htmx.LICENSE || \
	{ echo "Run make vendor-web and commit the updated libraries."; exit 1; }

# Real camera-page interaction coverage in mobile Chromium and WebKit. Install
# the pinned browser runtimes once with: npx playwright install chromium webkit firefox
test-browser: check-vendor
	npm run test:browser

# Race-enabled run of the full Go suite. The detector instruments every memory
# access, so this catches concurrency bugs the plain run cannot - the server
# lifecycle and fan-out paths are only exercised safely under -race. This is the
# CI gate's test step; `make test` stays race-free for a fast local loop.
test-race:
	go test -race ./...

bench:
	go test ./internal/detect/ -bench=. -benchmem -count=1
	go test ./internal/stream/ -run '^$$' -bench '^BenchmarkRepublish$$' -benchmem -count=1
	go test ./internal/media/ -run '^$$' -bench '^BenchmarkRecordingG711ToPCM$$' -benchmem -count=1

# Rewrite the published RF-DETR nano export into a model Vedetta's backends can
# run. Download the source yourself from
# https://huggingface.co/onnx-community/rfdetr_nano-ONNX at $(RFDETR_REVISION).
rfdetr-model:
	@test -n "$(RFDETR_SOURCE)" || (echo "Set RFDETR_SOURCE to onnx/model.onnx from https://huggingface.co/onnx-community/rfdetr_nano-ONNX/tree/$(RFDETR_REVISION)"; exit 1)
	$(PREPARE_MODEL) tools/detr/rfdetr.py "$(RFDETR_SOURCE)" internal/detect/models/rfdetr-nano.onnx

# Rewrite the published D-FINE nano export into a model Vedetta's backends can
# run. Download the source yourself from
# https://huggingface.co/onnx-community/dfine-nano-coco-ONNX at $(DFINE_REVISION).
dfine-model:
	@test -n "$(DFINE_SOURCE)" || (echo "Set DFINE_SOURCE to onnx/model.onnx from https://huggingface.co/onnx-community/dfine-nano-coco-ONNX/tree/$(DFINE_REVISION)"; exit 1)
	$(PREPARE_MODEL) tools/detr/dfine.py "$(DFINE_SOURCE)" internal/detect/models/dfine-nano.onnx

# Convert OpenMMLab's RTMDet-tiny checkpoint to ONNX. Download it yourself from
# the address tools/rtmdet/rtmdet.py names. The same source gives the same
# bytes, whose checksum is rtmdetTinySHA256.
rtmdet-model:
	@test -n "$(RTMDET_SOURCE)" || (echo "Set RTMDET_SOURCE to the RTMDet-tiny checkpoint; see tools/rtmdet/rtmdet.py"; exit 1)
	uv run --no-project --python $(PYTHON_VERSION) --with onnx --with numpy \
		python tools/rtmdet/rtmdet.py "$(RTMDET_SOURCE)" internal/detect/models/rtmdet-tiny.onnx

# Convert an ONNX detection model into the archive the coreml backend loads
# (macOS only: the conversion is ONNX Runtime's Core ML translation). Two
# exports are never the same bytes, so after publishing a new one update its
# checksum in internal/detect/pinned_models.go to the one this prints. Set
# COREML_ONNX_MODEL to convert another model than the default one. Runs on
# Python $(COREML_PYTHON_VERSION) rather than $(PYTHON_VERSION) because
# onnxruntime publishes no wheel for the newer one.
coreml-model:
	uv run --no-project --python $(COREML_PYTHON_VERSION) --with onnxruntime==$(ONNXRUNTIME_VERSION) --with numpy \
		python tools/coreml/export.py "$(COREML_ONNX_MODEL)" "internal/detect/models/$(basename $(notdir $(COREML_ONNX_MODEL)))-coreml.zip"

# Convert Intel's face-reidentification-retail-0095, which face recognition
# downloads, from OpenVINO IR to ONNX. Download the .xml and .bin file yourself
# from the FP32 directory that tools/face/reidentification.py names. The same
# source gives the same bytes, whose checksum is faceEmbedderSHA256.
face-model:
	@test -n "$(FACE_SOURCE)" || (echo "Set FACE_SOURCE to face-reidentification-retail-0095.xml, with the .bin file beside it; see tools/face/reidentification.py"; exit 1)
	uv run --no-project --python $(COREML_PYTHON_VERSION) --with onnxruntime==$(ONNXRUNTIME_VERSION) --with onnx --with openvino --with numpy \
		python tools/face/reidentification.py "$(FACE_SOURCE)" internal/detect/models/face-reidentification-retail-0095.onnx

# Install the linter CI uses. The version is pinned because an unpinned
# "@latest" lets a golangci-lint release turn main red with no change to this
# repository, and makes a local `make lint` disagree with CI about the same
# commit. Bump it deliberately, after running the new version here.
lint-install:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

lint:
	@installed=$$(golangci-lint version --short 2>/dev/null || echo none); \
	if [ "v$$installed" != "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "warning: golangci-lint v$$installed differs from the pinned $(GOLANGCI_LINT_VERSION) that CI runs; 'make lint-install' to match"; \
	fi
	golangci-lint run ./...

# The standard analyzers, with unsafeptr off.
#
# Three call sites in internal/media hand OpenH264 addresses back to Go as
# uintptr on purpose: the memory belongs to the C library, so storing it in a
# Go pointer type would hand the garbage collector a foreign address to trace.
# vet's unsafeptr analyzer cannot see that the address is not a Go pointer and
# has no per-line suppression, so it reports all three on every run and `go vet`
# has been red on main with nobody able to act on it.
#
# golangci-lint is the source of truth for unsafeptr. It runs the same analyzer
# over the same packages, it honours the //nolint:govet marker beside each
# documented site, and it therefore still fails on a new misuse anywhere in the
# tree. This target covers everything else vet checks.
vet:
	go vet -unsafeptr=false ./...

# Install the vulnerability scanner CI uses. Pinned for the same reason the
# linter is: an unpinned "@latest" lets a scanner release change the verdict on
# an unchanged tree. The vulnerability database is still fetched fresh on every
# run, which is the part that must not be pinned.
vulncheck-install:
	go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# Report known vulnerabilities that are reachable from this module's code.
# govulncheck resolves the call graph, so a finding means the vulnerable
# function is actually callable here, not merely present in the dependency
# graph. Run on its own rather than from check: it needs network access to
# fetch the vulnerability database, and its verdict changes when an advisory is
# published rather than when the code changes. CI runs it as a separate job so
# a new advisory is reported without gating a release on it.
vulncheck:
	@if ! command -v govulncheck >/dev/null 2>&1; then \
		echo "govulncheck not found, installing $(GOVULNCHECK_VERSION)"; \
		$(MAKE) vulncheck-install; \
	fi
	govulncheck ./...

clean:
	rm -rf $(BUILD_DIR)
	rm -f vedetta.db

fmt:
	gofmt -w .

generate:
	cd internal/api && $(OAPI_CODEGEN)

# Compare against the pinned generator without rewriting the checkout.
check-generated:
	@set -eu; \
	tmp=$$(mktemp -d); \
	trap 'rm -f "$$tmp/openapi.yaml" "$$tmp/oapi-codegen.yaml" "$$tmp/generated.go" "$$tmp/go.mod" "$$tmp/go.sum"; rmdir "$$tmp"' EXIT; \
	cp go.mod go.sum internal/api/openapi.yaml internal/api/oapi-codegen.yaml "$$tmp/"; \
	(cd "$$tmp" && $(OAPI_CODEGEN)); \
	cmp internal/api/generated.go "$$tmp/generated.go"

# License texts of the Go code in the binaries, embedded and printed by
# `vedetta licenses`. A dependency update that adds a module or changes a
# license fails check-licenses, so that someone reads the new terms before
# running `make licenses`.
LICENSES := internal/api/static/licenses.txt
.PHONY: licenses check-licenses
licenses:
	go run ./tools/licenses -out $(LICENSES)

check-licenses:
	@set -eu; \
	mkdir -p $(BUILD_DIR); \
	go run ./tools/licenses -out $(BUILD_DIR)/licenses.txt; \
	cmp $(LICENSES) $(BUILD_DIR)/licenses.txt || \
	{ echo "Third-party licenses changed. Read them with: diff $(LICENSES) $(BUILD_DIR)/licenses.txt"; \
	echo "Then run make licenses and commit the result."; exit 1; }

# The local pre-push gate. Deliberately excludes vulncheck: every target here
# runs offline against the code in the working tree, so the gate answers "is my
# change sound" and nothing else. vulncheck depends on a database fetched over
# the network and on advisories published after the code was written, so a
# newly disclosed CVE would redden an unchanged tree and, because the release
# job needs this target, silently block publication.
check: lint vet check-licenses test-js test-vendor-sync test-audio-bench test-deploy test-race

# Validate the proposed pins in an isolated tool directory. The updater
# rejects changes to its proposal, so use read-only module and codegen checks.
check-deps:
	go mod verify
	go mod tidy -diff
	npm ci --ignore-scripts --no-audit --no-fund
	python3 -m venv $(BUILD_DIR)/dependency-tools
	$(DEPS_BIN)/python -m pip install --disable-pip-version-check uv==$(UV_VERSION)
	$(DEPS_BIN)/uv pip compile --python-version 3.12 --only-binary=:all: tools/audiobench/requirements.txt >/dev/null
	GOBIN="$(DEPS_BIN)" $(MAKE) lint-install vulncheck-install
	PATH="$(DEPS_BIN):$$PATH" $(MAKE) check-generated check

docker-build:
	docker build --build-arg VERSION=$(VERSION) -t $(DOCKER_IMAGE):$(VERSION) -t $(DOCKER_IMAGE):latest .

docker-push:
	docker push $(DOCKER_IMAGE):$(VERSION)
	docker push $(DOCKER_IMAGE):latest

# Hardware-accelerated image variant (VA-API + NVDEC, linux/amd64). Includes
# libva and an LGPL build of libavcodec, so it is larger than the default
# image; pull it only on hosts that pass through a GPU (--device /dev/dri or --gpus all).
# Doubles as the CI compile-check for the -tags hwaccel build path.
docker-build-hwaccel:
	docker build --build-arg VERSION=$(VERSION) -f Dockerfile.hwaccel -t $(DOCKER_IMAGE):$(VERSION)-hwaccel -t $(DOCKER_IMAGE):hwaccel .

docker-push-hwaccel:
	docker push $(DOCKER_IMAGE):$(VERSION)-hwaccel
	docker push $(DOCKER_IMAGE):hwaccel

release-patch:
	vership bump patch

release-minor:
	vership bump minor

release-major:
	vership bump major

# Private QA inputs stay outside git. The renderer writes a fresh desktop
# and mobile set to VEDETTA_OUTPUT, reading UI files from VEDETTA_STATIC.
.PHONY: check-screens check-live
check-screens:
	@set -eu; test -n "$(REVIEW_RENDERER)" && test -n "$(REVIEW_BASELINE)" || { echo "Set REVIEW_RENDERER and REVIEW_BASELINE"; exit 1; }; \
	out=$$(mktemp -d); echo "Screenshots in $$out"; \
	(cd "$$(dirname "$(REVIEW_RENDERER)")" && VEDETTA_STATIC="$(CURDIR)/internal/api/static" VEDETTA_OUTPUT="$$out" node "$$(basename "$(REVIEW_RENDERER)")"); \
	node tools/review/compare.cjs "$(REVIEW_BASELINE)" "$$out"

check-live:
	@node tools/review/live-check.cjs

.PHONY: sync-upd-web test-vendor-sync
sync-upd-web:
	python3 tools/dependencies/vendor.py

test-vendor-sync:
	python3 -B -m unittest discover -s tools/dependencies
