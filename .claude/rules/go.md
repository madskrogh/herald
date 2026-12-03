---
paths:
  - "**/*.go"
  - "go.mod"
---

# Go conventions

Follow Effective Go and the Go Code Review Comments wiki. On top of those:

## Style

- Wrap errors with context: `fmt.Errorf("load endpoint %s: %w", id, err)`. Use `%w` (not `%v`) when callers may need `errors.Is`/`errors.As`. Don't log and return the same error.
- `context.Context` is the first parameter, named `ctx`. Never store it in a struct.
- Define interfaces where they are consumed, keep them small, and return concrete types.
- Standard library first. A new dependency needs a reason the standard library can't meet; the chosen stack is listed under "Built with" in `docs/service.md`.
- Log with `log/slog`. Pass the logger in; don't use the global default in library code.
- Checks that read spans from ClickHouse run `.sql` files over its HTTP interface with `net/http`, passing values as ClickHouse query parameters; never build SQL strings in Go (ADR 0006). sqlc doesn't support ClickHouse, so the rule below covers Postgres only.
- Postgres access goes through sqlc queries in `.sql` files; never build SQL strings in Go (ADR 0005). Three exceptions, each with a comment saying why:
  - DDL on identifiers in test helpers (`CREATE DATABASE` for a test's own database). Identifiers can't be query parameters.
  - Fixed bootstrap statements in the migrate step (`CREATE SCHEMA`, the advisory lock around the migrations): literals with no values in them.
  - A test that checks how a row is stored when the package's API deliberately can't show it (only a hash of an API key is stored): a fixed, read-only `SELECT`.
- A method with no production caller is allowed only when it was agreed as a test seam, and its doc comment says tests use it.
- Use the domain terms from `GLOSSARY.md` in identifiers: `Delivery`, `Attempt`, `Endpoint`, never `job`, `try`, `target`.

## Layout

- `cmd/herald-api`, `cmd/herald-dispatcher`, `cmd/herald-admin`: `main` packages only. They wire config and dependencies and call into `internal/`; no business logic.
- `internal/`: everything else, as packages named for what they provide (`signing`, `outbox`), not for what they contain (`utils`, `models`, `helpers`).
- herald-api code never reads the `delivery` schema and herald-dispatcher code never reads the `ingest` schema (ADR 0002). Production code has no exception. Tests have one:
  - A test that runs the other service's real code in that service's place may read that service's schema, to check what it stored.
- Generated code (sqlc, buf) is committed and never edited by hand. Change the source and regenerate.
