#!/bin/bash
# Rehearse the v4.2.0 -> v4.3 software upgrade end to end on a local
# single-validator chain, with real binaries and no Docker:
#
#   1. a chain is initialized and run by the released v4.2.0 binary, with
#      state shaped like mainnet where the v4.3 handler reads it (the removed
#      x/distro's params, the license and node catalog, an operator with
#      licenses and an active node, x/network's gasless settings);
#   2. on v4.2.0: the old distro module's last mint (everything its schedule
#      allows today), a zero-fee status update the old way, and a
#      governance software-upgrade proposal named v4.3, passed;
#   3. the old node halts at the plan height with UPGRADE "v4.3" NEEDED;
#   4. the binary built from this working tree takes over, applies the
#      upgrade and keeps producing blocks;
#   5. the result is checked against what the handler must leave (see the
#      "Verifying" steps), and the script fails on any miss.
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
# `make build DISTRO_LOCAL_FIRST_DATE=<the UTC day after today>` and copied
# into the run directory. NEW_BINARY=/path skips the build; its compiled
# first date is checked either way (through `tscd init`), and the script
# refuses a binary built for another date.
#
# The clock. The new module's first date must be the UTC day after the day
# the upgrade block lands on, and the old module's last mint must land the
# same day as the upgrade. The script computes both dates when it starts and
# refuses to run when fewer than MIN_MINUTES_BEFORE_MIDNIGHT (default 20)
# minutes remain before 00:00 UTC; it checks again after the build and
# after the upgrade that the day did not change.
#
# The chain ID must not be in the distro first-date table
# (app/distro_first_dates.go: tsc_87878-1, tsc_8878788-4): such a chain takes
# its first date from DISTRO_LOCAL_FIRST_DATE, which is what makes this
# rehearsal possible.
#
# Everything goes in a new directory under WORK_DIR (default
# build/upgrade-test-v4.3 in this repo), named after the start time;
# nothing is deleted. Ports default to a 46xxx range. KEEP_RUNNING=true leaves
# the upgraded node running at the end.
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

NODE_PID=""
die() { echo >&2 ""; echo >&2 "FAILED: $*"; exit 1; }
step() { echo ""; echo "=== $* ==="; }
ok() { echo "  ok: $*"; }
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

# day_to_date prints the YYYY-MM-DD of a day number (days since 1970-01-01).
day_to_date() {
  s=$(( $1 * 86400 ))
  date -u -r "$s" +%Y-%m-%d 2>/dev/null || date -u -d "@$s" +%Y-%m-%d
}
# rfc3339_day prints the day number of an RFC 3339 UTC time from a node.
rfc3339_day() {
  d=${1%%T*}
  for i in $(seq 0 4); do
    [ "$(day_to_date $(( NOW_DAY + 2 - i )))" = "$d" ] && { echo $(( NOW_DAY + 2 - i )); return; }
  done
  echo "unknown"
}

# ---------------------------------------------------------------------------
step "Dates"

NOW=$(date -u +%s)
NOW_DAY=$(( NOW / 86400 ))
SECS_LEFT=$(( 86400 - NOW % 86400 ))
UPGRADE_DAY=$NOW_DAY
UPGRADE_DATE=$(day_to_date $UPGRADE_DAY)
FIRST_DAY=$(( UPGRADE_DAY + 1 ))
FIRST_DATE=$(day_to_date $FIRST_DAY)
echo "now:             $(date -u +%Y-%m-%dT%H:%M:%SZ) ($(( SECS_LEFT / 60 )) minutes before 00:00 UTC)"
echo "upgrade day:     $UPGRADE_DATE (day $UPGRADE_DAY)"
echo "distro first day: $FIRST_DATE (day $FIRST_DAY)"
[ $SECS_LEFT -ge $(( MIN_MINUTES_BEFORE_MIDNIGHT * 60 )) ] || \
  die "only $(( SECS_LEFT / 60 )) minutes remain before 00:00 UTC; the mint and the upgrade must land on the same UTC day. Run again after midnight UTC, or lower MIN_MINUTES_BEFORE_MIDNIGHT."

