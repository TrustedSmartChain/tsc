#!/bin/bash
# Rehearse the v4.2.0 -> v4.3 software upgrade end to end on a local
# single-validator chain, with real binaries and no Docker:
#
#   1. a chain is initialized and run by the released v4.2.0 binary, with
#      state shaped like mainnet where the v4.3 handler reads it (the removed
#      x/distro's params, the license and node catalog, an operator with
#      licenses and an active node, x/network's gasless settings), and a
#      supply below TSC's schedule total through the day before the first
#      date, so the upgrade has a remainder to mint;
#   2. on v4.2.0: tsc.node.nano licenses for two more holders with
#      different start dates (one more than 90 days back, one after the
#      upgrade day), one revoked, a zero-fee status update the old way, and a governance
#      software-upgrade proposal named v4.3, passed;
#   3. the old node halts at the plan height with UPGRADE "v4.3" NEEDED;
#   4. a binary built with a first date the day before the upgrade day and
#      no snapshot height is started first and must refuse the upgrade
#      (WRONG_DATE_CHECK=false skips this);
#   5. the binary built from this working tree takes over, applies the
#      upgrade and keeps producing blocks;
#   6. the result is checked against what the handler must leave (see the
#      "Verifying" steps), the launch-day trusted members are added by grant
#      and message, and a Nano reward release is made by grant and
#      MsgReleaseNanoRewards; the script fails on any miss.
#
# Usage:
#   OLD_BINARY=/path/to/tscd-v4.2.0 bash scripts/test_upgrade_v4_3.sh
#
# The old binary is a parameter, not built here. To produce it from the
# v4.2.0 tag without touching this checkout:
#
#   mkdir -p /some/dir/src-v4.2.0
#   git archive v4.2.0 | tar -x -C /some/dir/src-v4.2.0
#   cd /some/dir/src-v4.2.0 && GOWORK=off make build VERSION=4.2.0 \
#     COMMIT=$(git -C <this repo> rev-parse v4.2.0)
#   # -> /some/dir/src-v4.2.0/build/tscd; `tscd version` prints 4.2.0
#
# (git archive has no .git, so VERSION and COMMIT are passed by hand.)
#
# The new binary is built from this working tree with
# `make build DISTRO_LOCAL_FIRST_DATE=<FIRST_DAY_OFFSET (default 2) UTC days
# after today>` and copied into the run directory. The default puts the
# first date two days after the upgrade day, so the remainder the upgrade
# mints covers more than the upgrade day's eve; FIRST_DAY_OFFSET=0 puts it
# on the upgrade day itself. A negative FIRST_DAY_OFFSET (-3, say) puts it
# that many days before the upgrade day: the binary is then also built with
# a snapshot height of 1 for each of those dates
# (DISTRO_LOCAL_SNAPSHOT_HEIGHTS), and the checks expect each type's
# distributions of those dates open for voting after the upgrade.
# DISTRO_LOCAL_PARAMS (for example approval.voting_period=1h) is passed to
# the build when set. NEW_BINARY=/path skips the build; its compiled first
# date is checked either way (after the upgrade, from the distribution
# types' start_day), and the script refuses a
# binary built for another date. The wrongly dated binary (first date the
# day before the upgrade day, with no snapshot height) is built the same
# way, or taken from WRONG_BINARY=/path.
#
# The clock. The upgrade block must land on the UTC day the dates were
# worked out for. The script computes the dates when it starts and
# refuses to run when fewer than MIN_MINUTES_BEFORE_MIDNIGHT (default 20)
# minutes remain before 00:00 UTC; it checks again after the builds and
# after the upgrade that the day did not change.
#
# The chain ID must not be in the distro first-date table
# (app/distro_first_dates.go: tsc_87878-1, tsc_8878788-4): such a chain takes
# its first date, snapshot heights and timing overrides from the build
# (DISTRO_LOCAL_FIRST_DATE, DISTRO_LOCAL_SNAPSHOT_HEIGHTS,
# DISTRO_LOCAL_PARAMS), which is what makes this rehearsal possible.
#
# Everything goes in a new directory under WORK_DIR (default
# build/upgrade-test-v4.3 in this repo), named after the start time;
# nothing is deleted. Ports default to a 46xxx range. KEEP_RUNNING=true leaves
# the upgraded node running at the end.
#
# The genesis shaping, the v4.2.0 transactions, the proposal and the upgrade
# checks are in scripts/upgrade_v4_3_lib.sh, shared with
# scripts/test_upgrade_v4_3_multi.sh, which runs them on four validators and
# a replaying node.
#
# Requires: bash, jq, curl, bc, make and go (unless NEW_BINARY is set).

