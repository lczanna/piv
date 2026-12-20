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

## Support Directories

- `tools/`: Windows release build and installer check scripts.
- `docs/`: human and LLM documentation, grouped by topic.
- `examples/`: example model configs and future example projects.
- `var/log/`: generated logs and local artifacts; ignored except `.gitkeep`.

## Naming Rules

- Use lower-case hyphenated docs filenames.
- Keep runtime package names short and domain-specific.
- Keep one-off captures out of git; promote only reusable fixtures into
  `testdata/`.
- Prefer adding a short README at a boundary over encoding ownership in long
  filenames.
