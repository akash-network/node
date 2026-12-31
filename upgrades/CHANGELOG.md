# Upgrades history

## Software upgrade

### Current module consensus versions

|   Module   | Version |
|:----------:|--------:|
|   audit    |       3 |
|    cert    |       4 |
| deployment |       7 |
|   escrow   |       3 |
|   market   |      10 |
|  provider  |       4 |
|    take    |       3 |

#### Upgrades

Template
-----

##### <Upgrade name>

###### Description

Goal of the upgrade here

- Stores (omit if all items below are not present in the upgrade)
    - added stores (omit if empty)
        - `store`
    - renamed stores (omit if empty)
        - `store`
    - deleted stores (omit if empty)
        - `store`

- Migrations (omit if all times below are not present in the upgrade)
    - deployment `2 -> 3`
    - market     `2 -> 3`

Add new upgrades after this line based on the template above
-----

##### Pending AEP-86 migrations

- Provider `3 -> 4` records registration at the upgrade block time for providers without an existing registration.
- Market `9 -> 10` rebuilds lease closure counts from retained terminal leases. These records have no close time and are excluded from time-limited queries.

##### v2.4.1

###### Description

Moves 300,000 AKT from the community pool to the BME vault, as v2.0.0 did to
seed it. The fall in the AKT price took the vault's collateral ratio below the
halt threshold, which stops ACT mints; the deposit raises it. The deposit adds
no remint credit, so it stays in the vault as a buffer. On mainnet the upgrade
fails if the pool cannot cover the deposit; other networks skip it.

The bme module account can now receive transfers from any account, so anyone can
add AKT to the vault with an ordinary send. Only AKT counts towards the
collateral ratio, and nothing sent there can be returned. ACT sends stay
disabled. There are no store changes and no migrations.

##### v2.4.0

###### Description

Freezes wallets in x/hold. `MsgFreeze`, signed by the wallet itself, freezes it
for good. Wallets still in v2.3.0's pending set are carried over as frozen: the
set keeps its prefix (`0x01 0x01`), and its collection is renamed
`frozen_wallets`. Listed wallets that v2.3.0 already dropped as drained stay
unfrozen, and drained wallets are no longer removed.

A frozen wallet may only sign, or pay fees for, the messages in hold's new
`allowed_msgs` param. The handler sets it to `MsgCloseDeployment` (deployment
v1beta4) and `MsgCloseLease` (market v1beta5). Governance can change the list
but can never allow `MsgSetWithdrawAddress`. Transfers into a frozen wallet are
rejected, except payouts from module accounts: distribution payouts are still
redirected to hold, and IBC receives and refunds are rejected.

Frozen-set lookups charge no gas, so each `MsgSetWithdrawAddress` and each
distribution payout costs 1000 gas less than in v2.3.0. There are no store
changes and no migrations; hold stays at consensus version 1.

While ACT sends are disabled, as on mainnet, modules may move an account's ACT
only to the addresses in bme's new `act_dest` param. The send-enabled flag was
checked only by bank's `MsgSend` and `MsgMultiSend`, IBC transfers, contract
funds and vesting accounts, so `MsgDepositValidatorRewardsPool`,
`MsgFundCommunityPool` and fees paid in ACT moved it between accounts. The two
messages now fail with bank's `ErrSendDisabled`; a fee in ACT fails fee
deduction, which reports `ErrInsufficientFunds` with the same reason. Listing an
address in `act_dest` does not let accounts send it ACT: those paths still check
the flag. Payouts from module accounts are unaffected: escrow still pays a
tenant's deposit to the provider of its lease, and ACT already in distribution
is still paid out. The checks charge no gas.

The handler rewrites bme's params in place, without a migration: it sets
`act_dest` to the escrow and bme module accounts, for deposits and burns, and
keeps every other bme param. Governance can change the list; removing escrow's
address stops ACT deposits.

##### v2.3.0

###### Description

Installs x/hold, which captures the staking and distribution payouts of the
compromised wallets listed in `pendingWallets` (`upgrades/software/v2.3.0/pending_wallets.go`).
From the upgrade height on, unbondings of those wallets that complete, and the
rewards and commission distribution pays them, move to the hold module account
and are recorded per wallet for a later claim. The handler clears each tracked
wallet's custom withdraw address, and an ante decorator rejects new ones. A
wallet with no coins and nothing left in staking is not tracked: it is skipped
at the upgrade, and removed once its last unbonding is swept. A wallet still
holding coins then stays tracked. The handler rejects a source version map that
already contains hold.

- Stores
    - added stores
        - `hold`

##### v2.2.0

###### Description

Installs x/sink with composite transfer IDs and recoverable genesis state,
repairs orphaned escrow payments and migrates the Pyth VAA contract. The handler
commits these changes together. It rejects a source version map that already
contains sink; this is not an in-place upgrade of the earlier testnet schema.
Deposits and refunds stay disabled until governance enables them. Any balance
already held at the sink module address moves to the community pool.

The SDK Amino JSON handler now resolves nested message descriptors. Ship the
matching node and SDK in this coordinated upgrade, not a rolling patch.
Update Amino-signing CLI and SDK clients before signing after the upgrade.
Pending Amino transactions signed with the old SDK may need to be signed again.
Direct and direct-aux signing are unchanged.

For wasm messages with an instantiate permission, Amino signers must use the
updated akash CLI or pkg.akt.dev/go handler. The existing cosmjs Amino converter
for MsgStoreCode.instantiate_permission remains incompatible. Cosmjs clients
should use SIGN_MODE_DIRECT for that message.

- Stores
    - added
        - `sink`: sink transfer records, settlement state and escrow accounting

##### v2.1.0

###### Description

- Migrations
    - oracle     `1 -> 2`
    - deployment `7 -> 8`

