---
name: write-pr
description: Write or update a pull request description so the human reviewer is invited to think and question rather than skim. Use whenever opening a PR or rewriting its description.
---

# Write a PR for a human coach

The reviewer works like a coach. They hold the context (the business, the users, the risks, the history) and they ask the questions. You hold the technical knowledge. They cannot read everything you wrote, so the PR description decides where their attention goes.

**Easy to read, so the effort goes into thinking.** The reader's attention is the scarce resource. Plain words, short sentences, nothing to decode. Every sentence should either inform a judgement or point to where one is needed. Curiosity comes from clarity and from leaving room for questions, never from making the reader work.

## Principles

1. **Questions about the work come from the human.** Point to where to look, never to what to ask. Do not write questions for the reviewer.
2. **Human terms first.** Goals, users, consequences, in the words of `GLOSSARY.md`. Identifiers, file names, library names and mechanics go in collapsed details.
3. **No reassurance without a pointer.** Never write robust, thorough, safe, comprehensive or fully tested unless evidence the reader can open sits next to it.
4. **Don't argue in the description.** Describe what was done. The case for it goes in the details.
5. **Scale to the stakes.** A trivial change gets one or two plain sentences, Verification and the Review notes. Use the full shape only when something is costly to get wrong.

## Before writing, gather

- The issue: goal, why it matters, stakes and risk appetite, non-goals, and the decisions recorded in its comments.
- The requirement IDs the diff adds, changes or withdraws in the spec, and each decision it surfaced from existing code: a value or behaviour that was only in the code and is now a requirement.
- Whether the diff meets the "When" of "State diagram", and if so, the transitions after the change, read from the code.
- Surprises recorded during implementation: anywhere reality didn't match the issue or plan.
- Review findings and their outcomes, with the reason given for each and the rejection review's verdict.
- Evidence for load-bearing claims: tests, file and line, logs, queries.
- What you ran to verify the change, with results, and what you didn't check.
- The `report.md` of the `make scenario-timing` run against `origin/main` before the PR opened (`CLAUDE.md`, Workflow step 6), unless the PR is light, and each baseline the diff re-records.
- Each review that ran: its model, its effort if it takes one, and the setup commit it ran on.
- Whether this fixes a defect found after the pre-PR reviews: the PR that shipped it, and its trace (`CLAUDE.md`, "What the history records"). A defect that reached `main` (labelled `bug`, or with a `Regression from #<n>` trace) also needs the traffic-file case that shows it.
- The "Raised by the human" comments on the issue.

## Shape

Fill in `.github/pull_request_template.md`. `gh pr create --body` doesn't apply it, so write the filled-in template to a file and pass it with `--body-file`. Link the issue, and if decisions were recorded there, say so; don't repeat them. A PR that goes ahead of another on the same issue links it with `For #<n>` in place of `Closes` (`CLAUDE.md`, "Workflow"). Delete the template's comments and any section that would be empty. Never pad. Requirements, Verification, the Review notes and the Trace always stay: Requirements is the evidence for the spec; Verification, the Review notes and the Trace are the evidence for later changes to the agent setup.

## Requirements

Never left out. One line per requirement ID the PR adds, changes or withdraws, saying which and what changed. Then one line per decision surfaced from existing code: the value or behaviour, where it was in the code, and the requirement that now states it. A PR that touches no requirement says "None", so an unstated decision shows as a gap in review and in the regeneration audit (`docs/ai-workflow.md`).

## Verification

A collapsed section with two lists, never left out:

- **Verified**: what was run, and the result. `make ci` on the pushed commit, integration tests by seam, a Message sent to the running stack and its Delivery observed. Name what was run, not how confident you are.
- **Not verified**: what wasn't checked, and why. No end-to-end run, retry timing checked only with a fake clock. If everything was checked, write "nothing".

The summary line counts the Not verified items, `Verification: 2 not verified`, so a gap shows while the section is collapsed. Write 0 for "nothing".

**The scenario run** of a full PR is under Verified, taken from its `report.md` (`docs/testing.md`, "The scenario report"):

- **Behaviour comparison:** "no differences", or each difference with the baseline update that accepts it. Every baseline change in the diff that isn't new traffic (Herald behaving differently for the same traffic file) is explained by a requirement ID the PR adds or changes, or, for a defect fix, the requirement the fixed build now meets. A difference that no requirement explains is a gap in the spec: the baselines record what Herald does, the spec says what it must do. State it as a requirement in the same PR; prose alone doesn't explain it.
- **Scenario invariants:** held, or each one broken.
- **Timing comparison:** within the margins, or each statistic that moved.
- **Profile diff:** only when the comparison found a difference in latency or lag, or the PR claims a performance effect. Then the relevant part of the run's profile diff (`OUT/profiles/diff.txt`), or of `make profile`'s. Otherwise leave it out.
- **Traffic-file case:** a PR that fixes a defect that reached `main` adds the case that shows it to the traffic file (`docs/testing.md`, "Where a new check belongs"), with the baselines re-recorded from it ("How they are tied"), and names the case here. The case is the defect's Closed by in the Trace. If only a new scenario invariant can show the defect, that is a check change: it lands first, in its own PR (`CLAUDE.md`, "Checks change on their own"), and this PR names it. A defect the scenario can't reach at all (in `herald-admin`, a migration, a script) names the test that shows it instead, and says why the scenario can't.

