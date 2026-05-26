---
description: 'Go conventions specific to Canonical Telemetry repositories'
applyTo: '**/*.go,**/go.mod,**/go.sum'
---

# Go Conventions for Telemetry

These conventions supplement the generic Go instructions and apply specifically to Telemetry repositories.

## Key Conventions

- All config via environment variables — no config files
- Sentinel errors in `models/errors.go` with `errors.Is()` checks
- Domain interfaces defined in `internal/models/` (store, service, gateway)
- Wire dependencies in `main()` — no DI frameworks
- CI: reusable workflows from `canonical/telemetry-cicd-workflows`

## Naming

- Method receivers: short (one to three letters), abbreviate the type, consistent across all methods; never use `this` or `self`
- When a package exports a primary type, name its constructor `New` (`api.New()`, not `api.NewAPI()`)
- Always initialize structs with named fields (`Foo{Name: "x"}`), never positional (`Foo{"x"}`)

## Imports

Use the standard 3-group layout enforced by `gci`:

```go
import (
    // stdlib
    "context"
    "fmt"

    // external
    "github.com/caarlos0/env/v11"

    // internal
    "github.com/canonical/<repo>/internal/models"
)
```

## Configuration

Use `caarlos0/env/v11`. Define a single `Config` struct with nested sub-structs. Never pass the full `*config.Config` beyond `main()`; each subsystem receives only its config slice. Prefix env vars by domain: `MQTT_*`, `APP_*`, `POSTGRESQL_DB_*`, `FGA_*`.

```go
type Config struct {
    API struct {
        Port string `env:"APP_PORT" envDefault:"8080"`
    }
    PostgreSQL struct {
        Hostname string `env:"POSTGRESQL_DB_HOSTNAME,required"`
        Port     string `env:"POSTGRESQL_DB_PORT" envDefault:"5432"`
    }
}
```

## Logging

Use `log/slog` with JSON output and RFC 3339 timestamps. Read level from `LOG_LEVEL` env var. Use structured key-value pairs: `logger.Info("message", "key", value)`. Pass logger via constructor injection.

## Error Handling

Define sentinel errors in `internal/models/errors.go`. Ignoring errcheck on `defer r.Close()` for readable objects (e.g., `io.ReadCloser`, `*http.Response.Body`) is acceptable.

Use "cannot X" when a precondition prevents the operation, "failed to X" when an operation was attempted and did not succeed.

## Graceful Shutdown

Use `signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)` for cancellation. Shutdown HTTP servers with a 5s timeout. Close database pools in deferred cleanup.

For a single-server service, spawn a goroutine that waits on `<-ctx.Done()` then calls `server.Shutdown`, and let `server.Start()` be the blocking call. No errgroup needed.

Use `errgroup.WithContext` only when you have 2+ independently failable goroutines and want "first error cancels all" (e.g., MQS runs both an HTTP server and a periodic cleanup worker).

## Context Propagation

- Every function doing I/O or calling a service must accept `context.Context` as its first parameter and propagate it through the call chain
- Do not store application data in context values; context is for request-scoped metadata like trace IDs and cancellation
- Pass `context.Context` through call chains for cancellation and timeouts

## Interfaces and Models

- Define all interfaces in `internal/models/` — stores, services, gateways
- Define interfaces where they are used, not where they are implemented; an interface should capture exactly the behavior the consumer depends on
- Keep interfaces small and focused
- Use `context.Context` as first parameter in all interface methods
- Return domain types, not database types
- Use pointer receivers for methods that modify state

## Common Dependencies

| Purpose | Package | Import |
|---------|---------|--------|
| Config | caarlos0/env | `github.com/caarlos0/env/v11` |
| UUID | Google UUID | `github.com/google/uuid` |
| Testing | Testify | `github.com/stretchr/testify` |
| Logging | slog | `log/slog` (stdlib) |
