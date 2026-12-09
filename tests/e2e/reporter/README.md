# Reporter test suites

`make test` and `make test-reporter` run self-contained tests. They do not need
an external signer, a Solana validator, or an environment variable to enable
service tests. The normal signer suite still exercises TLS, signing, verification,
errors and timeouts against its in-process server.

Tests requiring services use `e2e.integration`. The two-chain suite also requires
`e2e.reporter`, so the existing generic Akash integration suite does not implicitly
start a Solana network. Performance tests use `e2e.perf`. Selecting an
integration test without its required inputs is a failure, not a skip.

The reporter subdirectory and the `e2e.reporter` / `e2e.perf` tags extend the
existing test layout. The Akash CLI and gRPC suites remain in `tests/e2e` and use
`testutil.NetworkTestSuite`. This suite uses the existing Solana/four-validator
launcher to run both chains and separate Go reporter processes. Its lifecycle
stays separate from the generic Akash integration suite. The `perf` naming matches
`reporter-perf.yaml` and `REPORTER_PERF`.

## Commands

Run these from the repository root with the normal direnv environment enabled.
After installing the documented toolchain, the complete maintained suite is:

```bash
make reporter-e2e-setup
make test-reporter-all
```

`test-reporter-all` runs the targets below sequentially. CI splits them into jobs
so a KMS or performance failure is visible separately from a chain failure.

| Command                          | Coverage and dependencies                                                                                                                                                                                                                                                                                                                     |
| -------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `make test-reporter`             | Reporter/CLI unit tests, vet and race detector; no external services.                                                                                                                                                                                                                                                                         |
| `make test-reporter-integration` | Real pinned Cosmos-KMS with TLS, a disposable LocalStack AWS KMS key and a disposable file key; both signing schemes and their 4,096-byte/16 KiB payload checks. Requires Docker, Go, Python 3.11+, Git, OpenSSL and AWS CLI. No AWS account or production keys.                                                                              |
| `make test-reporter-perf`        | 100k simulated preview, 100k signed native deposits/query load, extended no-repeat gate and gas measurements. Existing time, heap, throughput and accounting assertions are unchanged.                                                                                                                                                        |
| `make reporter-e2e-setup`        | Builds the SDK version selected by `go.mod`, verifies its archive through `npm ci`, then runs the existing Solana development setup.                                                                                                                                                                                                          |
| `make test-reporter-solana`      | Generates a native sink proof, runs the actual Solana contract tests, then submits their observations to the native sink. Requires the Solana development setup.                                                                                                                                                                              |
| `make test-reporter-e2e`         | Builds the Go reporter and a separate `sinkdev` Akash binary. Starts four Akash validators, Solana, the existing TS relayer/reconciler and three **Go** reporters with software keys. Exercises a valid mint and an invalid-recipient void/refund, restarts the reporters, then repeats both transfers and exact supply/escrow/refund checks. |

The full-stack test uses the existing [Solana development toolchain](../../../contracts/solana/docs/setup.md).
It does not use a production RPC or a funded wallet. `sinkdev` shortens the local
refund challenge; it does not shorten epochs or qualify the production 72-hour
challenge. The test selects eight ticks per local Solana slot so finalization
fits the reporter's unchanged freshness bound. Finalized commitment and the
reporter's 60-second age limit remain enforced. Ordinary launcher defaults are
unchanged unless `AKT_SOLANA_TICKS_PER_SLOT` is set.
The cross-runtime fixture test proves native acceptance of actual
Solana observations; it is distinct from running the reporter process.

For a pre-existing KMS test deployment, select the integration test explicitly:

```bash
REPORTER_KMS_ADDR=127.0.0.1:9443 \
REPORTER_KMS_CA=/path/to/test-ca.pem \
REPORTER_KMS_KEYS=secp:ECDSA_SECP256K1,secp-eth:ECDSA_SECP256K1ETH \
GOWORK=off go test -tags=e2e.integration ./operator/reporter/signer \
  -run '^TestRemoteAgainstKMS$' -count=1
```

`REPORTER_KMS_ADDR` is the remote signer's gRPC address. It is not needed for
software-key operation or ordinary tests. `REPORTER_KMS_REQUIRED` is obsolete:
explicitly selecting the tagged test always requires all three KMS inputs.

## CI

- The regular tests workflow calls `reporter-integration.yaml`; the reporter
  release calls that **same** workflow. Both schemes must actually pass.
- `reporter-e2e.yaml` builds the stack and runs the fixture and Go-process tests
  on relevant pull requests, nightly, and on manual dispatch.
- `reporter-perf.yaml` runs the explicit performance target nightly, manually,
  and as a release prerequisite.

The command runners validate `go test -json`: missing/renamed tests, skipped
selected tests, and failed subtests cannot produce a passing gate. `-count=1`
prevents a cached integration result from replacing a service run.

## Evidence and cleanup

Results are under unique `.cache/tests/reporter-*` directories. The KMS runner
removes its container, process, disposable keys and source checkout. The full
stack uses a unique `.cache/solana/run/testnetify-stack-v2-*` directory and removes
its chain data and keys only after its owned processes are absent. Public logs
and receipts remain under `.cache/tests`. CI uploads only those explicit paths,
never a whole runtime directory. Failed cleanup fails the test and reports the
retained private directory; do not upload it.

Run only one full-stack test per checkout/host: the existing development stack
uses fixed ports (Akash RPC 27657/27667/27677/27687, gRPC starting at 9190, Solana
18999/19000 and auxiliary ports 18900–18950). The runner refuses a second local
owner. The existing `AKT_AKASH_RPC_PORT`, `AKT_AKASH_GRPC_PORT`,
`AKT_AKASH_REST_PORT` and `AKT_SOLANA_RPC_PORT` overrides are honored; Solana's
auxiliary range remains fixed by the launcher. Stop a failed run's owned
services before removing its lock or retrying;
never kill a process merely because it occupies a port.

The setup scripts retain reusable build outputs under `.cache/solana`; Go,
Cargo, npm, Docker and toolchain installers also use their normal external
caches. Those are not runtime fixtures and are not removed by the test runner.
Allow enough disk for those builds and local ledgers. The full-stack run cancels
if free space falls below 8 GiB and has a 35-minute execution budget plus cleanup.
CI uses a bounded job rather than retaining networks between runs.

## Remaining explicit skips

Platform/privilege-specific tests still skip on unsupported hosts (for example
Linux ACLs, permission checks when running as root, and OS keyring backends).
These remain ordinary tests and should run on the matching CI platform. They
are not a reason to require live services in `make test`.
The existing metrics test also skips its `localhost` case if local name
resolution is unavailable; its numeric loopback case remains independent.

`TestUnorderedReplayKeyBoundary` remains the documented Cosmos SDK timeout-equality
limitation. Moving it to E2E would not fix the dependency. No assertion was
weakened to turn it green.

This maintained suite does not import the historical private `.cache` harness.
The two-chain target covers the mint/refund/restart path described above; it does
not claim governance rotation, epoch rollover, production AWS/HSM qualification
or every historical acceptance scenario.
