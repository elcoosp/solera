GO      ?= go
GOFLAGS ?=

.PHONY: all check test fmt vet lint vuln tidy

all: check

# Run the full gate: formatting, vet, staticcheck, golangci-lint, tests, vuln scan.
check: fmt vet lint test vuln

fmt:
	@$(GO) fmt ./...

vet:
	@$(GO) vet $(GOFLAGS) ./...

lint:
	@$(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest run $(GOFLAGS) ./...

test:
	@$(GO) test -race $(GOFLAGS) ./...

vuln:
	@$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./...

tidy:
	@$(GO) mod tidy
