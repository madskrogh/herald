#!/usr/bin/env bash
# Fails when the change since BASE changes a judge file together with a
# judged file, and names both sets: a change to Herald must not ship beside
# a looser judge of it (docs/testing.md, "Check changes"). A judge file
# decides whether a change is good; a judged file is Herald and everything
# else; a helper goes with either. Every other combination goes together.
#
# Usage: scripts/checks-apart.sh <base>
#
# The change is what HEAD changed since its merge-base with BASE, so a
# commit on BASE after the branch started isn't part of it. CI runs the
# base's copy of it on every PR with BASE=HEAD^1, the main the PR's merge
# commit was made from, so a PR is judged by the list before it.
#
# This is the list the job uses.
set -euo pipefail

base=${1:?usage: scripts/checks-apart.sh <base>}

# kind prints what path $1 is: judge, helper, judged, or removable, a judge
# file whose diff is a helper when it only removes lines.
kind() {
  # In a case pattern, * matches / too: internal/e2e/*.sql is every .sql
  # file under internal/e2e, at any depth.
  case $1 in
    # The baselines, which a PR re-records with the change that moves
    # them (docs/testing.md, "The traffic file and the baseline").
    internal/scenario/testdata/baseline.json | \
      internal/scenario/testdata/counts.json | \
      internal/scenario/testdata/traffic.json) echo judged ;;
    # The test that runs the scenario.
    internal/scenario/scenario_test.go) echo judge ;;
    # The checker's unit tests: a span schema change breaks their fixtures,
    # and a unit test can't make the scenario pass.
    internal/scenario/*_test.go) echo helper ;;
    # The scenario's data plumbing: what it sends and how it reads. A read
    # here that hides data can't make a check pass, because the check it
    # feeds fails on missing data (docs/testing.md, "Scenario invariants").
    # A read whose check can't tell part of its data from all of it, such
    # as a goroutine profile with a stack left out, stays with its check.
    internal/scenario/read.go | internal/scenario/compose.go | \
      internal/scenario/traffic.go | internal/scenario/generate.go) echo helper ;;
    # The scenario's checks, comparisons, margins, limits and invariants,
    # the fault responses, the run, recording and normalisation, and the
    # report and its golden files.
    internal/scenario/*) echo judge ;;
    # The timing comparison and its report.
    cmd/scenario-timing/*) echo judge ;;
    # The queries the checks read spans and the final state with, the
    # harness schema they are written against, the code sqlc generates from
    # them, and the Postgres column list the harness schema must match
    # (R-84, R-85). Fewer lines in them is a tighter check, so a diff that
    # only removes lines goes with either. The end-to-end tests' Go code
    # isn't here: a feature adds its end-to-end tests with its code.
    internal/e2e/*.sql | internal/e2e/postgres/schema/* | internal/e2e/e2edb/* | \
      spec/postgres-columns.md) echo removable ;;
    # The code that holds Herald's migrations to the column list.
    internal/pgcolumns/*) echo judge ;;
    # What runs the checks and the profiles, and this job.
    scripts/scenario.sh | scripts/scenario-timing.sh | scripts/profile.sh | \
      scripts/checks-apart.sh | scripts/checks_apart_test.go) echo judge ;;
    # The margins, and what the checks are.
    docs/testing.md) echo judge ;;
    # Agent setup, as CLAUDE.md lists it: it sets how work on Herald is
    # done and judged. Only the root CLAUDE.md; .claude/worktrees/ is local
    # and ignored, so it never shows in a diff.
    CLAUDE.md | .claude/rules/* | .claude/skills/* | .claude/hooks/* | \
      .claude/settings.json | .github/pull_request_template.md | \
      docs/ai-workflow.md) echo judge ;;
    # CI's workflows, which run the checks, this job included.
    .github/workflows/*) echo judge ;;
    *) echo judged ;;
  esac
}

since=$(git merge-base "$base" HEAD 2>/dev/null) || {
  echo "checks-apart: no merge-base of HEAD and $base" >&2
  exit 2
}

# removes_only reports whether the change to path $1 only removes lines. A
# binary file's diff counts no lines, and isn't removal-only.
removes_only() {
  local added
  added=$(git diff --numstat --no-renames "$since" HEAD -- ":(literal)$1" | cut -f1)
  [[ $added == 0 ]]
}

judge=()
judged=()
# Without rename detection, a file moved counts at its old path and its new.
# Paths are NUL-terminated and unquoted, so that each is matched as it is.
while IFS= read -r -d '' path; do
  case $(kind "$path") in
    judge) judge+=("$path") ;;
    judged) judged+=("$path") ;;
    removable) removes_only "$path" || judge+=("$path") ;;
    helper) ;;
    *)
      echo "checks-apart: no kind for $path" >&2
      exit 2
      ;;
  esac
done < <(git -c core.quotePath=false diff -z --no-renames --name-only "$since" HEAD)

if ((${#judge[@]} > 0 && ${#judged[@]} > 0)); then
  echo "checks-apart: this change changes judge files together with judged files."
  echo "Change the judges in a PR of their own, then the rest (docs/testing.md, \"Check changes\")."
  echo
  echo "judge files:"
  printf '  %s\n' "${judge[@]}"
  echo
  echo "judged files:"
  printf '  %s\n' "${judged[@]}"
  exit 1
fi
