# Monitoring TSC nodes

This folder is for people who run TSC nodes and use Prometheus and Grafana. It covers what to turn on in a node, a sample scrape configuration, alert rules with what to do when each fires, and how to collect the node's logs.

| File | What it is |
|---|---|
| [prometheus.yml](prometheus.yml) | Sample Prometheus configuration: two scrape jobs, the rules file |
| [alerts.yml](alerts.yml) | Prometheus alerting rules |
| [config.alloy](config.alloy) | Sample Grafana Alloy configuration that ships the node's journal to Loki (not run, see [Logs](#logs)) |

## Turn metrics on in the node

In `app.toml`:

```toml
[telemetry]
enabled = true
prometheus-retention-time = 86400   # seconds; any positive value turns on the Prometheus output

[api]
enable = true                        # the metrics are served by the API server
```

The app's metrics (the Cosmos SDK, TSC's modules and the nodelabs modules) are then served on the REST port (`[api] address`, 1317 by default) at `/metrics?format=prometheus`.

CometBFT's own metrics (block height, consensus rounds, peers, mempool) are separate. In `config.toml`:

```toml
[instrumentation]
prometheus = true
prometheus_listen_addr = ":26660"
```

Restart the node after changing either file.

**Keep both ports off the public internet.** The REST port also serves every query of the chain, and neither port has any access control. Bind them to a private address or close them in the firewall, and let only your Prometheus reach them.

### Retention and restarts

Read this before you write your own rules. The app's metrics come from the Cosmos SDK's telemetry package, and it behaves differently from most Prometheus exporters:

- Counters have no `_total` suffix (`lockup_pruned`, not `lockup_pruned_total`).
- Every count starts from zero when the node restarts.
- A series that is not updated for `prometheus-retention-time` seconds disappears from the output, and starts again from zero when it is next updated. Set the retention well above the longest window in your rules. The rules here look back at most one hour, and 86400 (a day) is a good value.
- So always use `increase()` or `rate()` on counters, never the raw value. To catch the first count of a series that has just appeared, which `increase()` misses, the rules in [alerts.yml](alerts.yml) use `(increase(m[15m]) > 0) or (m unless m offset 15m)`.
- Only real block execution is counted: never CheckTx, gas simulation, `eth_call` or `eth_estimateGas`. The fee-exemption counters are the exception: they have a `mode` label (`check`, `recheck`, `finalize`) because they are about the mempool too.

## Where the metrics are listed

