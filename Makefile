GO      ?= go
GOFLAGS ?=

# Tool versions are pinned; the Go toolchain is pinned by go.mod's toolchain line.
STATICCHECK_VERSION ?= v0.8.2
GOLANGCI_VERSION   ?= v2.16.0
GOVULN_VERSION     ?= v1.11.0

.PHONY: all check fmt fmt-check vet staticcheck lint test gates vuln tidy fuzz bench-abba

all: check

# Full gate: gofmt -l, vet, staticcheck, golangci-lint, race tests, invariant
# gates, govulncheck.
check: fmt-check vet staticcheck lint test gates vuln

fmt:
	@$(GO) fmt $(GOFLAGS) ./...

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	@$(GO) vet $(GOFLAGS) ./...

staticcheck:
	@$(GO) run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) $(GOFLAGS) ./...

lint:
	@$(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION) run $(GOFLAGS) ./...

test:
	@$(GO) test -race -count=1 $(GOFLAGS) ./...

# Named invariant gates (I1 exclusive, I2 durability, I3 zero-alloc).
gates:
	@$(GO) test -race -run TestExclusiveInvariant ./internal/mover/
	@$(GO) test -run 'TestAckedPutIsFsynced|TestAckedPutSurvivesRestart' ./internal/mover/
	@$(GO) test -run 'TestZeroAllocGet|TestGetZeroAllocs' ./...

vuln:
	@$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULN_VERSION) ./...

fuzz:
	@$(GO) test -fuzz=Fuzz -fuzztime=60s ./internal/proto/

# Interleaved ABBA benchmark between two refs (default HEAD~1 vs HEAD), 5 pairs.
A ?= HEAD~1
B ?= HEAD
PAIRS ?= 5
bench-abba:
	@sh bench/abba.sh $(A) $(B) $(PAIRS)

tidy:
	@$(GO) mod tidy
