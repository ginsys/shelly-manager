# Testing Guide

This document describes the comprehensive testing framework for the Shelly Manager project, including all available test commands and when to use them.

## Test Structure

```
├── internal/
│   ├── api/handlers_test.go           # API endpoint tests
│   ├── database/database_test.go      # Database operations tests
│   ├── discovery/discovery_test.go    # Device discovery tests
│   └── testutil/testutil.go          # Test utilities and helpers
└── cmd/shelly-manager/main_test.go    # Integration/CLI tests
```

## Test Command Groups

All test commands are organized into logical groups and defined in the `Makefile`. The GitHub Actions workflow calls `make test-ci` to ensure exact parity with local validation.

### 1. Basic Test Commands

#### `make test`
**Purpose**: Run basic tests in fast mode, skipping network-dependent tests  
**Command**: `SHELLY_SECURITY_VALIDATION_TEST_MODE=true CGO_ENABLED=1 go test -v -short ./...`  
**When to use**: 
- During development for quick feedback
- Default test command for local development
- When you want to run most tests but skip slow network tests

#### `make test-unit` 
**Purpose**: Run only unit tests (internal packages)  
**Command**: `SHELLY_SECURITY_VALIDATION_TEST_MODE=true CGO_ENABLED=1 go test -v -short ./internal/...`  
**When to use**:
- Testing business logic in isolation
- Fastest test execution (11 seconds)
- When working on internal package changes

#### `make test-integration`
**Purpose**: Run integration tests (cmd packages)  
**Command**: `SHELLY_SECURITY_VALIDATION_TEST_MODE=true CGO_ENABLED=1 go test -v -short ./cmd/...`  
**When to use**:
- Testing CLI commands and their integration
- After changes to command-line interfaces
- Verifying end-to-end functionality

### 2. Race Detection Tests

#### `make test-race`
**Purpose**: Run tests with race detection in fast mode  
**Command**: `SHELLY_SECURITY_VALIDATION_TEST_MODE=true CGO_ENABLED=1 go test -v -short -race ./...`  
**When to use**:
- Detecting concurrency issues during development
- Before working with goroutines or shared data

### 3. Coverage Tests

#### `make test-coverage`
**Purpose**: Generate test coverage report in fast mode  
**Command**: `SHELLY_SECURITY_VALIDATION_TEST_MODE=true CGO_ENABLED=1 go test -v -short -coverprofile=coverage.out ./...`  
**When to use**:
- Regular coverage checking during development
- Quick coverage feedback
- Generates `coverage.html` report

#### `make test-coverage-ci`
**Purpose**: Coverage testing optimized for CI/CD  
**Command**: `CGO_ENABLED=1 go test -v -race -short -timeout=20m -coverprofile=coverage.out -covermode=atomic ./...`  
**When to use**:
- CI/CD pipelines (used by GitHub Actions)
- Combines race detection with coverage
- Atomic coverage mode for better accuracy

#### `make test-coverage-check`
**Purpose**: Check if coverage meets minimum threshold (27.5%)  
**When to use**:
- Quality gates in CI/CD
- Ensuring minimum test coverage
- **Requires**: Existing `coverage.out` file

### 4. CI Tests

#### `make test-ci`
**Purpose**: Complete CI test suite with all validations (Go version → deps → coverage+race → coverage threshold → lint → frontend type-check ratchet → vitest)

**When to use**:
- Main CI/CD pipeline
- Comprehensive validation
- Quality gate enforcement

#### `make typecheck-check`

