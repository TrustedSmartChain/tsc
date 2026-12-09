#!/usr/bin/env bash
# Rehearse the v4.2.0 -> v4.3 software upgrade on a local network of four
# validators with unequal power and a fifth node that replays the chain,
# with real binaries and no Docker. It checks what one node cannot: that
# every node computes the same state.
#
#   1. Four validators (powers 400,000, 300,000, 200,000 and 100,000) start
#      on v4.2.0 from a genesis shaped as scripts/test_upgrade_v4_3.sh shapes
#      it, run the same transactions, pass the same v4.3 proposal and halt
#      at the plan height.
#   2. Validators 0 to 2 switch to the new binary. Validator 3 (10% of the
#      power) is left on v4.2.0 for LAG_BLOCKS blocks: it must stay at the
#      height before the plan height and sign none of the blocks after the
#      upgrade block (it may precommit the upgrade block itself, which it
#      votes on before it executes it), while the other three (90%) carry on.
#      It then switches binary and rejoins.
#   3. With all four on the new binary, for at least SAME_BLOCKS blocks every
#      validator must have executed every block to the same app hash (each
#      node's own "executed block" log line, not the shared block headers),
#      and all four must sign every one of them.
#   4. The upgrade checks of scripts/test_upgrade_v4_3.sh (the shared
#      verify_upgrade) run against a validator that did not propose the
#      upgrade block.
#   5. A validator is stopped and restarted: it must rejoin, execute the
#      blocks it missed to the same app hashes, and sign again.
#   6. A fifth, non-validator node starts from genesis after the upgrade and
#      syncs by replaying blocks: v4.2.0 up to the halt, then the new
#      binary. Its app hash at the upgrade height and at the tip must match
#      the validators'.
#   7. The network is stopped; `tscd export` runs on a validator's home, the
#      export passes `tscd genesis validate`, and a fresh network of four
#      nodes (the same validator keys: a single node holds at most 40% of the
#      exported power, short of the two thirds CometBFT needs) starts from it
#      and produces blocks with matching app hashes.
#
# Usage:
#   OLD_BINARY=/path/to/tscd-v4.2.0 bash scripts/test_upgrade_v4_3_multi.sh
#
# The binaries, the dates and the clock work as in scripts/test_upgrade_v4_3.sh
# (see its header): NEW_BINARY=/path skips the build, FIRST_DAY_OFFSET picks
# the first date. The wrongly dated binary's refusal is the single-node
# script's check; it is off here unless WRONG_DATE_CHECK=true.
#
# ODD_NODE=<1-4> with ODD_BINARY=/path starts that node on ODD_BINARY instead
# of the new binary, everywhere the new binary is used. A binary built with a
# different first date makes that node compute a different state in the
# upgrade block, and the run must fail: that is the check that the app-hash
# comparisons bite.
#
# Everything goes in a new directory under WORK_DIR (default
# build/upgrade-test-v4.3-multi), named after the start time. Node i uses
# ports BASE_PORT + 100*i + {57 RPC, 56 P2P, 90 gRPC, 17 REST, 60 pprof, 45
# and 46 JSON-RPC}; the exported network adds 500. All processes are stopped
# at the end.
#
# Requires: bash, jq, curl, bc, make and go (unless NEW_BINARY is set).

set -eu

OLD_BINARY=${OLD_BINARY:-""}
NEW_BINARY=${NEW_BINARY:-""}
ODD_NODE=${ODD_NODE:-""}
ODD_BINARY=${ODD_BINARY:-""}
export CHAIN_ID=${CHAIN_ID:-"tsc_8878799-1"}
export DENOM=aTSC
export KEYRING=test
export KEYALGO=eth_secp256k1
export UPGRADE_NAME=v4.3

BASE_PORT=${BASE_PORT:-"47000"}
export BLOCK_TIME=${BLOCK_TIME:-"1s"}
export VOTING_PERIOD=${VOTING_PERIOD:-"20s"}
export EXPEDITED_VOTING_PERIOD=${EXPEDITED_VOTING_PERIOD:-"10s"}
export UPGRADE_DELTA=${UPGRADE_DELTA:-"45"}
export MIN_MINUTES_BEFORE_MIDNIGHT=${MIN_MINUTES_BEFORE_MIDNIGHT:-"30"}
export FIRST_DAY_OFFSET=${FIRST_DAY_OFFSET:-"2"}
export WRONG_DATE_CHECK=${WRONG_DATE_CHECK:-"false"}
WRONG_BINARY=${WRONG_BINARY:-""}
LAG_BLOCKS=${LAG_BLOCKS:-"20"}
SAME_BLOCKS=${SAME_BLOCKS:-"30"}