set -eu

OLD_BINARY=${OLD_BINARY:-""}
NEW_BINARY=${NEW_BINARY:-""}
export CHAIN_ID=${CHAIN_ID:-"tsc_8878799-1"}
export DENOM=aTSC
export KEYRING=test
export KEYALGO=eth_secp256k1
export UPGRADE_NAME=v4.3

export RPC=${RPC:-"46657"}
export P2P=${P2P:-"46656"}
export GRPC=${GRPC:-"49090"}
export REST=${REST:-"41317"}
export PPROF=${PPROF:-"46060"}
export JSONRPC=${JSONRPC:-"48545"}
export JSONRPC_WS=${JSONRPC_WS:-"48546"}

export BLOCK_TIME=${BLOCK_TIME:-"1s"}
export VOTING_PERIOD=${VOTING_PERIOD:-"20s"}
export EXPEDITED_VOTING_PERIOD=${EXPEDITED_VOTING_PERIOD:-"10s"}
# Blocks between the proposal and the plan height: the vote must close
# (VOTING_PERIOD at ~1.1 s blocks) well before the plan height.
export UPGRADE_DELTA=${UPGRADE_DELTA:-"45"}
export MIN_MINUTES_BEFORE_MIDNIGHT=${MIN_MINUTES_BEFORE_MIDNIGHT:-"20"}
export KEEP_RUNNING=${KEEP_RUNNING:-"false"}
export FIRST_DAY_OFFSET=${FIRST_DAY_OFFSET:-"2"}
export WRONG_DATE_CHECK=${WRONG_DATE_CHECK:-"true"}
WRONG_BINARY=${WRONG_BINARY:-""}

# The fee floor (feemarket min_gas_price), as on a real network, so that
# "without a fee" means refused.
GAS_PRICE=1000000000
FEES="--gas 400000 --gas-prices ${GAS_PRICE}${DENOM}"

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(dirname "$SCRIPT_DIR")
WORK_DIR=${WORK_DIR:-"$REPO_ROOT/build/upgrade-test-v4.3"}
RUN_DIR="$WORK_DIR/run-$(date -u +%Y%m%dT%H%M%SZ)"
HOME_DIR="$RUN_DIR/home"
OLD_LOG="$RUN_DIR/node-v4.2.0.log"
NEW_LOG="$RUN_DIR/node-v4.3.log"
NODE="tcp://127.0.0.1:$RPC"

# shellcheck source=scripts/upgrade_v4_3_lib.sh
. "$SCRIPT_DIR/upgrade_v4_3_lib.sh"

NODE_PID=""
cleanup() {
  code=$?
  if [ -n "$NODE_PID" ] && kill -0 "$NODE_PID" 2>/dev/null; then
    kill "$NODE_PID" 2>/dev/null || true
    wait "$NODE_PID" 2>/dev/null || true
  fi
  if [ $code -ne 0 ]; then
    echo >&2 "Run directory: $RUN_DIR"
    echo >&2 "Node logs: $OLD_LOG"
    echo >&2 "           $NEW_LOG"
  fi
}
trap cleanup EXIT

for tool in jq curl bc; do
  command -v $tool > /dev/null 2>&1 || die "$tool not installed"
done
[ -n "$OLD_BINARY" ] || die "set OLD_BINARY to a tscd built from v4.2.0 (see the header)"
[ -x "$OLD_BINARY" ] || die "OLD_BINARY $OLD_BINARY is not an executable"

dates_and_binaries

# ---------------------------------------------------------------------------
step "Genesis on v4.2.0 for $CHAIN_ID"