mkdir -p "$RUN_DIR"
echo "run directory:   $RUN_DIR"

# ---------------------------------------------------------------------------
step "Binaries"

OLD_VERSION=$("$OLD_BINARY" version 2>&1 | head -1)
[ "$OLD_VERSION" = "4.2.0" ] || die "OLD_BINARY reports version \"$OLD_VERSION\", expected 4.2.0"
ok "old binary $OLD_BINARY: version $OLD_VERSION"

NEW_BIN="$RUN_DIR/tscd-v4.3"
if [ -n "$NEW_BINARY" ]; then
  cp "$NEW_BINARY" "$NEW_BIN"
else
  make -C "$REPO_ROOT" build DISTRO_LOCAL_FIRST_DATE="$FIRST_DATE"
  cp "$REPO_ROOT/build/tscd" "$NEW_BIN"
fi
# The first date compiled in: tscd init writes it as algorithm version 1's
# effective day for a chain not in the table.
"$NEW_BIN" init probe --chain-id "$CHAIN_ID" --home "$RUN_DIR/probe" > /dev/null 2>&1
COMPILED_DAY=$(jq -r '.app_state.distro.algorithm_versions[0].effective_day' "$RUN_DIR/probe/config/genesis.json")
[ "$COMPILED_DAY" = "$FIRST_DAY" ] || \
  die "the new binary's distro first day is $COMPILED_DAY ($(day_to_date "$COMPILED_DAY" 2>/dev/null || true)), expected $FIRST_DAY ($FIRST_DATE): build it with DISTRO_LOCAL_FIRST_DATE=$FIRST_DATE"
ok "new binary $NEW_BIN: version $("$NEW_BIN" version 2>&1 | head -1), distro first date $FIRST_DATE"
[ $(( $(date -u +%s) / 86400 )) -eq $UPGRADE_DAY ] || die "the UTC day changed during the build; run again"

# ---------------------------------------------------------------------------
step "Genesis on v4.2.0 for $CHAIN_ID"

if curl -s "http://127.0.0.1:$RPC/status" > /dev/null 2>&1; then
  die "something already serves RPC on port $RPC: stop it or set RPC="
fi

OLD() { "$OLD_BINARY" "$@"; }
add_key() {
  echo "$2" | OLD keys add "$1" --keyring-backend $KEYRING --algo $KEYALGO --home "$HOME_DIR" --recover > /dev/null 2>&1
  OLD keys show "$1" -a --keyring-backend $KEYRING --home "$HOME_DIR"
}
# Test mnemonics, for this local chain only.
VAL=$(add_key validator "virus dinner recipe bid ripple amateur zebra frown flip walk acquire leopard poverty picture diamond pitch fresh talent color taste series faculty employ crew")
OWNER=$(add_key owner "color drastic bachelor local mansion twenty grace camera circle hover ensure civil finger walnut yellow myth sort pottery sustain midnight punch card village clever")
RECEIVER=$(add_key receiver "effort shift garlic pledge tiny where theme advice palm lift elephant giant erase critic off naive neutral person bone silly fall coconut ask boost")
OPERATOR=$(add_key operator "decorate bright ozone fork gallery riot bus exhaust worth way bone indoor calm squirrel merry zero scheme cotton until shop any excess stage laundry")
ACTKEY=$(add_key activation "wealth flavor believe regret funny network recall kiss grape useless pepper cram hint member few certain unveil rather brick bargain curious require crowd raise")
NODEKEY=$(add_key node "tilt steel wet bottom afraid return thrive wrestle camera bitter tape pretty")
echo "validator $VAL"
echo "owner (license, network; old distro minting address) $OWNER"
echo "receiver (old distro receiving address) $RECEIVER"
echo "operator $OPERATOR, activation key $ACTKEY, node $NODEKEY"

