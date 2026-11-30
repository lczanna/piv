# Project Structure

The repository is organized around the product path first, then supporting
reference code and tools.

## Root Go Module

`go.mod`, `cmd/`, `internal/`, and `testdata/` live at the repository root so a
new contributor or LLM can run `go test ./...` immediately without discovering a
nested module.

- `cmd/` contains thin command entrypoints only.
- `internal/` contains product logic grouped by domain: server, XMLA, MDX, SQL,
  model, and inference.
- `testdata/` contains Go-owned protocol fixtures, replay fixtures, and binary
  transport fixtures.

## Python Reference

`python/` contains the old Python implementation. It remains importable through
`pyproject.toml`, but it is no longer the visual center of the repo.

## Support Directories

- `tools/`: scripts that maintain, benchmark, or validate the repository.
- `lab/`: reusable local investigation assets that are not product runtime.
- `tests/`: Python tests and public fixtures.
- `docs/`: human and LLM documentation, grouped by topic.
- `examples/`: example model configs and future example projects.
- `var/log/`: generated logs and local artifacts; ignored except `.gitkeep`.

## Naming Rules

- Use lower-case hyphenated docs filenames.
- Keep runtime package names short and domain-specific.
- Keep one-off captures out of git; promote only reusable fixtures into
  `testdata/`, `tests/fixtures/`, or `lab/reference/`.
- Prefer adding a short README at a boundary over encoding ownership in long
  filenames.
