<!--
Written for a tired developer: short lines, lists allowed, plain words (write-pr).
Summary, always. One plain sentence, then bullets on what changes, for whom and why.
-->

_One plain sentence._

- **_What changes_:** _for whom, and why_

**If it breaks in prod, you'll see:**

- _span, outcome or query, and what it means_

Closes #

<!-- A PR that goes ahead of another on the same issue says "For #" instead, so the issue stays open. -->

<!-- If decisions were recorded on the issue, add a line after "Closes" saying so; don't repeat them. -->

## Requirements

<!--
Never left out. One row for each requirement this PR adds, changes, withdraws or surfaces from existing
code, and for each re-recorded baseline, with the requirement that explains it. With no rows, replace
the table with "None".
-->

| ID | What changed |
|---|---|
| R-_n_ _(new, withdrawn or surfaced)_ | _what_ |
| `_baseline file_` | _what moved_, explained by R-_n_ |

<!--
Visual: only for a state change, a cross-service flow, or a change to what Endpoints or Tenants
receive (write-pr, "Visual"). Otherwise delete it. Under a heading that says what it shows: a
statechart, a sequence diagram or a before/after example, then one line on what's new. Above a diagram,
say it was drawn by hand from the code and not checked by a tool.
-->

## _What the visual shows_

**New:** _what's new_

## Read closely

<!-- Only when something is costly to get wrong; otherwise delete the section. -->

**`_file or function_`**

- *If it's wrong:* _what happens_
- *Why:* _what makes it so_

## Gaps and assumptions

<!--
Never left out. Only what the CI run on HEAD can't show (write-pr, "Gaps and assumptions"). If CI
covers everything, replace the table with "None".
-->

| What | Status | Why |
|---|---|---|
| _what_ | ⚠️ Not tested, or Assumed | _reason_ |

<details>
<summary>Review notes: K reviews, N findings, F fixed, R rejected, D disputed</summary>

<!--
Reviews: one row per review that ran, including those that found nothing. Effort is the level
passed to /code-review, the inherited level for a sub-agent ("medium (session)"), or "default (<model>)". Setup is the last commit touching .claude/, CLAUDE.md or this template
when the review ran: git log -1 --format=%h -- .claude CLAUDE.md .github/pull_request_template.md
-->

| Review | Model | Effort | Setup | Findings |
|---|---|---|---|---|
| | | | | |

Claude Code version:

<!--
Every finding from the standards, spec and bug reviews. Findings the rejection review disputed
first, then rejected, then fixed; each group ordered by severity, most severe first, "unstated" last. Severity is High, Medium or Low as the review
stated it. The author rates each `/code-review` finding, marked "(author)": "Medium (author)". A standards or
spec finding without one is "unstated" (kept in the review's order). A rejection says why, and what the rejection review concluded;
deferring to a later issue counts as rejected, with that issue's number. Until a drafted issue is filed, the Outcome starts
"Rejected, deferred to an unfiled draft"; once it is filed, edit in the issue link in place of "an unfiled draft".
-->

| Finding | Severity | Review | Outcome |
|---|---|---|---|
| | | | |

</details>

<details>
<summary>Trace: # defects, # raised by the human</summary>

<!--
Never left out. The fields are defined in CLAUDE.md, "What the history records". Defects: each defect
this PR fixes that was found after the pre-PR reviews. Raised by the human: each "Raised by the human"
comment on the issue, before the PR and in review. "None" under a heading with nothing to list; 0 in
the summary.
-->

**Defects**

- Regression from #_n_. Got through at: _issue, spec, tests, review or implementation_ (_pointer_). Found by: _CI, the human, the agent or telemetry_. Closed by: _requirement, test, rule or check_, or none.

**Raised by the human**

- [_what was asked_](_comment link_): _what changed_, `_commit_`, _requirement ID or none_, _before the PR or in review_

</details>
