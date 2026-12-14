#!/usr/bin/env bash
# Rehearse the v4.2.0 -> v4.3 upgrade on mainnet-sized state, with real
# binaries, and measure it. Run before every release; not part of the test
# suite.
#
#   1. A v4.2.0 genesis is written with 15 validators (the RUNNING first ones
#      run a node and hold all but 0.2% of the power; the rest never sign) and
#      filled by scripts/gen_size_genesis_v4_3.py: tsc.node.trust licenses in
#      the SHAPE asked for (real: mainnet's spread over 1,835 holders; one:
#      one license per holder; few: twelve holders far above the vote-weight
#      cap), SCALE times mainnet's 52,487 (and 130 revoked; for real,
#      SCALE scales the holders, sampled evenly across the spread); mainnet's 47
#      tsc.node.nano licenses over 8 holders, with a start date after the
#      upgrade day, one of day 0 and one before 1970; an activation key per
#      holder, a node per license, an account per holder and node; a total
#      supply of SUPPLY_TSC (mainnet's 4,420,000 TSC on 2026-12-09); the old
#      distro params as on mainnet, its minting and receiving addresses and
#      the license and network owner being three keys of this run, as on
#      mainnet. The real v4.2.0 binary must accept it.
#   2. The chain runs on v4.2.0, passes the v4.3 proposal and halts.
#   3. The new binary takes over. Measured on every running node: the
#      upgrade block's wall time and its steps (from the handler's log lines,
#      timestamped to the millisecond as the node writes them), the node's
#      peak resident memory (sampled every 0.2 s), the state size before and
#      after, the next blocks' execution and intervals, and any consensus
#      timeout or round above 0 around the upgrade height.
#   4. Checked at size: the supply at the upgrade height is TSC's schedule
#      total through the day before the first date (the pre-upgrade supply
#      plus exactly the remainder), and nothing else moved it; every active
#      nano license is held on its expected day and no other license is; the
#      capped license vote weight total equals both the generator's figure
#      and a recount from every license read back from the chain (trust 100,
#      nano 5, cap 20,000 per holder), and sampled holders' weights match;
#      the license, network and distro invariants and the bank supply
#      invariant pass on the upgraded state (INVARIANTS=true; a Go test,
#      TestSizeRunInvariants, opens a stopped node's state).
#   5. MIDNIGHT=true (with FIRST_DAY_OFFSET=0, so the first date is the
#      upgrade day) keeps the chain running to the first block after 00:00
#      UTC, times it, and checks that it recorded the snapshot and created
#      the first date's distributions.
#   6. STAKE=true adds mainnet's delegators and locks, scaled by SCALE
#      (scripts/gen_size_genesis_v4_3.py STAKE_PLAN: 1,272 delegators, 98%
#      of them license holders, 6,967 delegations with mainnet's spread per
#      delegator and per validator, 983 lock accounts with 1 to 215 locks
#      over 726 unlock dates, and one lock for each other delegator). x/lockup
#      has no genesis, so they are made on v4.2.0 by transactions:
#      MsgMultiSendDelegateAndLock from one funded key, LOCK_TSC (mainnet's
#      3,172,651 locked, rounded) spread evenly over the outputs, in batches
#      of STAKE_BATCH outputs; the running validators' own stake is the rest
#      of 3,720,000. Delegations go to running validators only (a validator
#      index modulo RUNNING): power on a validator that never signs would
#      stop the chain. Six keyed delegators each delegate, unbond part and,
#      with RUNNING=4, redelegate part (mainnet: 6 unbonding delegations).
#      Checked: delegation counts per validator, unbonding and redelegation
#      counts and the total locked are the same after the upgrade as before
#      it; the invariant test adds the staking delegation-shares check and
#      the lockup checks (each account's locks are covered by its
#      delegations; the by-date total equals the sum of the by-address locks).
#      `tscd export` drops every lock (x/lockup exports nothing), so the
#      export round trip checks that and does not compare locks.
#   7. EXPORT=true: `tscd export` of the upgraded chain passes `tscd genesis
#      validate`, a fresh network of RUNNING nodes starts from it and
#      produces blocks with matching app hashes, and its own export carries
#      the same license, network, distro and bank state.
#
# Usage:
#   OLD_BINARY=/path/to/tscd-v4.2.0 [NEW_BINARY=/path] [SHAPE=real|one|few] \
#   [SCALE=0.02] [RUNNING=1|4] bash scripts/test_upgrade_v4_3_size.sh
#
# SCALE defaults to 0.02 (about 1,050 trust licenses) so that a run finishes
# in a few minutes; SCALE=1 is mainnet's size. The binaries, dates and clock
# work as in scripts/test_upgrade_v4_3.sh (see its header). Everything goes
# in a new directory under WORK_DIR (default build/upgrade-test-v4.3-size),
# with a summary in measurements.txt; node i uses ports BASE_PORT + 100*i +
# {57 RPC, 56 P2P, 90 gRPC, 17 REST, 60 pprof, 45 and 46 JSON-RPC}, the
# exported network adds 500. All processes are stopped at the end.
#
# Requires: bash, jq, curl, bc, perl, python3, make and go.

set -eu

OLD_BINARY=${OLD_BINARY:-""}
NEW_BINARY=${NEW_BINARY:-""}
SHAPE=${SHAPE:-"real"}
SCALE=${SCALE:-"0.02"}
RUNNING=${RUNNING:-"1"}
VALIDATORS=15
SUPPLY_TSC=${SUPPLY_TSC:-"4420000"}
MIDNIGHT=${MIDNIGHT:-"false"}
EXPORT=${EXPORT:-"true"}
INVARIANTS=${INVARIANTS:-"true"}
STAKE=${STAKE:-"false"}
LOCK_TSC=${LOCK_TSC:-"3170000"}
STAKE_BATCH=${STAKE_BATCH:-"150"}
STAKE_GAS_PER_OUTPUT=${STAKE_GAS_PER_OUTPUT:-"600000"}
export CHAIN_ID=${CHAIN_ID:-"tsc_8878799-1"}
export DENOM=aTSC
export KEYRING=test
export KEYALGO=eth_secp256k1
export UPGRADE_NAME=v4.3

