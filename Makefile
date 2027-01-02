# The checks every commit must pass. `make check` runs them all.
GO ?= go
CLEAN_ENV = env -u REX_BLOCK -u REX_SERVER -u REX_SESSION -u OSC7577_TOKEN

.PHONY: check fmt tidy vet test fuzz conformance spectrace licenses ghostty ghostty-test

check: fmt tidy vet spectrace licenses test fuzz conformance

# go.mod and go.sum must be what `go mod tidy` makes of them.
tidy:
	$(GO) mod tidy -diff

fmt:
	@out=$$(gofmt -l $$(git ls-files --cached --others --exclude-standard '*.go')); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	$(GO) vet ./...
	GOOS=linux $(GO) vet ./internal/...

spectrace:
	$(GO) run ./tools/spectrace -check >/dev/null

# Every component compiled in has a licence that constitution §5.3 allows
# (tools/licenses; release builds also write the licences file with it).
licenses:
	$(GO) run ./tools/licenses >/dev/null

test:
	$(CLEAN_ENV) $(GO) test -race -count=1 ./...

# Short runs of the differential and robustness fuzz targets.
FUZZTIME ?= 10s
fuzz:
	$(GO) test -run '^$$' -fuzz '^FuzzReflowMatchesReference$$' -fuzztime $(FUZZTIME) ./third_party/cvt
	$(GO) test -run '^$$' -fuzz '^FuzzPackRoundTrip$$' -fuzztime $(FUZZTIME) ./third_party/cvt
	$(GO) test -run '^$$' -fuzz '^FuzzReflow$$' -fuzztime $(FUZZTIME) ./internal/vt
	$(GO) test -run '^$$' -fuzz '^FuzzFormat$$' -fuzztime $(FUZZTIME) ./internal/vt
	$(GO) test -run '^$$' -fuzz '^FuzzEscTracker$$' -fuzztime $(FUZZTIME) ./internal/server

conformance:
	for m in rex nemo rex-cli nemo-cli; do $(CLEAN_ENV) NEMO_IMPL=$$m $(GO) test -count=1 ./conformance/ || exit 1; done

# Optional, and not part of `make check`: the libghostty-vt engine
# (spec/architecture/libghostty-vt.md). `make ghostty` fetches a pinned Zig
# and libghostty-vt into ~/.cache/nemo/ghostty and builds the library there;
# `make ghostty-test` runs the engine's tests and the conformance suite in
# nemo mode with the ghostty build tag (needs cgo).
ghostty:
	tools/ghostty/build-libghostty-vt.sh

ghostty-test:
	pc=$$(tools/ghostty/build-libghostty-vt.sh | sed -n 's/^PKG_CONFIG_PATH=//p') && \
	PKG_CONFIG_PATH=$$pc CGO_ENABLED=1 $(CLEAN_ENV) $(GO) test -tags ghostty -count=1 ./internal/vt/ ./internal/server/ ./internal/tui/... && \
	PKG_CONFIG_PATH=$$pc CGO_ENABLED=1 $(CLEAN_ENV) NEMO_IMPL=nemo $(GO) test -tags ghostty -count=1 ./conformance/ && \
	$(GO) run ./tools/licenses -tags ghostty >/dev/null