OLD init localvalidator --chain-id "$CHAIN_ID" --default-denom $DENOM --home "$HOME_DIR" > /dev/null 2>&1
G="$HOME_DIR/config/genesis.json"
gen() { jq "$1" "$G" > "$G.tmp" && mv "$G.tmp" "$G"; }

# Core modules, as scripts/test_node.sh at v4.2.0 sets them.
gen '.consensus_params["block"]["max_gas"]="100000000"'
gen ".app_state.gov.params.min_deposit=[{\"denom\":\"$DENOM\",\"amount\":\"1000000\"}]"
gen ".app_state.gov.params.expedited_min_deposit=[{\"denom\":\"$DENOM\",\"amount\":\"5000000\"}]"
gen ".app_state.gov.params.voting_period=\"$VOTING_PERIOD\""
gen ".app_state.gov.params.expedited_voting_period=\"$EXPEDITED_VOTING_PERIOD\""
gen ".app_state.bank.denom_metadata=[{\"description\":\"The native staking token of Trusted Smart Chain\",\"denom_units\":[{\"denom\":\"$DENOM\",\"exponent\":0,\"aliases\":[\"atsc\"]},{\"denom\":\"TSC\",\"exponent\":18}],\"base\":\"$DENOM\",\"display\":\"TSC\",\"name\":\"Trusted Smart Chain\",\"symbol\":\"TSC\"}]"
gen ".app_state.evm.params.evm_denom=\"$DENOM\""
gen '.app_state.feemarket.params.no_base_fee=true'
gen '.app_state.feemarket.params.base_fee="0.000000000000000000"'
gen ".app_state.feemarket.params.min_gas_price=\"$GAS_PRICE\""
gen ".app_state.staking.params.bond_denom=\"$DENOM\""
gen '.app_state.staking.params.min_commission_rate="0.050000000000000000"'
gen ".app_state.crisis.constant_fee={\"denom\":\"$DENOM\",\"amount\":\"1000\"}"
gen '.consensus.params.abci.vote_extensions_enable_height="1"'
gen '.app_state.tokenfactory.params.denom_creation_fee=[]'
gen '.app_state.tokenfactory.params.denom_creation_gas_consume=100000'

# The removed x/distro, as mainnet holds it: start 2025-03-29, 48-month
# halving, aTSC; the minting and receiving addresses are keys of this run.
gen ".app_state.distro.params={\"minting_address\":\"$OWNER\",\"receiving_address\":\"$RECEIVER\",\"denom\":\"$DENOM\",\"distribution_start_date\":\"2025-03-29\",\"months_in_halving_period\":\"48\"}"

# x/license and x/network: owner, the node license types, the node types
# bound to them, the owner's grants, and mainnet's gasless settings (the
# three fields v4.3 removes).
gen ".app_state.license.params.owner=\"$OWNER\""
gen ".app_state.network.params.owner=\"$OWNER\""
gen '.app_state.license.license_types=[{"id":"tsc.node.trust","transferrable":false,"max_supply":"240000","issued_count":"0","active_count":"0","revoked_count":"0"},{"id":"tsc.node.nano","transferrable":false,"max_supply":"200000","issued_count":"0","active_count":"0","revoked_count":"0"}]'
gen '.app_state.network.node_types=[{"id":"tsc.trust","license_type_id":"tsc.node.trust"},{"id":"tsc.nano","license_type_id":"tsc.node.nano"}]'
gen ".app_state.license.grants=[{\"grantee\":\"$OWNER\",\"action\":\"type.create\",\"scope\":\"\"},{\"grantee\":\"$OWNER\",\"action\":\"issue\",\"scope\":\"tsc.node.trust\"},{\"grantee\":\"$OWNER\",\"action\":\"revoke\",\"scope\":\"tsc.node.trust\"},{\"grantee\":\"$OWNER\",\"action\":\"issue\",\"scope\":\"tsc.node.nano\"},{\"grantee\":\"$OWNER\",\"action\":\"revoke\",\"scope\":\"tsc.node.nano\"}]"
gen ".app_state.network.grants=[{\"grantee\":\"$OWNER\",\"action\":\"nodetype.create\",\"scope\":\"\"}]"
gen ".app_state.network.params.deauthorize_fee=[{\"denom\":\"$DENOM\",\"amount\":\"10000000000000000\"}]"
gen '.app_state.network.params.max_gasless_gas="700000"'
gen '.app_state.network.params.max_gasless_msgs="10"'
gen '.app_state.network.params.max_gasless_tx_bytes="50000"'