BASE_PORT=${BASE_PORT:-"52000"}
export BLOCK_TIME=${BLOCK_TIME:-"1s"}
export VOTING_PERIOD=${VOTING_PERIOD:-"20s"}
export EXPEDITED_VOTING_PERIOD=${EXPEDITED_VOTING_PERIOD:-"10s"}
export UPGRADE_DELTA=${UPGRADE_DELTA:-"40"}
export MIN_MINUTES_BEFORE_MIDNIGHT=${MIN_MINUTES_BEFORE_MIDNIGHT:-"30"}
export FIRST_DAY_OFFSET=${FIRST_DAY_OFFSET:-"2"}
export WRONG_DATE_CHECK=false
AFTER_BLOCKS=${AFTER_BLOCKS:-"10"}

GAS_PRICE=1000000000
FEES="--gas 400000 --gas-prices ${GAS_PRICE}${DENOM}"
E18=000000000000000000

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(dirname "$SCRIPT_DIR")
WORK_DIR=${WORK_DIR:-"$REPO_ROOT/build/upgrade-test-v4.3-size"}
RUN_DIR="$WORK_DIR/run-$(date -u +%Y%m%dT%H%M%SZ)-$SHAPE-x$SCALE-$RUNNING"
OUT="$RUN_DIR/measurements.txt"

# shellcheck source=scripts/upgrade_v4_3_lib.sh
. "$SCRIPT_DIR/upgrade_v4_3_lib.sh"

case "$SHAPE" in real|one|few) ;; *) die "SHAPE must be real, one or few" ;; esac
case "$RUNNING" in 1|4) ;; *) die "RUNNING must be 1 or 4" ;; esac
[ "$FIRST_DAY_OFFSET" -ge 0 ] || die "FIRST_DAY_OFFSET must be 0 or more here: this script does not check dates before the upgrade day"
if [ "$MIDNIGHT" = "true" ] && [ "$FIRST_DAY_OFFSET" != 0 ]; then
  die "MIDNIGHT=true needs FIRST_DAY_OFFSET=0: the first midnight after the upgrade must end the first date"
fi
[ "$MIDNIGHT" = "true" ] && MIN_MINUTES_BEFORE_MIDNIGHT=${MIN_MINUTES_BEFORE_MIDNIGHT_MIDNIGHT:-"20"}

PIDS=(); SAMPLERS=()
cleanup() {
  code=$?
  for p in "${SAMPLERS[@]:-}" "${PIDS[@]:-}"; do
    [ -n "$p" ] && kill -0 "$p" 2>/dev/null && { kill "$p" 2>/dev/null || true; }
  done
  for p in "${PIDS[@]:-}"; do
    [ -n "$p" ] && wait "$p" 2>/dev/null || true
  done
  [ $code -ne 0 ] && echo >&2 "Run directory: $RUN_DIR"
  return 0
}
trap cleanup EXIT

for tool in jq curl bc perl python3; do
  command -v $tool > /dev/null 2>&1 || die "$tool not installed"
done
[ -n "$OLD_BINARY" ] || die "set OLD_BINARY to a tscd built from v4.2.0 (see scripts/test_upgrade_v4_3.sh)"
[ -x "$OLD_BINARY" ] || die "OLD_BINARY $OLD_BINARY is not an executable"

port() { echo $(( BASE_PORT + 100 * $1 + $2 )); }
home_of() { echo "$RUN_DIR/node$1"; }
# vhome_of <i>: validator i's home: a node's for a running one, else one used
# only for its keys and gentx.
vhome_of() { if [ "$1" -lt "$RUNNING" ]; then home_of "$1"; else echo "$RUN_DIR/offline/val$1"; fi; }
rpc_of() { echo "http://127.0.0.1:$(port "$1" 57)"; }
rest_of() { echo "http://127.0.0.1:$(port "$1" 17)"; }
now() { perl -MTime::HiRes=time -e 'printf "%.3f", time'; }
measure() { echo "$*" | tee -a "$OUT"; }