- TSC's own modules (`x/tscdistro`, `x/lockup`, `x/attestation`): the "Metrics" section of this repository's [README](../../README.md).
- The nodelabs modules, in the READMEs of [github.com/nodelabs-sdk/nodelabs](https://github.com/nodelabs-sdk/nodelabs): `x/distro/README.md`, `x/license/README.md`, `x/network/README.md` and `feeexempt/README.md`.
- CometBFT's metrics: the CometBFT v0.38 documentation. Their names start with `cometbft_` (the `namespace` setting in `config.toml`).

## The sample configuration

[prometheus.yml](prometheus.yml) has two jobs. `tsc-app` scrapes `/metrics` on port 1317 with `params: format: [prometheus]` (without it the node returns JSON). `tsc-cometbft` scrapes port 26660. Each target also gets a `node` label (the host without the port), so the two jobs of one node can be matched. Replace the placeholder targets (`node-1.example.internal` and so on) with your nodes, and set up `alerting` for your Alertmanager.

## The alerts

[alerts.yml](alerts.yml) has three groups. Values marked `SET:` depend on your network or your nodes; the values given are a starting point for TSC mainnet. Severity is `critical`, `warning` or `info`.

### tsc-chain

**TSCMetricsTargetDown** (critical): Prometheus cannot scrape a node's app or CometBFT metrics for 5 minutes. Every other rule goes quiet for that node while this fires. Look at: whether the node process runs (`systemctl status`), its logs, whether `[telemetry]`, `[api]` and `[instrumentation]` are still on, and the firewall between Prometheus and the node.

**TSCChainNotProducingBlocks** (critical): `cometbft_consensus_height` has not changed for 2 minutes. If every node fires, the chain has halted: look at the logs for `CONSENSUS FAILURE`, an `UPGRADE "..." NEEDED` line (a planned upgrade height was reached and the new binary is not in place) or `wrong Block.Header.AppHash`, and at how many validators are online. If only one node fires, that node is stuck or behind: look at its peers (`cometbft_p2p_peers`) and its logs.

### tsc-distro

**TSCDistroDaysBehind** (warning): `distro_days_behind` for a distribution type has stayed above the threshold for 2 hours. A healthy chain is always some days behind: a date cannot finalize before its voting period and the minimum challenge window have passed after the date ends. On TSC mainnet those are 4 hours (`approval.voting_period`) and 72 hours (`finalization.min_challenge_window`), so 3 to 4 days behind is normal, and the threshold is that normal value plus a margin (5). Set it from your network's two values. Look at: the first open date's status (`distro_first_open_status`), whether votes arrive and tallies run (`distro_tally_run`, `distro_msg{msg="Vote"}`), whether the type is paused (`distro_type_paused`), and the other distro alerts.

**TSCDistroDateStale** (warning): the type's first open date is `STALE` (a challenge against it, or against an earlier date of its type, was upheld). It stays so until it is reset with `MsgResetDistribution`; dates after it wait. Look at: the challenge and its ruling in the distro module's queries and events, and tell whoever holds the reset action.

**TSCDistroFirstOpenFinalizationBlocked** (critical): the type's first open date is due but fails its checks at finalization, and the type cannot move on until that is resolved. Look at: `distro_finalization_blocked{reason=...}`, which says which check failed (for example `approved_root_mismatch`, `allocation_exceeded`, `summary_check`, `scheduled_emission_exceeded`); the `finalization_blocked` event, whose `reasons` give the event's own names (for example `daily_allocation_exceeded` where the metric says `scheduled_emission_exceeded`, and each of TSC's summary-check reasons, such as `tsc.staking.validator_over_limit`, where the metric says `summary_check`); the node's `distribution blocked` log line (error level, `module=x/distro`, `step=finalization`), which gives what explains each reason; and the `finalization-preview` query, which gives the same reasons and details at any height.

The next eight rules fire on any count. Each one is a failure the chain logs or reports and carries on from, so nothing else shows it.

**TSCDistroLimitUnavailable** (critical): the network's limit rules or summary check failed (an error or a panic) at tally or finalization (`stage`, `source`, `reason` labels). The date cannot be approved or finalized while this goes on. Look at: the node's `distribution blocked` log lines (error level, `module=x/distro`) from that time, whose `reasons` say `limit_unavailable` or `summary_check_unavailable` and whose `detail` gives the error or the panic; this points at the network's code in `tscd`, so tell the developers.

**TSCDistroSummaryCheckRefused** (critical): the summary check refused an approved root at tally or at finalization (`reason` label, for example `tsc.staking.validator_over_limit`). Refusing a vote is normal and not alerted; refusing at tally or finalization means a root that got through voting breaks a limit. Look at: the reason, and the roots the voting agents voted for.

**TSCDistroFinalizationBlocked** (critical): a due date failed its checks at finalization (`reason` label, as for TSCDistroFirstOpenFinalizationBlocked). Counted once when the date is first blocked.

**TSCDistroRecordMismatch** (critical): a stored record (`vote`, `candidate_root`, `round`, `distribution` or `distribution_type`) does not match its key, or disagrees with a date's status. This is never expected and points at a bug or damaged state. The node writes no event for it. Look at: the node's `record mismatch` log lines (error level, `module=x/distro`), which give the step, the distribution, the record, the key it is stored under and the fields that are wrong; and whether other nodes show the same; tell the developers.

**TSCDistroClosingBlocked** (critical): a date whose last reward was paid failed a closing check at the end of that block (`reason` label: `not_finalized`, `claims_record_missing`, `approved_root_mismatch`, `claimed_count_mismatch`, `claim_chunks_mismatch` or `claimed_total_mismatch`). It stays `FINALIZED` and is not tried again; every reward was paid. This is never expected. Look at: the `closing_blocked` event (its `reasons` give `record_mismatch` for four of the metric's six checks), the node's `distribution blocked` log line (`step=closing`), which says which check failed and why, and the date's claim records; tell the developers, as only an upgrade handler can close it (`CloseDistribution`).

**TSCDistroClaimChunksKept** (critical): a closed date's claim chunks failed the check before they were pruned, and were kept. It can fire only with `pruning.claim_chunks` on, which TSC leaves off. The node writes no event for it. Look at: the node's `record mismatch` log line (error level, `module=x/distro`, `step=pruning`), which names the record and the fields that are wrong; tell the developers.

**TSCDistroStartupLimitRulesFailed** (critical): when the node started, the check of a type's limit rules failed. Look at: the node's start-up log lines with `module=x/distro`, and whether the binary is the right release for the chain.

**TSCDistroStartupLicenseTypeMissing** (critical): when the node started, a license type that a voter group uses was missing, or could not be read. Look at: the license types on chain (`x/license` queries) and the node's start-up logs.

**TSCDistroTallyFailed** (critical): a tally ended with a result other than `approved` or `no_root` (the first of the tally's blocked reasons: `voter_groups_invalid`, `candidate_root_mismatch`, `snapshot_mismatch`, `tree_format_mismatch`, `algorithm_mismatch`, `over_allocation`, `summary_check` or `limits_unavailable`). The metric keeps these earlier names: the tally's own reasons, in the `distribution_tallied` event's `blocked_reasons` and the `tally` query, are `invalid_voter_groups`, `candidate_root_mismatch`, `wrong_snapshot_height`, `wrong_tree_format`, `wrong_algorithm`, `allocation_exceeded`, TSC's summary-check reasons each as itself, `limit_unavailable` and `summary_check_unavailable`. `no_root` (no root met every voter group yet) is normal while votes are coming in. Look at: the result label, the `distribution_tallied` event, the node's `distribution blocked` log line (`step=tally`), which gives the blocked root and what explains each reason, the date's votes, and the alerts above.

**TSCDistroTypePaused** (info): a distribution type has been paused for more than 6 hours. A pause is set on purpose by whoever holds the pause action; this alert is a reminder that it is still in place.

**TSCDistroBeginBlockSlow** (warning): the distro module's begin-block step takes long (the 0.99 quantile of `begin_blocker{module="distro"}`, in milliseconds, over the last 10 seconds of blocks). Set the threshold well above what your nodes normally show. Look at: the node's CPU and disk, and whether a large backlog of dates is being worked through.

### tsc-transactions

**TSCFeeExemptRefusedSpike** (warning): many zero-fee (gasless) transactions are refused in CheckTx, per second (`reason` label). Someone is sending many zero-fee transactions that fail, by mistake (a misconfigured node client, a used-up quota) or to load the node. Look at: the reason, and the senders in the node's mempool and logs.

**TSCHandlerPanics** (info): many handlers of `distro`, `tscdistro` or `lockup` stopped part-way (`result="panic"`) in the last hour. That is normally a transaction that ran out of gas: the transaction fails and its changes are undone. A few are normal. Many for one message can mean a client sets its gas too low, or a message became more expensive. Look at: the `module` and `msg` labels, and the gas of the failing transactions.

## Logs

Prometheus does not take logs. Collect them separately and send them to a log store such as Loki. The recipe:

1. **Run the node under systemd**, so journald keeps its output (both its log lines and anything it prints when it crashes). Cap the journal's size, for example in `/etc/systemd/journald.conf.d/size.conf`:

   ```ini
   [Journal]
   Storage=persistent
   SystemMaxUse=2G
   ```

   and restart `systemd-journald`.

2. **Log as JSON at info level.** In `config.toml`:

   ```toml
   log_level = "info"
   log_format = "json"
   ```

   Each line is then one JSON object with `level` (`debug`, `info`, `warn`, `error`), `module` and `message` fields, plus the line's own fields.

3. **Ship the unit's journal to Loki** with Grafana Alloy or Vector. Promtail has reached end of life; do not start with it. [config.alloy](config.alloy) is a sample for Alloy: it reads only the node's unit from the journal, keeps the unit name, adds a chain ID and a host name, takes `level` from the JSON as a label, and sends to Loki. **It has not been run**: it is written from Grafana's Alloy reference for `loki.relabel`, `loki.source.journal`, `loki.process` and `loki.write`. Check it with your Alloy version (`alloy fmt` and a test run) before relying on it.

4. **Keep labels few and fixed**: chain ID, host, unit and level. Never make a height, an address, a hash or a module's free text a label; each new value makes a new stream in Loki. Filter on everything else in the query instead (`| json | module="x/distro"`).

5. **Alert on a short list of lines.** These LogQL queries are written for the labels of the sample (`unit`, `level`); they have not been run. Use them as Loki ruler rules or Grafana alerts, each firing when the count is above 0:

   | What | LogQL |
   |---|---|
   | Consensus failure (CometBFT logs `CONSENSUS FAILURE!!!` and stops) | `count_over_time({unit="tscd.service"} \|= "CONSENSUS FAILURE" [5m])` |
   | A Go panic | `count_over_time({unit="tscd.service"} \|= "panic" [5m])` |
   | An upgrade height reached (`UPGRADE "<name>" NEEDED at ...`; the node stops until the new binary runs) | `count_over_time({unit="tscd.service"} \|~ "UPGRADE \".*\" NEEDED" [5m])` |
   | This node computed a different state from the chain | `count_over_time({unit="tscd.service"} \|= "wrong Block.Header.AppHash" [5m])` |
   | Error lines of the chain's own modules | `count_over_time({unit="tscd.service", level="error"} \| json \| module=~"x/(distro\|license\|network\|lockup\|attestation)" [15m])` |

   The `panic` query also matches harmless lines that only mention the word; narrow it if it is noisy. The `module` values are the ones these modules log with: `x/distro`, `x/license` and `x/network` (nodelabs modules), and `x/lockup` and `x/attestation` (TSC's). `x/tscdistro` and the fee-exemption gate write no log lines of their own. CometBFT's own lines use other `module` values (`consensus`, `p2p`, `state` and others).
