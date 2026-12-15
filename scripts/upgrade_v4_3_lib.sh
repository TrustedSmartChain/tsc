# Shared by scripts/test_upgrade_v4_3.sh (one validator) and
# scripts/test_upgrade_v4_3_multi.sh (four validators and a replaying node):
# sourced by them, not run on its own. Each script sets the variables these
# functions read (CHAIN_ID, DENOM, RUN_DIR, HOME_DIR, NODE, RPC, REST, the
# binaries, the keys) before calling them.

# shellcheck shell=bash

die() { echo >&2 ""; echo >&2 "FAILED: $*"; exit 1; }
step() { echo ""; echo "=== $* ==="; }
ok() { echo "  ok: $*"; }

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
  # The binary does not show its first date before the upgrade: algorithm
  # version 1 is in effect from 2025-03-29 on every chain, so `tscd init` no
  # longer writes it, and -trimpath drops the link flags from the build
  # settings. The checks after the upgrade read it from the distribution
  # types' start_day, and fail on a binary built for another date.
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

  # Nano licenses for two more holders, with start dates in the past, one
  # after the upgrade day, and one revoked (not held). The operator's two
  # start on the upgrade day. The upgrade holds each under its start date
  # plus 90 days.
  D1=$(day_to_date $(( UPGRADE_DAY - 30 )))
  D2=$(day_to_date $(( UPGRADE_DAY - 10 )))
  DFUT=$(day_to_date $(( UPGRADE_DAY + 5 )))
  tx "$OLD_BINARY" "issue tsc.node.nano: 2 to holder1 from $D1, 1 to holder1 from $D2, 3 to holder2 from $D1, 1 to holder2 from $DFUT" \
    license issue-licenses "tsc.node.nano:$HOLDER1:2:$D1" "tsc.node.nano:$HOLDER1:1:$D2" "tsc.node.nano:$HOLDER2:3:$D1" "tsc.node.nano:$HOLDER2:1:$DFUT" --from owner $FEES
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

  for marker in "Minted the rest of the removed distro module's schedule" "Replaced the distro module" "Set the tsc.node.nano hold period" "Held the existing tsc.node.nano licenses"; do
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
  # (distroConsensusVersionOffset), above the removed module's 2.
  for mv in distro:3 network:3 license:4; do
    got=$(echo "$VERSIONS" | jq -r ".module_versions[] | select(.name==\"${mv%%:*}\") | .version")
    [ "$got" = "${mv#*:}" ] || die "module version of ${mv%%:*} is $got, expected ${mv#*:}"
  done
  ok "module versions: distro 3, network 3, license 4"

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

  ES=$(Q distro emission-settings)
  [ "$(echo "$ES" | jq -r '.emission_settings.emitted_before')" = "$SUPPLY_AT_UPGRADE" ] || die "emitted_before is $(echo "$ES" | jq -r '.emission_settings.emitted_before'), expected $SUPPLY_AT_UPGRADE"
  [ "$(echo "$ES" | jq -r '.emission_settings.supply_cap')" = "21000000${E18}" ] || die "supply_cap: $(echo "$ES" | jq -c .)"
  [ "$(echo "$ES" | jq -r '.emission_settings.base_decimals')" = "18" ] || die "base_decimals: $(echo "$ES" | jq -c .)"
  ok "emission settings: $(echo "$ES" | jq -c .emission_settings) (emitted_before = the supply after the remainder mint)"

  TYPES=$(Q distro distribution-types)
  [ "$(echo "$TYPES" | jq -r '[.entries[].distribution_type.id] | sort | join(",")')" = "network,staking" ] || die "distribution types: $(echo "$TYPES" | jq -c '[.entries[].distribution_type.id]')"
  for d in $(echo "$TYPES" | jq -r '.entries[].distribution_type.start_day'); do
    [ "$d" = "$FIRST_DAY" ] || die "a distribution type starts on day $d, expected $FIRST_DAY"
  done
  ok "distribution types network and staking, both from $FIRST_DATE (day $FIRST_DAY)"
  SNAPS=$(Q distro snapshots | jq -c '[(.snapshots // [])[] | "\(.day)=\(.height)"]')
  DISTS=$(Q distro distributions | jq -c '[(.distributions // [])[] | "\(.distribution_type)|\(.day)|\(.status)"] | sort')
  if [ -n "$BACKFILL_HEIGHTS" ]; then
    # A first date before the upgrade day: the snapshots built in, one per
    # date from the first date through the day before the upgrade day, and
    # each type's distribution of each of those dates open for voting since
    # the upgrade block (nothing has voted, so none is approved).
    WANT_SNAPS=$(seq $FIRST_DAY $(( UPGRADE_DAY - 1 )) | jq -Rc '[inputs] as $r | ([.] + $r) | map("\(.)=1")')
    [ "$SNAPS" = "$WANT_SNAPS" ] || die "snapshots: $SNAPS, expected $WANT_SNAPS"
    ok "snapshots (day=height): $SNAPS"
    WANT_DISTS=$(for typ in network staking; do for d in $(seq $FIRST_DAY $(( UPGRADE_DAY - 1 ))); do echo "$typ|$d|DISTRIBUTION_STATUS_VOTING"; done; done | jq -Rc '[inputs] as $r | ([.] + $r) | sort')
    [ "$DISTS" = "$WANT_DISTS" ] || die "distributions: $DISTS, expected $WANT_DISTS"
    ok "distributions (type|day|status): $DISTS"
    ok "first tally times: $(Q distro distributions | jq -c '[(.distributions // [])[] | .next_tally_time] | unique')"
  else
    # The blocks since the upgrade ran on dates before the first date ended:
    # no snapshot or distribution yet.
    [ "$SNAPS" = "[]" ] || die "snapshots before the first date has ended: $SNAPS"
    [ "$DISTS" = "[]" ] || die "distributions before the first date has ended: $DISTS"
    ok "no snapshot or distribution yet"
  fi
  # Each type's state waits at the day before its first date (nothing is
  # finalized), and the limit rules give the first date's limits.
  for lf in $(echo "$TYPES" | jq -r '.entries[].state.last_finalized_day'); do
    [ "$lf" = "$(( FIRST_DAY - 1 ))" ] || die "a type state's last_finalized_day is $lf, expected $(( FIRST_DAY - 1 ))"
  done
  ok "both type states at last_finalized_day $(( FIRST_DAY - 1 ))"
  ok "distro timing params: $(Q distro params | jq -c '{approval: .params.approval, finalization: .params.finalization}')"
  for typ in network staking; do
    L=$(Q distro limits "$typ" "$FIRST_DATE" 2>&1) || die "limits $typ $FIRST_DATE: $L"
    echo "$L" | jq -e '.allocation' > /dev/null || die "limits $typ $FIRST_DATE: $L"
    ok "limits $typ $FIRST_DATE: allocation $(echo "$L" | jq -r '.allocation')"
  done
  AV=$(Q distro algorithm-versions | jq -c '.algorithm_versions')
  # Only version 2, in effect from 2026-07-04 (day 20638), whatever the
  # first date.
  echo "$AV" | jq -e 'length == 1 and (.[0].version | tostring) == "2" and (.[0].effective_day | tostring) == "20638"' > /dev/null \
    || die "algorithm versions: $AV"
  ok "algorithm versions: $AV"
  # Version 2's reward types, as the node's code defines them, with the
  # version's fingerprint.
  RT=$(Q distro reward-types 2 2>&1) || die "reward-types 2: $RT"
  RTIDS=$(echo "$RT" | jq -r '[.reward_types[].id] | sort | join(",")')
  [ "$RTIDS" = "network.node.nano,network.node.trust,staking.delegator,staking.extended.delegator,staking.validator" ] \
    || die "algorithm version 2's reward types: $RTIDS"
  ok "algorithm version 2's reward types: $RTIDS; fingerprint $(echo "$RT" | jq -r '.fingerprint')"
  # The tree format version is in the node's code, not on the algorithm
  # version: 1, supported, on 2026-07-04 and on the first date.
  for d in 2026-07-04 "$FIRST_DATE"; do
    TF=$(Q distro tree-format-version "$d" 2>&1) || die "tree-format-version $d: $TF"
    echo "$TF" | jq -e '(.tree_format_version | tostring) == "1" and (.supported // false) == true' > /dev/null \
      || die "tree format version of $d: $TF"
  done
  ok "tree format version 1, supported, on 2026-07-04 and $FIRST_DATE"
  # In use by the distributions that are not closed: 1 and algorithm
  # version 2, both supported, when there are any; none otherwise.
  TFU=$(Q distro tree-format-versions-in-use | jq -c '[(.versions // [])[] | "\(.tree_format_version)=\(.supported // false)"]')
  AVU=$(Q distro algorithm-versions-in-use | jq -c '[(.versions // [])[] | "\(.algorithm_version)=\(.defined // false)"]')
  if [ "$DISTS" = "[]" ]; then
    [ "$TFU" = "[]" ] && [ "$AVU" = "[]" ] || die "versions in use with no distribution: tree formats $TFU, algorithm versions $AVU"
  else
    [ "$TFU" = '["1=true"]' ] || die "tree format versions in use: $TFU"
    [ "$AVU" = '["2=true"]' ] || die "algorithm versions in use: $AVU"
  fi
  ok "in use: tree format versions $TFU, algorithm versions $AVU"

  VS=$(Q license vote-settings | jq -c '.vote_settings')
  [ "$(echo "$VS" | jq -r '[.weights[] | "\(.license_type_id)=\(.weight)"] | sort | join(",")')" = "tsc.node.nano=5,tsc.node.trust=100" ] || die "license vote weights: $VS"
  [ "$(echo "$VS" | jq -r '.max_weight_per_holder')" = "20000" ] || die "license vote cap: $VS"
  ok "license vote settings: $VS"
  W=$(Q license holder-vote-weight "$OPERATOR" 2>/dev/null | jq -c . || echo "(no query)")
  echo "  operator's vote weight: $W"

  # The tsc.node.nano hold period is 90 days; tsc.node.trust has none.
  HD=$(Q license license-type tsc.node.nano | jq -r '.license_type.hold_days // 0')
  [ "$HD" = "90" ] || die "tsc.node.nano hold_days is $HD, expected 90"
  HDT=$(Q license license-type tsc.node.trust | jq -r '.license_type.hold_days // 0')
  [ "$HDT" = "0" ] || die "tsc.node.trust hold_days is $HDT, expected none"
  ok "hold periods: tsc.node.nano 90 days, tsc.node.trust none"

  # The nano holds: one per (holder, start date), each under its start date
  # plus 90 days, unreleased, the future one too; the revoked license is not
  # held; the trust license is not held.
  HOLDS=$(Q license unreleased-license-holds | jq -c '[.holds[] | "\(.holder)|\(.hold_day)|\(.count)|\(.released // false)"] | sort')
  HU=$(( UPGRADE_DAY + 90 )); H1=$(( UPGRADE_DAY - 30 + 90 )); H2=$(( UPGRADE_DAY - 10 + 90 )); HF=$(( UPGRADE_DAY + 5 + 90 ))
  WANT_HOLDS=$(jq -nc --arg o "$OPERATOR" --arg h1 "$HOLDER1" --arg h2 "$HOLDER2" \
    --arg u "$HU" --arg d1 "$H1" --arg d2 "$H2" --arg f "$HF" \
    '["\($o)|\($u)|2|false", "\($h1)|\($d1)|2|false", "\($h1)|\($d2)|1|false", "\($h2)|\($d1)|2|false", "\($h2)|\($f)|1|false"] | sort')
  [ "$HOLDS" = "$WANT_HOLDS" ] || die "holds: $HOLDS, expected $WANT_HOLDS"
  ok "nano holds (holder|hold day|count|released), start + 90: $HOLDS"
  for h in "$OPERATOR|$(day_to_date $HU)|2" "$HOLDER1|$(day_to_date $H1)|2" "$HOLDER1|$(day_to_date $H2)|1" "$HOLDER2|$(day_to_date $H1)|2" "$HOLDER2|$(day_to_date $HF)|1"; do
    IFS='|' read -r hh hd hc <<< "$h"
    got=$(Q license license-hold "$hh" tsc.node.nano "$hd" | jq -r '.hold.count')
    [ "$got" = "$hc" ] || die "license-hold $hh $hd: count $got, expected $hc"
  done
  ok "each hold reads back by its date"
  [ "$(Q license license "$REVOKED_ID" | jq -r '.license.hold_day // 0')" = "0" ] || die "the revoked license $REVOKED_ID is held"
  ok "the revoked license $REVOKED_ID has no hold"
  NOT_HELD=$(Q license licenses-by-type tsc.node.trust | jq -r '[.licenses[] | select((.hold_day // 0) != 0)] | length')
  [ "$NOT_HELD" = "0" ] || die "$NOT_HELD trust license(s) are held"
  ok "no tsc.node.trust license is held"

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
  # The launch voter groups (validators and trusted operators): validator
  # and trusted enabled, license and stakeholder disabled, at the thresholds
  # of DistroParams.
  VOTER_GROUPS=$(Q distro params | jq -c '.params.voting.groups')
  WANT_GROUPS='{"license":[false,"0.000000000000000000"],"validator":[true,"0.510000000000000000"],"stakeholder":[false,"0.000000000000000000"],"trusted":[true,"0.750000000000000000"]}'
  GOT_GROUPS=$(echo "$VOTER_GROUPS" | jq -c '{license:[(.license.enabled // false),.license.threshold],validator:[(.validator.enabled // false),.validator.threshold],stakeholder:[(.stakeholder.enabled // false),.stakeholder.threshold],trusted:[(.trusted.enabled // false),.trusted.threshold]}')
  [ "$GOT_GROUPS" = "$WANT_GROUPS" ] || die "distro voter groups: $GOT_GROUPS, expected $WANT_GROUPS"
  ok "distro voter groups (enabled, threshold): $GOT_GROUPS"
  # No trusted member: the upgrade seeds none, on any chain. The members are
  # added by MsgAddTrustedMembers on upgrade day, and the real addresses are
  # kept out of the repository.
  TM=$(Q distro trusted-members | jq -r '.members // [] | join(",")')
  [ -z "$TM" ] || die "the upgrade seeded distro trusted members: $TM"
  ok "no distro trusted member after the upgrade"
  marker="The distro trusted voter group is enabled with no members"
  grep -qF "$marker" "$VERIFY_LOG" || die "no \"$marker\" in $VERIFY_LOG"
  ok "log: $(grep -m1 -F "$marker" "$VERIFY_LOG" | sed 's/\x1b\[[0-9;]*m//g' | cut -c1-300)"
  DG=$(Q distro grants | jq -c '.grants // []')
  [ "$DG" = "[]" ] || die "the upgrade left distro grants: $DG"
  ok "no distro grant"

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

  launch_day_trusted_members

  wait_for_height $(( $(rpc_height) + 2 )) 30 > /dev/null
  ok "still producing blocks (at $(rpc_height))"
}