GAS_PRICE=1000000000
FEES="--gas 400000 --gas-prices ${GAS_PRICE}${DENOM}"
E18=000000000000000000

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(dirname "$SCRIPT_DIR")
WORK_DIR=${WORK_DIR:-"$REPO_ROOT/build/upgrade-test-v4.3-multi"}
RUN_DIR="$WORK_DIR/run-$(date -u +%Y%m%dT%H%M%SZ)"

# shellcheck source=scripts/upgrade_v4_3_lib.sh
. "$SCRIPT_DIR/upgrade_v4_3_lib.sh"

REPLAYER=4             # node 4 replays the chain
LAGGARD=3              # the validator left on v4.2.0
STAKES=(400000 300000 200000 100000)
PIDS=()

cleanup() {
  code=$?
  for p in "${PIDS[@]:-}"; do
    [ -n "$p" ] && kill -0 "$p" 2>/dev/null && { kill "$p" 2>/dev/null || true; }
  done
  for p in "${PIDS[@]:-}"; do
    [ -n "$p" ] && wait "$p" 2>/dev/null || true
  done
  [ $code -ne 0 ] && echo >&2 "Run directory: $RUN_DIR"
  return 0
}
trap cleanup EXIT

for tool in jq curl bc; do
  command -v $tool > /dev/null 2>&1 || die "$tool not installed"
done
[ -n "$OLD_BINARY" ] || die "set OLD_BINARY to a tscd built from v4.2.0 (see scripts/test_upgrade_v4_3.sh)"
[ -x "$OLD_BINARY" ] || die "OLD_BINARY $OLD_BINARY is not an executable"
if [ -n "$ODD_NODE" ]; then
  [ -x "$ODD_BINARY" ] || die "ODD_NODE needs ODD_BINARY"
fi

# Ports and homes of node i (the exported network's node i is node i+5).
port() { echo $(( BASE_PORT + 100 * $1 + $2 )); }
home_of() { echo "$RUN_DIR/node$1"; }
rpc_of() { echo "http://127.0.0.1:$(port "$1" 57)"; }
new_bin_of() {
  if [ -n "$ODD_NODE" ] && [ "$1" = "$ODD_NODE" ]; then echo "$RUN_DIR/tscd-odd"; else echo "$NEW_BIN"; fi
}

# start <i> <binary> <log> [extra flags]: starts node i in the background.
start() {
  i=$1; bin=$2; log=$3; shift 3
  "$bin" start --home "$(home_of "$i")" --chain-id "$CHAIN_ID" --pruning=nothing --minimum-gas-prices=0$DENOM \
    --log_no_color \
    --rpc.laddr "tcp://127.0.0.1:$(port "$i" 57)" --p2p.laddr "tcp://127.0.0.1:$(port "$i" 56)" \
    --rpc.pprof_laddr "127.0.0.1:$(port "$i" 60)" --grpc.address "127.0.0.1:$(port "$i" 90)" --api.enable \
    --json-rpc.address "127.0.0.1:$(port "$i" 45)" --json-rpc.ws-address "127.0.0.1:$(port "$i" 46)" \
    "$@" >> "$log" 2>&1 &
  PIDS[$i]=$!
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
# wait_node <i> <height> <timeout s>: waits for node i to reach height.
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
# executed <i> <height>: the app hash node i computed for the block at
# height, from its own "executed block" log line (empty if it has none).
executed() {
  cat "$RUN_DIR"/node"$1"-*.log 2>/dev/null | grep -F "executed block" | grep -E " height=$2( |$)" | tail -1 \
    | sed -E 's/.*app_hash=([0-9A-F]+).*/\1/'
}
# signers <height>: the validator addresses whose commit signatures for the
# block at height are in the next block's last_commit (block_id_flag 2).
signers() {
  curl -s "$(rpc_of 0)/block?height=$(( $1 + 1 ))" | jq -r '[.result.block.last_commit.signatures[] | select(.block_id_flag == 2) | .validator_address] | sort | join(",")'
}
# count_signed <from> <to>: SIGNED[i] is the number of blocks from..to whose
# commit holds validator i's signature. A commit needs only two thirds of the
# power, and a precommit that reaches the proposer late is left out, so a
# running validator may miss a few; one that does not run signs none.
count_signed() {
  SIGNED=(0 0 0 0)
  for h in $(seq "$1" "$2"); do
    s=$(signers "$h")
    for v in 0 1 2 3; do
      case ",$s," in *",${CONSADDR[$v]},"*) SIGNED[$v]=$(( SIGNED[v] + 1 )) ;; esac
    done
  done
}