A light PR (`scripts/checks-apart.sh --scope origin/main` prints `light`) has no scenario run and no report. In its place, Verified says the scenario didn't run because the change is only agent setup or prose, and it isn't counted as Not verified. A later push that makes the PR full takes its scenario result from CI's report.

On a full PR, if the run didn't happen, or stopped before it finished, it goes under Not verified with the reason.

## The opening and plain explanation

- Come first, before the mechanics and the evidence.
- Five sentences at most. Vagueness shows in five; it hides in twenty.
- If you can't explain it plainly, that is a finding: say so in Surprises.

## State diagram

A change to how something moves between states is hard to review from the diff: the reviewer has to rebuild the transitions from code spread over several functions. A diagram gives them that view.

- **When:** the diff changes code that sets one of the columns that record where a Message, Delivery or lease stands (`state`, `handed_off_at`, `parked_at`, `lease_id`, `next_attempt_at`), or code that decides which value they get. That is how a transition is added, removed or rerouted, or comes to be triggered by something else, and it can be checked against the diff. Otherwise leave the diagram out.
- **Where:** right after the plain explanation, before Closes, never in a collapsed section. It frames the rest of the description and the diff.
- **What:** a Mermaid `stateDiagram-v2` of that thing after the change. One diagram for each of them whose transitions changed.
  - Name states and steps as the operator sees them, in the words of `GLOSSARY.md` where it has them, not as columns or functions. Put the condition in brackets: `InBatch --> InBatch: its part is rejected [split in half]`.
  - Say above it that it was drawn by hand from the code, not produced or checked by a model checker.
  - Below it, one sentence names the transition the PR added, removed or rerouted, and what it caused or now allows.

The model is #185's ([comment](https://github.com/madskrogh/herald/pull/185#issuecomment-7280310783)), here with its states renamed to the words of `GLOSSARY.md`:

````markdown
How one Message moves through a Handoff after this PR (R-59, R-60). Drawn by hand from the code, not produced or checked by a model checker.

```mermaid
stateDiagram-v2
    Waiting: Waiting in the Outbox
    InBatch: In a Batch with others
    Alone: In a Batch of its own
    HandedOff: Handed off
    Parked: Parked
    Waiting --> InBatch: a relay claims it
    InBatch --> HandedOff: the dispatcher stores its part
    InBatch --> InBatch: its part is rejected [split in half]
    InBatch --> Alone: its part is rejected [down to one]
    InBatch --> Waiting: the dispatcher fails, or no reply [round rolls back]
    Alone --> HandedOff: stored alone
    Alone --> Parked: rejected alone
    Alone --> Waiting: the dispatcher fails [round rolls back]
    Parked --> Waiting: an operator clears it
```