# 2,000,000 TSC in all: under the 21,000,000 cap and under what the old
# schedule allows by now, so the last mint has something to mint.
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

rpc_height() {
  h=$(curl -s "http://127.0.0.1:$RPC/status" 2>/dev/null | jq -r '.result.sync_info.latest_block_height // "0"' 2>/dev/null) || h=0
  case "$h" in ''|null) h=0 ;; esac
  echo "$h"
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
block_time() { curl -s "http://127.0.0.1:$RPC/block?height=$1" | jq -r '.result.block.header.time'; }

# result <bin> <broadcast json>: "code|log" of the tx: its CheckTx result when
# refused there, else its result in a block.
result() {
  bin=$1; out=$2
  code=$(echo "$out" | jq -r '.code // empty' 2>/dev/null)
  [ -n "$code" ] || { echo "-1|$out"; return; }
  if [ "$code" != "0" ]; then echo "$code|$(echo "$out" | jq -r '.raw_log')"; return; fi
  hash=$(echo "$out" | jq -r '.txhash')
  for _ in $(seq 1 30); do
    tx=$("$bin" q tx "$hash" --node "$NODE" -o json 2>/dev/null) && {
      echo "$(echo "$tx" | jq -r '.code')|$(echo "$tx" | jq -r '.raw_log')"; return; }
    sleep 1
  done
  echo "-2|tx $hash never landed"
}
# tx <bin> <label> <args...>: a CLI tx that must succeed.
tx() {
  bin=$1; label=$2; shift 2
  out=$("$bin" tx "$@" --keyring-backend $KEYRING --home "$HOME_DIR" --chain-id "$CHAIN_ID" --node "$NODE" -y -o json 2>&1) || true
  r=$(result "$bin" "$out")
  [ "${r%%|*}" = "0" ] || die "$label: $r"
  ok "$label"
}
# json_tx <bin> <signer> <gas> <fee coins JSON> <msg JSON>: signs and
# broadcasts a tx whose msg has no CLI command, and echoes "code|log".
json_tx() {
  bin=$1; signer=$2; gas=$3; fee=$4; msg=$5
  f="$RUN_DIR/tx-$(date +%s)-$RANDOM"
  echo "{\"body\":{\"messages\":[$msg],\"memo\":\"\",\"timeout_height\":\"0\",\"extension_options\":[],\"non_critical_extension_options\":[]},\"auth_info\":{\"signer_infos\":[],\"fee\":{\"amount\":$fee,\"gas_limit\":\"$gas\",\"payer\":\"\",\"granter\":\"\"}},\"signatures\":[]}" > "$f.json"
  "$bin" tx sign "$f.json" --from "$signer" --keyring-backend $KEYRING --home "$HOME_DIR" --chain-id "$CHAIN_ID" --node "$NODE" -o json > "$f.signed.json" 2> "$f.err" \
    || { echo "-3|sign failed: $(cat "$f.err")"; return; }
  out=$("$bin" tx broadcast "$f.signed.json" --node "$NODE" -o json 2>&1) || true
  result "$bin" "$out"
}
supply() { "$1" q bank total-supply-of $DENOM --node "$NODE" -o json "${@:2}" | jq -r '.amount.amount // .amount'; }
balance() { "$1" q bank balance "$2" $DENOM --node "$NODE" -o json | jq -r '.balance.amount'; }
status_msg() {
  echo "{\"@type\":\"/network.v1.MsgUpdateNodeStatus\",\"node_address\":\"$NODEKEY\",\"payload\":{\"device\":\"rehearsal\",\"os\":\"linux\",\"hostname\":\"node-$1\",\"node_info\":\"v4.3 rehearsal\",\"workloads\":[],\"memory\":\"\",\"cpu\":\"\",\"storage\":\"\"}}"
}

