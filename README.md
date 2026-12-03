# Herald

[![CI](https://github.com/madskrogh/herald/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/madskrogh/herald/actions/workflows/ci.yml?query=branch%3Amain)

Herald is a lab for building production software with coding agents. Agents write the code; a human decides and merges. What they build is a webhook delivery service: signed, retried and observable ([the service](docs/service.md)).

## The workflow

```mermaid
flowchart TD
    issue["Issue<br/>problem, requirement IDs,<br/>which files are judge or judged"]
    ask{{"Human: open points<br/>that pass the gates"}}
    spec["Spec<br/>requirement and vectors"]
    tests["Failing tests"]
    code["Code"]
    reviews["Reviews<br/>standards and spec · bugs"]
    rejections["Rejection review<br/>every rejected finding"]
    dispute{{"Human: a disputed rejection<br/>the author still holds"}}
    gate["make ci<br/>scenario against main, unless light"]
    pr["PR<br/>risk labels · CI"]
    human{{"Human: review and merge"}}
    main["main<br/>CI again"]

    subgraph judgelane ["When the issue also needs a check changed"]
        judge["Judge PR<br/>checks, CI, agent setup<br/>same steps, own worktree"]
    end

    issue --> spec --> tests --> code --> reviews --> rejections --> gate
    issue -.-> ask -.-> spec
    rejections -.-> dispute -.-> gate
    gate --> pr --> human --> main
    issue -.-> judge
    judge -. "reviewed and<br/>merged apart" .-> human

    classDef person fill:#fff3c4,stroke:#b58900,color:#000
    class ask,dispute,human person
```

Each issue gets its own worktree and agent session. Yellow steps are the human's; dotted paths are taken only when needed. Hooks, Make targets and CI hold the agent to its instructions. The full setup: [Working with coding agents](docs/ai-workflow.md).

## The spec and the ADRs

The [spec](spec/README.md) is the source of truth. Every decision visible at Herald's boundaries is a numbered requirement with a reason, stated in the same PR that makes it. Easily misread requirements carry test vectors, and tests are written from them ([ADR 0013](docs/adr/0013-vectors-are-input-for-tests.md)). The aim is that the code can be regenerated from the spec ([ADR 0007](docs/adr/0007-code-regenerated-from-the-spec.md)), so a reviewer checks a PR against the requirements it names. The [ADRs](docs/adr/) hold settled decisions; changing one takes a new ADR.

## Judges change apart from what they judge

Whoever changes behaviour must not also change what judges it. A PR never changes a judge file together with a judged file; helpers go with either. CI runs `main`'s copy of [`scripts/checks-apart.sh`](scripts/checks-apart.sh) on every PR. The scenario's binary holds none of Herald's code, so no check grades Herald by its own logic.

The files, from `kind()` in that script, where they are listed. The first row that matches wins.

| Files | Kind | Why |
|---|---|---|
| `internal/scenario/testdata/` `baseline.json`, `counts.json`, `traffic.json` | Judged | Re-recorded with the change that moves them, so an intended change is a diff the reviewer approves |
| `internal/scenario/judge/*` | Judge | The tests that judge Herald: the run, the traffic's coverage, the harness's imports |
| `internal/scenario/*_test.go` | Helper | The checks' unit tests, which a span schema change breaks; not built into the run's binary |
| the rest of `internal/scenario/*` | Judge | Checks, margins, invariants, faults, the run and its report, all built into the run's binary |
| `cmd/scenario-timing/*` | Judge | The timing comparison and its report |
| `spec/postgres-columns.md`, `internal/e2e/postgres/schema/*.sql`, `internal/e2e/e2edb/models.go` | Judge, or helper when the diff only removes lines | Fewer columns for the harness to write is a tighter check |
| `internal/e2e/*.sql`, the rest of `internal/e2e/e2edb/*` and `internal/e2e/postgres/schema/*` | Judge | The check queries: removing a line can widen what they let through |
| `internal/e2e/queries.go`, `reads.go`, `schema.go` | Judge | The harness code the checks rest on |
| `internal/spanschema/*`, `internal/endpointtest/*`, `internal/spec/*` | Judge | The span schema checker, the fake Endpoints and the spec's parser, built into the run's binary |
| `internal/pgcolumns/*` | Judge | Holds Herald's migrations to the column list |
| `scripts/` `scenario.sh`, `scenario-timing.sh`, `profile.sh`, `checks-apart.sh`, `checks_apart_test.go` | Judge | Run the checks, the profiles and this job |
| `docs/testing.md` | Judge | The margins, and what the checks are |
| `CLAUDE.md`, `.claude/` `rules/*`, `skills/*`, `hooks/*`, `settings.json`, `.github/pull_request_template.md`, `docs/ai-workflow.md` | Judge | Agent setup: how work is done and judged |
| `.github/workflows/*` | Judge | CI, which runs the checks |
| everything else | Judged | Herald |

One more case is a helper: a change to the judge side's sqlc-generated code (`internal/e2e/e2edb/*.go`, `internal/pgcolumns/pgcolumnsdb/*.go`) that only changes sqlc's version line, as an upgrade does.

## Test layers

| Layer | Runs against | Passes when it matches | Runs |
|---|---|---|---|
| Unit | the code, in process | the expected result | every PR |
| Integration | real Postgres and NATS, in containers | the expected result | every PR |
| End-to-end | the built images in the compose stack | the expected result | every full PR |
| Behaviour comparison | the stack, under the scenario | a committed baseline, or a run of `main` for timing | every full PR, and once before it opens |
| Scenario invariants | the stack, after the scenario | a rule that holds on any build | every full PR, and once before it opens |

The scenario sends committed traffic, with faults injected, to a running stack, and judges it from outside (what the Endpoints received) and inside (Herald's spans):

```mermaid
flowchart LR
    traffic["Traffic file<br/>and faults"] --> stack["Stack under test"]
    stack --> edge["Edge recording"]
    stack --> spans["Spans"]
    edge --> b1["Edge baseline"]
    spans --> b2["Counts baseline"]
    spans --> b3["Timing vs main"]
    edge --> inv["Invariants"]
    spans --> inv
```

A light PR, only agent setup or prose, skips the stack ([ADR 0014](docs/adr/0014-light-prs-skip-the-stack.md)). Details: [Testing](docs/testing.md).

## The PR format

Every PR fills in the same [template](.github/pull_request_template.md), for a tired reviewer: a short summary, the requirements it touches, a visual when behaviour moves, what to read closely, and only the gaps CI can't show. Review notes (every review, finding and outcome) and the Trace (defects that got past, and what the human's questions changed) stay collapsed. CI adds `risk:*` labels from the changed paths. Example: [#240](https://github.com/madskrogh/herald/pull/240).

## What the human decides

The agent asks only about points that are hard to reverse, surprising and a real trade-off. Answers are recorded on the issue. The human merges every PR. Comments say who wrote them (`Agent:` or `Agent, for the human:`), and the Review notes and Trace become the evidence for changing the setup ([case study](docs/case-study.md)).

## Read more

- [The service](docs/service.md): what Herald does, how it works, how to run it.
- [Working with coding agents](docs/ai-workflow.md): the full setup.
- [Spec](spec/README.md), [ADRs](docs/adr/), [Testing](docs/testing.md), [Glossary](GLOSSARY.md), [Case study](docs/case-study.md).
