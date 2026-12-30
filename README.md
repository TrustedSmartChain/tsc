# Trusted Smart Chain

`tscd` is the node daemon and CLI for Trusted Smart Chain (TSC), a Cosmos SDK chain with a built-in EVM.

- **Cosmos SDK** v0.53, **CometBFT** v0.38, **cosmos/evm** v0.6
- **Native token:** TSC, base denom `aTSC` (18 decimals), fixed supply of 21,000,000 TSC
- **Addresses:** bech32 prefix `tsc`, `eth_secp256k1` keys, so one key works for Cosmos and EVM transactions

## Networks

| Network | Chain ID | EVM chain ID |
|---|---|---|
| Mainnet | `tsc_87878-1` | `87878` |
| Testnet | `tsc_8878788-4` | `8878788` |

Both IDs come from genesis. The EVM chain ID is the number after `_` in the chain ID, so one binary serves every network. A node won't start if `--chain-id` or `evm.evm-chain-id` in `app.toml` contradicts genesis.

## Modules

TSC-specific modules in [x/](x/):

- **`x/lockup`**: locks tokens until a date, optionally sending and delegating them in the same transaction.
- **`x/attestation`**: active nodes report RWA and RWU contract supply here. It enforces daily per-node limits on gasless attestations and records when each node last attested.
- **`x/tscdistro`**: TSC's own additions to `x/distro`, new in v4.3: the release of held Nano rewards and wallet holds. A `network.node.nano` reward may carry a `hold_start_date`; `x/distro` refuses its claim (reasons `tsc.claim.too_early` and `tsc.claim.not_released`) until the date is at least 90 days back and the pair of recipient and date has been released by `MsgReleaseNanoRewards` (`tscd tx tscdistro release`; `tscd query tscdistro releases` lists them). A release needs the distro action `tsc.rewards.nano.release`, takes 1 to 100 pairs, and checks each against an active `tsc.node.nano` license of the operator with that start date. A wallet put on hold by `MsgHoldWallets` (`tscd tx tscdistro hold-wallets`, action `tsc.rewards.wallet.hold`) has every reward refused (reason `tsc.claim.wallet_hold`), of any date, distribution type and reward type, until `MsgReleaseWallets` (`tscd tx tscdistro release-wallets`, action `tsc.rewards.wallet.release`) releases it; each takes only the signer and 1 to 100 wallets, changes all of them or none, and pays the normal fee. `tscd query tscdistro wallet-hold` and `wallet-holds` read them. No distribution changes: a date with an unpaid reward of a held wallet stays finalized. The releases and holds are kept in the module's own store, `tscdistro` (holds at prefix 101, releases at 104; 102 and 103 are reserved for later collections), which the v4.3 upgrade adds empty, and in this module's genesis section. A release is kept under its operator and its hold start date as `YYYY-MM-DD` text, the form the reward carries; only a valid date in that exact form is stored, from a message or from genesis. Nothing of it is in the `distro` store.

From the nodelabs SDK:

- **`x/license`**: license types and the licenses issued to operators.
- **`x/network`**: node types, activation keys, node activation and status. It also admits allowlisted messages with a zero fee (gasless) under per-node quotas, each zero-fee transaction within the gas and size limits of its messages. For node software released before v4.3, a zero-fee transaction of status updates, node activations or deactivations, or RWA and RWU attestations may declare up to 700,000 gas, and the Params query still returns `max_gasless_gas` 700,000 and `max_gasless_msgs` 10, which that software reads (`app/feeexempt.go`; a later release removes this).
- **`x/distro`**: daily reward distributions that node operators' voting agents vote on, claimed by recipients against the voted reward roots. It issues new TSC within limit rules compiled into `tscd` (10,500,000 TSC per cycle of four calendar years from 2025-03-29, each cycle starting on March 29, halving each cycle; each day's amount split 80% to `network` and 20% to `staking`), and is the only module that mints. The schedule and its limits are worked out by the `emission` package, which TSC's Distributor App also uses. A vote and a root are refused when a `staking` summary goes over a limit within it (the summary check): `staking.validator` and `staking.delegator` together over half the staking allocation (`tsc.staking.standard_over_limit`), `staking.extended.delegator` over the other half (`tsc.staking.extended_over_limit`), or `staking.validator` over 4% of the first half (`tsc.staking.validator_over_limit`). A claim fails if it would take the `aTSC` supply above the schedule's total through the day before the claim's block, or above the maximum of 21,000,000 TSC (`supply.max_supply`, coded config on every chain); nothing configures the first check, which every chain makes. Amounts are truncated to 8 decimal places in cycles 1 to 3, one more every 3 cycles after, up to 18. When it starts, `tscd` checks the schedule's daily amount and running total against fixed amounts on seven dates and the maximum supply against 21,000,000 TSC, and refuses to start if either differs. TSC's algorithm 2, with its distribution types (`network`, `staking`) and reward types, is defined in `tscd`'s code and takes effect on the chain's first date (2027-01-15 on mainnet); nothing about it is stored. A reward that cannot be paid fails its claim, unless the claim's `skip` list names every one of the reward's reasons (`claim.already_paid`, `tsc.claim.too_early`, `tsc.claim.not_released`, `tsc.claim.wallet_hold`); then that reward is skipped and the rest are paid. It replaced TSC's own `x/distro` in v4.3, whose upgrade minted the rest of the schedule through the day before the new module's first date (the schedule's own total, the one the module checks claims and the supply against). A date's first tally is 4 hours after its end (`approval.voting_period`), and an approved date finalizes at the later of 48 hours after its approval (`finalization.challenge_period`) and 72 hours after its end (`finalization.min_challenge_window`). The voter groups (validators at 51% of the power and trusted operators at 51%, both required; the license and stakeholder groups off, with no license weights) are TSC's coded config, not params. The trusted operators are added by `MsgAddTrustedOperators` (`tscd tx distro add-trusted-operators`, action `trusted.operators.add`); the upgrade adds none. The module has two accounts: `distro`, with Minter only, which mints what claims pay, and `distro_bonds`, with Burner only, which holds challenge bonds until the ruling; the v4.3 upgrade sets up both. The module closes a fully paid date at the end of the block of its last claim (its end-block step, which runs after the Governance Module).

