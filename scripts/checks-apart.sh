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
    # The tests that judge Herald: the run, the traffic's coverage and the
    # harness's imports. A package of their own, so that no test below is
    # built into the run's binary, where an init() could loosen a margin.
    # Before the pattern below, whose * matches / too.
    internal/scenario/judge/*) echo judge ;;
    # The checker's unit tests: a span schema change breaks their fixtures,
    # and none is built into the run's binary, so none can change what the
    # run checks.
    internal/scenario/*_test.go) echo helper ;;
    # What the scenario sends and the generator of drafts: the traffic file
    # it reads is a judged file, and what it must cover is a judge file
    # (coverage.go).
    internal/scenario/traffic.go | internal/scenario/generate.go) echo helper ;;
    # The scenario's checks, comparisons, margins, limits and invariants,
    # the faults and the fault responses, the run, its reads, recording and
    # normalisation, and the report and its golden files. A read or a fault
    # can make a check pass: a read that drops a repeat hides a duplicate,
    # and a fault that doesn't happen leaves untested what it was there to
    # test.
    internal/scenario/*) echo judge ;;
    # The timing comparison and its report.
    cmd/scenario-timing/*) echo judge ;;
    # The Postgres column list (R-84, R-85), the harness schema, which must
    # match it, and the models sqlc generates from the schema. Fewer
    # columns the harness may write is a tighter check, so a diff that only
    # removes lines goes with either.
    spec/postgres-columns.md | internal/e2e/postgres/schema/*.sql | \
      internal/e2e/e2edb/models.go) echo removable ;;
    # The queries the checks read spans and the final state with, the rest
    # of the code sqlc generates from them, and the rest of the harness
    # schema, such as the Go that embeds it. Removing a line from a query
    # can widen what it lets through, and removing a go:embed directive can
    # empty the schema, so any change is a judge's. The end-to-end tests'
    # Go code isn't here: a feature adds its end-to-end tests with its code.
    internal/e2e/*.sql | internal/e2e/e2edb/* | internal/e2e/postgres/schema/*) echo judge ;;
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
# file the change adds isn't removal-only, even empty, and nor is a binary
# file, whose diff counts no lines.
removes_only() {
  local added
  git cat-file -e "$since:$1" 2>/dev/null || return 1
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