##### v2.0.0

###### Description

- Stores
    - added
        - `epochs`
        - `oracle`
        - `awasm`
        - `wasm`
        - `bme`
    - deleted
        - `take`

- Migrations
    - deployment `6 -> 7`

##### v1.2.0

1. Migrate deployment and market module stores from manual KVStore key encoding to cosmossdk.io/collections.IndexedMap,
replacing hand-rolled prefix keys with type-safe, indexed collections. This improves maintainability, eliminates key-encoding bugs, and enables efficient secondary index lookups.

- Migrations
    - deployment `5 -> 6`
    - market     `7 -> 8`


##### v1.1.0

1. Fix overdrawn escrow accounts that prevent deployment from being closed by resolving account state and it’s associated objects into correct overdrawn state and close related deployments

##### v1.0.0

1. Migrate to cosmos-sdk v0.47.x

- Stores
    - deleted
        - `astaking`: cosmos-sdk staking module is now offering `MinCommissionRate`.
        - `agov`: cosmos-sdk staking module is now offering `MinDepositRatio`.

- Migrations
    - audit      `2 -> 3`
    - cert       `2 -> 3`
    - deployment `4 -> 5`
    - escrow     `2 -> 3`
    - market     `6 -> 7`
    - provider   `2 -> 3`
    - take       `2 -> 3`
    - astaking   `1 -> 2`

##### v0.38.0

Upgrade x/stores keys to improve read performance of certain modules as described in [AEP-61](https://github.com/akash-network/AEP/blob/main/AEPS/AEP-61.md)

- Migrations
    - cert `2 -> 3`
    - deployment `3 -> 4`
    - market `5 -> 6`
    - authz `1 -> 2`

##### v0.36.0

1. Init Feegrant Keeper reference for `NewDeductFeeDecorator`. Fixes issue with feegrant enabled but not actually working due to uninitialized reference in Ante config 

##### v0.34.0

1. Extend authz implementation for DeploymentDeposit to allow grantee re-use of unspent funds.
    - Example of previous behavior:
      Deployment authz granted from account B (grantor) to account A (grantee) in amount of 5AKT.
      Deployment is created with authorized spend and deposit amount of 3AKT.
      Deployment spends 1.5AKT and lease was closed. 1.5AKT remainder is returned to the grantor, and authorization has 2AKT left to spend
    - Example of new behavior:
      Deployment authz granted from account B (grantor) to account A (grantee) in amount of 5AKT.
      Deployment is created with authorized spend and deposit amount of 3AKT.Deployment spends 1.5AKT and lease was closed.
      1.5AKT remainder is returned to the grantor, and authorization is updated and has 3.5AKT left to spend.
2. Don’t allow multiple grants from different grantors to be used for deposit on same deployment.
   This issue may lead to a case where all remaining funds after deployment is closed are returned to last grantor.
   Such use case has been guarded against and only one authz depositor will be allowed per deployment

##### v0.32.0

1. remove checking if provider has active leases during provider update transactions. This check was iterating thru all existing leases on the network causing gas and thus transaction fees go to up to 3AKT which is way above desired values. Initial intention of check was to prevent provider changing attributes that is in use by active leases. Akash Network team will reintroduce check by adding secondary indexes in future network upgrades.
2. remove secondary index for market store which was never user.

- Migrations
    - market `4 -> 5`

##### v0.30.0

1. fix `MatchGSpec` which used during Bid validation. Previous upgrade **v0.28.0** brought up resources offer.Existing implementation of `MatchGSpec` improperly validates offer against group spec, which rejects bids on multi-service deployments with unequal amount of replicas.

##### v0.28.0

1. Add resource offer for the bid, allowing providers to show details on the resources they offer, when order has wildcard resources, for example GPU.

- Migrations
    - market `3 -> 4`

##### v0.26.0

1. Enforce **Minimum Validators commission** using onchain parameter. Default value is set to 5%. This is carry-over from v0.24.0 upgrade, as this change was dry-run
 
##### v0.24.0

1. Update following stores to the `v1beta3`:
    - `audit`
    - `cert`
    - `deployment`
    - `market`
    - `provider`
    - `escrow`
2. Enforce **Minimum Validators commission** using onchain parameter. Default value is set to 5%.
   During upgrade each validator with commission less than 5% will be updated to 5%.
3. Introduce **Minimum Initial Deposit** for governance proposal using onchain parameter.
   Proposal originator must deposit at least **Minimum Initial Deposit** for proposal transaction to succeed. Default value is set to 40% of MinDeposit.
4. Fix dangling Escrow Payments. Some escrow payments remain in open state when actual escrow account is closed.
5. Deployment store is updated with `v1beta3/ResourceUnits` (added GPU unit)
   Migrate `MinDeposit` param to `MinDeposits`, allowing deployments to be paid in non-akt currencies.
6. Market store is updated with `v1beta3/ResourceUnits` (added GPU unit)
7. Introduce **Take Pay**

- Stores
    - Added
        - `agov`
        - `astaking`
        - `feegrant`
        - `take`

- Migrations
    - deployment `2 -> 3`
    - market     `2 -> 3`

##### v0.20.0

1. Remove support of interchain accounts (aka ICA)

- Stores
    - Deleted
        - `icacontroller`
        - `icahost`

##### v0.18.0

1. Introduce interchain accounts (aka ICA)

- Stores
    - Added
        - `icacontroller`
        - `icahost`

##### v0.15.0 (upgrade name `akash_v0.15.0_cosmos_v0.44.x`)

1. Introduce Akash marketplace
2. Migrate store prefixes from v0.38/v0.39 to 0.40

- Stores
    - Added
      - `audit`
      - `cert`
      - `deployment`
      - `escrow`
      - `market`
      - `provider` 