if curl -s "http://127.0.0.1:$RPC/status" > /dev/null 2>&1; then
  die "something already serves RPC on port $RPC: stop it or set RPC="
fi

VAL=$(add_key validator "virus dinner recipe bid ripple amateur zebra frown flip walk acquire leopard poverty picture diamond pitch fresh talent color taste series faculty employ crew")
add_client_keys
echo "validator $VAL"

OLD init localvalidator --chain-id "$CHAIN_ID" --default-denom $DENOM --home "$HOME_DIR" > /dev/null 2>&1
G="$HOME_DIR/config/genesis.json"
shape_genesis

# 2,000,000 TSC in all: under the 21,000,000 cap and under what the old
# schedule allows by now, so the upgrade has a remainder to mint.
E18=000000000000000000
OLD genesis add-genesis-account validator 1000000${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account owner      900000${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account operator    99000${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account activation    999${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account node            1${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis gentx validator 500000${E18}$DENOM --min-self-delegation 500${E18} --gas-prices ${GAS_PRICE}$DENOM \
  --keyring-backend $KEYRING --chain-id "$CHAIN_ID" --home "$HOME_DIR" > /dev/null 2>&1
OLD genesis collect-gentxs --home "$HOME_DIR" > /dev/null 2>&1
OLD genesis validate-genesis --home "$HOME_DIR" || die "the v4.2.0 genesis does not validate"

C="$HOME_DIR/config/config.toml"
sed -e "s/^timeout_commit = .*/timeout_commit = \"$BLOCK_TIME\"/" "$C" > "$C.tmp" && mv "$C.tmp" "$C"
# The REST server's address has no start flag.
A="$HOME_DIR/config/app.toml"
sed -e "s#^address = \"tcp://localhost:1317\"#address = \"tcp://127.0.0.1:$REST\"#" "$A" > "$A.tmp" && mv "$A.tmp" "$A"
grep -q "tcp://127.0.0.1:$REST" "$A" || die "could not set the REST address in $A"

start_node() {
  "$1" start --home "$HOME_DIR" --chain-id "$CHAIN_ID" --pruning=nothing --minimum-gas-prices=0$DENOM \
    --rpc.laddr "tcp://127.0.0.1:$RPC" --p2p.laddr "tcp://127.0.0.1:$P2P" --rpc.pprof_laddr "127.0.0.1:$PPROF" \
    --grpc.address "127.0.0.1:$GRPC" --api.enable \
    --json-rpc.address "127.0.0.1:$JSONRPC" --json-rpc.ws-address "127.0.0.1:$JSONRPC_WS" \
    > "$2" 2>&1 &
  NODE_PID=$!
}

wait_for_height() {
  target=$1; timeout=$2; waited=0
  while :; do
    h=$(rpc_height)
    [ "$h" -ge "$target" ] 2>/dev/null && { echo "$h"; return 0; }
    kill -0 "$NODE_PID" 2>/dev/null || die "the node exited while waiting for height $target"
    [ $waited -ge $timeout ] && die "timed out after ${timeout}s waiting for height $target (at $h)"
    sleep 1; waited=$((waited+1))
  done
}
vote_yes() { tx "$OLD_BINARY" "the validator votes yes" gov vote "$1" yes --from validator $FEES; }


# ---------------------------------------------------------------------------
step "Running v4.2.0"

start_node "$OLD_BINARY" "$OLD_LOG"
echo "pid $NODE_PID, log $OLD_LOG"
wait_for_height 3 120 > /dev/null
ok "v4.2.0 produces blocks"

old_chain_activity

propose_upgrade


# ---------------------------------------------------------------------------
step "Waiting for v4.2.0 to halt at height $UPGRADE_HEIGHT"

waited=0
while ! grep -qF "UPGRADE \"$UPGRADE_NAME\" NEEDED" "$OLD_LOG"; do
  kill -0 "$NODE_PID" 2>/dev/null || die "the v4.2.0 node exited without UPGRADE \"$UPGRADE_NAME\" NEEDED"
  [ $waited -ge 240 ] && die "no UPGRADE \"$UPGRADE_NAME\" NEEDED after 240s"
  sleep 1; waited=$((waited+1))
done
ok "log: $(grep -m1 -oF "UPGRADE \"$UPGRADE_NAME\" NEEDED at height: $UPGRADE_HEIGHT" "$OLD_LOG" || grep -m1 -F "UPGRADE \"$UPGRADE_NAME\" NEEDED" "$OLD_LOG" | cut -c1-160)"
# The old node still serves queries: the supply just before the upgrade.
# The app's last committed height (abci_info) is the one before the plan
# height; CometBFT's own status may already show the plan height's block,
# which it stored but the app refused to execute.
LAST_HEIGHT=$(curl -s "http://127.0.0.1:$RPC/abci_info" | jq -r '.result.response.last_block_height')
[ "$LAST_HEIGHT" -eq $(( UPGRADE_HEIGHT - 1 )) ] || die "the app's last committed height is $LAST_HEIGHT, expected $(( UPGRADE_HEIGHT - 1 ))"
SUPPLY_BEFORE=$(supply "$OLD_BINARY")
RECEIVER_BEFORE=$(balance "$OLD_BINARY" "$RECEIVER")
ok "last v4.2.0 height $LAST_HEIGHT, supply $SUPPLY_BEFORE, receiving address balance $RECEIVER_BEFORE"
kill "$NODE_PID"; wait "$NODE_PID" 2>/dev/null || true; NODE_PID=""
[ "$(jq -r '.name' "$HOME_DIR/data/upgrade-info.json")" = "$UPGRADE_NAME" ] || die "upgrade-info.json does not name $UPGRADE_NAME"

# ---------------------------------------------------------------------------
if [ "$WRONG_DATE_CHECK" != "false" ]; then
  step "A binary whose first date is the day before the upgrade day, with no snapshot height, refuses the upgrade"
  WRONG_LOG="$RUN_DIR/node-v4.3-wrong-date.log"
  start_node "$WRONG_BIN" "$WRONG_LOG"
  echo "pid $NODE_PID, log $WRONG_LOG"
  WANT="the distro first date is $WRONG_DATE, but the upgrade runs on $UPGRADE_DATE: a first date before the upgrade day needs a snapshot height"
  waited=0
  while ! grep -qF "$WANT" "$WRONG_LOG"; do
    [ $waited -ge 120 ] && die "the wrongly dated binary did not refuse the upgrade within 120s (see $WRONG_LOG)"
    sleep 1; waited=$((waited+1))
  done
  ok "log: v4.3 upgrade: $WANT"
  sleep 2
  H=$(curl -s "http://127.0.0.1:$RPC/abci_info" 2>/dev/null | jq -r '.result.response.last_block_height // empty' 2>/dev/null || true)
  [ -z "$H" ] || [ "$H" -lt "$UPGRADE_HEIGHT" ] || die "the wrongly dated binary committed height $H"
  ok "no block at the upgrade height was committed (app height ${H:-unreachable})"
  kill "$NODE_PID" 2>/dev/null || true; wait "$NODE_PID" 2>/dev/null || true; NODE_PID=""
fi

# ---------------------------------------------------------------------------
step "Running v4.3"

start_node "$NEW_BIN" "$NEW_LOG"
echo "pid $NODE_PID, log $NEW_LOG"
wait_for_height $(( UPGRADE_HEIGHT + 3 )) 120 > /dev/null
ok "blocks continue past the upgrade height (at $(rpc_height))"

VERIFY_LOG="$NEW_LOG"
verify_upgrade


# ---------------------------------------------------------------------------
step "SUCCESS: v4.2.0 -> $UPGRADE_NAME rehearsed on $CHAIN_ID"
echo "upgrade height: $UPGRADE_HEIGHT on $UPGRADE_DATE; distro first date $FIRST_DATE; remainder minted $REMAINDER"
echo "run directory:  $RUN_DIR"
if [ "$KEEP_RUNNING" != "false" ]; then
  echo "Leaving the node running: pid $NODE_PID, rpc $NODE. Stop it with: kill $NODE_PID"
  NODE_PID=""
fi