# ---------------------------------------------------------------------------
step "Running v4.2.0"

start_node "$OLD_BINARY" "$OLD_LOG"
echo "pid $NODE_PID, log $OLD_LOG"
wait_for_height 3 120 > /dev/null
ok "v4.2.0 produces blocks"

# An operator with licenses and an active node, through real transactions.
tx "$OLD_BINARY" "issue 1 tsc.node.trust and 2 tsc.node.nano licenses to the operator" \
  license issue-licenses "tsc.node.trust:$OPERATOR:1:$UPGRADE_DATE" "tsc.node.nano:$OPERATOR:2:$UPGRADE_DATE" --from owner $FEES
tx "$OLD_BINARY" "the operator authorizes an activation key" network authorize-activation-key "$ACTKEY" --from operator $FEES
tx "$OLD_BINARY" "the activation key activates the trust node" network activate-node "$OPERATOR" "$NODEKEY" tsc.trust --from activation $FEES
NODE_STATUS=$(OLD q network node "$NODEKEY" --node "$NODE" -o json | jq -r '.node.status')
echo "  node status: $NODE_STATUS"

# A zero-fee status update the old way: zero fee, gas under max_gasless_gas.
before=$(balance "$OLD_BINARY" "$NODEKEY")
r=$(json_tx "$OLD_BINARY" node 200000 '[]' "$(status_msg old)")
[ "${r%%|*}" = "0" ] || die "zero-fee status update on v4.2.0: $r"
[ "$(balance "$OLD_BINARY" "$NODEKEY")" = "$before" ] || die "the zero-fee status update on v4.2.0 paid a fee"
ok "zero-fee status update on v4.2.0 (gas 200000, no fee)"

# The old module's last mint: everything its schedule allows today. The
# old limit is on the total supply: 10,500,000 TSC per 1,461-day period from
# 2025-03-29, pro rata by days elapsed counting today, so today's limit is
# 10500000e18 * (today - 20176 + 1) / 1461.
LIMIT=$(echo "10500000${E18} * ($UPGRADE_DAY - 20176 + 1) / 1461" | bc)
SUPPLY=$(supply "$OLD_BINARY")
MINT=$(echo "$LIMIT - $SUPPLY" | bc)
echo "  old schedule's limit today $LIMIT, supply $SUPPLY, mint $MINT"
[ "$(echo "$MINT > 0" | bc)" = "1" ] || die "nothing to mint: supply $SUPPLY is at the limit $LIMIT"
tx "$OLD_BINARY" "the last MsgMint, $MINT $DENOM" distro mint "$MINT" --from owner $FEES
[ "$(supply "$OLD_BINARY")" = "$LIMIT" ] || die "after the mint the supply is $(supply "$OLD_BINARY"), expected $LIMIT"
ok "supply is now the old schedule's limit for $UPGRADE_DATE: $LIMIT"
out=$(OLD tx distro mint 1 --from owner $FEES --keyring-backend $KEYRING --home "$HOME_DIR" --chain-id "$CHAIN_ID" --node "$NODE" -y -o json 2>&1) || true
r=$(result "$OLD_BINARY" "$out")
[ "${r%%|*}" != "0" ] || die "a mint of 1 $DENOM more went through"
ok "one $DENOM more is refused: ${r#*|}"
MINT_HEIGHT=$(rpc_height)
MINT_DAY=$(rfc3339_day "$(block_time "$MINT_HEIGHT")")
[ "$MINT_DAY" = "$UPGRADE_DAY" ] || die "the mint landed on day $MINT_DAY, not the upgrade day $UPGRADE_DAY"

