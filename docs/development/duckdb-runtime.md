# Go DuckDB Runtime Strategy

This project uses `github.com/marcboeker/go-duckdb`, which requires CGO.

## Build/runtime approach

- Keep Go server source in the root Go module (`cmd/`, `internal/`, `testdata/`).
- Build with `-tags duckdb` for production and integration runs.
- Standardize on a GCC-based CGO toolchain for Windows builds.

## Windows baseline

- Go toolchain: `go1.26+`.
- Compiler toolchain: MinGW-w64 GCC/G++ (WinLibs POSIX UCRT variant validated).
- Environment:
  - `CC=<path-to-gcc>`
  - `CXX=<path-to-g++>`

## CI baseline

- Linux CI uses `go run -tags duckdb` in workflow `go-port-ci`.
- Endpoint integration tests run against the live Go XMLA process.
- Race checks run via `go test -race ./...` with `CGO_ENABLED=1`.

## Operational guidance

- Do not mix MSVC-only clang with CGO DuckDB builds on Windows.
- Pin toolchain versions for release builds and record in release notes.
- Keep a smoke query in deployment checks to validate driver load and query execution.

## Runtime tuning defaults

The Go backend applies conservative automatic DuckDB tuning by default:

- `PIV_DUCKDB_AUTO_TUNE=1` is the default.
- `PIV_DUCKDB_THREADS=auto` or an unset thread value uses Go's current
  `GOMAXPROCS` as the DuckDB thread count.
- `PIV_DUCKDB_ENABLE_OBJECT_CACHE` defaults to the auto-tune setting, which
  helps repeated file-backed scans.
- `PIV_DUCKDB_MEMORY_LIMIT`, `PIV_DUCKDB_TEMP_DIRECTORY`, and
  `PIV_DUCKDB_PRESERVE_INSERTION_ORDER` remain explicit knobs for deployments
  that need memory/spill control or exact insertion-order semantics.

For cold benchmark runs, keep execute cache and prewarm disabled separately; the
DuckDB runtime knobs only control query execution, not XMLA response caching.
