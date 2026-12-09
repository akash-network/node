#!/usr/bin/env bash

set -euo pipefail

source "$(dirname "$0")/workspace.sh"

if [[ -z $solana_repo ]]; then
	echo "solana_repo var is not set"
	exit 1
fi

cd "$solana_repo"

node_repo="$NODE_SINK_DIR"
node_repo=$(cd "$node_repo" && pwd)

mkdir -p "$SOLANA_RUN"
fixture_run=$(mktemp -d "$SOLANA_RUN/sink-proof-v2.XXXXXX")
export SINK_PROOF_FIXTURE="$fixture_run/proof.json"
export SINK_REPORTER_FIXTURE="$fixture_run/reporter.json"
mkdir "$fixture_run/tmp"
export TMPDIR="$fixture_run/tmp"
trap 'rm -rf "$fixture_run/tmp"' EXIT
echo "Sink fixture evidence: $fixture_run"
(
  cd "$node_repo"
  go test -mod=readonly -json ./x/sink -run '^TestSinkSignedDepositAndProof$' -count=1 > "$fixture_run/proof-tests.json"
  python3 -B tests/e2e/reporter/results.py "$fixture_run/proof-tests.json" TestSinkSignedDepositAndProof
)

npm test
(
  cd "$node_repo"
  go test -mod=readonly -json -tags=e2e.integration ./x/sink -run '^TestSinkAcceptsSolanaObserverReports$' -count=1 > "$fixture_run/observer-tests.json"
  python3 -B tests/e2e/reporter/results.py "$fixture_run/observer-tests.json" TestSinkAcceptsSolanaObserverReports
)