# ---------------------------------------------------------------------------
step "Governance: software upgrade \"$UPGRADE_NAME\""

UPGRADE_HEIGHT=$(( $(rpc_height) + UPGRADE_DELTA ))
out=$(OLD tx upgrade software-upgrade "$UPGRADE_NAME" --title "$UPGRADE_NAME" --summary "Upgrade to $UPGRADE_NAME" \
  --upgrade-height "$UPGRADE_HEIGHT" --upgrade-info "rehearsal" --no-validate --deposit 10000000$DENOM \
  --from validator $FEES --keyring-backend $KEYRING --home "$HOME_DIR" --chain-id "$CHAIN_ID" --node "$NODE" -y -o json 2>&1) || true
r=$(result "$OLD_BINARY" "$out")
[ "${r%%|*}" = "0" ] || die "submit the proposal: $r"
PROP_ID=$(OLD q gov proposals --node "$NODE" -o json | jq -r '.proposals[-1].id')
ok "proposal $PROP_ID for height $UPGRADE_HEIGHT"
tx "$OLD_BINARY" "the validator votes yes" gov vote "$PROP_ID" yes --from validator $FEES
waited=0
while :; do
  STATUS=$(OLD q gov proposal "$PROP_ID" --node "$NODE" -o json | jq -r '.proposal.status // .status')
  case "$STATUS" in
    *PASSED) break ;;
    *REJECTED|*FAILED) die "proposal $PROP_ID: $STATUS" ;;
  esac
  [ $waited -ge 120 ] && die "proposal $PROP_ID still $STATUS after 120s"
  sleep 2; waited=$((waited+2))
done
ok "proposal $PROP_ID passed"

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
ok "last v4.2.0 height $LAST_HEIGHT, supply $SUPPLY_BEFORE"
kill "$NODE_PID"; wait "$NODE_PID" 2>/dev/null || true; NODE_PID=""
[ "$(jq -r '.name' "$HOME_DIR/data/upgrade-info.json")" = "$UPGRADE_NAME" ] || die "upgrade-info.json does not name $UPGRADE_NAME"

# ---------------------------------------------------------------------------
step "Running v4.3"

start_node "$NEW_BIN" "$NEW_LOG"
echo "pid $NODE_PID, log $NEW_LOG"
wait_for_height $(( UPGRADE_HEIGHT + 3 )) 120 > /dev/null
ok "blocks continue past the upgrade height (at $(rpc_height))"

NEW() { "$NEW_BIN" "$@"; }
Q() { NEW q "$@" --node "$NODE" -o json; }

step "Verifying the upgrade"

grep -q "Replaced the distro module" "$NEW_LOG" || die "no \"Replaced the distro module\" in $NEW_LOG"
ok "log: $(grep -m1 "Replaced the distro module" "$NEW_LOG" | sed 's/\x1b\[[0-9;]*m//g' | cut -c1-300)"
APPLIED=$(Q upgrade applied "$UPGRADE_NAME" | jq -r '.height // .header.height')
[ "$APPLIED" = "$UPGRADE_HEIGHT" ] || die "applied at $APPLIED, expected $UPGRADE_HEIGHT"
ok "x/upgrade: $UPGRADE_NAME applied at height $APPLIED"
UPGRADE_BLOCK_DAY=$(rfc3339_day "$(block_time "$UPGRADE_HEIGHT")")
[ "$UPGRADE_BLOCK_DAY" = "$UPGRADE_DAY" ] || die "the upgrade block is on day $UPGRADE_BLOCK_DAY, not $UPGRADE_DAY"
ok "the upgrade block ($(block_time "$UPGRADE_HEIGHT")) is on $UPGRADE_DATE, the day before the first date"

