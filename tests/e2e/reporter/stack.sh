#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.."
mkdir -p .cache/tests
run=$(mktemp -d "$PWD/.cache/tests/reporter-stack-result-XXXXXX")
mkdir "$run/tmp"
trap 'rm -rf "$run/tmp"' EXIT
export TMPDIR="$run/tmp"
echo "Reporter full-stack test result: $run"
GOWORK=off go test -mod=readonly -json -tags=e2e.integration,e2e.reporter \
  ./tests/e2e/reporter -run '^TestReporter(FullStack|ProcessCleanup)$' -count=1 -timeout=45m \
  > "$run/tests.json" 2> "$run/build.log"
python3 -B tests/e2e/reporter/results.py "$run/tests.json" TestReporterFullStack TestReporterProcessCleanup
