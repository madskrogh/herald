#!/usr/bin/env bash
# Fails when the change since BASE changes a judge file together with a
# judged file, and names both sets: a change to Herald must not ship beside
# a looser judge of it (docs/testing.md, "Check changes"). A judge file
# decides whether a change is good; a judged file is Herald and everything
# else; a helper goes with either. Every other combination goes together.
#
# Usage: scripts/checks-apart.sh <base>
#        scripts/checks-apart.sh --scope <base>
#
# With --scope it judges nothing, and prints light or full: light when every
# file of the change is agent setup or prose, which nothing the image
# builds, the end-to-end tests or the scenario find depends on. CI and the
# run before a PR skip those for a light change (docs/testing.md, "CI").
#
# The change is what HEAD changed since its merge-base with BASE, so a
# commit on BASE after the branch started isn't part of it. CI runs the
# base's copy of it on every PR with BASE=HEAD^1, the main the PR's merge
# commit was made from, so a PR is judged by the list before it.
#
# These are the lists the jobs use.
set -euo pipefail

usage='usage: scripts/checks-apart.sh [--scope] <base>'
scope=
if [[ ${1-} == --scope ]]; then
  scope=1
  shift
fi
base=${1:?$usage}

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
    # The scenario's checks, comparisons, margins, limits and invariants,
    # the faults and the fault responses, the run, its reads, recording and
    # normalisation, the traffic reader and the generator of drafts, and the
    # report and its golden files. Every one of them is built into the run's
    # binary, where an init() could loosen a margin. A read or a fault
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
    # of the code sqlc generates from them, and any other file under the
    # harness schema. Removing a line from a query can widen what it lets
    # through, so any change is a judge's.
    internal/e2e/*.sql | internal/e2e/e2edb/* | internal/e2e/postgres/schema/*) echo judge ;;
    # The harness's Go code the scenario's checks rest on: the check
    # queries' runner, the reads and the span schema check. The rest of
    # internal/e2e/, the end-to-end tests and their helpers, isn't here: a
    # feature adds its end-to-end tests with its code.
    internal/e2e/queries.go | internal/e2e/reads.go | internal/e2e/schema.go) echo judge ;;
    # The span schema's checker, the fake Endpoints, which record what the
    # checks judge and verify its signatures, and the parser that reads the
    # spec's tables for them. All are built into the run's binary. Their
    # tests aren't, but are judge files too: the parser's tests hold the
    # spec to its conventions.
    internal/spanschema/* | internal/endpointtest/* | internal/spec/*) echo judge ;;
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

# light reports whether path $1 may be part of a light change. A path new to
# the list is full, so a missing entry costs time, never a check.
light() {
  case $1 in
    # Generated, so a change to it comes from what it is generated from.
    docs/openapi/*) return 1 ;;
    # spec/*.md isn't here: spec/spec.go embeds it, and Herald and the
    # scenario read the limits and the span schema from it.
    CLAUDE.md | .claude/* | .github/pull_request_template.md | docs/* | \
      README.md | GLOSSARY.md | LICENSE) return 0 ;;
    *) return 1 ;;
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

# version_only reports whether path $1 is the judge side's sqlc-generated
# code and its change is only the version line of the generated header,
# line 3. A sqlc upgrade changes that comment in every generated file, Herald's
# too, and no order of PRs can keep them apart.
version_only() {
  case $1 in
    internal/e2e/e2edb/*.go | internal/pgcolumns/pgcolumnsdb/*.go) ;;
    *) return 1 ;;
  esac
  local line='//   sqlc v[0-9]+\.[0-9]+\.[0-9]+' diff
  diff=$(git diff -U0 --no-renames --no-color --no-ext-diff --no-textconv "$since" HEAD -- ":(literal)$1" |
    sed -n '/^@@/,$p')
  [[ $diff =~ ^"@@ -3 +3 @@"[^$'\n']*$'\n'-$line$'\n'\+$line$ ]]
}

# changed prints the paths the change touches. Without rename detection, a
# file moved counts at its old path and its new. Paths are NUL-terminated and
# unquoted, so that each is matched as it is.
changed() {
  git -c core.quotePath=false diff -z --no-renames --name-only "$since" HEAD
}

if [[ $scope ]]; then
  # A change with no files, as a diff that failed would show, is full.
  answer=full
  while IFS= read -r -d '' path; do
    if ! light "$path"; then
      answer=full
      break
    fi
    answer=light
  done < <(changed)
  echo "$answer"
  exit
fi

judge=()
judged=()
while IFS= read -r -d '' path; do
  case $(kind "$path") in
    judge) version_only "$path" || judge+=("$path") ;;
    judged) judged+=("$path") ;;
    removable) removes_only "$path" || version_only "$path" || judge+=("$path") ;;
    helper) ;;
    *)
      echo "checks-apart: no kind for $path" >&2
      exit 2
      ;;
  esac
done < <(changed)

if ((${#judge[@]} > 0 && ${#judged[@]} > 0)); then
  echo "checks-apart: this change changes judge files together with judged files."
  echo "Split it so judge and judged files are in separate PRs (docs/testing.md, \"Check changes\", has the order)."
  echo
  echo "judge files:"
  printf '  %s\n' "${judge[@]}"
  echo
  echo "judged files:"
  printf '  %s\n' "${judged[@]}"
  exit 1
fi