The app also includes the standard SDK modules (bank, staking, gov, slashing, authz, feegrant, upgrade and others), IBC with ICA, and the EVM, fee market and ERC-20 modules from cosmos/evm. Unordered Cosmos transactions are enabled.

## Building

Requires Go 1.26.12 (the `go` line of go.mod; with an older Go installed, the `go` command downloads 1.26.12 itself unless `GOTOOLCHAIN=local` is set). Release binaries are built with Go 1.26.12 in the Dockerfile's `golang:1.26.12-alpine3.24` image.

```sh
make install        # installs tscd into $GOPATH/bin
make build          # builds ./build/tscd
make build-linux    # static linux/amd64 binary at ./build/tscd-linux, built in Docker
```

`make build-linux` produces the same fully static binary as a release. It has no host dependencies. If Docker runs out of disk, the build can fail while leaving an older `build/tscd-linux` in place, so check the binary's version before shipping it.

## Running a local chain

```sh
make sh-testnet               # one validator
make sh-testnet-multi-node    # two validators
```

Both wrap [scripts/test_node.sh](scripts/test_node.sh) and [scripts/test_2node.sh](scripts/test_2node.sh). They create keys, write genesis and start the chain in `~/.tsc`. To customize, set environment variables when running the script directly:

```sh
CHAIN_ID="tsc_8878788-1" HOME_DIR="~/.tsc" BLOCK_TIME="1000ms" CLEAN=true sh scripts/test_node.sh
```

`CLEAN=true` wipes `HOME_DIR` and starts a fresh chain. The script header lists the remaining options, such as ports and block time.

Default local endpoints:

| Service | Address |
|---|---|
| CometBFT RPC | `localhost:26657` |
| REST | `localhost:1317` |
| gRPC | `localhost:9090` |
| EVM JSON-RPC | `localhost:8545` |

## Metrics

A node serves Prometheus metrics when telemetry is on. In `app.toml`:

```toml
[telemetry]
enabled = true
prometheus-retention-time = 86400   # seconds; any positive value turns on the Prometheus output

[api]
enable = true
```

The metrics are then served on the REST port (`api.address`, 1317 by default) at `/metrics?format=prometheus`. CometBFT's own metrics (consensus, peers, mempool) are separate: set `prometheus = true` in the `[instrumentation]` section of `config.toml`, and they are served at `prometheus_listen_addr` (`:26660` by default).

