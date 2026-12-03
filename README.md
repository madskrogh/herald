# Herald

[![CI](https://github.com/madskrogh/herald/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/madskrogh/herald/actions/workflows/ci.yml?query=branch%3Amain)

Herald is a lab for building production software with coding agents. The agents write the code, and a human decides and merges. What they build is a webhook delivery service: signed, retried and observable ([the service](docs/service.md)).

This page is about how it is built: the workflow, the spec, how checks are kept apart from what they check, the test layers, and what each PR shows its reviewer. The full setup is in [Working with coding agents](docs/ai-workflow.md).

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

Each issue is built in its own git worktree, by its own agent session, and lands as one PR, or two when it also needs a check changed. The yellow steps are the human's; a dotted path is taken only when needed. Everything else is the agent's, held to its instructions by hooks, Make targets and CI.

1. **Issue.** States the problem in plain words and names the requirements it touches. Before it is filed, its files are sorted into judge and judged (below), so it never asks for a PR CI would refuse.
2. **Test-first.** A behaviour change starts in the spec: the requirement and any vectors, then the tests for them, failing, then the code.
3. **Reviews before the PR.** A standards and spec review (does it follow the conventions, does it match the issue and the requirements, is every decision in the spec), then a bug review of the final diff. Every finding the author rejects goes to a fresh reviewer, who upholds or disputes the reason. A disputed rejection is fixed, unless the author has an argument the reviewer didn't address.
4. **Gate.** `make ci`, which is exactly what CI's `make ci` job runs, and, unless the PR is light, the scenario once against `main` (below).
5. **PR and merge.** The description follows a fixed format (below). The human reviews and merges every PR; `main`'s ruleset requires an approval after the last push and a green `ci` check.

## The spec and the ADRs

The [spec](spec/README.md) is Herald's source of truth. Every decision someone at Herald's boundaries could notice is a numbered requirement with its status and its reason: a limit, a timeout, a format, what happens in a case, the debugging data Herald leaves. Requirements that are easy to misread carry test vectors, and the tests are written from them ([ADR 0013](docs/adr/0013-vectors-are-input-for-tests.md)).

- **Decisions go in the spec, in the same PR.** That holds for a decision a change makes, and for one found in code it touches. A value moved out of the code takes its reason with it; one without a reason is asked about, not copied.
- **The review checks it.** The spec review flags each decision in the diff that no requirement states.
- **The aim is regeneration.** Herald's code should be rebuildable from the spec, the API shapes, the glossary and the ADRs alone ([ADR 0007](docs/adr/0007-code-regenerated-from-the-spec.md)). So a reviewer checks a PR against the requirements it names, not every line. The regeneration audit, which tests that, hasn't run yet ([#164](https://github.com/madskrogh/herald/issues/164)).

The [ADRs](docs/adr/) hold settled decisions and the architecture. They are not reopened in passing: changing one takes a new ADR. The [glossary](GLOSSARY.md) is the domain language used in code, tests and docs.

## Judges change apart from what they judge

Whoever changes behaviour must not also change what judges it, for example by loosening a margin beside the change that would have failed it. So every file is one of three kinds:

- **Judge files** decide whether a change is good, or run what does: the scenario's checks, margins and invariants, the harness code they rest on, `docs/testing.md`, CI's workflows, and the agent setup (`CLAUDE.md`, the rules, skills, hooks and settings under `.claude/`, the PR template and `docs/ai-workflow.md`).
- **Judged files** are Herald and everything else. The committed baselines are judged too: a PR re-records them with the change that moves them, so an intended change shows up as a diff the reviewer approves.
- **Helpers** can't make a check pass, and go with either.

A PR never changes a judge file together with a judged file. A change that needs both is two PRs, usually the judge first. `kind()` in [`scripts/checks-apart.sh`](scripts/checks-apart.sh) is the one list of which file is which, and a CI job runs it on every PR, using `main`'s copy, so a PR can't loosen the list that judges it.

Two more guards keep the judge honest. The scenario's binary holds none of Herald's code, which a test checks, so a check can't grade Herald by Herald's own logic. And the scripts that run the scenario fail when no stack is named, rather than skip. The gaps that remain are listed in [testing](docs/testing.md#what-judged-files-can-still-do-to-the-run).

## Test layers

Each layer differs in what it runs against and in what decides whether it passes.

| Layer | Runs against | Passes when it matches | Can't catch |
|---|---|---|---|
| Unit | the code, in process | the expected result | anything that needs Postgres, NATS or another service |
| Integration | real Postgres and NATS, in containers | the expected result | how the services are wired, configured or deployed |
| End-to-end | the built images in the compose stack | the expected result, one hand-picked case per test | the cases nobody picked, faults in the stack |
| Behaviour comparison | the stack, under the scenario | a committed baseline, or a run of `main` for timing | a bug the baseline already holds |
| Scenario invariants | the stack, after the scenario | a rule that holds on any build | inputs the traffic file doesn't have |
| Load test (planned, [#82](https://github.com/madskrogh/herald/issues/82)) | the stack scaled up | nothing: it measures | regressions on a PR |

**The scenario** sends a committed traffic file to a running stack: Applications, Endpoints that misbehave as real ones do, and Messages in phases, with faults injected into the stack. It judges the run from both sides.

```mermaid
flowchart LR
    traffic["Traffic file<br/>and faults"] --> stack["Stack under test"]
    stack --> edge["Edge recording<br/>what the Endpoints received"]
    stack --> spans["Spans<br/>Herald's own account"]
    edge --> b1["Edge baseline"]
    spans --> b2["Counts baseline"]
    spans --> b3["Timing, against main<br/>run beside it"]
    edge --> inv["Scenario invariants"]
    spans --> inv
```

The edge shows what actually arrived, but not how long a handoff took or how late a retry ran. The spans show that, but they are Herald's account of itself. The invariants check the spec's requirements against both. In production, the same spans show whether a feature works.

**Where each runs.**

| When | What |
|---|---|
| Before every push | `make ci`: lint, unit and integration tests with `-race`, `buf` checks, generated code up to date |
| Once, before a full PR opens | the scenario against `origin/main`, with a stack for each, for the behaviour and timing comparison |
| Every PR | `make ci`, the check-changes job (judge and judged files apart), and the risk labels |
| Every full PR, and `main` after each merge | image builds, the end-to-end tests, and the scenario against the `main` before the change |

A light PR, one that changes only agent setup or prose, skips the stack ([ADR 0014](docs/adr/0014-light-prs-skip-the-stack.md)). [Testing](docs/testing.md) says where a new check belongs.

## The PR format

Every PR fills in the same [template](.github/pull_request_template.md), written for a tired reviewer who asks the questions. It points to where to look, and doesn't argue for the change. [#240](https://github.com/madskrogh/herald/pull/240) is an example.

- **Summary.** One plain sentence, then what changes, for whom and why, and what you'd see in production if it broke. It links the issue, where the human's decisions are recorded.
- **Requirements.** Each requirement the PR adds, changes or withdraws, each decision it surfaced from existing code, and each re-recorded baseline with the requirement that explains it. "None" is written out.
- **Visual.** Only when behaviour moves: a state diagram, a sequence diagram, or a before/after example of what Endpoints or Tenants receive, drawn by hand from the code.
- **Read closely.** Where a mistake is costly, what happens if it's wrong, and why.
- **Gaps and assumptions.** Only what CI's run can't show: what wasn't tested, and what was assumed.
- **Review notes** (collapsed). Every review that ran, with its model, effort and setup commit, and every finding with its severity and outcome.
- **Trace** (collapsed). Each defect the PR fixes, with the PR that shipped it and the step it got past, and each point where the human's question changed the work.

CI also labels the PR `risk:migration`, `risk:wire`, `risk:state` or `risk:signing` from the paths it changes. A label means "look here", not "risky".

## What the human decides

The agent asks only when a point is hard to reverse, surprising without context, and a real trade-off, and only for three cases: a point the issue leaves open; a rejected finding the reviewer disputes, when the author has an argument the reviewer didn't address, or one that rests on the issue's intent; and a change to the agent setup. Everything else is the agent's call, settled by the spec, the ADRs and the workflow. Each answer is recorded on the issue, so a later change is checked against it.

The human merges every PR. Agent setup is a judge file, so it never changes inside a feature PR: it is proposed by the agent, agreed by the human, and reviewed in a PR of its own.

## What the work records

The human and the agent post as one GitHub account, so each comment says who wrote it: an `Agent:` line for the agent's own words, `Agent, for the human:` for a decision it records. A hook refuses a comment posted with `gh` that has neither, so a comment without one is the human's. Alongside the Review notes and the Trace, an issue records when the human's question exposed an assumption, as it happens. These are the evidence for changing the setup: findings that keep coming up become rules, and procedures repeated across PRs become skills. The [case study](docs/case-study.md) counts the Review notes of the earlier PRs, and says what the newer records will add.

## Read more

- [The service](docs/service.md): what Herald does, how it works, how to run it, and what it is built with.
- [Working with coding agents](docs/ai-workflow.md): the full setup.
- [Spec](spec/README.md): every rule Herald follows, with its reason and test vectors.
- [Architecture decisions](docs/adr/): the architecture, and the trade-offs behind it.
- [Testing](docs/testing.md): the test layers, the scenario, and where a new check belongs.
- [Glossary](GLOSSARY.md): the domain language used throughout the code.
- [Case study](docs/case-study.md): what the workflow catches, and where.