# compare <from> <to> <nodes...>: every node executed every block from..to,
# to the app hash node 0 computed.
compare() {
  from=$1; to=$2; shift 2
  for h in $(seq "$from" "$to"); do
    want=$(executed 0 "$h")
    [ -n "$want" ] || die "node 0 has no executed block line for height $h"
    for i in "$@"; do
      got=$(executed "$i" "$h")
      [ "$got" = "$want" ] || die "app hash at height $h: node $i computed ${got:-nothing}, node 0 $want"
    done
  done
}
# check_upgrade_block <i> <timeout s>: waits for node i to execute the upgrade
# block, and requires node 0's app hash for it.
check_upgrade_block() {
  waited=0
  until [ -n "$(executed "$1" "$UPGRADE_HEIGHT")" ]; do
    alive "$1" || die "node $1 exited before executing the upgrade block"
    [ $waited -ge "$2" ] && die "node $1 did not execute the upgrade block within $2 s"
    sleep 1; waited=$((waited+1))
  done
  compare "$UPGRADE_HEIGHT" "$UPGRADE_HEIGHT" "$1"
}

dates_and_binaries
if [ -n "$ODD_NODE" ]; then
  cp "$ODD_BINARY" "$RUN_DIR/tscd-odd"
  "$RUN_DIR/tscd-odd" init probe --chain-id "$CHAIN_ID" --home "$RUN_DIR/probe-odd" > /dev/null 2>&1
  echo "node $ODD_NODE runs $ODD_BINARY (distro first day $(jq -r '.app_state.distro.algorithm_versions[0].effective_day' "$RUN_DIR/probe-odd/config/genesis.json")) instead of the new binary"
fi

# ---------------------------------------------------------------------------
step "Genesis on v4.2.0 for $CHAIN_ID: four validators, one replaying node"

for i in 0 1 2 3 4 5 6 7 8; do
  if curl -s "$(rpc_of "$i")/status" > /dev/null 2>&1; then
    die "something already serves RPC on port $(port "$i" 57): stop it or set BASE_PORT="
  fi
done

for i in 0 1 2 3 4; do
  OLD init "node$i" --chain-id "$CHAIN_ID" --default-denom $DENOM --home "$(home_of "$i")" > /dev/null 2>&1
done
HOME_DIR=$(home_of 0)
G="$HOME_DIR/config/genesis.json"
add_client_keys
VALADDR=(); CONSADDR=()
for i in 0 1 2 3; do
  VALADDR[$i]=$(HOME_DIR=$(home_of "$i") new_key "val$i")
  CONSADDR[$i]=$(jq -r '.address' "$(home_of "$i")/config/priv_validator_key.json")
  echo "validator $i: ${VALADDR[$i]}, stake ${STAKES[$i]} TSC, consensus address ${CONSADDR[$i]}"
done
shape_genesis

# 2,000,000 TSC in all, as in the single-node run: each validator holds its
# stake and 1,000 more (1,004,000), the owner 896,000.
for i in 0 1 2 3; do
  OLD genesis add-genesis-account "${VALADDR[$i]}" $(( STAKES[i] + 1000 ))${E18}$DENOM --home "$HOME_DIR" --append
