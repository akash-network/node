#!/usr/bin/env bash
# Build the same locked SDK archive as release-operators, then use the Solana build owners.
set -euo pipefail
root=$(cd "$(dirname "$0")/../../.." && pwd)
cd "$root"
umask 022
mkdir -p .cache/solana "${AKASH_DEVCACHE_BIN:?enable the node direnv environment}" "${AKASH_DEVCACHE_LIB:?}"
scratch=$(mktemp -d "$root/.cache/solana/reporter-setup-XXXXXX")
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/tmp"
export TMPDIR="$scratch/tmp" GOWORK=off
version=$(go list -mod=readonly -m -f '{{.Version}}' pkg.akt.dev/go)
git clone --depth 1 --branch "go/$version" https://github.com/akash-network/chain-sdk.git "$scratch/sdk"
(
  cd "$scratch/sdk/ts"
  npm ci
  npm run build
  rm dist/tsconfig.build.tsbuildinfo
  archive=$(npm pack --ignore-scripts --silent --pack-destination "$scratch")
  mv "$scratch/$archive" "$root/.cache/solana/chain-sdk.tgz"
)
# npm ci checks that the rebuilt archive matches the committed lockfile integrity.
cd contracts/solana
bash scripts/setup-local.sh
