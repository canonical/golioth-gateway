---
description: 'Contributing workflow, CI expectations, and code quality rules for Telemetry repos'
applyTo: '**/*.go,**/*.yml,**/*.yaml'
---

# Contributing to Telemetry

## CI Pipeline

All repos share reusable workflows from `canonical/telemetry-cicd-workflows`. Every PR triggers:

1. **`go mod tidy`** — checked for tidiness (fails if go.sum changes)
2. **`go build ./...`** — must compile
3. **`golangci-lint`** — ~26 linters (see below)
4. **`go test -race ./...`** — unit + integration tests with race detector
5. **`govulncheck`** — vulnerability scanning
6. **Trivy** — dependency/image vulnerability scanning
7. **Dependency review** — fails on moderate+ severity

## Linting (golangci-lint)

### Enabled Linters (~26)

```
asasalint, asciicheck, bidichk, decorder, dogsled, dupword,
errchkjson, errname, ginkgolinter, gocheckcompilerdirectives,
goconst, gocritic, godot, godox, goprintffuncname, govet,
importas, ineffassign, loggercheck, makezero, mirror,
misspell, nakedret, staticcheck, unused, whitespace
```

### Key Rules

- **gocritic**: `importShadow`, `httpNoBody`, `builtinShadow`, `exposedSyncMutex` enabled
- **errname**: error type names must end in `Error`, error vars must start with `Err`
- **staticcheck**: ST1000, ST1003, ST1020-ST1022 disabled (naming convention checks)
- **misspell**: `mosquitto` excluded (domain term)
- **importas**: `no-unaliased: true` — require aliases for non-standard imports

### Formatters

- **gofumpt** — stricter gofmt
- **goimports** — auto-manage imports
- **gci** — import grouping (stdlib, external, internal)

### Running Locally

```bash
golangci-lint run ./...       # Check
golangci-lint run --fix ./... # Auto-fix formatting
```

## Git Workflow

- Branch from `main`
- Commit messages: imperative mood, concise (`Add device registration endpoint`)
- Keep commits focused — one logical change per commit
- Ensure `go mod tidy` is clean before pushing
- All tests pass locally with `go test -race ./...`

## Code Review Checklist

Before submitting a PR, verify:

- [ ] `go build ./...` succeeds
- [ ] `go test -race ./...` passes
- [ ] `golangci-lint run ./...` passes
- [ ] `go mod tidy` produces no changes
- [ ] New code has appropriate test coverage (minimum 80%, target 90%)
- [ ] Error handling follows sentinel error patterns
- [ ] Error messages use "cannot X" / "failed to X" convention
- [ ] Structured logging with slog (no fmt.Println)
- [ ] Config changes use env vars with `caarlos0/env` tags
- [ ] No positional struct initialization (use named fields)
- [ ] `context.Context` propagated through all I/O call chains
- [ ] SQL uses parameterized queries (no string interpolation)
- [ ] Database changes include tern migrations
- [ ] API changes include handler tests
- [ ] Bug fixes include tests that fail before the fix