done
OLD genesis add-genesis-account owner      896000${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account operator    99000${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account activation    999${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
OLD genesis add-genesis-account node            1${E18}$DENOM --keyring-backend $KEYRING --home "$HOME_DIR" --append
for i in 0 1 2 3; do
  H=$(home_of "$i")
  [ "$i" = 0 ] || cp "$G" "$H/config/genesis.json"
  OLD genesis gentx "val$i" ${STAKES[$i]}${E18}$DENOM --min-self-delegation 500${E18} --gas-prices ${GAS_PRICE}$DENOM \
    --keyring-backend $KEYRING --chain-id "$CHAIN_ID" --home "$H" > /dev/null 2>&1 || die "gentx of validator $i"
  [ "$i" = 0 ] || cp "$H"/config/gentx/*.json "$HOME_DIR/config/gentx/"
done
OLD genesis collect-gentxs --home "$HOME_DIR" > /dev/null 2>&1
OLD genesis validate-genesis --home "$HOME_DIR" || die "the v4.2.0 genesis does not validate"
for i in 1 2 3 4; do cp "$G" "$(home_of "$i")/config/genesis.json"; done

# configure <home> <i> <peers>: block time, peers on one machine, REST port.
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
for i in 0 1 2 3 4; do NODEID[$i]=$(OLD comet show-node-id --home "$(home_of "$i")"); done
peers_except() {
  out=""
  for j in 0 1 2 3; do
    [ "$j" = "$1" ] && continue
    out="$out${out:+,}${NODEID[$j]}@127.0.0.1:$(port "$j" 56)"
  done
  echo "$out"
}
for i in 0 1 2 3 4; do configure "$(home_of "$i")" "$i" "$(peers_except "$i")"; done
ok "genesis with four validators; node 4 is a full node peered with them"

# ---------------------------------------------------------------------------
step "Running v4.2.0 on the four validators"

for i in 0 1 2 3; do start "$i" "$OLD_BINARY" "$RUN_DIR/node$i-v4.2.0.log"; done
wait_node 0 3 120
ok "v4.2.0 produces blocks"

# The shared helpers talk to node 0.
RPC=$(port 0 57); REST=$(port 0 17); NODE="tcp://127.0.0.1:$RPC"
old_chain_activity

vote_yes() {
  for i in 0 1 2 3; do
    HOME_DIR=$(home_of "$i") tx "$OLD_BINARY" "validator $i votes yes" gov vote "$1" yes --from "val$i" $FEES
  done
}
PROPOSAL_KEY=val0
propose_upgrade

# ---------------------------------------------------------------------------
step "Waiting for the four v4.2.0 validators to halt at height $UPGRADE_HEIGHT"

for i in 0 1 2 3; do
  waited=0
  while ! grep -qF "UPGRADE \"$UPGRADE_NAME\" NEEDED" "$RUN_DIR/node$i-v4.2.0.log"; do
    alive "$i" || die "validator $i exited without UPGRADE \"$UPGRADE_NAME\" NEEDED"
    [ $waited -ge 240 ] && die "validator $i: no UPGRADE \"$UPGRADE_NAME\" NEEDED after 240s"
    sleep 1; waited=$((waited+1))
  done
  [ "$(app_height_of "$i")" -eq $(( UPGRADE_HEIGHT - 1 )) ] || die "validator $i committed height $(app_height_of "$i"), expected $(( UPGRADE_HEIGHT - 1 ))"
done
ok "all four logged UPGRADE \"$UPGRADE_NAME\" NEEDED, each with last committed height $(( UPGRADE_HEIGHT - 1 ))"
SUPPLY_BEFORE=$(supply "$OLD_BINARY")
RECEIVER_BEFORE=$(balance "$OLD_BINARY" "$RECEIVER")
ok "supply $SUPPLY_BEFORE, receiving address balance $RECEIVER_BEFORE"

# ---------------------------------------------------------------------------
step "Validators 0 to 2 switch to the new binary; validator 3 stays on v4.2.0"

for i in 0 1 2; do
  stop "$i"
  start "$i" "$(new_bin_of "$i")" "$RUN_DIR/node$i-v4.3.log"
done
check_upgrade_block 0 120
check_upgrade_block 1 120
check_upgrade_block 2 120
LAG_TO=$(( UPGRADE_HEIGHT + LAG_BLOCKS ))
for i in 0 1 2; do wait_node "$i" "$LAG_TO" 300; done
ok "validators 0 to 2 (90% of the power) produce blocks to height $LAG_TO without validator 3"
[ "$(app_height_of $LAGGARD)" -eq $(( UPGRADE_HEIGHT - 1 )) ] || die "validator 3 on v4.2.0 is at app height $(app_height_of $LAGGARD), expected $(( UPGRADE_HEIGHT - 1 ))"
[ -z "$(executed $LAGGARD "$UPGRADE_HEIGHT")" ] || die "validator 3 on v4.2.0 executed the upgrade block"
if alive $LAGGARD; then L3STATE="running, halted"; else L3STATE="exited"; fi
# The upgrade block itself may carry validator 3's precommit: v4.2.0 votes
# on the block before it executes it, and only executing it halts the node.
# No later block can.
case ",$(signers "$UPGRADE_HEIGHT")," in *",${CONSADDR[$LAGGARD]},"*) L3H="its precommit is in the upgrade block's commit" ;; *) L3H="its precommit is not in the upgrade block's commit" ;; esac
count_signed $(( UPGRADE_HEIGHT + 1 )) $(( LAG_TO - 1 ))
[ "${SIGNED[$LAGGARD]}" = 0 ] || die "validator 3 on v4.2.0 signed ${SIGNED[$LAGGARD]} of blocks $(( UPGRADE_HEIGHT + 1 )) to $(( LAG_TO - 1 ))"
for i in 0 1 2; do
  [ $(( SIGNED[i] * 3 )) -ge $(( (LAG_BLOCKS - 1) * 2 )) ] || die "validator $i signed only ${SIGNED[$i]} of the $(( LAG_BLOCKS - 1 )) blocks"
done
ok "validator 3 on v4.2.0 ($L3STATE): app height stays $(( UPGRADE_HEIGHT - 1 )), signed none of blocks $(( UPGRADE_HEIGHT + 1 )) to $(( LAG_TO - 1 )) ($L3H); validators 0 to 2 signed ${SIGNED[0]}, ${SIGNED[1]} and ${SIGNED[2]} of those $(( LAG_BLOCKS - 1 ))"

stop $LAGGARD
start $LAGGARD "$(new_bin_of $LAGGARD)" "$RUN_DIR/node$LAGGARD-v4.3.log"
check_upgrade_block $LAGGARD 120
TIP=$(height_of 0)
wait_node $LAGGARD "$TIP" 300
ok "validator 3 switched binary and caught up to height $TIP"

# ---------------------------------------------------------------------------
step "Every validator computes the same state"

JOINED=$(( TIP + 1 ))
for i in 0 1 2 3; do wait_node "$i" $(( JOINED + SAME_BLOCKS + 1 )) 300; done
compare "$UPGRADE_HEIGHT" $(( JOINED + SAME_BLOCKS )) 1 2 3
count_signed "$JOINED" $(( JOINED + SAME_BLOCKS - 1 ))
for i in 0 1 2 3; do
  [ $(( SIGNED[i] * 3 )) -ge $(( SAME_BLOCKS * 2 )) ] || die "validator $i signed only ${SIGNED[$i]} of the $SAME_BLOCKS blocks from $JOINED"
done
ok "upgrade block $UPGRADE_HEIGHT: app hash $(executed 0 "$UPGRADE_HEIGHT") on all four validators"
ok "heights $UPGRADE_HEIGHT to $(( JOINED + SAME_BLOCKS )): each validator's own executed app hash is the same"
ok "heights $JOINED to $(( JOINED + SAME_BLOCKS - 1 )) ($SAME_BLOCKS blocks): validators 0 to 3 signed ${SIGNED[0]}, ${SIGNED[1]}, ${SIGNED[2]} and ${SIGNED[3]} of them"
# The same height at the same moment: stop nothing, read all four, retry
# until a read lands between blocks.
for _ in $(seq 1 20); do
  hs=""; for i in 0 1 2 3; do hs="$hs $(app_height_of "$i")"; done
  set -- $hs
  [ "$1" = "$2" ] && [ "$2" = "$3" ] && [ "$3" = "$4" ] && break
  sleep 0.3
done
[ "$1" = "$2" ] && [ "$2" = "$3" ] && [ "$3" = "$4" ] || die "the validators' app heights differ:$hs"
SAMEH=$1
hashes=""; for i in 0 1 2 3; do hashes="$hashes $(curl -s "$(rpc_of "$i")/abci_info" | jq -r '.result.response.last_block_app_hash')"; done
set -- $hashes
[ "$1" = "$2" ] && [ "$2" = "$3" ] && [ "$3" = "$4" ] || die "app hashes at height $SAMEH differ:$hashes"
ok "abci_info: all four at app height $SAMEH, app hash $1"

# ---------------------------------------------------------------------------
PROPOSER=$(curl -s "$(rpc_of 0)/block?height=$UPGRADE_HEIGHT" | jq -r '.result.block.header.proposer_address')
Q_NODE=""
for i in 0 1 2; do
  [ "${CONSADDR[$i]}" = "$PROPOSER" ] && continue
  Q_NODE=$i; break
done
P_NODE="?"; for i in 0 1 2 3; do [ "${CONSADDR[$i]}" = "$PROPOSER" ] && P_NODE=$i; done
step "Verifying the upgrade from validator $Q_NODE (validator $P_NODE proposed block $UPGRADE_HEIGHT)"

RPC=$(port "$Q_NODE" 57); REST=$(port "$Q_NODE" 17); NODE="tcp://127.0.0.1:$RPC"
NEW_BIN=$(new_bin_of "$Q_NODE")
VERIFY_LOG="$RUN_DIR/node$Q_NODE-v4.3.log"
wait_for_height() { wait_node "$Q_NODE" "$1" "$2"; }
rpc_height() { height_of "$Q_NODE"; }
verify_upgrade

# ---------------------------------------------------------------------------
RESTART=1
[ "$RESTART" != "$Q_NODE" ] || RESTART=2
step "Validator $RESTART is stopped and restarted"

stop $RESTART
DOWN=$(height_of 0)
wait_node 0 $(( DOWN + 5 )) 60
start $RESTART "$(new_bin_of $RESTART)" "$RUN_DIR/node$RESTART-v4.3-restart.log"
wait_node $RESTART $(( DOWN + 5 )) 120
BACK=$(height_of 0)
wait_node 0 $(( BACK + 6 )) 60
wait_node $RESTART $(( BACK + 6 )) 60
compare $(( DOWN - 1 )) $(( BACK + 5 )) 1 2 3
count_signed $(( BACK + 1 )) $(( BACK + 5 ))
[ "${SIGNED[$RESTART]}" -ge 3 ] || die "validator $RESTART signed only ${SIGNED[$RESTART]} of the 5 blocks after its restart"
if grep -F "the limit rules" "$RUN_DIR/node$RESTART-v4.3-restart.log" > /dev/null; then
  die "validator $RESTART logged a limit-rule failure at restart: $(grep -m1 -F "the limit rules" "$RUN_DIR/node$RESTART-v4.3-restart.log")"
fi
ok "validator $RESTART stopped at ~$DOWN, restarted, executed the missed blocks to the same app hashes (to $(( BACK + 5 ))), signed ${SIGNED[$RESTART]} of the 5 blocks after it caught up; no start-up check failure logged"

# ---------------------------------------------------------------------------
step "Node 4 replays the chain from genesis: v4.2.0, then the new binary"

R4=$REPLAYER
start $R4 "$OLD_BINARY" "$RUN_DIR/node$R4-v4.2.0.log"
waited=0
while ! grep -qF "UPGRADE \"$UPGRADE_NAME\" NEEDED" "$RUN_DIR/node$R4-v4.2.0.log"; do
  [ $waited -ge 300 ] && die "node 4: no UPGRADE \"$UPGRADE_NAME\" NEEDED after 300s"
  sleep 1; waited=$((waited+1))
done
sleep 2
R4_OLD_HEIGHT=$(app_height_of $R4)
if alive $R4; then R4STATE="running, halted"; else R4STATE="exited"; fi
[ "$R4_OLD_HEIGHT" = "0" ] || [ "$R4_OLD_HEIGHT" -eq $(( UPGRADE_HEIGHT - 1 )) ] || die "node 4 on v4.2.0 committed height $R4_OLD_HEIGHT"
compare 2 $(( UPGRADE_HEIGHT - 1 )) $R4
ok "node 4 on v4.2.0 replayed heights 2 to $(( UPGRADE_HEIGHT - 1 )) to the validators' app hashes and halted ($R4STATE, app height ${R4_OLD_HEIGHT/#0/unreachable})"
stop $R4
start $R4 "$(new_bin_of $R4)" "$RUN_DIR/node$R4-v4.3.log"
check_upgrade_block $R4 300
TIP=$(height_of 0)
wait_node $R4 "$TIP" 600
for _ in $(seq 1 60); do
  [ "$(curl -s "$(rpc_of $R4)/status" | jq -r '.result.sync_info.catching_up')" = "false" ] && break
  sleep 1
done
R4TIP=$(app_height_of $R4)
wait_node 0 $(( R4TIP + 1 )) 30
compare "$UPGRADE_HEIGHT" "$R4TIP" $R4
ok "node 4 replayed the upgrade block $UPGRADE_HEIGHT to app hash $(executed $R4 "$UPGRADE_HEIGHT"), the validators' hash"
ok "node 4 at the tip, height $R4TIP: app hash $(executed $R4 "$R4TIP"), the validators' hash, every height between matching"

# ---------------------------------------------------------------------------
step "Export, validate, and a fresh network from the export"

for i in 4 3 2 1 0; do stop "$i"; done
EXPORT="$RUN_DIR/export.json"
"$(new_bin_of 2)" export --home "$(home_of 2)" --output-document "$EXPORT" > "$RUN_DIR/export.log" 2>&1 || die "tscd export refused: $(tail -5 "$RUN_DIR/export.log")"
EXPORT_HEIGHT=$(jq -r '.initial_height' "$EXPORT")
ok "tscd export from validator 2's home: $(du -h "$EXPORT" | cut -f1), initial_height $EXPORT_HEIGHT"
"$NEW_BIN" genesis validate "$EXPORT" > "$RUN_DIR/validate.log" 2>&1 || die "tscd genesis validate refused the export: $(tail -5 "$RUN_DIR/validate.log")"
ok "tscd genesis validate: $(tail -1 "$RUN_DIR/validate.log")"

for i in 0 1 2 3; do
  j=$(( i + 5 ))
  H=$(home_of $j)
  "$NEW_BIN" init "export$i" --chain-id "$CHAIN_ID" --home "$H" > /dev/null 2>&1
  cp "$(home_of "$i")/config/priv_validator_key.json" "$(home_of "$i")/config/node_key.json" "$H/config/"
  cp "$EXPORT" "$H/config/genesis.json"
  NODEID[$j]=${NODEID[$i]}
done
peers_export() {
  out=""
  for j in 5 6 7 8; do
    [ "$j" = "$1" ] && continue
    out="$out${out:+,}${NODEID[$j]}@127.0.0.1:$(port "$j" 56)"
  done
  echo "$out"
}
for j in 5 6 7 8; do configure "$(home_of $j)" "$j" "$(peers_export $j)"; done
for j in 5 6 7 8; do start "$j" "$NEW_BIN" "$RUN_DIR/node$j-export.log"; done
for j in 5 6 7 8; do wait_node "$j" $(( EXPORT_HEIGHT + 5 )) 180; done
for h in $(seq "$EXPORT_HEIGHT" $(( EXPORT_HEIGHT + 4 ))); do
  want=$(executed 5 "$h")
  [ -n "$want" ] || die "the exported network's node 5 has no executed block line for height $h"
  for j in 6 7 8; do
    [ "$(executed $j "$h")" = "$want" ] || die "the exported network: app hash at $h differs on node $j"
  done
done
ok "a fresh four-node network from the export produced heights $EXPORT_HEIGHT to $(( EXPORT_HEIGHT + 4 )) with the same app hashes"
EXP_TYPES=$("$NEW_BIN" q distro distribution-types --node "tcp://127.0.0.1:$(port 5 57)" -o json | jq -c '[.entries[] | {id: .distribution_type.id, start_day: .distribution_type.start_day, last_finalized_day: .state.last_finalized_day}]')
ok "the exported network's distribution types: $EXP_TYPES"
for j in 5 6 7 8; do stop "$j"; done

# ---------------------------------------------------------------------------
step "SUCCESS: v4.2.0 -> $UPGRADE_NAME on four validators and a replaying node, $CHAIN_ID"
echo "upgrade height: $UPGRADE_HEIGHT on $UPGRADE_DATE; app hash $(executed 0 "$UPGRADE_HEIGHT"); distro first date $FIRST_DATE"
echo "run directory:  $RUN_DIR"
