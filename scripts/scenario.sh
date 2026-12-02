#!/usr/bin/env bash
# Runs the scenario against a checkout's stack, started with `make up`, as
# `go test` runs it, with the test binary's further arguments (-update, to
# record the baselines). Run through `make scenario-compare` and
# `make scenario-record`, so both run the same command.
#
# Usage: scripts/scenario.sh <checkout> [<test binary argument>...]
#
# Settings, from the environment:
#
#   HOST_ENDPOINT_IP  the host address the fake Endpoints listen on
#                     (scripts/stack-env.sh; default 127.0.0.1)
#   OUT               directory to write the run's statistics to, as
#                     OUT/statistics.json (default: none)
set -euo pipefail

checkout=${1:?usage: scenario.sh <checkout> [<test binary argument>...]}
shift

stackenv=$("$(dirname "$0")/stack-env.sh" "$checkout")
# They go before the command below, where any other word would replace it.
if grep -qvE '^(HERALD_[A-Z0-9_]+=[^[:space:]]*)?$' <<<"$stackenv"; then
  echo "scenario: stack-env.sh printed a line that isn't a HERALD_ setting" >&2
  exit 1
fi

out=()
if [ -n "${OUT:-}" ]; then
  out=(-out "$(realpath -m "$OUT")")
fi

# The settings are one assignment per line, with no spaces in them. Without
# them the run fails (-require-stack), rather than skip as plain go test does.
# shellcheck disable=SC2086
env $stackenv go test -race -count=1 -v -timeout 20m -run '^TestScenario$' \
  ./internal/scenario/judge/ -args -require-stack ${out[@]+"${out[@]}"} "$@"
