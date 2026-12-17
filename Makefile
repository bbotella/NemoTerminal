# The checks every commit must pass. `make check` runs them all.
GO ?= go
CLEAN_ENV = env -u REX_BLOCK -u REX_SERVER -u REX_SESSION -u OSC7577_TOKEN

.PHONY: check fmt vet test cvt fuzz conformance spectrace

check: fmt vet spectrace test cvt fuzz conformance

fmt:
	@out=$$(gofmt -l $$(git ls-files '*.go')); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	$(GO) vet ./...
	GOOS=linux $(GO) vet ./internal/...
	cd third_party/cvt && $(GO) vet ./...

spectrace:
	$(GO) run ./tools/spectrace -check >/dev/null

test:
	$(CLEAN_ENV) $(GO) test -race -count=1 ./...

# The patched terminal engine is a module of its own: ./... does not reach it.
cvt:
	cd third_party/cvt && $(GO) test -race -count=1 ./...

# Short runs of the differential and robustness fuzz targets.
FUZZTIME ?= 10s
fuzz:
	cd third_party/cvt && $(GO) test -run '^$$' -fuzz '^FuzzReflowMatchesReference$$' -fuzztime $(FUZZTIME) .
	cd third_party/cvt && $(GO) test -run '^$$' -fuzz '^FuzzPackRoundTrip$$' -fuzztime $(FUZZTIME) .
	$(GO) test -run '^$$' -fuzz '^FuzzReflow$$' -fuzztime $(FUZZTIME) ./internal/vt
	$(GO) test -run '^$$' -fuzz '^FuzzFormat$$' -fuzztime $(FUZZTIME) ./internal/vt

conformance:
	for m in rex nemo rex-cli; do $(CLEAN_ENV) NEMO_IMPL=$$m $(GO) test -count=1 ./conformance/ || exit 1; done