VERSIONS=$(Q upgrade module-versions)
for mv in distro:1 network:3 license:4; do
  got=$(echo "$VERSIONS" | jq -r ".module_versions[] | select(.name==\"${mv%%:*}\") | .version")
  [ "$got" = "${mv#*:}" ] || die "module version of ${mv%%:*} is $got, expected ${mv#*:}"
done
ok "module versions: distro 1, network 3, license 4"

OLD_ROUTE=$(curl -s "http://127.0.0.1:$REST/tsc/distro/v1/params")
echo "$OLD_ROUTE" | jq -e '.code == 12' > /dev/null || die "the old route /tsc/distro/v1/params answered: $OLD_ROUTE"
ok "REST /tsc/distro/v1/params: $(echo "$OLD_ROUTE" | jq -c .)"
curl -s "http://127.0.0.1:$REST/nodelabs/distro/params" | jq -e '.params.owner' > /dev/null || die "REST /nodelabs/distro/params does not answer"
ok "REST /nodelabs/distro/params answers"

ES=$(Q distro emission-settings)
[ "$(echo "$ES" | jq -r '.emission_settings.emitted_before')" = "$SUPPLY_BEFORE" ] || die "emitted_before is $(echo "$ES" | jq -r '.emission_settings.emitted_before'), expected $SUPPLY_BEFORE"
[ "$(echo "$ES" | jq -r '.emission_settings.supply_cap')" = "21000000${E18}" ] || die "supply_cap: $(echo "$ES" | jq -c .)"
[ "$(echo "$ES" | jq -r '.emission_settings.base_decimals')" = "18" ] || die "base_decimals: $(echo "$ES" | jq -c .)"
ok "emission settings: $(echo "$ES" | jq -c .emission_settings) (emitted_before = the supply before the upgrade)"

TYPES=$(Q distro distribution-types)
[ "$(echo "$TYPES" | jq -r '[.entries[].distribution_type.id] | sort | join(",")')" = "network,staking" ] || die "distribution types: $(echo "$TYPES" | jq -c '[.entries[].distribution_type.id]')"
for d in $(echo "$TYPES" | jq -r '.entries[].distribution_type.start_day'); do
  [ "$d" = "$FIRST_DAY" ] || die "a distribution type starts on day $d, expected $FIRST_DAY"
done
ok "distribution types network and staking, both from $FIRST_DATE (day $FIRST_DAY)"
AV=$(Q distro algorithm-versions | jq -c '.algorithm_versions')
[ "$(echo "$AV" | jq -r '.[0].effective_day')" = "$FIRST_DAY" ] || die "algorithm versions: $AV"
ok "algorithm versions: $AV"

VS=$(Q license vote-settings | jq -c '.vote_settings')
[ "$(echo "$VS" | jq -r '[.weights[] | "\(.license_type_id)=\(.weight)"] | sort | join(",")')" = "tsc.node.nano=5,tsc.node.trust=100" ] || die "license vote weights: $VS"
[ "$(echo "$VS" | jq -r '.max_weight_per_holder')" = "20000" ] || die "license vote cap: $VS"
ok "license vote settings: $VS"
W=$(Q license holder-vote-weight "$OPERATOR" 2>/dev/null | jq -c . || echo "(no query)")
echo "  operator's vote weight: $W"

DOWNER=$(Q distro params | jq -r '.params.owner')
LOWNER=$(Q license params | jq -r '.params.owner')
[ "$DOWNER" = "$LOWNER" ] && [ "$DOWNER" = "$OWNER" ] || die "distro owner $DOWNER, license owner $LOWNER"
ok "distro owner = license owner = $DOWNER"

NP=$(Q network params | jq -c '.params')
for f in max_gasless_gas max_gasless_msgs max_gasless_tx_bytes; do
  echo "$NP" | jq -e "has(\"$f\") | not" > /dev/null || die "x/network params still carry $f: $NP"