# launch_day_trusted_members runs the launch-day procedure for the trusted
# voter group on the upgraded chain, as on mainnet: the owner, without a
# grant of its own, cannot add; the owner grants trusted.add and the grantee
# (the operator key) adds the members by MsgAddTrustedMembers, paying a fee
# (a zero-fee add is refused); trusted.add does not allow a removal; the
# owner grants trusted.remove and the grantee removes one; a revoked
# trusted.add stops working at once. The members are this rehearsal's
# throwaway local keys (owner and operator), never real addresses.
launch_day_trusted_members() {
  members=$(printf '%s\n' "$OWNER" "$OPERATOR" | sort | paste -sd, -)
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
  trusted() { Q distro trusted-members | jq -r '.members // [] | sort | join(",")'; }

  refused "the owner adds trusted members without trusted.add" distro add-trusted-members "$OWNER" "$OPERATOR" --from owner $FEES
  tx "$NEW_BIN" "the owner grants the operator trusted.add" distro grant-access "$OPERATOR" trusted.add - --from owner $FEES
  refused "a zero-fee add" distro add-trusted-members "$OWNER" "$OPERATOR" --from operator --gas 300000
  tx "$NEW_BIN" "the operator adds the trusted members by message" distro add-trusted-members "$OWNER" "$OPERATOR" --from operator $FEES
  [ "$(trusted)" = "$members" ] || die "distro trusted members after the add: $(trusted), expected $members"
  ok "distro trusted members: $(trusted)"
  refused "the operator removes with trusted.add only" distro remove-trusted-members "$OWNER" --from operator $FEES
  tx "$NEW_BIN" "the owner grants the operator trusted.remove" distro grant-access "$OPERATOR" trusted.remove - --from owner $FEES
  tx "$NEW_BIN" "the operator removes the owner key from the trusted members" distro remove-trusted-members "$OWNER" --from operator $FEES
  [ "$(trusted)" = "$OPERATOR" ] || die "distro trusted members after the removal: $(trusted), expected $OPERATOR"
  ok "distro trusted members: $(trusted)"
  tx "$NEW_BIN" "the owner revokes the operator's trusted.add" distro revoke-access "$OPERATOR" trusted.add --from owner $FEES
  refused "an add after the revocation" distro add-trusted-members "$OWNER" --from operator $FEES
  [ "$(trusted)" = "$OPERATOR" ] || die "distro trusted members changed: $(trusted)"
  ok "distro trusted members unchanged after the refused add: $(trusted)"
}