# start <i> <binary> <log> [flags]: node i in the background, each log line
# prefixed with the Unix time (ms) at which the node wrote it.
start() {
  i=$1; bin=$2; log=$3; shift 3
  "$bin" start --home "$(home_of "$i")" --chain-id "$CHAIN_ID" --pruning=nothing --minimum-gas-prices=0$DENOM \
    --log_no_color \
    --rpc.laddr "tcp://127.0.0.1:$(port "$i" 57)" --p2p.laddr "tcp://127.0.0.1:$(port "$i" 56)" \
    --rpc.pprof_laddr "127.0.0.1:$(port "$i" 60)" --grpc.address "127.0.0.1:$(port "$i" 90)" --api.enable \
    --json-rpc.address "127.0.0.1:$(port "$i" 45)" --json-rpc.ws-address "127.0.0.1:$(port "$i" 46)" \
    "$@" > >(perl -MTime::HiRes=time -ne 'BEGIN{$|=1} printf "%.3f %s", time, $_' >> "$log") 2>&1 < /dev/null &
  PIDS[$i]=$!
}
# sample <i> <file>: node i's resident memory (KiB) every 0.2 s while it runs.
sample() {
  perl -MTime::HiRes=time,sleep -e '$|=1; $p=shift; while (kill 0, $p) { $r=`ps -o rss= -p $p`; $r=~s/\s//g; printf "%.3f %s\n", time, $r if $r ne ""; sleep 0.2 }' "${PIDS[$1]}" >> "$2" < /dev/null &
  SAMPLERS[$1]=$!
}
stop() {
  p=${PIDS[$1]:-}
  [ -n "$p" ] || return 0
  kill "$p" 2>/dev/null || true
  wait "$p" 2>/dev/null || true
  PIDS[$1]=""
}
alive() { p=${PIDS[$1]:-}; [ -n "$p" ] && kill -0 "$p" 2>/dev/null; }
height_of() {
  h=$(curl -s "$(rpc_of "$1")/status" 2>/dev/null | jq -r '.result.sync_info.latest_block_height // "0"' 2>/dev/null) || h=0
  case "$h" in ''|null) h=0 ;; esac
  echo "$h"
}
app_height_of() {
  h=$(curl -s "$(rpc_of "$1")/abci_info" 2>/dev/null | jq -r '.result.response.last_block_height // "0"' 2>/dev/null) || h=0
  case "$h" in ''|null) h=0 ;; esac
  echo "$h"
}
wait_node() {
  i=$1; target=$2; timeout=$3; waited=0
  while :; do
    h=$(height_of "$i")
    [ "$h" -ge "$target" ] 2>/dev/null && return 0
    alive "$i" || die "node $i exited while waiting for height $target (at $h); see its log in $RUN_DIR"
    [ $waited -ge "$timeout" ] && die "node $i: timed out after ${timeout}s waiting for height $target (at $h)"
    sleep 1; waited=$((waited+1))
  done
}
# executed <i> <height>: node i's app hash for the block, from its log.
executed() {
  grep -hF "executed block" "$RUN_DIR"/node"$1"-*.log 2>/dev/null | grep -E " height=$2( |$)" | tail -1 \
    | sed -E 's/.*app_hash=([0-9A-F]+).*/\1/'
}
# t_of <log> <fixed string> [height]: the time of the first line with it.
t_of() {
  if [ $# -ge 3 ]; then
    grep -F "$2" "$1" | grep -E " height=$3( |$)" | head -1 | cut -d' ' -f1
  else
    grep -F "$2" "$1" | head -1 | cut -d' ' -f1
  fi
}
# rng <from> <to>: the integers from..to, none when to < from (BSD seq
# counts down).
rng() { k=$1; while [ "$k" -le "$2" ]; do echo "$k"; k=$((k+1)); done; }
ms() { [ -n "$1" ] && [ -n "$2" ] && echo "$(echo "($2 - $1) * 1000 / 1" | bc) ms" || echo "n/a"; }
# rss_peak <file> [from to]: the largest sample (MiB), within from..to if given.
rss_peak() {
  awk -v a="${2:-0}" -v b="${3:-99999999999}" '$1 >= a && $1 <= b && $2 > m { m = $2 } END { printf "%d MiB", m / 1024 }' "$1"
}
size_of() { du -sk "$1" | awk '{ printf "%.1f MiB", $1 / 1024 }'; }

dates_and_binaries
[ "$MIDNIGHT" != "true" ] || [ "$FIRST_DATE" = "$UPGRADE_DATE" ] || die "MIDNIGHT=true: the first date must be the upgrade day"
: > "$OUT"
measure "size run: shape $SHAPE, scale $SCALE, $RUNNING running validator(s) of $VALIDATORS, first date $FIRST_DATE"
measure "new binary: $("$NEW_BIN" version 2>&1 | head -1), $(go version -m "$NEW_BIN" 2>/dev/null | head -1 | awk '{print $2}')"

# ---------------------------------------------------------------------------
step "Genesis on v4.2.0: $VALIDATORS validators, $SHAPE x$SCALE licenses"

for i in $(rng 0 $(( RUNNING - 1 ))) 5 6 7 8; do
  if curl -s "$(rpc_of "$i")/status" > /dev/null 2>&1; then
    die "something already serves RPC on port $(port "$i" 57): stop it or set BASE_PORT="
  fi
done

# Stakes: the running validators share 3,720,000 TSC (mainnet bonds about
# that over 15 validators); the others, which never sign, 500 TSC each (v4.2.0's
# minimum self-delegation, app/hooks/min_self_delegation.go), so
# that they are almost never the proposer: a round above 0 then means a slow
# block, not a proposer that is not there.
STAKES=()
SELF_TSC=3720000
[ "$STAKE" = "true" ] && SELF_TSC=$(( 3720000 - LOCK_TSC ))
for i in $(rng 0 $(( VALIDATORS - 1 ))); do
  if [ "$i" -lt "$RUNNING" ]; then STAKES[$i]=$(( SELF_TSC / RUNNING )); else STAKES[$i]=500; fi
done
for i in $(rng 0 $(( VALIDATORS - 1 ))); do
  OLD init "node$i" --chain-id "$CHAIN_ID" --default-denom $DENOM --home "$(vhome_of "$i")" > /dev/null 2>&1
done
HOME_DIR=$(home_of 0)
G="$HOME_DIR/config/genesis.json"
add_client_keys
MINTER=$(new_key minter)
echo "old distro minting address $MINTER"
VALADDR=(); CONSADDR=()
for i in $(rng 0 $(( VALIDATORS - 1 ))); do
  VALADDR[$i]=$(HOME_DIR=$(vhome_of "$i") new_key "val$i")
  CONSADDR[$i]=$(jq -r '.address' "$(vhome_of "$i")/config/priv_validator_key.json")
done
shape_genesis
# Mainnet's arrangement: the old distro's minting address, its receiving
# address and the license and network owner are three different accounts.
gen ".app_state.distro.params.minting_address=\"$MINTER\""
for i in $(rng 0 $(( VALIDATORS - 1 ))); do
  OLD genesis add-genesis-account "${VALADDR[$i]}" $(( STAKES[i] + 1000 ))${E18}$DENOM --home "$HOME_DIR" --append
done
OLD genesis add-genesis-account owner 1000${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account minter 10${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account receiver 10${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
STAKE_PLAN=""
if [ "$STAKE" = "true" ]; then
  FUNDER=$(new_key delegfunder)
  OLD genesis add-genesis-account delegfunder $(( LOCK_TSC + 1000 ))${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
  for k in 1 2 3 4 5 6; do
    new_key "unbond$k" > /dev/null
    OLD genesis add-genesis-account "unbond$k" 1000${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
  done
  STAKE_PLAN="$RUN_DIR/stake-plan.json"
fi
for i in $(rng 0 $(( VALIDATORS - 1 ))); do
  H=$(vhome_of "$i")
  [ "$i" = 0 ] || cp "$G" "$H/config/genesis.json"
  OLD genesis gentx "val$i" ${STAKES[$i]}${E18}$DENOM --min-self-delegation 500${E18} --gas-prices ${GAS_PRICE}$DENOM \
    --keyring-backend $KEYRING --chain-id "$CHAIN_ID" --home "$H" > /dev/null 2>&1 || die "gentx of validator $i"
  [ "$i" = 0 ] || cp "$H"/config/gentx/*.json "$HOME_DIR/config/gentx/"
done
OLD genesis collect-gentxs --home "$HOME_DIR" > /dev/null 2>&1
EXPECTED="$RUN_DIR/expected.json"
T0=$(now)
python3 "$SCRIPT_DIR/gen_size_genesis_v4_3.py" "$G" "$EXPECTED" "$SHAPE" "$SCALE" "$UPGRADE_DAY" "$SUPPLY_TSC" $STAKE_PLAN | tee -a "$OUT"
OLD genesis validate-genesis --home "$HOME_DIR" > /dev/null || die "v4.2.0 refuses the generated genesis"
measure "genesis: $(size_of "$G"), generated and accepted by v4.2.0's validate-genesis in $(ms "$T0" "$(now)")"
for i in $(rng 1 $(( RUNNING - 1 ))); do cp "$G" "$(home_of "$i")/config/genesis.json"; done

configure() {
  C="$1/config/config.toml"
  sed -e "s/^timeout_commit = .*/timeout_commit = \"$BLOCK_TIME\"/" \
      -e "s/^persistent_peers = .*/persistent_peers = \"$3\"/" \
      -e "s/^allow_duplicate_ip = .*/allow_duplicate_ip = true/" \
      -e "s/^addr_book_strict = .*/addr_book_strict = false/" "$C" > "$C.tmp" && mv "$C.tmp" "$C"
  A="$1/config/app.toml"
  sed -e "s#^address = \"tcp://localhost:1317\"#address = \"tcp://127.0.0.1:$(port "$2" 17)\"#" "$A" > "$A.tmp" && mv "$A.tmp" "$A"
  grep -q "tcp://127.0.0.1:$(port "$2" 17)" "$A" || die "could not set the REST address in $A"
}
NODEID=()
for i in $(rng 0 $(( RUNNING - 1 ))); do NODEID[$i]=$(OLD comet show-node-id --home "$(home_of "$i")"); done
peers() {
  out=""
  for j in $(rng "$2" $(( $2 + RUNNING - 1 ))); do
    [ "$j" = "$1" ] && continue
    out="$out${out:+,}${NODEID[$j]}@127.0.0.1:$(port "$j" 56)"
  done
  echo "$out"
}
for i in $(rng 0 $(( RUNNING - 1 ))); do configure "$(home_of "$i")" "$i" "$(peers "$i" 0)"; done

# ---------------------------------------------------------------------------
step "Running v4.2.0"

T0=$(now)
for i in $(rng 0 $(( RUNNING - 1 ))); do start "$i" "$OLD_BINARY" "$RUN_DIR/node$i-v4.2.0.log"; done
wait_node 0 2 1800
measure "v4.2.0: genesis import and first block in $(ms "$T0" "$(now)")"

RPC=$(port 0 57); REST=$(port 0 17); NODE="tcp://127.0.0.1:$RPC"
vote_yes() {
  for i in $(rng 0 $(( RUNNING - 1 ))); do
    HOME_DIR=$(home_of "$i") tx "$OLD_BINARY" "validator $i votes yes" gov vote "$1" yes --from "val$i" $FEES
  done
}
# stake_counts prints the staking and lockup counts the upgrade must keep,
# from the node's REST: delegations per running validator, unbonding and
# redelegation entries of the keyed delegators, and the total locked.
stake_counts() {
  for i in $(rng 0 $(( RUNNING - 1 ))); do
    printf 'delegations of validator %s: %s\n' "$i" "$(curl -s "http://127.0.0.1:$REST/cosmos/staking/v1beta1/validators/${VALOPER[$i]}/delegations?pagination.limit=1&pagination.count_total=true" | jq -r '.pagination.total')"
    printf 'delegator shares of validator %s: %s\n' "$i" "$(curl -s "http://127.0.0.1:$REST/cosmos/staking/v1beta1/validators/${VALOPER[$i]}" | jq -r '.validator.delegator_shares')"
  done
  u=0; r=0
  for k in 1 2 3 4 5 6; do
    a=$(OLD keys show "unbond$k" -a --keyring-backend $KEYRING --home "$HOME_DIR")
    u=$(( u + $(curl -s "http://127.0.0.1:$REST/cosmos/staking/v1beta1/delegators/$a/unbonding_delegations" | jq '[.unbonding_responses[].entries | length] | add // 0') ))
    r=$(( r + $(curl -s "http://127.0.0.1:$REST/cosmos/staking/v1beta1/delegators/$a/redelegations" | jq '[.redelegation_responses[]?.entries | length] | add // 0') ))
  done
  echo "unbonding entries: $u"
  echo "redelegation entries: $r"
  echo "total locked: $(curl -s "http://127.0.0.1:$REST/tsc/lockup/total_locked_amount" | jq -c '.')"
}
VALOPER=()
for i in $(rng 0 $(( VALIDATORS - 1 ))); do
  VALOPER[$i]=$(OLD keys show "val$i" --bech val -a --keyring-backend $KEYRING --home "$(vhome_of "$i")")
done
if [ "$STAKE" = "true" ]; then
  step "Delegations and locks on v4.2.0 ($(jq '.outputs | length' "$STAKE_PLAN") outputs)"
  N_OUT=$(jq '.outputs | length' "$STAKE_PLAN")
  AMT=$(echo "$LOCK_TSC * 10^18 / $N_OUT" | bc)
  RUNVALS=$(for i in $(rng 0 $(( RUNNING - 1 ))); do echo "${VALOPER[$i]}"; done | jq -R . | jq -sc .)
  T0=$(now); start_i=0; txs=0
  while [ "$start_i" -lt "$N_OUT" ]; do
    cnt=$(( N_OUT - start_i < STAKE_BATCH ? N_OUT - start_i : STAKE_BATCH ))
    msg=$(jq -c --arg f "$FUNDER" --arg amt "$AMT" --arg total "$(echo "$AMT * $cnt" | bc)" --argjson vals "$RUNVALS" \
      --argjson s "$start_i" --argjson n "$cnt" \
      '{"@type":"/lockup.v1.MsgMultiSendDelegateAndLock", from_address:$f, total_amount:{denom:"aTSC",amount:$total},
        outputs:[.outputs[$s:$s+$n][] | {from_address:$f, to_address:.[0], validator_address:$vals[.[1] % ($vals|length)],
        unlock_date:.[2], amount:{denom:"aTSC",amount:$amt}}]}' "$STAKE_PLAN")
    gas=$(( cnt * STAKE_GAS_PER_OUTPUT + 200000 ))
    r=$(json_tx "$OLD_BINARY" delegfunder $gas "[{\"denom\":\"$DENOM\",\"amount\":\"$(( gas ))$(printf '%09d' 0)\"}]" "$msg")
    [ "${r%%|*}" = "0" ] || die "MsgMultiSendDelegateAndLock outputs $start_i..$(( start_i + cnt - 1 )): $(echo "$r" | cut -c1-400)"
    start_i=$(( start_i + cnt )); txs=$(( txs + 1 ))
  done
  measure "stake: $N_OUT delegate-and-lock outputs in $txs txs on v4.2.0 in $(ms "$T0" "$(now)") ($(jq -c 'del(.outputs)' "$STAKE_PLAN"))"
  for k in 1 2 3 4 5 6; do
    tx "$OLD_BINARY" "unbond$k delegates" staking delegate "${VALOPER[0]}" 100${E18}$DENOM --from "unbond$k" $FEES
    tx "$OLD_BINARY" "unbond$k unbonds part" staking unbond "${VALOPER[0]}" 10${E18}$DENOM --from "unbond$k" $FEES
    if [ "$RUNNING" -gt 1 ]; then
      tx "$OLD_BINARY" "unbond$k redelegates part" staking redelegate "${VALOPER[0]}" "${VALOPER[$(( 1 + k % (RUNNING - 1) ))]}" 10${E18}$DENOM --from "unbond$k" $FEES
    fi
  done
  STAKE_BEFORE=$(stake_counts)
  echo "$STAKE_BEFORE" | sed 's/^/  before: /' | tee -a "$OUT"
fi
PROPOSAL_KEY=val0
propose_upgrade

# ---------------------------------------------------------------------------
step "Waiting for v4.2.0 to halt at height $UPGRADE_HEIGHT"

for i in $(rng 0 $(( RUNNING - 1 ))); do
  waited=0
  while ! grep -qF "UPGRADE \"$UPGRADE_NAME\" NEEDED" "$RUN_DIR/node$i-v4.2.0.log"; do
    alive "$i" || die "validator $i exited without UPGRADE \"$UPGRADE_NAME\" NEEDED"
    [ $waited -ge 600 ] && die "validator $i: no UPGRADE \"$UPGRADE_NAME\" NEEDED after 600s"
    sleep 1; waited=$((waited+1))
  done
  [ "$(app_height_of "$i")" -eq $(( UPGRADE_HEIGHT - 1 )) ] || die "validator $i committed height $(app_height_of "$i"), expected $(( UPGRADE_HEIGHT - 1 ))"
done
SUPPLY_BEFORE=$(supply "$OLD_BINARY")
RECEIVER_BEFORE=$(balance "$OLD_BINARY" "$RECEIVER")
ok "halted at $UPGRADE_HEIGHT; supply $SUPPLY_BEFORE, receiving address balance $RECEIVER_BEFORE"
for i in $(rng 0 $(( RUNNING - 1 ))); do stop "$i"; done
measure "state before the upgrade (node 0): application.db $(size_of "$HOME_DIR/data/application.db"), data $(size_of "$HOME_DIR/data")"
[ $(( $(date -u +%s) / 86400 )) -eq "$UPGRADE_DAY" ] || die "the UTC day changed before the upgrade; run again"

# ---------------------------------------------------------------------------
step "The new binary applies the upgrade"

for i in $(rng 0 $(( RUNNING - 1 ))); do
  start "$i" "$NEW_BIN" "$RUN_DIR/node$i-v4.3.log"
  sample "$i" "$RUN_DIR/rss$i.txt"
done
for i in $(rng 0 $(( RUNNING - 1 ))); do
  waited=0
  until [ -n "$(executed "$i" "$UPGRADE_HEIGHT")" ]; do
    alive "$i" || die "node $i exited before executing the upgrade block: $(grep -m1 -E 'v4.3 upgrade|panic|ERR' "$RUN_DIR/node$i-v4.3.log" | cut -c1-300)"
    [ $waited -ge 1800 ] && die "node $i did not execute the upgrade block within 1800 s"
    sleep 1; waited=$((waited+1))
  done
done
AFTER_TO=$(( UPGRADE_HEIGHT + AFTER_BLOCKS ))
for i in $(rng 0 $(( RUNNING - 1 ))); do wait_node "$i" $(( AFTER_TO + 1 )) 600; done
for h in $(rng "$UPGRADE_HEIGHT" "$AFTER_TO"); do
  want=$(executed 0 "$h")
  for i in $(rng 1 $(( RUNNING - 1 ))); do
    [ "$(executed "$i" "$h")" = "$want" ] || die "app hash at height $h: node $i $(executed "$i" "$h"), node 0 $want"
  done
done
ok "heights $UPGRADE_HEIGHT to $AFTER_TO executed to the same app hashes on all $RUNNING running node(s)"

measure ""
measure "upgrade block $UPGRADE_HEIGHT (handler steps from the log lines that close them):"
for i in $(rng 0 $(( RUNNING - 1 ))); do
  L="$RUN_DIR/node$i-v4.3.log"
  t_start=$(head -1 "$L" | cut -d' ' -f1)
  t_run=$(t_of "$L" "Running v4.3 upgrade")
  t_mint=$(t_of "$L" "Minted the rest of the removed distro module's schedule")
  t_repl=$(t_of "$L" "Replaced the distro module")
  t_l3=$(t_of "$L" "migrating module license from version 2 to version 3")
  t_l4=$(t_of "$L" "migrating module license from version 3 to version 4")
  t_n3=$(t_of "$L" "migrating module network from version 2 to version 3")
  t_held=$(t_of "$L" "Held the existing tsc.node.nano licenses")
  t_fin=$(t_of "$L" "finalized block" "$UPGRADE_HEIGHT")
  t_com=$(t_of "$L" "committed state" "$UPGRADE_HEIGHT")
  measure "  node $i: process start to handler $(ms "$t_start" "$t_run"); handler start to block committed $(ms "$t_run" "$t_com")"
  measure "    old params read, checks, module account, remainder mint: $(ms "$t_run" "$t_mint")"
  measure "    supply read, ReplaceEarlierModule, params check:        $(ms "$t_mint" "$t_repl")"
  measure "    RunMigrations up to license 2->3:                       $(ms "$t_repl" "$t_l3")"
  measure "    license 2->3 (RebuildVoteWeights, no weights yet):      $(ms "$t_l3" "$t_l4")"
  measure "    license 3->4:                                           $(ms "$t_l4" "$t_n3")"
  measure "    network 2->3, other modules, nano holds:                $(ms "$t_n3" "$t_held")"
  measure "    vote weights (SetVoteSettings), rest of the block:      $(ms "$t_held" "$t_fin")"
  measure "    commit:                                                 $(ms "$t_fin" "$t_com")"
  measure "    $(grep -F "Held the existing tsc.node.nano licenses" "$L" | head -1 | sed -E 's/.*licenses //' | cut -c1-200)"
  measure "    peak RSS: whole run $(rss_peak "$RUN_DIR/rss$i.txt"); from 1 s before the handler to 1 s after the commit $(rss_peak "$RUN_DIR/rss$i.txt" "$(echo "$t_run - 1" | bc)" "$(echo "$t_com + 1" | bc)")"
done
measure "blocks after the upgrade (node 0): height, header time, execution (finalizing commit -> finalized), commit, interval since the previous commit"
L="$RUN_DIR/node0-v4.3.log"
prev=$(t_of "$L" "committed state" "$UPGRADE_HEIGHT")
for h in $(rng $(( UPGRADE_HEIGHT + 1 )) $(( UPGRADE_HEIGHT + 5 ))); do
  a=$(t_of "$L" "finalizing commit of block" "$h"); b=$(t_of "$L" "finalized block" "$h"); c=$(t_of "$L" "committed state" "$h")
  measure "  $h $(block_time "$h") exec $(ms "$a" "$b") commit $(ms "$b" "$c") interval $(ms "$prev" "$c")"
  prev=$c
done
for i in $(rng 0 $(( RUNNING - 1 ))); do
  L="$RUN_DIR/node$i-v4.3.log"
  rounds=$(grep -E "height=($(rng $(( UPGRADE_HEIGHT - 1 )) "$AFTER_TO" | paste -sd'|' -))( |$)" "$L" | grep -cE "round=[1-9]" || true)
  touts=$(grep -E "height=($(rng $(( UPGRADE_HEIGHT - 1 )) "$AFTER_TO" | paste -sd'|' -))( |$)" "$L" | grep -F "Timed out" | grep -cvF "step=RoundStepNewHeight" || true)
  measure "  node $i, heights $(( UPGRADE_HEIGHT - 1 )) to $AFTER_TO: $rounds log line(s) at a round above 0, $touts timeout(s) other than the commit wait"
done

# ---------------------------------------------------------------------------
step "Checks at size"

NEW() { "$NEW_BIN" "$@"; }
Q() { NEW q "$@" --node "$NODE" -o json; }
APPLIED=$(Q upgrade applied "$UPGRADE_NAME" | jq -r '.height // .header.height')
[ "$APPLIED" = "$UPGRADE_HEIGHT" ] || die "applied at $APPLIED, expected $UPGRADE_HEIGHT"
ok "x/upgrade: $UPGRADE_NAME applied at height $APPLIED"

# TSC's schedule total through the day before the first date: cycle 1
# (through 2029-03-28, day 21636) pays 7,186.85831622 TSC a day.
THROUGH_DAY=$(( FIRST_DAY - 1 ))
[ $THROUGH_DAY -le 21636 ] || die "the script's formula covers the first cycle only"
LIMIT=$(echo "($THROUGH_DAY - 20176 + 1) * 7186858316220000000000" | bc)
REMAINDER=$(echo "$LIMIT - $SUPPLY_BEFORE" | bc)
[ "$(echo "$REMAINDER > 0" | bc)" = "1" ] || die "setup: no remainder (supply $SUPPLY_BEFORE, limit $LIMIT)"
SUPPLY_AT_UPGRADE=$(supply "$NEW_BIN" --height "$UPGRADE_HEIGHT")
[ "$SUPPLY_AT_UPGRADE" = "$(echo "$SUPPLY_BEFORE + $REMAINDER" | bc)" ] || die "the supply at the upgrade height is $SUPPLY_AT_UPGRADE, expected $SUPPLY_BEFORE + $REMAINDER"
ok "supply at the upgrade height $SUPPLY_AT_UPGRADE = the supply before, $SUPPLY_BEFORE, plus the remainder through $(day_to_date $THROUGH_DAY), $REMAINDER"
RECEIVER_AFTER=$(balance "$NEW_BIN" "$RECEIVER")
[ "$(echo "$RECEIVER_AFTER - $RECEIVER_BEFORE" | bc)" = "$REMAINDER" ] || die "the receiving address rose by $(echo "$RECEIVER_AFTER - $RECEIVER_BEFORE" | bc), expected $REMAINDER"
ok "the receiving address rose by exactly the remainder"
SUPPLY_NOW=$(supply "$NEW_BIN")
[ "$SUPPLY_NOW" = "$SUPPLY_AT_UPGRADE" ] || die "the supply moved after the upgrade: $SUPPLY_NOW"
ok "the supply at height $(height_of 0) is still $SUPPLY_NOW"

# Every license, read back page by page over REST.
fetch_all() {  # fetch_all <path> <array field> <out>
  : > "$3"; key=""
  while :; do
    url="$(rest_of 0)$1?pagination.limit=5000"
    [ -n "$key" ] && url="$url&pagination.key=$(jq -rn --arg k "$key" '$k|@uri')"
    r=$(curl -s "$url")
    echo "$r" | jq -c ".$2[]" >> "$3" || die "REST $1: $(echo "$r" | cut -c1-200)"
    key=$(echo "$r" | jq -r '.pagination.next_key // empty')
    [ -n "$key" ] || break
  done
}
fetch_all /nodelabs/license/licenses_by_type/tsc.node.trust licenses "$RUN_DIR/trust.jsonl"
fetch_all /nodelabs/license/licenses_by_type/tsc.node.nano licenses "$RUN_DIR/nano.jsonl"
fetch_all /nodelabs/license/unreleased_license_holds holds "$RUN_DIR/holds.jsonl"
GOT_TRUST=$(wc -l < "$RUN_DIR/trust.jsonl" | tr -d ' ')
[ "$GOT_TRUST" = "$(jq -r '.trust_active + .trust_revoked' "$EXPECTED")" ] || die "read back $GOT_TRUST trust licenses"
HELD_TRUST=$(jq -s '[.[] | select((.hold_day // 0 | tonumber) != 0)] | length' "$RUN_DIR/trust.jsonl")
[ "$HELD_TRUST" = 0 ] || die "$HELD_TRUST tsc.node.trust license(s) are held"
ok "$GOT_TRUST tsc.node.trust licenses read back, none held"
HELD_NANO=$(jq -sc '[.[] | select((.hold_day // 0 | tonumber) != 0) | .id | tonumber] | sort' "$RUN_DIR/nano.jsonl")
[ "$HELD_NANO" = "$(jq -c '.held_ids' "$EXPECTED")" ] || die "held nano licenses $HELD_NANO, expected $(jq -c '.held_ids' "$EXPECTED")"
ok "the $(jq '.held_ids | length' "$EXPECTED") active tsc.node.nano licenses are held; the revoked one ($(jq -r '.revoked_nano_id' "$EXPECTED")) is not"
HOLDS=$(jq -sc '[.[] | "\(.holder)|\(.hold_day)|\(.count)"] | sort' "$RUN_DIR/holds.jsonl")
[ "$HOLDS" = "$(jq -c '.holds | sort' "$EXPECTED")" ] || die "holds $HOLDS, expected $(jq -c '.holds' "$EXPECTED")"
[ "$(jq -s '[.[] | select(.license_type_id != "tsc.node.nano" or (.released // false))] | length' "$RUN_DIR/holds.jsonl")" = 0 ] || die "a hold is not an unreleased nano hold"
ok "unreleased holds (holder|day|count) as expected, each under start + 90 days, the pre-1970 start date on the upgrade day: $(jq -c '[.holds[] | split("|")[1:] | join("|")] | group_by(.) | map("\(.[0]) x\(length)")' "$EXPECTED")"
# The capped total: stored, from the generator, and recounted here from the
# licenses read back.
STORED_TOTAL=$(curl -s "$(rest_of 0)/nodelabs/license/total_capped_vote_weight" | jq -r '.total')
RECOUNT=$(cat "$RUN_DIR/trust.jsonl" "$RUN_DIR/nano.jsonl" | jq -s '[.[] | select(.status == "LICENSE_STATUS_ACTIVE")] | group_by(.holder)
  | map([.[] | if .type == "tsc.node.trust" then 100 else 5 end] | add | if . > 20000 then 20000 else . end) | add')
[ "$STORED_TOTAL" = "$(jq -r '.total_capped_vote_weight' "$EXPECTED")" ] || die "stored capped total $STORED_TOTAL, generator $(jq -r '.total_capped_vote_weight' "$EXPECTED")"
[ "$STORED_TOTAL" = "$RECOUNT" ] || die "stored capped total $STORED_TOTAL, recount from the licenses $RECOUNT"
ok "capped license vote weight total $STORED_TOTAL = the generator's figure = the recount from the $(( GOT_TRUST + $(wc -l < "$RUN_DIR/nano.jsonl") )) licenses read back"
n=0
for h in $(jq -r '.sample_weights | keys[]' "$EXPECTED"); do
  want=$(jq -r --arg h "$h" '.sample_weights[$h]' "$EXPECTED")
  got=$(curl -s "$(rest_of 0)/nodelabs/license/holder_vote_weight/$h" | jq -r '.weight')
  [ "$got" = "$want" ] || die "holder $h: weight $got, expected $want"
  n=$((n+1))
done
ok "$n sampled holders' weights (the largest, every n-th, the nano holders) match"
GOT_GROUPS=$(Q distro params | jq -c '.params.voting.groups | {license:[(.license.enabled // false),.license.threshold],validator:[(.validator.enabled // false),.validator.threshold],stakeholder:[(.stakeholder.enabled // false),.stakeholder.threshold],trusted:[(.trusted.enabled // false),.trusted.threshold]}')
[ "$GOT_GROUPS" = '{"license":[false,"0.000000000000000000"],"validator":[true,"0.510000000000000000"],"stakeholder":[false,"0.000000000000000000"],"trusted":[true,"0.750000000000000000"]}' ] || die "distro voter groups: $GOT_GROUPS"
TM=$(Q distro trusted-members | jq -r '.members // [] | join(",")')
[ -z "$TM" ] || die "the upgrade seeded distro trusted members: $TM"
Q distro params | jq -e '.params.challenges.bond.denom == "aTSC" and .params.challenges.bond.amount == "100000000000000000000"' > /dev/null \
  || die "the distro challenge bond is not 100 TSC"
ok "distro voter groups $GOT_GROUPS; no trusted member (added by message after the upgrade); bond 100 TSC"
if [ "$STAKE" = "true" ]; then
  STAKE_AFTER=$(stake_counts)
  [ "$STAKE_AFTER" = "$STAKE_BEFORE" ] || die "staking or lockup counts changed across the upgrade: before $STAKE_BEFORE; after $STAKE_AFTER"
  echo "$STAKE_AFTER" | sed 's/^/  after: /'
  ok "delegations per validator, delegator shares, unbonding and redelegation entries and the total locked are as before the upgrade"
fi
measure "checks: supply + remainder, holds, vote weights ($STORED_TOTAL) passed"

# ---------------------------------------------------------------------------
if [ "$MIDNIGHT" = "true" ]; then
  step "Waiting for the first block after 00:00 UTC"
  MID=$(( (UPGRADE_DAY + 1) * 86400 ))
  echo "  midnight in $(( MID - $(date -u +%s) )) s"
  while [ "$(date -u +%s)" -lt $(( MID + 20 )) ]; do
    for i in $(rng 0 $(( RUNNING - 1 ))); do alive "$i" || die "node $i exited before midnight"; done
    sleep 5
  done
  MH=""
  for h in $(rng "$(( $(height_of 0) - 40 ))" "$(height_of 0)"); do
    d=$(rfc3339_day "$(block_time "$h")")
    [ "$d" = "$(( UPGRADE_DAY + 1 ))" ] && { MH=$h; break; }
  done
  [ -n "$MH" ] || die "no block after midnight found"
  L="$RUN_DIR/node0-v4.3.log"
  measure "first block after midnight: $MH at $(block_time "$MH"), previous $(block_time $(( MH - 1 )))"
  for h in $(( MH - 1 )) "$MH" $(( MH + 1 )); do
    a=$(t_of "$L" "finalizing commit of block" "$h"); b=$(t_of "$L" "finalized block" "$h"); c=$(t_of "$L" "committed state" "$h")
    measure "  $h exec $(ms "$a" "$b") commit $(ms "$b" "$c")"
  done
  SNAP=$(Q distro snapshot "$FIRST_DATE" | jq -c .)
  echo "$SNAP" | jq -e ".snapshot.height == \"$(( MH - 1 ))\" or .snapshot.height == $(( MH - 1 ))" > /dev/null || die "snapshot of $FIRST_DATE: $SNAP"
  DISTS=$(Q distro distributions | jq -c '[.distributions[] | {t: .distribution_type, d: .day, s: .status}]')
  measure "  snapshot $SNAP; distributions $DISTS"
  echo "$DISTS" | jq -e 'length == 2' > /dev/null || die "distributions after midnight: $DISTS"
  ok "the first date's snapshot is height $(( MH - 1 )) and both types' distributions exist"
fi

# ---------------------------------------------------------------------------
H_END=$(app_height_of 0)
for i in $(rng 0 $(( RUNNING - 1 ))); do stop "$i"; done
measure "state after the upgrade, at height $H_END (node 0): application.db $(size_of "$HOME_DIR/data/application.db"), data $(size_of "$HOME_DIR/data")"

if [ "$INVARIANTS" = "true" ]; then
  step "Invariants on the upgraded state"
  T0=$(now)
  ( cd "$REPO_ROOT" && SIZE_RUN_HOME="$HOME_DIR" SIZE_RUN_FIRST_DATE="$FIRST_DATE" \
      SIZE_RUN_STAKE="$STAKE" go test -tags='ledger test_ledger_mock test sizetest' -run '^TestSizeRunInvariants$' -count=1 -v ./app/ ) \
      > "$RUN_DIR/invariants.log" 2>&1 || die "invariants: $(grep -E 'FAIL|Error|invariant' "$RUN_DIR/invariants.log" | head -20)"
  grep -E "^\s+size_run" "$RUN_DIR/invariants.log" | tee -a "$OUT" || true
  measure "invariants (license, network, distro CheckInvariants; bank total supply; staking bonded pool and delegation shares; lockup with STAKE=true): pass, $(ms "$T0" "$(now)") including the test build"
fi

# ---------------------------------------------------------------------------
if [ "$EXPORT" = "true" ]; then
  step "Export, validate, and a fresh network from the export"
  EXPORT_FILE="$RUN_DIR/export.json"
  T0=$(now)
  /usr/bin/time -l "$NEW_BIN" export --home "$HOME_DIR" --output-document "$EXPORT_FILE" > "$RUN_DIR/export.log" 2>&1 || die "tscd export refused: $(tail -5 "$RUN_DIR/export.log")"
  measure "export: $(size_of "$EXPORT_FILE") in $(ms "$T0" "$(now)"), peak RSS $(awk '/maximum resident set size/ { printf "%d MiB", $1 / 1048576 }' "$RUN_DIR/export.log")"
  EXPORT_HEIGHT=$(jq -r '.initial_height' "$EXPORT_FILE")
  "$NEW_BIN" genesis validate "$EXPORT_FILE" > "$RUN_DIR/validate.log" 2>&1 || die "tscd genesis validate refused the export: $(tail -5 "$RUN_DIR/validate.log")"
  ok "the export validates"
  for i in $(rng 0 $(( RUNNING - 1 ))); do
    j=$(( i + 5 ))
    H=$(home_of $j)
    rm -rf "$H"
    "$NEW_BIN" init "export$i" --chain-id "$CHAIN_ID" --home "$H" > /dev/null 2>&1
    cp "$(home_of "$i")/config/priv_validator_key.json" "$(home_of "$i")/config/node_key.json" "$H/config/"
    cp "$EXPORT_FILE" "$H/config/genesis.json"
    NODEID[$j]=${NODEID[$i]}
  done
  for i in $(rng 0 $(( RUNNING - 1 ))); do configure "$(home_of $(( i + 5 )))" $(( i + 5 )) "$(peers $(( i + 5 )) 5)"; done
  T0=$(now)
  for i in $(rng 0 $(( RUNNING - 1 ))); do start $(( i + 5 )) "$NEW_BIN" "$RUN_DIR/node$(( i + 5 ))-export.log"; done
  for i in $(rng 0 $(( RUNNING - 1 ))); do wait_node $(( i + 5 )) $(( EXPORT_HEIGHT + 4 )) 1800; done
  measure "the exported network: genesis import and 5 blocks in $(ms "$T0" "$(now)")"
  for h in $(rng "$EXPORT_HEIGHT" $(( EXPORT_HEIGHT + 3 ))); do
    want=$(executed 5 "$h")
    [ -n "$want" ] || die "the exported network has no executed block line for height $h"
    for i in $(rng 1 $(( RUNNING - 1 ))); do
      [ "$(executed $(( i + 5 )) "$h")" = "$want" ] || die "the exported network: app hash at $h differs on node $(( i + 5 ))"
    done
  done
  ok "the exported network produced heights $EXPORT_HEIGHT to $(( EXPORT_HEIGHT + 3 )) with the same app hashes on its $RUNNING node(s)"
  if [ "$STAKE" = "true" ]; then
    # x/lockup exports nothing (pre-existing, not v4.3): the exported network
    # has the delegations but no locks.
    measure "  locks after the export round trip (x/lockup has no genesis): total locked $(curl -s "$(rest_of 5)/tsc/lockup/total_locked_amount" | jq -c .), before the export $(echo "$STAKE_BEFORE" | grep 'total locked')"
  fi
  for i in $(rng 0 $(( RUNNING - 1 ))); do stop $(( i + 5 )); done
  "$NEW_BIN" export --home "$(home_of 5)" --output-document "$RUN_DIR/export2.json" > "$RUN_DIR/export2.log" 2>&1 || die "the second export: $(tail -5 "$RUN_DIR/export2.log")"
  for m in license network distro bank staking; do
    a=$(jq -cS ".app_state.$m" "$EXPORT_FILE" | shasum -a 256 | cut -c1-16)
    b=$(jq -cS ".app_state.$m" "$RUN_DIR/export2.json" | shasum -a 256 | cut -c1-16)
    [ "$a" = "$b" ] || die "the $m state differs between the export and the exported network's export ($a, $b)"
  done
  ok "the exported network's own export carries the same license, network, distro, bank and staking state"
  measure "export round trip: validate, import on $RUNNING node(s), same app hashes, same license/network/distro/bank state on re-export"
fi

step "SUCCESS: v4.2.0 -> $UPGRADE_NAME at size ($SHAPE x$SCALE, $RUNNING running)"
echo "run directory: $RUN_DIR"
echo "measurements:  $OUT"