done
ok "x/network params without max_gasless_gas, max_gasless_msgs, max_gasless_tx_bytes: $NP"

# Zero-fee status updates under the fee-exemption gate. A one-status tx's
# limit is the base figure plus the status update's: 80,000 + 68,000 =
# 148,000 gas (feeexempt.DefaultBaseGas; x/network's status allowance, its
# measured 33,580 plus 10 gas per byte of its 2,048-byte size allowance,
# with headroom). Declared at that limit it is admitted; one gas over, or at
# 700,000 (the old max_gasless_gas, which the old path accepted), it is
# refused.
STATUS_LIMIT=148000
before=$(balance "$NEW_BIN" "$NODEKEY")
r=$(json_tx "$NEW_BIN" node $STATUS_LIMIT '[]' "$(status_msg at-limit)")
[ "${r%%|*}" = "0" ] || die "zero-fee status update declared at $STATUS_LIMIT: $r"
[ "$(balance "$NEW_BIN" "$NODEKEY")" = "$before" ] || die "the zero-fee status update paid a fee"
ok "zero-fee status update declared at $STATUS_LIMIT gas: accepted, nothing paid"
for gas in $(( STATUS_LIMIT + 1 )) 700000; do
  r=$(json_tx "$NEW_BIN" node $gas '[]' "$(status_msg "at-$gas")")
  [ "${r%%|*}" != "0" ] || die "a zero-fee status update declared at $gas gas was accepted"
  ok "zero-fee status update declared at $gas gas: refused (${r%%|*}: $(echo "${r#*|}" | cut -c1-200))"
done

S0=$(supply "$NEW_BIN")
r=$(json_tx "$NEW_BIN" owner 300000 "[{\"denom\":\"$DENOM\",\"amount\":\"$(( 300000 ))000000000\"}]" \
  "{\"@type\":\"/distro.v1.MsgMint\",\"amount\":\"1000000000000000000\",\"minter\":\"$OWNER\"}")
[ "${r%%|*}" != "0" ] || die "an old MsgMint went through on v4.3"
[ "$(supply "$NEW_BIN")" = "$S0" ] || die "the supply changed after the old MsgMint"
ok "old MsgMint refused (${r%%|*}: $(echo "${r#*|}" | cut -c1-200)), supply unchanged"

out=$(NEW tx distro authorize-voting-agent "$NODEKEY" --from operator --gas 300000 --keyring-backend $KEYRING --home "$HOME_DIR" --chain-id "$CHAIN_ID" --node "$NODE" -y -o json 2>&1) || true
r=$(result "$NEW_BIN" "$out")
[ "${r%%|*}" != "0" ] || die "authorizing a voting agent without a fee went through"
ok "authorize-voting-agent without a fee: refused (${r%%|*}: $(echo "${r#*|}" | cut -c1-200))"
tx "$NEW_BIN" "authorize-voting-agent with a fee" distro authorize-voting-agent "$NODEKEY" --from operator $FEES
AGENT=$(Q distro voting-agent "$NODEKEY" | jq -c .)
echo "$AGENT" | grep -q "$OPERATOR" || die "voting agent record: $AGENT"
ok "voting agent: $AGENT"

wait_for_height $(( $(rpc_height) + 2 )) 30 > /dev/null
ok "still producing blocks (at $(rpc_height))"

# ---------------------------------------------------------------------------
step "SUCCESS: v4.2.0 -> $UPGRADE_NAME rehearsed on $CHAIN_ID"
echo "upgrade height: $UPGRADE_HEIGHT on $UPGRADE_DATE; distro first date $FIRST_DATE"
echo "run directory:  $RUN_DIR"
if [ "$KEEP_RUNNING" != "false" ]; then
  echo "Leaving the node running: pid $NODE_PID, rpc $NODE. Stop it with: kill $NODE_PID"
  NODE_PID=""
fi