TSC's modules record the metrics below. The nodelabs modules (`x/license`, `x/network`, `x/distro` and the rest) list theirs in their own READMEs.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `tscdistro_msg` | counter | `msg`, `result`, `codespace`, `code` | Messages handled: `msg` is `ReleaseNanoRewards`, `HoldWallets` or `ReleaseWallets`; `result` is `ok` (with an empty `codespace` and `code` `0`), `error` (with the error's codespace and code as in the transaction result) or `panic` (empty `codespace`, `code` `0`). `panic` means the handler stopped part-way, normally because the transaction ran out of gas; the transaction fails and its changes are undone. |
| `tscdistro_msg_duration` | summary | `msg` | Time to handle a message, in milliseconds. |
| `tscdistro_nano_released` | counter | none | Pairs of operator and hold start date newly released. A pair released already, or listed twice in a message, is not counted. |
| `tscdistro_wallets_held` | counter | none | Wallets put on hold. |
| `tscdistro_wallets_released` | counter | none | Wallets released from hold. |
| `lockup_msg` | counter | `msg`, `result`, `codespace`, `code` | Messages handled, as for `tscdistro_msg`: `msg` is `Lock`, `Extend`, `SendDelegateAndLock` or `MultiSendDelegateAndLock`, also when sent through the lockup EVM precompile. A message is counted once, as itself: the outputs of a `MultiSendDelegateAndLock` are not counted again as `SendDelegateAndLock` or `Lock`. |
| `lockup_msg_duration` | summary | `msg` | Time to handle a message, in milliseconds. |
| `lockup_locked` | counter | none | Locks made or added to by accepted messages: one for each `Lock` and `SendDelegateAndLock`, one for each output of a `MultiSendDelegateAndLock`. |
| `lockup_extended` | counter | none | Extensions of accepted `Extend` messages (one for each entry). |
| `lockup_pruned` | counter | none | Expired locks removed at the end of a block (at most 100 a block). |
| `lockup_delegation_refused` | counter | none | Reductions of a delegation (an undelegation, the source side of a redelegation, a removal), by any path, refused because the delegator's delegations would fall below its active locks. |
| `end_blocker` | summary | `module="lockup"` | Time of the lockup module's end-block work, in milliseconds. This is the SDK's shared end-block summary; other modules report under their own `module`. |
| `attestation_msg` | counter | `msg`, `result`, `codespace`, `code` | Messages handled, as for `tscdistro_msg`: `msg` is `AttestRwa`, `AttestRwu` or `UpdateParams`. |
| `attestation_msg_duration` | summary | `msg` | Time to handle a message, in milliseconds. |
| `attestation_attested` | counter | `kind` (`rwa` or `rwu`) | Contract attestations recorded by accepted messages: one for each entry of a message, not one for each message. |

A summary has quantiles 0.5, 0.9 and 0.99 over the last 10 seconds, and `_sum` and `_count` series.

Things to know when reading them:

- Counts restart from zero when the node restarts. Prometheus' `rate()` and `increase()` allow for this.
- A series not recorded for `prometheus-retention-time` seconds drops out of the output, and starts again from zero when next recorded. Choose a retention longer than the quiet periods you want to see through (a day, say).
- If `service-name` is set in `[telemetry]`, it is put in front of every name (`tscd_lockup_msg` for `service-name = "tscd"`). The names above assume it is empty, the default.
- `global-labels` from `[telemetry]` are added to every metric above except the `_msg_duration` summaries.
- Only block execution is recorded: never CheckTx, gas simulation, `eth_call` or `eth_estimateGas`. A message is counted with its own result. If a later message in the same transaction fails, or the EVM transaction that called the lockup precompile reverts, the chain undoes the message's changes but the count stays.
- Recording reads nothing from the chain's state, writes nothing and uses no gas, so a node with metrics on processes every block exactly as one with them off.

## Testing

```sh
make test           # unit tests
make test-race      # unit tests with the race detector
make test-cover     # unit tests with coverage
```

The `app` package's tests each build a full app, and cosmos/evm sets its chain config once per process. Running two of them in one process panics with "chainConfig already set", so run `app` tests one at a time with `-run`.

[scripts/test_upgrade_v4_3.sh](scripts/test_upgrade_v4_3.sh), [scripts/test_upgrade_v4_3_multi.sh](scripts/test_upgrade_v4_3_multi.sh) and [scripts/test_upgrade_v4_3_size.sh](scripts/test_upgrade_v4_3_size.sh) run a local chain on a v4.2.0 binary and upgrade it to `v4.3` through governance.

## Protobuf

Proto definitions are in [proto/](proto/). Generated Go code goes to `x/*/types` (gogoproto) and [api/](api/) (pulsar).

```sh
make proto-gen      # regenerate Go code (runs in Docker)
make proto-lint
```

`make proto-gen` also sweeps up any proto sources under the gitignored `build/` directory, such as the old release sources the upgrade scripts download. Move `build/` aside before regenerating, and revert any unrelated `.pb.go` changes the generator makes.

## Upgrades

Each chain upgrade has a handler in `app/upgrades_*.go`, named after the upgrade (`v4.3`, for example); a binary carries only the handlers it can still run, so earlier ones are in git history. Mainnet upgrades are applied by a governance software-upgrade proposal with that name. Operators running cosmovisor stage the new binary at `$DAEMON_HOME/cosmovisor/upgrades/<name>/bin/tscd`.

## Releases

Release binaries are built by the [Build Linux Binary](.github/workflows/build.yml) workflow, which is started manually:

- **`none`**: build and upload a workflow artifact only.
- **`nightly`**: replace the rolling `nightly` pre-release.
- **`release`**: publish `v<version>` from the selected commit, with `tscd-linux` and its SHA-256 checksum attached.