- **Purpose**: Frontend `vue-tsc` baseline ratchet. Runs the tooling's own parser tests, then compares per-file error counts against `ui/typecheck-baseline.json`.
- **Behaviour**: fails if any file's count rises, if a new file reports errors, **and** if counts drop — a drop means the baseline is stale and must be regenerated in the same PR with `cd ui && npm run typecheck:update-baseline`. That strictness is what makes each improvement permanent.
- **Note**: raw `npm run typecheck` is still red (30 known pre-existing errors, tracked by #260); `npm run typecheck:baseline` is the gate.

#### Database provider migration matrix (CI job `database-providers`)

- **Purpose**: tests that need a real server, such as those of the database
  upgrade, run against PostgreSQL and MySQL, not just SQLite.
- **Where**: the `database-providers` job in `.github/workflows/test.yml`, using
  health-checked `postgres:16` and `mysql:8` service containers. The job runs
  once for each database, with only that database's test host set.
- **Command**: the `go test` lines of that job in
  [test.yml](../../.github/workflows/test.yml), which pick the tests by name or
  name prefix.
- **Deliberately narrow**: the lines pick tests rather than running whole
  packages with the provider env vars set, because `POSTGRES_TEST_HOST` also
  switches on the repository's other env-gated PostgreSQL suites. Enabling those
  is a separate decision, not a side effect of this job.
- **Running it locally**, here one of those tests:

  ```bash
  docker run -d --rm --name pg -e POSTGRES_PASSWORD=postgres -p 55432:5432 postgres:16
  docker run -d --rm --name my -e MYSQL_ROOT_PASSWORD=root -p 53306:3306 mysql:8

  POSTGRES_TEST_HOST=127.0.0.1 POSTGRES_TEST_PORT=55432 \
  MYSQL_TEST_HOST=127.0.0.1 MYSQL_TEST_PORT=53306 \
    go test ./internal/database -run '^TestConfigTemplateScopeMigrationProviders$' -v
  ```

  Each provider skips with a clear message when its server is not configured, so
  the suite stays green on a workstation without containers. Fixtures use an
  isolated database per run and are dialect-specific — the SQLite legacy DDL is
  not portable verbatim.

### 5. Performance Tests

#### `make benchmark`
**Purpose**: Run benchmark tests  
**Command**: `SHELLY_SECURITY_VALIDATION_TEST_MODE=true CGO_ENABLED=1 go test -v -short -bench=. ./...`  
**When to use**:
- Performance regression testing
- Optimizing critical code paths
- Measuring performance improvements

### 6. Quality and Dependencies

#### `make lint`
**Purpose**: Run linting (go vet + golangci-lint)  
**Command**: `go vet ./... && golangci-lint run --timeout=5m`  
**When to use**:
- Basic code quality checking
- Before commits
- Quick formatting and basic issue detection

#### `make hooks-install`
**Purpose**: Install git pre-commit hook for automatic formatting  
**When to use**:
- Initial development setup
- Enable automatic code formatting before commits
- Ensure consistent code quality

#### `make hooks-uninstall`
**Purpose**: Remove git pre-commit hook  
**When to use**:
- Disable automatic formatting
- Troubleshooting commit issues

#### `make deps`
**Purpose**: Download and verify dependencies  
**Command**: `go mod download && go mod verify`  
**When to use**:
- Initial project setup
- CI/CD dependency installation
- Verifying dependency integrity

#### `make deps-tidy`
**Purpose**: Clean up go.mod  
**Command**: `go mod tidy`  
**When to use**:
- After adding/removing dependencies
- Cleaning up unused dependencies
- Preparing for commits

## GitHub Actions Integration

The GitHub Actions workflow (`test.yml`) uses these steps:

- Main test job: `make test-ci` (installs deps, runs coverage+race, enforces 27.5% threshold, runs lint via golangci-lint 2.15.0 read from `mise.toml`, enforces the frontend type-check ratchet, and runs vitest).
- Frontend Unit Tests job: `npm ci` → type-check baseline tooling tests → `vue-tsc` baseline ratchet → vitest with coverage. The tooling tests run first so a broken parser is reported as its own failure rather than as a gate verdict.
- Build job: `make build` and publish artifact.

## Command Selection Guide

**For Development**:
- Quick feedback: `make test`
- Unit testing: `make test-unit`
- Coverage checking: `make test-coverage`
- Race detection: `make test-race`

**Before Commits**:
- Full validation: `make test-ci`
- Race detection: `make test-race`
- Code quality: `make lint`

**Before Releases**:
- Performance check: `make benchmark`

**CI/CD Usage**:
- Main pipeline: `make test-ci`
- Coverage CI: `make test-coverage-ci`

## Coverage Thresholds and Environment

### Coverage Requirements
- **Minimum coverage**: 27.5% (enforced in CI)
- **Coverage check**: Automatically enforced with `make test-coverage-check`
- **Files generated**: `coverage.out`, `coverage.html`

### Environment Requirements
- **CGO_ENABLED=1**: Required for most tests (SQLite database functionality)
- **Go version**: 1.27+ (pinned in `.go-version`; workflows read it via `go-version-file`)
- **Optional tools**: 
  - `golangci-lint 2.15.0` for linting (pinned via `mise.toml`)
  - `bc` for coverage calculations

### Test Categories by Location
- **Unit tests**: `./internal/...` - Business logic, isolated testing
- **Integration tests**: `./cmd/...` - CLI commands, end-to-end functionality
- **All tests**: `./...` - Complete test suite

## Coverage Results

Current test coverage by package:
- **Database**: 94.4% - Excellent coverage of all CRUD operations
- **API**: 81.4% - Good coverage of HTTP handlers and routing
- **Discovery**: 53.0% - Core device discovery logic covered
- **Overall**: ~65% - Good foundation with room for improvement

## Test Categories

### Unit Tests (`internal/*/`)

**Database Tests** (`internal/database/database_test.go`):
- ✅ Database connection and migration
- ✅ Device CRUD operations 
- ✅ Constraint validation (unique IP addresses)
- ✅ Timestamp handling (CreatedAt, UpdatedAt)
- ✅ Error handling for invalid operations
- ✅ Multiple device management

**API Tests** (`internal/api/handlers_test.go`):
- ✅ All HTTP endpoints (GET, POST, PUT, DELETE)
- ✅ JSON serialization/deserialization
- ✅ Error responses (400, 404, 500)
- ✅ Request routing and parameter handling
- ✅ Integration with database layer

**Discovery Tests** (`internal/discovery/discovery_test.go`):
- ✅ HTTP scanner configuration and timeouts
- ✅ Gen1 and Gen2 device detection
- ✅ Device type classification (30+ device types)
- ✅ Network scanning with CIDR ranges
- ✅ Mock Shelly server responses
- ✅ Error handling and edge cases

### Integration Tests (`cmd/shelly-manager/main_test.go`)

**CLI Command Tests**:
- ✅ Help command output validation
- ✅ List command with empty/populated database
- ✅ Discovery command with network scanning
- ✅ Provision command (mock implementation)
- ✅ Server startup and configuration
- ✅ Config file handling (valid/invalid/missing)
- ✅ Error scenarios and timeouts

## Test Utilities

### Mock Servers (`internal/testutil/testutil.go`)

**MockShellyServer()** - Simulates Gen1 devices:
```json
{
  "type": "SHPLG-S",
  "mac": "A4CF12345678", 
  "auth": true,
  "fw": "20231219-134356"
}
```

**MockShellyGen2Server()** - Simulates Gen2+ devices:
```json
{
  "id": "shellyplusht-08b61fcb7f3c",
  "mac": "08B61FCB7F3C",
  "model": "SNSN-0013A",
  "gen": 2
}
```

### Helper Functions

- `TestDatabase(t)` - Creates in-memory SQLite for testing
- `TestDevice()` - Generates realistic test device data
- `TestConfig()` - Creates test configuration
- `TempDir(t)` - Creates temporary directories with cleanup
- `AssertNoError(t, err)` - Common assertion helpers

## Test Data

### Device Types Tested

The discovery tests validate correct classification of 30+ Shelly device types:

**Gen1 Devices**: SHPLG-S, SHSW-1, SHSW-PM, SHSW-25, SHIX3-1, SHDM-1, etc.
**Gen2 Devices**: SNSN-*, SPSW-*, SPSH-* pattern matching
**Pattern Matching**: plug, dimmer, sensor, controller, etc.

### Test Scenarios

- **Happy Path**: Valid devices, successful operations
- **Error Cases**: Invalid data, network timeouts, missing resources
- **Edge Cases**: Empty databases, malformed config files
- **Concurrency**: Race condition detection with `-race` flag
- **Performance**: Benchmarking with network operations

## Continuous Integration

### Pre-commit Checks
```bash
# Recommended before committing
make test-unit      # Fast feedback (11 seconds)
make test-coverage  # Full coverage report
```

### Required Before Commit
- Run `make test-ci` for local/CI parity (installs deps, runs coverage+race, enforces coverage threshold, lint, the frontend type-check ratchet, and vitest). This is the gate used by CI and should pass locally before committing or opening a PR.

### CI Pipeline Suggestions
```yaml
# Example GitHub Actions
- name: Run Tests
  run: |
    make test-unit
    make test-race
    make test-coverage
```

## Adding New Tests

### For New Features

1. **Unit Tests**: Add to relevant `internal/*/test.go` file
2. **API Tests**: Add endpoint tests to `api/handlers_test.go`
3. **Integration**: Add CLI tests to `cmd/*/main_test.go`

### Test Naming Conventions

```go
func TestFeatureName(t *testing.T)           // Basic functionality
func TestFeatureName_ErrorCase(t *testing.T) // Error scenarios  
func TestFeatureName_EdgeCase(t *testing.T)  // Edge cases
```

### Mock Usage

```go
// Use mock servers for external dependencies
server := testutil.MockShellyServer()
defer server.Close()

// Use test database for persistence
db := testutil.TestDatabase(t)
```

## Performance Testing

### Benchmarks

Current benchmarks test CLI command performance:

```bash
make benchmark
# BenchmarkListCommand-8    100    10.2ms/op
```

### Profiling

```bash
# CPU profiling
go test -cpuprofile=cpu.prof -bench=.
go tool pprof cpu.prof

# Memory profiling  
go test -memprofile=mem.prof -bench=.
go tool pprof mem.prof
```

## Future Improvements

### Areas for Enhanced Coverage

1. **Service Layer**: Add tests for `internal/service/` (0% coverage)
2. **Config Package**: Add tests for `internal/config/` (0% coverage)
3. **mDNS Discovery**: Real mDNS integration tests
4. **Network Scenarios**: Test with actual Shelly devices
5. **Error Propagation**: More comprehensive error path testing

### Test Infrastructure

1. **Test Containers**: Docker containers for integration testing
2. **Mock Device Farm**: Simulate multiple device types
3. **Performance Regression**: Automated performance monitoring
4. **Chaos Testing**: Network failure simulation

## Coverage Goals

- **Target**: 80%+ overall coverage
- **Critical Paths**: 90%+ for database and API packages
- **Integration**: All CLI commands and major workflows
- **Performance**: Benchmark coverage for critical operations

The testing framework provides a solid foundation for reliable development and ensures the Shelly Manager works correctly across all supported device types and usage scenarios.
