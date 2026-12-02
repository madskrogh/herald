# Light PRs skip the checks that need the stack

This ADR supersedes one bullet of [ADR 0008](0008-testing-design.md)'s "Consequences". The rest of 0008 stands.

- "Every PR is to run the end-to-end tests, the comparison and the invariants, which adds the full stack and two scenario runs (the candidate, and `main` for timing) to its CI time. The telemetry statistics, the `main` run and running all of it on every PR came with #81 (`docs/testing.md`)."

Instead, every PR that isn't light, and `main` after each merge, runs the end-to-end tests, the comparison and the invariants. A PR is light when nothing it changes can change what the image builds, the end-to-end tests or the scenario find. `scripts/checks-apart.sh --scope <base>` decides which PRs are light, and anything it doesn't know to be light is not.

A light PR skips the image builds too, which 0008 doesn't speak of. The checks need the images built, the full stack and, for timing, two scenario runs, which is minutes of CI time. On a light PR they can find nothing the PR did, and many PRs are light: 14 of the last 40 merged when this was decided ([#226](https://github.com/madskrogh/herald/issues/226)).

## Considered Options

- **Every PR runs them** (ADR 0008 as written): rejected. A light PR would wait for results it can't affect.

## Consequences

- Kind, in [ADR 0007](0007-code-regenerated-from-the-spec.md)'s terms: architecture, as 0008 is.
- A path wrongly counted as light lets a PR merge without the checks that run Herald. The run on `main` after the merge is then the first to see what it broke.
- So a change that makes Herald or the checks read a file under a light path takes that path off the script's list no later than the read: in the same PR where the check-changes job allows it, and otherwise in a PR that merges first. The script is a judge file, so a change to Herald can't take a path off itself.
- A path that no pattern in the script names is not light, so a missing entry costs time, never a check. A new file under a path the script names as light is light at once.
- Where [ADR 0006](0006-clickhouse-telemetry-store.md) speaks of "checks that run on every PR", this ADR says which PRs run them. Its choice of telemetry store stands.