Before this PR, "In a Batch of its own" could also go to "Parked" when the Message failed alone for any reason, as long as another Message of the Batch had been stored. That path is how an outage partway through the search parked a good Message (#66, third case).
````

## Read closely

Each item is a location plus what makes a mistake there costly: it can't be changed after merge, it runs on every request, one outcome has two possible causes. Do not explain the code. The reviewer reads it and judges.

## Evidence and assumptions

- Mark every load-bearing claim **checked** (with a pointer) or **inferred**. A pointer beats a label. "Inferred" is a fine answer.
- List assumptions you know you made. No generic filler ("assumes the database is available").
- The list is never complete. Don't present it as if it were.

## Review notes

**Reviews table.** One row per review that ran (Standards, Spec, Bug, Rejection, and any second round), including those that found nothing, so "found nothing" can be told apart from "didn't run":

- **Model**: the model that ran the review: the `model` the skill spawns it with, or the session's model if it sets none.
- **Effort**: for `/code-review`, the level you passed to it; "unknown" if you passed none, since it then reuses an earlier level. The skills don't set an effort for their sub-agents, on purpose: a pinned level would override one the session turned down to save cost. So a sub-agent on the session's model inherits the session's level: write it with "(session)", for example "medium (session)". A sub-agent on another model runs at that model's default: "default (Sonnet)".
- **Setup**: `git log -1 --format=%h -- .claude CLAUDE.md .github/pull_request_template.md`, run when the review ran, in the checkout the session loaded its setup from. A session started in its worktree loads the worktree's; one that moved into a worktree mid-session keeps the setup of the checkout it started in. If the setup changed between rounds, the rows show different commits.
- **Findings**: the count. The rejection review judges only the rejected findings, so its cell says both numbers: "1 disputed of 10 rejections judged". A rejection review skipped because nothing was rejected still gets a row: "none: no rejections".

Below the table, the Claude Code version (`claude --version`): the built-in `/code-review` changes with it, and the Setup commit can't show that.

**Findings table.** Every finding from the standards, spec and bug reviews. A finding deferred to a draft that isn't filed yet has an Outcome that starts "Rejected, deferred to an unfiled draft", followed by the reason and the rejection review's verdict as for any rejection. Once the issue is filed, edit those words to "Rejected, deferred to" and the issue's link. Findings the rejection review disputed come first, whether they were then fixed or settled by the human: they are where the author was wrong and only the second look caught it. Then rejected, then fixed. Within each group, most severe first, with "unstated" findings last. Each has its **Severity**: High, Medium or Low as the review stated it. `/code-review` states none, so rate each of its findings High, Medium or Low yourself and mark the rating "(author)", for example "Medium (author)". Rate no other review's findings: if a standards or spec finding has no severity, write "unstated" and keep those findings in the order the review gave them.

Route rejected findings by the reason given:

- **Justified by how the code works** (a transaction, a library's behaviour, a test's needs): stays in the Review notes.
- **Justified by the issue, the spec, a non-goal or "not needed yet"**: agents can check their reading of the human's words, not the human's intent, however many reviewers agree. So the human is asked if it passes the three gates, even when the rejection review upheld it (see `CLAUDE.md`, "Asking the human"), and the Outcome cites the decision recorded on the issue. If it fails them, it stays in the Review notes, marked "settled by reading the issue", so the reviewer can still pull it up.

## Trace

A collapsed section after the Review notes, never left out. The Review notes show what the reviews before the PR caught; the Trace shows what they didn't, and what only the human saw.

`CLAUDE.md`'s "What the history records" defines the fields of both lists; the template shows their shape.

- **Defects.** One line per defect the PR fixes that was found after the pre-PR reviews, with all four fields. If the issue already traces it, complete it with Closed by rather than restating it differently.
- **Raised by the human.** One line per "Raised by the human" comment on the issue, linked, with that comment's fields.

Write "None" under a heading with nothing to list. The summary counts both, `Trace: 1 defect, 2 raised by the human`, so a PR with neither shows 0 rather than a missing section.

## Before publishing, check

- Could someone new to the codebase understand the opening?
- If the diff meets the "When" of "State diagram", is there a diagram right after the plain explanation, outside any collapsed section, with the line saying it was drawn by hand from the code and the sentence naming the transition that changed?
- Does the description link the issue and, if decisions were recorded there, say so without repeating them?
- Does Requirements list every requirement ID the diff adds, changes or withdraws, and every decision surfaced from code, or say "None"?
- Is every rejection that rests on intent either settled by a decision recorded on the issue or marked "settled by reading the issue"?
- Does every reassuring word have a pointer?
- Does Verification say what wasn't checked, or "nothing"?
- Does the Verification summary count match the Not verified list?
- Does Verification give the scenario run's comparison, invariants and timing results, and a profile diff exactly when latency or lag differed or the PR claims a performance effect? Or, for a light PR, say that the scenario didn't run and why?
- Is every baseline change in the diff that isn't new traffic explained by a requirement ID the PR adds or changes, or, for a defect fix, the one the fixed build now meets?
- If the PR fixes a defect that reached `main`, does it add the traffic-file case that shows it (or name the test, when the scenario can't reach it), and name it in Verification and as the Trace's Closed by?
- Does every review that ran have a row, including those with no findings?
- Does the Trace list every defect the PR fixes with all four fields, and every "Raised by the human" comment on the issue?
- Is anything in the main text that belongs in details?

## After the PR opens

- After each push that addresses review, run `make wait-ci` to wait for CI.
- A commit that addresses review says what was wrong, not only what changed: `Release the key when the insert fails` is a change; `Fix key leak when the insert fails` says what was wrong.
- Every review comment gets a reply starting with `Agent:`: "Fixed in `<sha>`", the answer, or the reason it was rejected.
- When a review comment from the human exposes an assumption you didn't share, or a mistake of yours, add a "Raised by the human" comment to the issue, marked "in review".
- When fixes change what the description says, update it, including Verification (and its summary count), the Review notes and the Trace. A push that changes behaviour or re-records a baseline takes its scenario result from CI's report for that push, in place of the local run's.
