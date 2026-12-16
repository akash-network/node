#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/../../.." && pwd)
cd "$root"
mkdir -p .cache/tests
run=$(mktemp -d "$root/.cache/tests/reporter-perf-XXXXXX")
mkdir "$run/tmp"
trap 'rm -rf "$run/tmp"' EXIT
export TMPDIR="$run/tmp" REPORTER_PERF_OUT="$run" REPORTER_PERF=1 GOWORK=off
echo "Reporter performance results: $run"
go test -mod=readonly -json -tags=e2e.perf \
  ./operator/reporter/scan/ ./operator/reporter/tx/ ./x/sink/ \
  -run '^(TestSteady100k|TestReporterNodeLoad|TestNoVoteExecutesTwice|TestReporterGasMeasure)$' \
  -count=1 -timeout=60m -p=1 > "$run/tests.json" 2> "$run/build.log"
python3 -B tests/e2e/reporter/results.py "$run/tests.json" \
  TestSteady100k TestReporterNodeLoad TestNoVoteExecutesTwice TestReporterGasMeasure
