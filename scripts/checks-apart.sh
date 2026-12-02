#!/usr/bin/env bash
# Fails when the change since BASE changes a check file together with any
# other file, and names both sets: whoever changes behaviour must not also
# change what judges it (docs/testing.md, "Check changes"). A change that
# needs both, such as a feature that needs a new invariant, is two PRs: the
# check first, then the change.
#
# It fails the same way for an agent-setup file (the list in CLAUDE.md's
# Workflow): the files that set how work on Herald is done and judged change
# in a PR of their own, so a feature can't also change what constrains it.
# Every other file counts against it, check files included.
#
# A change to CI's workflows goes with either, and is pointed out with a
# warning, as a GitHub annotation on the file when run there: it can change
# how the checks run, but a tool version it pins can be tied to generated
# code, which then has to change with it.
#
# Usage: scripts/checks-apart.sh <base>
#
# The change is what HEAD changed since its merge-base with BASE, so a
# commit on BASE after the branch started isn't part of it. CI runs the
# base's copy of it on every PR with BASE=HEAD^1, the main the PR's merge
# commit was made from, so a PR is judged by the list before it.
#
# This is the list the job uses, of check files and of agent-setup files.
set -euo pipefail

base=${1:?usage: scripts/checks-apart.sh <base>}

# kind prints what path $1 is: check, setup, ci or other. A check file holds a
# check, a margin, an invariant or a span attribute a check reads, or runs
# them. A setup file is agent setup.
kind() {
  # In a case pattern, * matches / too: internal/e2e/*.sql is every .sql
  # file under internal/e2e, at any depth.
  case $1 in
    # The baselines, which a PR re-records with the change that moves
    # them (docs/testing.md, "The traffic file and the baseline").
    internal/scenario/testdata/baseline.json | \
      internal/scenario/testdata/counts.json | \
      internal/scenario/testdata/traffic.json) echo other ;;
    # The scenario's checks, comparisons, margins and their tests.
    internal/scenario/*) echo check ;;
    # The timing comparison and its report.
    cmd/scenario-timing/*) echo check ;;
    # The queries the checks read spans and the final state with, the
    # harness schema those queries are written against, and the code sqlc
    # generates from them. A renamed span attribute changes them. The
    # end-to-end tests' Go code isn't here: a feature adds its end-to-end
    # tests with its code.
    internal/e2e/*.sql | internal/e2e/postgres/schema/* | internal/e2e/e2edb/*) echo check ;;
    # The Postgres column list: the columns the scenario's harness may read
    # and write, which Herald's migrations are held to on its behalf (R-84,
    # R-85), and the code that holds them to it. The harness schema must
    # match the list exactly, so the two change together, apart from the
    # change they judge.
    spec/postgres-columns.md | internal/pgcolumns/*) echo check ;;
    # What runs the checks and the profiles, and this job.
    scripts/scenario.sh | scripts/scenario-timing.sh | scripts/profile.sh | \
      scripts/checks-apart.sh | scripts/checks_apart_test.go) echo check ;;
    # The margins, and what the checks are.
    docs/testing.md) echo check ;;
    # Agent setup, as CLAUDE.md lists it. Only the root CLAUDE.md;
    # .claude/worktrees/ is local and ignored, so it never shows in a
    # diff.
    CLAUDE.md | .claude/rules/* | .claude/skills/* | .claude/hooks/* | \
      .claude/settings.json | .github/pull_request_template.md | \
      docs/ai-workflow.md) echo setup ;;
    .github/workflows/*) echo ci ;;
    *) echo other ;;
  esac
}

since=$(git merge-base "$base" HEAD 2>/dev/null) || {
  echo "checks-apart: no merge-base of HEAD and $base" >&2
  exit 2
}

checks=()
setup=()
others=()
ci=()
# Without rename detection, a file moved counts at its old path and its new.
# Paths are NUL-terminated and unquoted, so that each is matched as it is.
while IFS= read -r -d '' path; do
  case $(kind "$path") in
    check) checks+=("$path") ;;
    setup) setup+=("$path") ;;
    ci) ci+=("$path") ;;
    *) others+=("$path") ;;
  esac
done < <(git -c core.quotePath=false diff -z --no-renames --name-only "$since" HEAD)

failed=0
if ((${#checks[@]} > 0 && ${#others[@]} > 0)); then
  failed=1
  echo "checks-apart: this change changes check files together with other files."
  echo "Change the checks in a PR of their own, then the rest (docs/testing.md, \"Check changes\")."
  echo
  echo "check files:"
  printf '  %s\n' "${checks[@]}"
  echo
  echo "other files:"
  printf '  %s\n' "${others[@]}"
  echo
fi

# Every file that isn't agent setup or CI counts against agent setup.
# Joined first: an empty array's expansion fails under set -u in bash < 4.4.
against=(${checks[@]+"${checks[@]}"} ${others[@]+"${others[@]}"})
if ((${#setup[@]} > 0 && ${#against[@]} > 0)); then
  failed=1
  echo "checks-apart: this change changes agent-setup files together with other files."
  echo "Change the agent setup in a PR of its own (CLAUDE.md, \"Workflow\")."
  echo
  echo "agent-setup files:"
  printf '  %s\n' "${setup[@]}"
  echo
  echo "other files:"
  printf '  %s\n' "${against[@]}"
  echo
fi

if ((${#ci[@]} > 0)); then
  echo "warning: this change changes CI:"
  printf '  %s\n' "${ci[@]}"
  if [[ ${GITHUB_ACTIONS:-} == true ]]; then
    for path in "${ci[@]}"; do
      echo "::warning file=$path,title=CI changed::This PR changes CI. Check it doesn't change how the checks run (docs/testing.md, \"Check changes\")."
    done
  fi
fi
exit "$failed"
