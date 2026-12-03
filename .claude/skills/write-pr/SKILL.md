---
name: write-pr
description: Write or update a pull request description so the human reviewer is invited to think and question rather than skim. Use whenever opening a PR or rewriting its description.
---

# Write a PR for a human coach

The reviewer works like a coach. They hold the context (the business, the users, the risks, the history) and they ask the questions. You hold the technical knowledge. They cannot read everything you wrote, so the PR description decides where their attention goes.

**Write for a tired developer, so the effort goes into thinking.** The reader's attention is the scarce resource. Short lines, lists allowed, plain words, nothing to decode. Every sentence should either inform a judgement or point to where one is needed. Curiosity comes from clarity and from leaving room for questions, never from making the reader work.

## Principles

1. **Questions about the work come from the human.** Point to where to look, never to what to ask. Do not write questions for the reviewer.
2. **Human terms first.** Goals, users, consequences, in the words of `GLOSSARY.md`. File names, library names and mechanics stay out of the Summary: they belong in Read closely and the visual. The spans, outcomes and queries that show a failure are the exception.
3. **No reassurance without a pointer.** Never write robust, thorough, safe, comprehensive or fully tested unless evidence the reader can open sits next to it.
4. **Don't argue in the description.** Describe what was done. A reason is one short line, where a section asks for it.
5. **Scale to the stakes.** A trivial change gets a short Summary and only the sections that are always there. The visual and Read closely are for changes that need them.

## Before writing, gather

