# Shared by scripts/test_upgrade_v4_3.sh (one validator),
# scripts/test_upgrade_v4_3_multi.sh (four validators and a replaying node)
# and scripts/test_upgrade_v4_3_size.sh (mainnet-sized state): sourced by
# them, not run on its own. Each script sets DENOM before sourcing it, and
# the variables these functions read (CHAIN_ID, RUN_DIR, HOME_DIR, NODE, RPC,
# REST, BASE_PORT, PIDS, the binaries, the keys) before calling them.

# shellcheck shell=bash

die() { echo >&2 ""; echo >&2 "FAILED: $*"; exit 1; }
step() { echo ""; echo "=== $* ==="; }
ok() { echo "  ok: $*"; }

# The fee floor (feemarket min_gas_price), as on a real network, so that
# "without a fee" means refused.
GAS_PRICE=1000000000
FEES="--gas 400000 --gas-prices ${GAS_PRICE}${DENOM}"
E18=000000000000000000

# wait_upgrade_needed <log> <timeout s> <who> [command...]: waits for the old
# binary's UPGRADE "v4.3" NEEDED line in log; the command, if given, must
# succeed while waiting (the node is still running).
wait_upgrade_needed() {
  local log=$1 limit=$2 who=$3 waited=0
  shift 3
  while ! grep -qF "UPGRADE \"$UPGRADE_NAME\" NEEDED" "$log"; do
    [ $# -eq 0 ] || "$@" 2>/dev/null || die "$who exited without UPGRADE \"$UPGRADE_NAME\" NEEDED"
    [ $waited -ge "$limit" ] && die "$who: no UPGRADE \"$UPGRADE_NAME\" NEEDED after ${limit}s"
    sleep 1; waited=$((waited+1))
  done
}

# Node i of the multi-node scripts: its ports (BASE_PORT + 100*i + offset),
# home and RPC address, and the process control on PIDS.
port() { echo $(( BASE_PORT + 100 * $1 + $2 )); }
home_of() { echo "$RUN_DIR/node$1"; }
rpc_of() { echo "http://127.0.0.1:$(port "$1" 57)"; }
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

# dates_and_binaries works out the upgrade day and the first date, refuses to
# run too close to midnight, creates RUN_DIR, and prepares the new binary and
# (unless WRONG_DATE_CHECK=false) the wrongly dated one.
#
# A negative FIRST_DAY_OFFSET puts the first date before the upgrade day. The
# new binary is then built with one snapshot height for each date from the
# first date through the day before the upgrade day
# (DISTRO_LOCAL_SNAPSHOT_HEIGHTS), and the upgrade block opens those dates for
# voting. The chain begins today, so it has no block on those dates: every
# height is 1, which the module accepts (positive, not decreasing, below the
# upgrade height). DISTRO_LOCAL_PARAMS, when set, is built in as well.
dates_and_binaries() {
  step "Dates"

  NOW=$(date -u +%s)
  NOW_DAY=$(( NOW / 86400 ))
  SECS_LEFT=$(( 86400 - NOW % 86400 ))
  UPGRADE_DAY=$NOW_DAY
  UPGRADE_DATE=$(day_to_date $UPGRADE_DAY)
  FIRST_DAY=$(( UPGRADE_DAY + FIRST_DAY_OFFSET ))
  FIRST_DATE=$(day_to_date $FIRST_DAY)
  BACKFILL_HEIGHTS=""
  if [ "$FIRST_DAY_OFFSET" -lt 0 ]; then
    BACKFILL_HEIGHTS=$(for _ in $(seq 1 $(( -FIRST_DAY_OFFSET ))); do echo 1; done | paste -sd, -)
  fi
  echo "now:             $(date -u +%Y-%m-%dT%H:%M:%SZ) ($(( SECS_LEFT / 60 )) minutes before 00:00 UTC)"
  echo "upgrade day:     $UPGRADE_DATE (day $UPGRADE_DAY)"
  echo "distro first day: $FIRST_DATE (day $FIRST_DAY)"
  [ -z "$BACKFILL_HEIGHTS" ] || echo "snapshot heights: $BACKFILL_HEIGHTS ($FIRST_DATE through $(day_to_date $(( UPGRADE_DAY - 1 ))))"
  [ -z "${DISTRO_LOCAL_PARAMS:-}" ] || echo "distro params:   $DISTRO_LOCAL_PARAMS"
  [ $SECS_LEFT -ge $(( MIN_MINUTES_BEFORE_MIDNIGHT * 60 )) ] || \
    die "only $(( SECS_LEFT / 60 )) minutes remain before 00:00 UTC; the upgrade must land on $UPGRADE_DATE. Run again after midnight UTC, or lower MIN_MINUTES_BEFORE_MIDNIGHT."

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
    make -C "$REPO_ROOT" build DISTRO_LOCAL_FIRST_DATE="$FIRST_DATE" \
      DISTRO_LOCAL_SNAPSHOT_HEIGHTS="$BACKFILL_HEIGHTS" DISTRO_LOCAL_PARAMS="${DISTRO_LOCAL_PARAMS:-}"
    cp "$REPO_ROOT/build/tscd" "$NEW_BIN"
  fi
  # The binary does not show its first date before the upgrade: `tscd init`
  # writes no algorithm or type state (TSC's only algorithm, 2, takes effect
  # on the first date and is in code), and -trimpath drops the link flags
  # from the build settings. The checks after the upgrade read it from the
  # algorithms' and tree formats' effective dates and the types' last
  # finalized date, and fail on a binary built for another date.
  ok "new binary $NEW_BIN: version $("$NEW_BIN" version 2>&1 | head -1), built for distro first date $FIRST_DATE (checked after the upgrade)"

  # The wrongly dated binary: its first date is the day before the upgrade
  # day, with no snapshot height, which the handler must refuse.
  WRONG_DAY_WANT=$(( UPGRADE_DAY - 1 ))
  WRONG_DATE=$(day_to_date $WRONG_DAY_WANT)
  WRONG_BIN="$RUN_DIR/tscd-v4.3-wrong-date"
  if [ "$WRONG_DATE_CHECK" != "false" ]; then
    if [ -n "$WRONG_BINARY" ]; then
      cp "$WRONG_BINARY" "$WRONG_BIN"
    else
      make -C "$REPO_ROOT" build DISTRO_LOCAL_FIRST_DATE="$WRONG_DATE" DISTRO_LOCAL_SNAPSHOT_HEIGHTS= DISTRO_LOCAL_PARAMS=
      cp "$REPO_ROOT/build/tscd" "$WRONG_BIN"
    fi
    ok "wrongly dated binary $WRONG_BIN: distro first date $WRONG_DATE (the day before the upgrade day; its refusal names the date)"
  fi
  [ $(( $(date -u +%s) / 86400 )) -eq $UPGRADE_DAY ] || die "the UTC day changed during the build; run again"
}

OLD() { "$OLD_BINARY" "$@"; }
add_key() {
  echo "$2" | OLD keys add "$1" --keyring-backend $KEYRING --algo $KEYALGO --home "$HOME_DIR" --recover > /dev/null 2>&1
  OLD keys show "$1" -a --keyring-backend $KEYRING --home "$HOME_DIR"
}
# Two more nano holders, with keys made up for this run.
new_key() {
  OLD keys add "$1" --keyring-backend $KEYRING --algo $KEYALGO --home "$HOME_DIR" > /dev/null 2>&1
  OLD keys show "$1" -a --keyring-backend $KEYRING --home "$HOME_DIR"
}
gen() { jq "$1" "$G" > "$G.tmp" && mv "$G.tmp" "$G"; }

# add_client_keys adds the keys every run uses to the keyring in HOME_DIR.
add_client_keys() {
  OWNER=$(add_key owner "color drastic bachelor local mansion twenty grace camera circle hover ensure civil finger walnut yellow myth sort pottery sustain midnight punch card village clever")
  RECEIVER=$(add_key receiver "effort shift garlic pledge tiny where theme advice palm lift elephant giant erase critic off naive neutral person bone silly fall coconut ask boost")
  OPERATOR=$(add_key operator "decorate bright ozone fork gallery riot bus exhaust worth way bone indoor calm squirrel merry zero scheme cotton until shop any excess stage laundry")
  ACTKEY=$(add_key activation "wealth flavor believe regret funny network recall kiss grape useless pepper cram hint member few certain unveil rather brick bargain curious require crowd raise")
  NODEKEY=$(add_key node "tilt steel wet bottom afraid return thrive wrestle camera bitter tape pretty")
  HOLDER1=$(new_key holder1)
  HOLDER2=$(new_key holder2)
  echo "owner (license, network; old distro minting address) $OWNER"
  echo "receiver (old distro receiving address) $RECEIVER"
  echo "operator $OPERATOR, activation key $ACTKEY, node $NODEKEY"
  echo "nano holders $HOLDER1, $HOLDER2"
}

# shape_genesis writes the v4.2.0 module state the upgrade reads into $G.
shape_genesis() {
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
}

rpc_height() {
  h=$(curl -s "http://127.0.0.1:$RPC/status" 2>/dev/null | jq -r '.result.sync_info.latest_block_height // "0"' 2>/dev/null) || h=0
  case "$h" in ''|null) h=0 ;; esac
  echo "$h"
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

# old_chain_activity runs, on v4.2.0, the transactions that shape the state
# the upgrade migrates.
old_chain_activity() {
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

  # Nano licenses for two more holders, with start dates in the past (one
  # more than 90 days back, so its rewards can be released on the upgraded
  # chain), one after the upgrade day, and one revoked. The operator's two
  # start on the upgrade day. The upgrade leaves every license as it is.
  D0=$(day_to_date $(( UPGRADE_DAY - 100 )))
  D1=$(day_to_date $(( UPGRADE_DAY - 30 )))
  D2=$(day_to_date $(( UPGRADE_DAY - 10 )))
  DFUT=$(day_to_date $(( UPGRADE_DAY + 5 )))
  tx "$OLD_BINARY" "issue tsc.node.nano: 1 to holder1 from $D0, 2 to holder1 from $D1, 1 to holder1 from $D2, 3 to holder2 from $D1, 1 to holder2 from $DFUT" \
    license issue-licenses "tsc.node.nano:$HOLDER1:1:$D0" "tsc.node.nano:$HOLDER1:2:$D1" "tsc.node.nano:$HOLDER1:1:$D2" "tsc.node.nano:$HOLDER2:3:$D1" "tsc.node.nano:$HOLDER2:1:$DFUT" --from owner $FEES
  REVOKED_ID=$(OLD q license licenses-by-holder "$HOLDER2" --node "$NODE" -o json | jq -r "[.licenses[] | select(.start_date==\"$D1\") | .id] | sort_by(tonumber) | last")
  tx "$OLD_BINARY" "revoke holder2's license $REVOKED_ID" license revoke-licenses tsc.node.nano "$REVOKED_ID" --from owner $FEES
  [ "$(OLD q license license "$REVOKED_ID" --node "$NODE" -o json | jq -r '.license.status')" = "LICENSE_STATUS_REVOKED" ] || die "license $REVOKED_ID is not revoked"
}

# propose_upgrade submits the software-upgrade proposal, has the validators
# vote yes (vote_yes, which each script defines) and waits for it to pass.
propose_upgrade() {
  step "Governance: software upgrade \"$UPGRADE_NAME\""

  UPGRADE_HEIGHT=$(( $(rpc_height) + UPGRADE_DELTA ))
  out=$(OLD tx upgrade software-upgrade "$UPGRADE_NAME" --title "$UPGRADE_NAME" --summary "Upgrade to $UPGRADE_NAME" \
    --upgrade-height "$UPGRADE_HEIGHT" --upgrade-info "rehearsal" --no-validate --deposit 10000000$DENOM \
    --from "${PROPOSAL_KEY:-validator}" $FEES --keyring-backend $KEYRING --home "$HOME_DIR" --chain-id "$CHAIN_ID" --node "$NODE" -y -o json 2>&1) || true
  r=$(result "$OLD_BINARY" "$out")
  [ "${r%%|*}" = "0" ] || die "submit the proposal: $r"
  PROP_ID=$(OLD q gov proposals --node "$NODE" -o json | jq -r '.proposals[-1].id')
  ok "proposal $PROP_ID for height $UPGRADE_HEIGHT"
  vote_yes "$PROP_ID"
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
}

# verify_upgrade checks what the handler must leave, querying NODE and REST,
# and the handler's log lines in VERIFY_LOG.
verify_upgrade() {
  NEW() { "$NEW_BIN" "$@"; }
  Q() { NEW q "$@" --node "$NODE" -o json; }

  step "Verifying the upgrade"

  for marker in "Minted the rest of the removed distro module's schedule" "Replaced the distro module"; do
    grep -qF "$marker" "$VERIFY_LOG" || die "no \"$marker\" in $VERIFY_LOG"
    ok "log: $(grep -m1 -F "$marker" "$VERIFY_LOG" | sed 's/\x1b\[[0-9;]*m//g' | cut -c1-400)"
  done
  APPLIED=$(Q upgrade applied "$UPGRADE_NAME" | jq -r '.height // .header.height')
  [ "$APPLIED" = "$UPGRADE_HEIGHT" ] || die "applied at $APPLIED, expected $UPGRADE_HEIGHT"
  ok "x/upgrade: $UPGRADE_NAME applied at height $APPLIED"
  UPGRADE_BLOCK_DAY=$(rfc3339_day "$(block_time "$UPGRADE_HEIGHT")")
  [ "$UPGRADE_BLOCK_DAY" = "$UPGRADE_DAY" ] || die "the upgrade block is on day $UPGRADE_BLOCK_DAY, not $UPGRADE_DAY"
  ok "the upgrade block ($(block_time "$UPGRADE_HEIGHT")) is on $UPGRADE_DATE; the first date is $FIRST_DATE (offset $FIRST_DAY_OFFSET day(s))"

  VERSIONS=$(Q upgrade module-versions)
  # distro is the nodelabs module's version 1 reported as 3
  # (distroConsensusVersionOffset), above the removed module's 2; x/license
  # stays at 2, as on mainnet; tscdistro is new in v4.3, at 1, in the store
  # the upgrade adds.
  for mv in distro:3 network:3 license:2 tscdistro:1; do
    got=$(echo "$VERSIONS" | jq -r ".module_versions[] | select(.name==\"${mv%%:*}\") | .version")
    [ "$got" = "${mv#*:}" ] || die "module version of ${mv%%:*} is $got, expected ${mv#*:}"
  done
  ok "module versions: distro 3, network 3, license 2, tscdistro 1"

  OLD_ROUTE=$(curl -s "http://127.0.0.1:$REST/tsc/distro/v1/params")
  echo "$OLD_ROUTE" | jq -e '.code == 12' > /dev/null || die "the old route /tsc/distro/v1/params answered: $OLD_ROUTE"
  ok "REST /tsc/distro/v1/params: $(echo "$OLD_ROUTE" | jq -c .)"
  curl -s "http://127.0.0.1:$REST/nodelabs/distro/params" | jq -e '.params.owner' > /dev/null || die "REST /nodelabs/distro/params does not answer"
  ok "REST /nodelabs/distro/params answers"

  # The remainder mint. TSC's schedule total through the day before the
  # first date, computed here on its own: cycle 1 (2025-03-29, day 20176,
  # through 2029-03-28, day 21636) pays 7,186.85831622 TSC a day at
  # precision 8, so through day D it is (D - 20176 + 1) * 7186858316220000000000
  # aTSC. The removed module's own pro-rata limit, 10500000e18 * (D - 20176 +
  # 1) / 1461 truncated, is never below it in cycle 1; the upgrade would
  # refuse otherwise.
  THROUGH_DAY=$(( FIRST_DAY - 1 ))
  [ $THROUGH_DAY -le 21636 ] || die "the script's formula covers the first cycle only"
  LIMIT=$(echo "($THROUGH_DAY - 20176 + 1) * 7186858316220000000000" | bc)
  OLD_LIMIT=$(echo "10500000${E18} * ($THROUGH_DAY - 20176 + 1) / 1461" | bc)
  [ "$(echo "$OLD_LIMIT >= $LIMIT" | bc)" = "1" ] || die "the schedule total $LIMIT is above the old limit $OLD_LIMIT"
  REMAINDER=$(echo "$LIMIT - $SUPPLY_BEFORE" | bc)
  [ "$(echo "$REMAINDER > 0" | bc)" = "1" ] || die "setup: no remainder (supply $SUPPLY_BEFORE, limit $LIMIT)"
  SUPPLY_AT_UPGRADE=$(supply "$NEW_BIN" --height "$UPGRADE_HEIGHT")
  [ "$SUPPLY_AT_UPGRADE" = "$LIMIT" ] || die "the supply at the upgrade height is $SUPPLY_AT_UPGRADE, expected the schedule total through $(day_to_date $THROUGH_DAY), $LIMIT"
  ok "supply at the upgrade height = the schedule total through $(day_to_date $THROUGH_DAY): $LIMIT (the old limit, $OLD_LIMIT, is $(echo "$OLD_LIMIT - $LIMIT" | bc) aTSC more)"
  RECEIVER_AFTER=$(balance "$NEW_BIN" "$RECEIVER")
  [ "$(echo "$RECEIVER_AFTER - $RECEIVER_BEFORE" | bc)" = "$REMAINDER" ] || die "the receiving address rose by $(echo "$RECEIVER_AFTER - $RECEIVER_BEFORE" | bc), expected $REMAINDER"
  ok "receiving address $RECEIVER rose by exactly the remainder, $REMAINDER"

  # The maximum supply, 21,000,000 TSC, is coded config.
  MAXS=$(Q distro config | jq -r '.config.supply.max_supply')
  [ "$MAXS" = "21000000${E18}" ] || die "supply.max_supply is $MAXS, expected 21000000${E18}"
  ok "supply.max_supply: $MAXS"

  TYPES=$(Q distro distribution-types)
  [ "$(echo "$TYPES" | jq -r '[.distribution_types[].id] | sort | join(",")')" = "network,staking" ] || die "distribution types: $(echo "$TYPES" | jq -c '[.distribution_types[].id]')"
  # A type's first date is the effective date of the first algorithm that
  # lists it: the earliest effective day of the algorithms listing each type.
  # The dates are YYYY-MM-DD text, which sorts as the dates do.
  STARTS=$(Q distro algorithms | jq -c '[(.algorithms // [])[] | .effective_date as $d | .distribution_types[] | {id, d: $d}] | group_by(.id) | map("\(.[0].id)=\(map(.d) | min)")')
  [ "$STARTS" = "[\"network=$FIRST_DATE\",\"staking=$FIRST_DATE\"]" ] || die "the types' first dates from the algorithms: $STARTS, expected both $FIRST_DATE"
  ok "distribution types network and staking, both from $FIRST_DATE (from the algorithms)"
  SNAPS=$(Q distro snapshots | jq -c '[(.snapshots // [])[] | "\(.date)=\(.height)"]')
  DISTS=$(Q distro distributions | jq -c '[(.distributions // [])[] | "\(.distribution_type)|\(.date)|\(.status)"] | sort')
  if [ -n "$BACKFILL_HEIGHTS" ]; then
    # A first date before the upgrade day: the snapshots built in, one per
    # date from the first date through the day before the upgrade day, and
    # each type's distribution of each of those dates open for voting since
    # the upgrade block (nothing has voted, so none is approved).
    WANT_SNAPS=$(for d in $(seq $FIRST_DAY $(( UPGRADE_DAY - 1 ))); do day_to_date "$d"; done | jq -Rc '[inputs] as $r | ([.] + $r) | map("\(.)=1")')
    [ "$SNAPS" = "$WANT_SNAPS" ] || die "snapshots: $SNAPS, expected $WANT_SNAPS"
    ok "snapshots (date=height): $SNAPS"
    WANT_DISTS=$(for typ in network staking; do for d in $(seq $FIRST_DAY $(( UPGRADE_DAY - 1 ))); do echo "$typ|$(day_to_date "$d")|DISTRIBUTION_STATUS_VOTING"; done; done | jq -Rc '[inputs] as $r | ([.] + $r) | sort')
    [ "$DISTS" = "$WANT_DISTS" ] || die "distributions: $DISTS, expected $WANT_DISTS"
    ok "distributions (type|date|status): $DISTS"
    ok "first tally times: $(Q distro distributions | jq -c '[(.distributions // [])[] | .next_tally_time] | unique')"
    # The claimed-rewards query answers for the first date: voting, so no
    # reward count and nothing claimed.
    CR=$(Q distro claimed-rewards network "$FIRST_DATE" 2>&1) || die "claimed-rewards network $FIRST_DATE: $CR"
    echo "$CR" | jq -e '.status == "DISTRIBUTION_STATUS_VOTING" and (.reward_count | tostring) == "0" and (.claimed_reward_count | tostring) == "0" and ((.claimed_indexes // []) == [])' > /dev/null \
      || die "claimed-rewards network $FIRST_DATE: $CR"
    ok "claimed-rewards network $FIRST_DATE: $(echo "$CR" | jq -c .)"
  else
    # The blocks since the upgrade ran on dates before the first date ended:
    # no snapshot or distribution yet.
    [ "$SNAPS" = "[]" ] || die "snapshots before the first date has ended: $SNAPS"
    [ "$DISTS" = "[]" ] || die "distributions before the first date has ended: $DISTS"
    ok "no snapshot or distribution yet"
    # The claimed-rewards query answers for the first date: no distribution.
    CR=$(Q distro claimed-rewards network "$FIRST_DATE" 2>&1) && die "claimed-rewards network $FIRST_DATE before the date has ended: $CR"
    echo "$CR" | grep -q 'distribution not found' || die "claimed-rewards network $FIRST_DATE: $CR, expected distribution not found"
    ok "claimed-rewards network $FIRST_DATE: distribution not found"
  fi
  # Each type's state waits at the day before its first date (nothing is
  # finalized), and the limit rules give the first date's allocation per
  # distribution type: the first cycle's 80% and 20% of 7,186.85831622 TSC
  # (TSC's emission package, through the chain's limit rules).
  EVE=$(day_to_date $(( FIRST_DAY - 1 )))
  for lf in $(echo "$TYPES" | jq -r '.distribution_types[].last_finalized_date'); do
    [ "$lf" = "$EVE" ] || die "a type's last_finalized_date is $lf, expected $EVE"
  done
  ok "both types at last_finalized_date $EVE, the day before the first date"
  ok "distro timing params: $(Q distro params | jq -c '{approval: .params.approval, finalization: .params.finalization}')"
  # The allocations query: algorithm 2 on the first date, the day's
  # allocation (7,186.85831622 TSC) and each type's part (80% and 20%,
  # truncated); no allocation on the day before (no algorithm then).
  AL=$(Q distro allocations "$FIRST_DATE" 2>&1) || die "allocations $FIRST_DATE: $AL"
  echo "$AL" | jq -e --arg d "$FIRST_DATE" '.date == $d and (.algorithm | tostring) == "2" and .limit == "7186858316220000000000"' > /dev/null \
    || die "allocations $FIRST_DATE: $AL, expected algorithm 2 and a limit of 7186858316220000000000 (the day's allocation)"
  for tl in network:5749486652970000000000 staking:1437371663240000000000; do
    typ=${tl%%:*}; want=${tl#*:}
    got=$(echo "$AL" | jq -r --arg t "$typ" '.allocations[] | select(.distribution_type == $t) | .limit')
    [ "$got" = "$want" ] || die "allocations $FIRST_DATE: $typ limit $got, expected $want"
    ok "allocations $FIRST_DATE: $typ limit $got"
  done
  out=$(Q distro allocations "$EVE" 2>&1) && die "an allocation before the first date: $out"
  ok "allocations $FIRST_DATE: algorithm 2, limit $(echo "$AL" | jq -r .limit); none on $EVE"
  # TSC's algorithms are in the node's code: algorithm 2 alone, effective
  # from the first date.
  AV=$(Q distro algorithms | jq -c '[(.algorithms // [])[] | {n: (.number | tostring), d: .effective_date}]')
  [ "$AV" = "[{\"n\":\"2\",\"d\":\"$FIRST_DATE\"}]" ] || die "algorithms: $AV, expected algorithm 2 from $FIRST_DATE"
  ok "algorithms (number, effective date): $AV"
  # Algorithm 2's reward types, as the node's code defines them.
  RT=$(Q distro algorithm 2 2>&1) || die "algorithm 2: $RT"
  RTIDS=$(echo "$RT" | jq -r '[.algorithm.distribution_types[].reward_types[].id] | sort | join(",")')
  [ "$RTIDS" = "network.node.nano,network.node.trust,staking.delegator,staking.extended.delegator,staking.validator" ] \
    || die "algorithm 2's reward types: $RTIDS"
  ok "algorithm 2's reward types: $RTIDS"
  # The tree formats are in the node's code: version 1 alone, from the
  # first date.
  TF=$(Q distro tree-formats | jq -c '[(.tree_formats // [])[] | "\(.number)=\(.effective_date)"]')
  [ "$TF" = "[\"1=$FIRST_DATE\"]" ] || die "tree formats: $TF, expected version 1 from $FIRST_DATE"
  ok "tree formats (version=effective date): $TF"
  # The module's two accounts: distro with Minter only (it mints what
  # claims pay), and distro_bonds with Burner only (it holds challenge
  # bonds), which the upgrade sets up.
  for ap in distro:minter distro_bonds:burner; do
    MA=$(Q auth module-account "${ap%%:*}" 2>&1) || die "module account ${ap%%:*}: $MA"
    got=$(echo "$MA" | jq -c '[.. | objects | select(has("permissions")) | .permissions[]]')
    [ "$got" = "[\"${ap#*:}\"]" ] || die "module account ${ap%%:*} has permissions $got, expected [\"${ap#*:}\"]: $MA"
  done
  ok "module accounts: distro [minter], distro_bonds [burner]"

  # The upgrade leaves the licenses as they are: every nano license keeps
  # its start date and status, the revoked one stays revoked, and no Nano
  # reward is released yet.
  NANO=$(Q license licenses-by-type tsc.node.nano | jq -c '[.licenses[] | "\(.holder)|\(.start_date)|\(.status)"] | group_by(.) | map("\(.[0])x\(length)") | sort')
  WANT_NANO=$(jq -nc --arg o "$OPERATOR" --arg h1 "$HOLDER1" --arg h2 "$HOLDER2" \
    --arg u "$UPGRADE_DATE" --arg d0 "$D0" --arg d1 "$D1" --arg d2 "$D2" --arg f "$DFUT" \
    '["\($o)|\($u)|LICENSE_STATUS_ACTIVEx2", "\($h1)|\($d0)|LICENSE_STATUS_ACTIVEx1", "\($h1)|\($d1)|LICENSE_STATUS_ACTIVEx2", "\($h1)|\($d2)|LICENSE_STATUS_ACTIVEx1", "\($h2)|\($d1)|LICENSE_STATUS_ACTIVEx2", "\($h2)|\($d1)|LICENSE_STATUS_REVOKEDx1", "\($h2)|\($f)|LICENSE_STATUS_ACTIVEx1"] | sort')
  [ "$NANO" = "$WANT_NANO" ] || die "nano licenses: $NANO, expected $WANT_NANO"
  ok "nano licenses (holder|start date|status x count), as before the upgrade: $NANO"
  NR=$(Q tscdistro releases | jq -c '.releases // []')
  [ "$NR" = "[]" ] || die "Nano reward releases after the upgrade: $NR"
  ok "no Nano reward release"
  WH=$(Q tscdistro wallet-holds | jq -c '.holds // []')
  [ "$WH" = "[]" ] || die "wallet holds after the upgrade: $WH"
  ok "no wallet hold"

  DOWNER=$(Q distro params | jq -r '.params.owner')
  LOWNER=$(Q license params | jq -r '.params.owner')
  [ "$DOWNER" = "$LOWNER" ] && [ "$DOWNER" = "$OWNER" ] || die "distro owner $DOWNER, license owner $LOWNER"
  ok "distro owner = license owner = $DOWNER"

  # The challenge bond is 100 TSC (DistroChallengeBondTSC), slashed bonds go
  # to the community pool, and the upgrade grants no distro action.
  DP=$(Q distro params | jq -c '.params.challenges')
  echo "$DP" | jq -e '.bond.denom == "aTSC" and .bond.amount == "100000000000000000000"' > /dev/null \
    || die "the distro challenge bond is not 100 TSC: $DP"
  echo "$DP" | jq -e '.slashing.destination == "SLASH_DESTINATION_COMMUNITY_POOL" and ((.slashing.recipient // "") == "")' > /dev/null \
    || die "slashed challenge bonds do not go to the community pool: $DP"
  ok "distro challenges: $DP"
  # TSC's timing (D-22, D-23): a date's first tally 4 hours after its end,
  # finalization at the later of 48 hours after approval and 72 hours after
  # the end. A build with DISTRO_LOCAL_PARAMS stores those values instead.
  TP=$(Q distro params | jq -c '{voting_period:.params.approval.voting_period, challenge_period:.params.finalization.challenge_period, min_challenge_window:.params.finalization.min_challenge_window}')
  if [ -z "${DISTRO_LOCAL_PARAMS:-}" ]; then
    [ "$TP" = '{"voting_period":"4h0m0s","challenge_period":"48h0m0s","min_challenge_window":"72h0m0s"}' ] || die "distro timing params: $TP"
  fi
  ok "distro timing params: $TP"
  # The launch voter groups (validators and trusted operators), TSC's coded
  # config (DistroVoterGroups): validator and trusted operator enabled, each at 51%
  # (D-25), license and stakeholder disabled; the disabled license group
  # has no weights and no cap (the module refuses them while it is off).
  # The params carry no voter group.
  CONFIG=$(Q distro config)
  VOTER_GROUPS=$(echo "$CONFIG" | jq -c '.config.voting.groups')
  WANT_GROUPS='{"license":[false,"0.000000000000000000"],"validator":[true,"0.510000000000000000"],"stakeholder":[false,"0.000000000000000000"],"trusted_operator":[true,"0.510000000000000000"]}'
  GOT_GROUPS=$(echo "$VOTER_GROUPS" | jq -c '{license:[(.license.enabled // false),.license.threshold],validator:[(.validator.enabled // false),.validator.threshold],stakeholder:[(.stakeholder.enabled // false),.stakeholder.threshold],trusted_operator:[(.trusted_operator.enabled // false),.trusted_operator.threshold]}')
  [ "$GOT_GROUPS" = "$WANT_GROUPS" ] || die "distro voter groups: $GOT_GROUPS, expected $WANT_GROUPS"
  ok "distro voter groups (enabled, threshold): $GOT_GROUPS"
  LW=$(echo "$VOTER_GROUPS" | jq -c '([(.license.weights // [])[] | "\(.license_type)=\(.weight)"] | sort) + [(.license.max_weight_per_holder // "0.000000000000000000")]')
  [ "$LW" = '["0.000000000000000000"]' ] || die "license weights and cap: $LW"
  ok "license weights and cap: $LW"
  Q distro params | jq -e '.params.voting | has("groups") | not' > /dev/null || die "the distro params carry voter groups: $(Q distro params | jq -c .params.voting)"
  # TSC's network actions, tsc.rewards.nano.release,
  # tsc.rewards.wallet.hold and tsc.rewards.wallet.release, are in the
  # action vocabulary, and take no scope (no action of the module does).
  ACTS=$(Q distro actions)
  for a in tsc.rewards.nano.release tsc.rewards.wallet.hold tsc.rewards.wallet.release; do
    echo "$ACTS" | jq -e --arg a "$a" '[.actions[] | select(.id == $a and (.scope_type // null) == null)] | length == 1' > /dev/null \
      || die "$a is not a distro action without a scope: $(echo "$ACTS" | jq -c .)"
  done
  ok "distro actions: $(echo "$ACTS" | jq -c '[.actions[].id]')"
  # No trusted operator: the upgrade seeds none, on any chain. The operators
  # are added by MsgAddTrustedOperators on upgrade day, and the real
  # addresses are kept out of the repository.
  TM=$(Q distro trusted-operators | jq -r '.operators // [] | join(",")')
  [ -z "$TM" ] || die "the upgrade seeded distro trusted operators: $TM"
  ok "no distro trusted operator after the upgrade"
  marker="The distro trusted operator voter group is enabled with no operators"
  grep -qF "$marker" "$VERIFY_LOG" || die "no \"$marker\" in $VERIFY_LOG"
  ok "log: $(grep -m1 -F "$marker" "$VERIFY_LOG" | sed 's/\x1b\[[0-9;]*m//g' | cut -c1-300)"
  DG=$(Q distro grants | jq -c '.grants // []')
  [ "$DG" = "[]" ] || die "the upgrade left distro grants: $DG"
  ok "no distro grant"

  # The x/network Params query still returns max_gasless_gas 700,000 and
  # max_gasless_msgs 10 (TSC's FeeExemptLegacyGas and FeeExemptLegacyMsgs,
  # from the node's code, for the node software that reads them before it
  # builds a zero-fee transaction); max_gasless_tx_bytes is gone. The store
  # no longer holds them: the 2-to-3 migration cleared them.
  NP=$(Q network params | jq -c '.params')
  echo "$NP" | jq -e '(.max_gasless_gas | tostring) == "700000" and (.max_gasless_msgs | tostring) == "10"' > /dev/null \
    || die "x/network params do not return max_gasless_gas 700000 and max_gasless_msgs 10: $NP"
  echo "$NP" | jq -e 'has("max_gasless_tx_bytes") | not' > /dev/null || die "x/network params still carry max_gasless_tx_bytes: $NP"
  ok "x/network params return max_gasless_gas 700000 and max_gasless_msgs 10, no max_gasless_tx_bytes: $NP"

  # Zero-fee status updates under the fee-exemption gate. A one-status tx's
  # own limit is the base figure plus the status update's: 80,000 + 68,000 =
  # 148,000 gas (feeexempt.DefaultBaseGas; x/network's status allowance, its
  # measured 33,580 plus 10 gas per byte of its 2,048-byte size allowance,
  # with headroom). Declared at that limit it is admitted. The legacy
  # exception also admits it at up to 700,000 gas (FeeExemptLegacyGas, what
  # the old node software declares), so 148,001 and 700,000 are admitted and
  # 700,001 is refused.
  STATUS_LIMIT=148000
  for gas in $STATUS_LIMIT $(( STATUS_LIMIT + 1 )) 700000; do
    before=$(balance "$NEW_BIN" "$NODEKEY")
    r=$(json_tx "$NEW_BIN" node $gas '[]' "$(status_msg "at-$gas")")
    [ "${r%%|*}" = "0" ] || die "zero-fee status update declared at $gas: $r"
    [ "$(balance "$NEW_BIN" "$NODEKEY")" = "$before" ] || die "the zero-fee status update declared at $gas paid a fee"
    ok "zero-fee status update declared at $gas gas: accepted, nothing paid"
  done
  r=$(json_tx "$NEW_BIN" node 700001 '[]' "$(status_msg at-700001)")
  [ "${r%%|*}" != "0" ] || die "a zero-fee status update declared at 700001 gas was accepted"
  ok "zero-fee status update declared at 700001 gas: refused (${r%%|*}: $(echo "${r#*|}" | cut -c1-200))"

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

  launch_day_trusted_operators
  nano_reward_release
  wallet_hold_and_release

  wait_for_height $(( $(rpc_height) + 2 )) 30 > /dev/null
  ok "still producing blocks (at $(rpc_height))"
}

# refused <label> <tx args...>: a tx on the new binary that the chain must
# refuse.
refused() {
  label=$1; shift
  out=$(NEW tx "$@" --keyring-backend $KEYRING --home "$HOME_DIR" --chain-id "$CHAIN_ID" --node "$NODE" -y -o json 2>&1) || true
  r=$(result "$NEW_BIN" "$out")
  [ "${r%%|*}" != "0" ] || die "$label went through"
  # A chain refusal has a positive code; -1 to -3 mean the CLI never got a
  # transaction to the chain, which proves nothing.
  [ "${r%%|*}" -gt 0 ] 2>/dev/null || die "$label: no chain result: $r"
  ok "$label: refused (${r%%|*}: $(echo "${r#*|}" | cut -c1-200))"
}

# launch_day_trusted_operators runs the launch-day procedure for the
# trusted operator voter group on the upgraded chain, as on mainnet: the
# owner, without a grant of its own, cannot add; the owner grants
# trusted.operators.add and the grantee (the operator key) adds the
# operators by MsgAddTrustedOperators, paying a fee (a zero-fee add is
# refused); trusted.operators.add does not allow a removal; the owner grants
# trusted.operators.remove and the grantee removes one; a revoked
# trusted.operators.add stops working at once. The operators are this
# rehearsal's throwaway local keys (owner and operator), never real
# addresses.
launch_day_trusted_operators() {
  operators=$(printf '%s\n' "$OWNER" "$OPERATOR" | sort | paste -sd, -)
  trusted() { Q distro trusted-operators | jq -r '.operators // [] | sort | join(",")'; }

  refused "the owner adds trusted operators without trusted.operators.add" distro add-trusted-operators "$OWNER" "$OPERATOR" --from owner $FEES
  tx "$NEW_BIN" "the owner grants the operator trusted.operators.add" distro grant-access "$OPERATOR" trusted.operators.add --from owner $FEES
  refused "a zero-fee add" distro add-trusted-operators "$OWNER" "$OPERATOR" --from operator --gas 300000
  tx "$NEW_BIN" "the operator adds the trusted operators by message" distro add-trusted-operators "$OWNER" "$OPERATOR" --from operator $FEES
  [ "$(trusted)" = "$operators" ] || die "distro trusted operators after the add: $(trusted), expected $operators"
  ok "distro trusted operators: $(trusted)"
  refused "the operator removes with trusted.operators.add only" distro remove-trusted-operators "$OWNER" --from operator $FEES
  tx "$NEW_BIN" "the owner grants the operator trusted.operators.remove" distro grant-access "$OPERATOR" trusted.operators.remove --from owner $FEES
  tx "$NEW_BIN" "the operator removes the owner key from the trusted operators" distro remove-trusted-operators "$OWNER" --from operator $FEES
  [ "$(trusted)" = "$OPERATOR" ] || die "distro trusted operators after the removal: $(trusted), expected $OPERATOR"
  ok "distro trusted operators: $(trusted)"
  tx "$NEW_BIN" "the owner revokes the operator's trusted.operators.add" distro revoke-access "$OPERATOR" trusted.operators.add --from owner $FEES
  refused "an add after the revocation" distro add-trusted-operators "$OWNER" --from operator $FEES
  [ "$(trusted)" = "$OPERATOR" ] || die "distro trusted operators changed: $(trusted)"
  ok "distro trusted operators unchanged after the refused add: $(trusted)"
}

# nano_reward_release releases Nano rewards on the upgraded chain, as TSC
# does once a hold has ended: the owner, without a grant of its own, cannot
# release; the owner grants tsc.rewards.nano.release and the
# grantee (the operator key) sends MsgReleaseNanoRewards, paying a fee. A
# pair whose date is less than 90 days back is refused, and so is a pair
# with no active tsc.node.nano license on that date; a failing pair
# releases nothing. Holder1's license from 100 days back is released; a
# second release of it releases nothing new.
nano_reward_release() {
  pair() { printf '{"operator":"%s","hold_start_date":"%s"}' "$1" "$2"; }
  releases() { Q tscdistro releases "$@" | jq -c '[(.releases // [])[] | "\(.operator)|\(.hold_start_date)"]'; }

  refused "the owner releases without tsc.rewards.nano.release" tscdistro release "$(pair "$HOLDER1" "$D0")" --from owner $FEES
  tx "$NEW_BIN" "the owner grants the operator tsc.rewards.nano.release" distro grant-access "$OPERATOR" tsc.rewards.nano.release --from owner $FEES
  refused "a release of a date 30 days back" tscdistro release "$(pair "$HOLDER1" "$D0")" "$(pair "$HOLDER1" "$D1")" --from operator $FEES
  refused "a release with no license on that date" tscdistro release "$(pair "$HOLDER2" "$D0")" --from operator $FEES
  [ "$(releases)" = "[]" ] || die "a refused release stored: $(releases)"
  tx "$NEW_BIN" "the operator releases holder1's rewards of $D0" tscdistro release "$(pair "$HOLDER1" "$D0")" --from operator $FEES
  # A record holds the date as the message gave it, YYYY-MM-DD.
  WANT="[\"$HOLDER1|$D0\"]"
  [ "$(releases)" = "$WANT" ] || die "releases: $(releases), expected $WANT"
  [ "$(releases "$HOLDER1")" = "$WANT" ] || die "holder1's releases: $(releases "$HOLDER1"), expected $WANT"
  [ "$(releases "$HOLDER2")" = "[]" ] || die "holder2's releases: $(releases "$HOLDER2")"
  ok "Nano reward releases: $(releases)"
  REC=$(Q tscdistro releases "$HOLDER1" | jq -c '.releases[0]')
  echo "$REC" | jq -e --arg s "$OPERATOR" '.released_by == $s and (.released_height | tonumber) > 0' > /dev/null || die "release record: $REC"
  ok "release record: $REC"
  # The query reads only stored records, so at a past height it answers as
  # the chain was then: none the block before the release, this one at it.
  RH=$(echo "$REC" | jq -r '.released_height')
  [ "$(releases --height $(( RH - 1 )))" = "[]" ] || die "releases at height $(( RH - 1 )), before the release: $(releases --height $(( RH - 1 )))"
  [ "$(releases --height "$RH")" = "$WANT" ] || die "releases at height $RH: $(releases --height "$RH"), expected $WANT"
  ok "releases at a past height: none at $(( RH - 1 )), $(releases --height "$RH") at $RH"
  tx "$NEW_BIN" "the same release again (nothing new)" tscdistro release "$(pair "$HOLDER1" "$D0")" --from operator $FEES
  [ "$(releases)" = "$WANT" ] || die "releases after the repeat: $(releases)"
  ok "releases unchanged after the repeat"
}

# wallet_hold_and_release holds and releases a wallet on the upgraded chain
# (x/tscdistro, D-26): the operator, without a grant, cannot hold; the
# owner grants tsc.rewards.wallet.hold and the operator holds holder2's
# wallet, paying a fee; tsc.rewards.wallet.hold does not allow a release; a
# hold of a wallet already on hold is refused; the owner grants
# tsc.rewards.wallet.release and the operator releases it. The hold is read
# back, also at a past height after the release.
wallet_hold_and_release() {
  holds() { Q tscdistro wallet-holds "$@" | jq -c '[(.holds // [])[] | "\(.wallet)|\(.held_by)"]'; }

  refused "a hold without tsc.rewards.wallet.hold" tscdistro hold-wallets "$HOLDER2" --from operator $FEES
  tx "$NEW_BIN" "the owner grants the operator tsc.rewards.wallet.hold" distro grant-access "$OPERATOR" tsc.rewards.wallet.hold --from owner $FEES
  tx "$NEW_BIN" "the operator holds holder2's wallet" tscdistro hold-wallets "$HOLDER2" --from operator $FEES
  WANT="[\"$HOLDER2|$OPERATOR\"]"
  [ "$(holds)" = "$WANT" ] || die "wallet holds: $(holds), expected $WANT"
  HOLD=$(Q tscdistro wallet-hold "$HOLDER2" | jq -c '.hold')
  HH=$(echo "$HOLD" | jq -r '.held_height')
  [ "$(echo "$HOLD" | jq -c 'keys')" = '["held_by","held_height","held_time","wallet"]' ] || die "wallet hold fields: $HOLD, expected held_by, held_height, held_time and wallet only"
  ok "wallet hold: $HOLD"
  refused "a hold of a wallet already on hold" tscdistro hold-wallets "$HOLDER2" --from operator $FEES
  refused "a release without tsc.rewards.wallet.release" tscdistro release-wallets "$HOLDER2" --from operator $FEES
  tx "$NEW_BIN" "the owner grants the operator tsc.rewards.wallet.release" distro grant-access "$OPERATOR" tsc.rewards.wallet.release --from owner $FEES
  tx "$NEW_BIN" "the operator releases holder2's wallet" tscdistro release-wallets "$HOLDER2" --from operator $FEES
  [ "$(holds)" = "[]" ] || die "wallet holds after the release: $(holds)"
  [ "$(holds --height "$HH")" = "$WANT" ] || die "wallet holds at height $HH: $(holds --height "$HH"), expected $WANT"
  ok "no wallet hold after the release; at height $HH: $(holds --height "$HH")"
}
