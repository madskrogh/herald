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

Whoever changes behaviour must not also change what judges it. A PR never changes a judge file (checks, margins, the scenario harness, `docs/testing.md`, CI, agent setup) together with a judged file (Herald and everything else). `kind()` in [`scripts/checks-apart.sh`](scripts/checks-apart.sh) is the list, and CI runs `main`'s copy on every PR. Baselines are judged files, re-recorded with the change that moves them, so an intended change is a diff the reviewer approves. The scenario's binary holds none of Herald's code, so no check grades Herald by its own logic.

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