- The issue: goal, why it matters, stakes and risk appetite, non-goals, and the decisions recorded in its comments.
- The requirement IDs the diff adds, changes or withdraws in the spec, and each decision it surfaced from existing code: a value or behaviour that was only in the code and is now a requirement.
- Whether the diff meets the "When" of "Visual", and if so, the states, flow or example after the change, read from the code.
- Surprises recorded during implementation (anywhere reality didn't match the issue or plan) and scope deliberately left out. These go in comments on the issue, not in the description ("Surprises and scope left out").
- What someone watching production would see if the change broke: spans, outcomes, queries.
- Review findings and their outcomes, with the reason given for each and the rejection review's verdict.
- What you ran to verify the change, what the CI run on `HEAD` can't show, and what you assumed.
- The `report.md` of the `make scenario-timing` run against `origin/main` before the PR opened (`CLAUDE.md`, Workflow step 6), unless the PR is light, and each baseline the diff re-records.
- Each review that ran: its model, its effort if it takes one, and the setup commit it ran on.
- Whether this fixes a defect found after the pre-PR reviews: the PR that shipped it, and its trace (`CLAUDE.md`, "What the history records"). A defect that reached `main` (labelled `bug`, or with a `Regression from #<n>` trace) also needs the traffic-file case that shows it.
- The "Raised by the human" comments on the issue.

## Shape

Fill in `.github/pull_request_template.md`. `gh pr create --body` doesn't apply it, so write the filled-in template to a file and pass it with `--body-file`. Delete the template's comments and placeholders. Never pad.

| # | Section | Shown | When |
|---|---|---|---|
| 1 | Summary | Open | Always |
| 2 | Requirements | Open, table | Always ("None" if none) |
| 3 | Visual | Open | Only for a state change, a cross-service flow, or a change to what Endpoints or Tenants receive |
| 4 | Read closely | Open | When something is costly to get wrong |
| 5 | Gaps and assumptions | Open, table | Always ("None" if CI covers everything) |
| 6 | Review notes, Trace | Collapsed | Always |

Requirements is the evidence for the spec. Gaps and assumptions, the Review notes and the Trace are the evidence for later changes to the agent setup.

## Summary

The opening, with no heading.

- **One plain sentence**, then bullets on what changes, for whom and why. Someone new to the codebase can follow it. If you can't explain it plainly, that is a finding: say so in a comment on the issue.
- **"If it breaks in prod, you'll see":** a list of the spans, outcomes and queries that would show it. A change to nothing that runs in production says that in its one line.
- **`Closes #<n>`**, or `For #<n>` on a PR that goes ahead of another on the same issue (`CLAUDE.md`, "Workflow"). If decisions were recorded on the issue, say so; don't repeat them.

## Requirements

Never left out. A table with one row for each:

- requirement ID the PR adds, changes or withdraws, and what changed;
- decision surfaced from existing code: the value or behaviour, under the requirement that now states it, marked "surfaced";
- baseline the diff re-records, with the requirement that explains it.

With no rows, write "None", so an unstated decision shows as a gap in review and in the regeneration audit (`docs/ai-workflow.md`).

**Baselines.** Every baseline change in the diff that isn't new traffic (Herald behaving differently for the same traffic file) is explained by a requirement ID the PR adds or changes, or, for a defect fix, the requirement the fixed build now meets. A difference that no requirement explains is a gap in the spec: the baselines record what Herald does, the spec says what it must do. State it as a requirement in the same PR; prose alone doesn't explain it. A row for new traffic alone says so.

**Traffic-file case.** A PR that fixes a defect that reached `main` adds the case that shows it to the traffic file (`docs/testing.md`, "Where a new check belongs"), with the baselines re-recorded from it ("How they are tied"). The case is the defect's Closed by in the Trace. If only a new scenario invariant can show the defect, that is a check change: it lands first, in its own PR (`CLAUDE.md`, "Checks change on their own"), and this PR's Closed by names it. A defect the scenario can't reach at all (in `herald-admin`, a migration, a script) names the test that shows it instead as the Closed by, and says there why the scenario can't.

## Visual

A change to how something moves, between states or between services, is hard to review from the diff: the reviewer has to rebuild it from code spread over several functions.

- **When:** only for one of these. Otherwise leave it out.
  - A state change: the diff changes code that sets one of the columns that record where a Message, Delivery or lease stands (`state`, `handed_off_at`, `parked_at`, `lease_id`, `next_attempt_at`), or code that decides which value they get. That is how a transition is added, removed or rerouted, or comes to be triggered by something else, and it can be checked against the diff.
  - A cross-service flow that changes.
  - A change to what Endpoints or Tenants receive.
- **What:** a Mermaid `stateDiagram-v2` of the thing after the change (one for each whose transitions changed), a Mermaid sequence diagram of the flow, or a before/after example of what is received.
  - Name states and steps as the operator sees them, in the words of `GLOSSARY.md` where it has them, not as columns or functions. Put a condition in brackets: `InBatch --> InBatch: its part is rejected [split in half]`.
  - Above a diagram, say it was drawn by hand from the code and not checked by a tool.
  - Below it, one line on what's new.
- **Where:** after Requirements, never in a collapsed section, under a heading that says what it shows.

The model is #185's ([comment](https://github.com/madskrogh/herald/pull/185#issuecomment-7280310783)), here with its states renamed to the words of `GLOSSARY.md`:

````markdown
## How a Message moves through a Handoff after this PR

R-59, R-60. Drawn by hand from the code. Not checked by a tool.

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

**New:** "In a Batch of its own" no longer goes to "Parked" when the Message failed alone for any reason while another of its Batch was stored, which is how an outage parked a good Message (#66, third case).
````

## Read closely

For each file or function where a mistake is costly (it can't be changed after merge, it runs on every request, one outcome has two possible causes):

- *If it's wrong:* what happens.
- *Why:* what makes it so, including the mechanism the reader needs to judge it.

Don't walk through the rest of the code. With nothing costly to get wrong, leave the section out.

## Gaps and assumptions

Never left out. A table of **only what the CI run on `HEAD` can't show**: What, Status (⚠️ Not tested, or Assumed), and Why. If CI covers everything, write "None".

- What CI's run shows isn't listed, neither as verified nor as a gap. That includes `make ci`, the end-to-end tests and the scenario.
- A local run that was skipped isn't a gap, and nor are the jobs a light PR skips. A run that started and stopped before it finished isn't skipped: it gets a row, with why it stopped.
- **Assumed:** a load-bearing claim you didn't check, and any assumption you know you made. No generic filler ("assumes the database is available"). The list is never complete; don't present it as if it were.
- **The local scenario run** (`CLAUDE.md`, Workflow step 6) adds to this only when something moved in its `report.md`: a behaviour difference, a broken invariant or a statistic beyond its margin (`docs/testing.md`, "The scenario report"). A baseline re-recorded for a difference is in Requirements, not here. For anything else that moved, the row says what moved and what is still unexplained. It stays even though CI runs the scenario too: CI's run may not move the same way, so it can't show what the local run saw.
- **A performance claim** the CI run can't show is a row, with the relevant part of the run's profile diff (`OUT/profiles/diff.txt`), or of `make profile`'s, in a collapsed block under the table.

## Surprises and scope left out

Neither has a section. Post each as an `Agent:` comment on the issue: where reality didn't match the issue or plan and what was done about it, and scope deliberately left out. A surprise that invalidates the issue's premise isn't just a comment: ask the human (`CLAUDE.md`, "Asking the human").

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

- Could someone new to the codebase understand the Summary, and would a tired developer read it through?
- Does the Summary say what you'd see in production if it broke, link the issue and, if decisions were recorded there, say so without repeating them?
- Does Requirements list every requirement ID the diff adds, changes or withdraws, every decision surfaced from code and every re-recorded baseline, or say "None"?
- Is every baseline change in the diff that isn't new traffic explained by a requirement ID the PR adds or changes, or, for a defect fix, the one the fixed build now meets?
- If the diff meets the "When" of "Visual", is there one outside any collapsed section, with one line on what's new and, for a diagram, the line saying it was drawn by hand?
- Does each item in Read closely say what happens if it's wrong, and why?
- Does Gaps and assumptions hold only what the CI run on `HEAD` can't show, or say "None"?
- Are surprises and scope left out in comments on the issue?
- Is every rejection that rests on intent either settled by a decision recorded on the issue or marked "settled by reading the issue"?
- Does every reassuring word have a pointer?
- If the PR fixes a defect that reached `main`, does it add the traffic-file case that shows it (or name the test, when the scenario can't reach it), and name it as the Trace's Closed by?
- Does every review that ran have a row, including those with no findings?
- Does the Trace list every defect the PR fixes with all four fields, and every "Raised by the human" comment on the issue?

## After the PR opens

- After each push that addresses review, run `make wait-ci` to wait for CI.
- A commit that addresses review says what was wrong, not only what changed: `Release the key when the insert fails` is a change; `Fix key leak when the insert fails` says what was wrong.
- Every review comment gets a reply starting with `Agent:`: "Fixed in `<sha>`", the answer, or the reason it was rejected.
- When a review comment from the human exposes an assumption you didn't share, or a mistake of yours, add a "Raised by the human" comment to the issue, marked "in review".
- When fixes change what the description says, update it, including Requirements, Gaps and assumptions, the Review notes and the Trace. After a push that changes behaviour or re-records a baseline, CI's report for that push replaces the local run's: drop or update the rows that came from the local run.
