---
description: 'Testing conventions for Canonical Telemetry Go repositories'
applyTo: '**/*_test.go'
---

# Testing Conventions for Telemetry

## Test Organization

- Test files live next to the code they test (`*_test.go` in same package)
- Use `export_test.go` to expose private functions for external test packages
- Separate unit tests (mocks) from integration tests (real infrastructure)

## Test Naming

- Test functions: `Test<Operation>_<Scenario>_<Outcome>` (e.g., `TestManageSessions_Create_Success`, `TestExchange_SessionNotFound`)
- Subtests: `t.Run("descriptive case name", ...)`
- Test suites: `TestXxxSuite` with `suite.Run(t, new(XxxSuite))`

## Table-Driven Tests

Use table-driven tests for multiple cases:

```go
func TestCreateResource(t *testing.T) {
    testCases := []struct {
        name           string
        input          CreateRequest
        expectedStatus int
        setupMock      func(*MockService)
    }{
        {
            name:           "success",
            input:          CreateRequest{Name: "test"},
            expectedStatus: http.StatusCreated,
            setupMock: func(m *MockService) {
                m.On("Create", mock.Anything, mock.Anything).Return(&Resource{}, nil)
            },
        },
        {
            name:           "validation error",
            input:          CreateRequest{},
            expectedStatus: http.StatusBadRequest,
            setupMock:      func(m *MockService) {},
        },
    }

    for _, tc := range testCases {
        t.Run(tc.name, func(t *testing.T) {
            svc := &MockService{}
            tc.setupMock(svc)
            // ... test body
            svc.AssertExpectations(t)
        })
    }
}
```

## Mocking with Testify

- Use `testify/mock` for interface mocks
- Place mocks in a `mock/` subpackage or inline in test files
- Pattern: `.On("Method", args...).Return(results...)`
- Always call `mock.AssertExpectations(t)` at end of test

```go
type MockStore struct {
    mock.Mock
}

func (m *MockStore) GetByID(ctx context.Context, id string) (models.Resource, error) {
    args := m.Called(ctx, id)
    return args.Get(0).(models.Resource), args.Error(1)
}
```

## Test Isolation

- Use `t.TempDir()` for temporary files
- Use `t.Setenv()` for environment variables (scoped to test)
- Prefer `t.Cleanup()` over `defer` for cleanup — `defer` runs when the enclosing function returns, but `t.Cleanup()` runs when the test (including subtests) completes, making it safe for setup helpers and table-driven tests
- Never rely on test execution order
- Each test case should be independent

## Assertions

- Use `testify/require` (fail fast) + `testify/assert`
- Prefer `require.NoError(t, err)` over `assert.NoError` for errors that would make subsequent assertions meaningless

## Code Coverage

- **Minimum**: 80% line coverage
- **Target**: 90% line coverage
- Check coverage locally before pushing: `go test -cover ./...`
- Generate detailed report: `go test -coverprofile=coverage.out ./... && go tool cover -html=coverage.out`

## Running Tests

```bash
go test -v ./...              # All tests with verbose output
go test -race ./...           # With race detector (CI default)
go test -v -cover ./...       # With coverage
go test -run TestSpecific ./internal/...        # Specific test
```

## Race Detection

All CI pipelines run `go test -race ./...`. Always verify your code passes the race detector locally before pushing.

## Bug Fix Coverage

Bug fixes must be accompanied by new tests that fail before the fix and pass after. This prevents regressions and documents the exact failure scenario.
