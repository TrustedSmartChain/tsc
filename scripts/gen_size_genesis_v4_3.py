#!/usr/bin/env python3
"""Fill a v4.2.0 genesis with mainnet-sized license, node and account state.

Used by scripts/test_upgrade_v4_3_size.sh, which writes the base genesis with
the v4.2.0 binary (validators, the owner's keys, the old distro params) and
then calls this to add, in place:

  - tsc.node.trust licenses for synthetic holders, in one of three shapes:
      real  the spread of licenses per holder read from mainnet on
            2026-12-09 (1,835 holders, 52,487 active licenses; two holders
            with 3,824 each, 43 above the vote-weight cap of 200 licenses),
            stored below as counts only, no addresses;
      one   one license per holder (52,487 holders): the most holders;
      few   twelve holders with 1,000 to 10,000 licenses each, all above the
            cap;
    with mainnet's 130 revoked trust licenses (scaled), spread over holders
    that also hold active ones and holders that hold none;
  - the 47 active tsc.node.nano licenses over 8 holders as mainnet holds them
    (19, 19, 2, 2, 2, 1, 1, 1; six of the holders also hold trust licenses),
    one revoked, with start dates spread over the months before the upgrade
    day, one after it, "1970-01-01" (day 0) and "0001-01-01" (before 1970).
    The v4.3 handler holds each under its start date plus 90 days (the
    tsc.node.nano hold period), the one after the upgrade day and day 0
    included, and "0001-01-01", which gives no hold day, on the upgrade day.
    v4.2.0's
    genesis checks a start date's form only, so these import; a date of
    another form does not, and so cannot be on the chain;
  - one activation key per holder and one active node per active license
    (mainnet: 54,456 nodes), of the node type bound to the license type;
  - an account for every holder (1 TSC each) and every node (no balance);
  - a reserve account that tops the total supply up to SUPPLY_TSC (mainnet:
    4,420,000 TSC on 2026-12-09).

SCALE scales the trust licenses: for real, the number of holders (sampled
evenly across mainnet's spread, the largest holders included, so a small
SCALE keeps more licenses than SCALE x 52,487); for one, the holders; for few,
the licenses per holder. It scales the revoked ones too; the nano licenses
do not scale. It also writes EXPECTED, a JSON file of what the v4.3 upgrade must
leave, computed here from the generated licenses alone: every nano hold
(holder, day, count), the held license ids, each holder's vote weight and the
capped total (trust 100, nano 5, cap 20,000 per holder).

With a seventh argument, STAKE_PLAN, it also writes the delegations and
lockups to create on the running v4.2.0 chain (x/lockup has no genesis
state, and delegations in a genesis need validators in it rather than
gentxs, so the size script creates both with MsgMultiSendDelegateAndLock):
mainnet's 1,272 delegators (SCALE times; 98% of them license holders, as on
mainnet) with mainnet's spread of delegations per delegator (1 to 15) and per
validator; mainnet's 983 lock accounts, all delegators as on mainnet, with
its spread of locks per account (1 to 215) and unlock dates over the two
years after the upgrade day. The other delegators get their delegations
through the same message, so each holds one lock as well (on mainnet they
hold none): an assumption that adds about 290 locks to mainnet's 8,546.

The ceiling. The environment variables TRUST_TOTAL and NANO_TOTAL, when set,
fix the active license counts instead: TRUST_TOTAL active trust licenses in
the shape asked for (one: that many holders; real: mainnet's spread with its
holders scaled by TRUST_TOTAL / 52,487; few: the twelve holders scaled the
same way; for real and few the largest holder absorbs the rounding), and
NANO_TOTAL active nano licenses: the 47 above plus the rest one per trust
holder in turn, with start dates spread over the 300 days before the upgrade
day. On mainnet the license types' max_supply (240,000 trust, 200,000 nano,
fixed at creation) caps the active licenses of a type; revoked ones do not
count against it.

Usage:
  [TRUST_TOTAL=n] [NANO_TOTAL=n] gen_size_genesis_v4_3.py GENESIS EXPECTED SHAPE SCALE UPGRADE_DAY SUPPLY_TSC [STAKE_PLAN]
"""

import hashlib
import json
import os
import sys
from datetime import date, timedelta

E18 = 10**18
DENOM = "aTSC"
TRUST, NANO = "tsc.node.trust", "tsc.node.nano"
# The tsc.node.nano hold period the v4.3 upgrade sets (DistroNanoHoldDays).
NANO_HOLD_DAYS = 90
TRUST_NODE, NANO_NODE = "tsc.trust", "tsc.nano"
TRUST_WEIGHT, NANO_WEIGHT, CAP = 100, 5, 20_000

# Active tsc.node.trust licenses per holder on mainnet, 2026-12-09 (height
# 1,063,993): "count" or "count x holders".
REAL_SHAPE = (
    "1x427 2x125 3x57 4x146 5x98 6x139 7x109 8x71 9x39 10x81 11x26 12x55 13x22 "
    "14x26 15x43 16x13 17x12 18x9 19x17 20x34 21x11 22x8 23x4 24x4 25x24 26x10 "
    "27x3 28x10 29x7 30x5 31x7 32x5 33x7 34x2 35x6 36x6 37x3 38x3 39 40x9 42x4 "
    "44x2 45x3 48 49 50x8 51x2 53x3 55x4 56x3 58x2 59 60x7 61x2 65x2 66x3 67x2 "
    "68 70 72 73 75x3 79 82 84 89 90 91 93 100x11 105x6 106x2 108 109 110x2 113 "
    "116 121 127 133x2 143 150x2 151 153 155 166 167 168 200x6 209 218 225 226 "
    "229 246 250x2 275 276 284 306 317 345 390 400x2 500x2 525 550x5 600x2 625 "
    "666 735 800x2 811 815 895 900 954 999 1000x3 3824x2"
)
MAINNET_ACTIVE_TRUST = 52_487
MAINNET_REVOKED_TRUST = 130
# Mainnet, 2026-12-09: delegations per delegator, per validator, and locks
# per lock account ("count" or "count x accounts").
DELEGATION_SHAPE = "1x286 2x171 3x117 4x99 5x94 6x69 7x56 8x52 9x48 10x40 11x40 12x45 13x91 14x55 15x9"
VALIDATOR_DELEGATIONS = [629, 616, 614, 563, 552, 528, 521, 501, 494, 491, 474, 467, 368, 78, 71]
LOCK_SHAPE = (
    "1x342 2x147 3x96 4x66 5x65 6x39 7x22 8x14 9x19 10x10 11x10 12x7 13x9 14x7 15x8 16x11 17x4 "
    "18x7 19 20x2 21x3 22x4 23x3 24x2 25 26x2 27 29x6 30x3 31 32x4 33x4 34 35x4 36x3 37x2 39x2 "
    "40x2 41x4 43x2 44 45x2 46x2 48 49 50x3 53 55x2 57 60 64 66 67 68 72 73 76 78 79 85 86 88 93 "
    "94 96 103 104 112 118 119 120 122 127 130 131 133 141 215"
)
MAINNET_DELEGATORS, MAINNET_LOCK_ACCOUNTS, DELEGATORS_HOLDING_LICENSES = 1272, 983, 1252
FEW_SHAPE = [10000, 8000, 6000, 5000, 5000, 4000, 4000, 3000, 3000, 2000, 1487, 1000]

CHARSET = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"


def _polymod(values):
    gen = [0x3B6A57B2, 0x26508E6D, 0x1EA119FA, 0x3D4233DD, 0x2A1462B3]
    chk = 1
    for v in values:
        b = chk >> 25
        chk = (chk & 0x1FFFFFF) << 5 ^ v
        for i in range(5):
            chk ^= gen[i] if ((b >> i) & 1) else 0
    return chk


def bech32(hrp, data20):
    acc, bits, out = 0, 0, []
    for b in data20:
        acc = (acc << 8) | b
        bits += 8
        while bits >= 5:
            bits -= 5
            out.append((acc >> bits) & 31)
    if bits:
        out.append((acc << (5 - bits)) & 31)
    hrpx = [ord(c) >> 5 for c in hrp] + [0] + [ord(c) & 31 for c in hrp]
    pm = _polymod(hrpx + out + [0] * 6) ^ 1
    chk = [(pm >> 5 * (5 - i)) & 31 for i in range(6)]
    return hrp + "1" + "".join(CHARSET[d] for d in out + chk)


def addr(label):
    return bech32("tsc", hashlib.sha256(("size-run/" + label).encode()).digest()[:20])


def day_date(d):
    return (date(1970, 1, 1) + timedelta(days=d)).isoformat()


def scaled(n, scale):
    return max(1, round(n * scale))


def spread(text):
    out = []
    for tok in text.split():
        c, _, k = tok.partition("x")
        out += [int(c)] * int(k or 1)
    return sorted(out, reverse=True)


def sample(sorted_counts, want):
    """want values evenly spaced over sorted_counts (repeated past its length)."""
    n = len(sorted_counts)
    return sorted((sorted_counts[(i * n // want) % n] for i in range(want)), reverse=True)


def stake_plan(scale, holders, upgrade_day):
    """[to, validator index, unlock date] per MsgMultiSendDelegateAndLock
    output, and the counts the plan makes."""
    import random
    n = scaled(MAINNET_DELEGATORS, scale)
    n_lock = min(n, scaled(MAINNET_LOCK_ACCOUNTS, scale))
    n_holding = min(len(holders), round(n * DELEGATORS_HOLDING_LICENSES / MAINNET_DELEGATORS))
    step = max(1, len(holders) // max(1, n_holding))
    delegators = [holders[(i * step) % len(holders)] for i in range(n_holding)]
    delegators = list(dict.fromkeys(delegators))
    delegators += [addr("delegator/%d" % i) for i in range(n - len(delegators))]
    # Lock accounts delegate to more validators on mainnet (6.2 on average,
    # against 3.2): the largest delegation counts go to them.
    dcounts = sample(spread(DELEGATION_SHAPE), n)
    lcounts = sample(spread(LOCK_SHAPE), n_lock)
    random.Random(7).shuffle(lcounts)
    dates = [day_date(upgrade_day + 1 + (i * 730) // 726) for i in range(726)]
    rnd = random.Random(11)
    outputs, delegations, locks = [], 0, 0
    for i, d in enumerate(delegators):
        k = dcounts[i]
        vals = []
        while len(vals) < k:
            v = rnd.choices(range(len(VALIDATOR_DELEGATIONS)), weights=VALIDATOR_DELEGATIONS)[0]
            if v not in vals:
                vals.append(v)
        nl = lcounts[i] if i < n_lock else 1
        start = rnd.randrange(len(dates))
        mydates = [dates[(start + j * 3) % len(dates)] for j in range(nl)]
        for j in range(max(k, nl)):
            outputs.append([d, vals[j % k], mydates[j % nl]])
        delegations += k
        locks += nl
    return outputs, {"delegators": n, "delegators_holding_licenses": sum(1 for d in delegators if d in set(holders)),
                     "delegations": delegations, "lock_accounts": n, "lock_accounts_as_on_mainnet": n_lock,
                     "locks": locks, "outputs": len(outputs)}


def trust_counts(shape, scale):
    if shape == "real":
        counts = []
        for tok in REAL_SHAPE.split():
            c, _, k = tok.partition("x")
            counts += [int(c)] * int(k or 1)
        counts.sort(reverse=True)
        want = scaled(len(counts), scale)
        if want >= len(counts):
            reps, rest = divmod(want, len(counts))
            out = counts * reps
            out += [counts[(i * len(counts)) // rest] for i in range(rest)] if rest else []
            return sorted(out, reverse=True)
        # Evenly spaced holders of the sorted spread, the largest included.
        return [counts[(i * len(counts)) // want] for i in range(want)]
    if shape == "one":
        return [1] * scaled(MAINNET_ACTIVE_TRUST, scale)
    if shape == "few":
        return [scaled(c, scale) for c in FEW_SHAPE]
    raise SystemExit("SHAPE must be real, one or few, not %r" % shape)


def main():
    if len(sys.argv) not in (7, 8):
        raise SystemExit(__doc__)
    gpath, epath, shape, scale_s, upgrade_day_s, supply_tsc = sys.argv[1:7]
    plan_path = sys.argv[7] if len(sys.argv) == 8 else None
    scale, upgrade_day = float(scale_s), int(upgrade_day_s)
    g = json.load(open(gpath))
    app = g["app_state"]
    genesis_time = g["genesis_time"]

    trust_total = int(os.environ.get("TRUST_TOTAL") or 0)
    nano_total = int(os.environ.get("NANO_TOTAL") or 0)
    if trust_total:
        scale = trust_total / MAINNET_ACTIVE_TRUST
    counts = trust_counts(shape, scale)
    if trust_total:
        if shape == "one":
            counts = [1] * trust_total
        else:
            counts[0] += trust_total - sum(counts)
            if counts[0] < 1:
                raise SystemExit("TRUST_TOTAL %d: the rounding does not fit the largest holder" % trust_total)
    holders = [addr("%s/holder/%d" % (shape, i)) for i in range(len(counts))]
    revoked_n = scaled(MAINNET_REVOKED_TRUST, scale)

    licenses, next_id = [], 1
    active = {}  # holder -> [trust, nano]

    def add_license(holder, typ, start, status="LICENSE_STATUS_ACTIVE", end=""):
        nonlocal next_id
        licenses.append({"id": str(next_id), "type": typ, "holder": holder,
                         "start_date": start, "end_date": end, "status": status})
        if status == "LICENSE_STATUS_ACTIVE":
            active.setdefault(holder, [0, 0])[0 if typ == TRUST else 1] += 1
        next_id += 1
        return next_id - 1

    # Trust start dates cycle over the ~23 months before the upgrade day, as
    # mainnet's run from 2025-01-01.
    first_trust_day = upgrade_day - 700
    k = 0
    for h, c in zip(holders, counts):
        for _ in range(c):
            add_license(h, TRUST, day_date(first_trust_day + (k * 7919) % 700))
            k += 1
    # Revoked trust: two holders with active licenses, the rest holders with
    # none (mainnet: 11 holders, 2 of them also active).
    rev_holders = holders[:2] + [addr("%s/revoked/%d" % (shape, i)) for i in range(9)]
    for i in range(revoked_n):
        add_license(rev_holders[i % len(rev_holders)], TRUST, day_date(upgrade_day - 400),
                    "LICENSE_STATUS_REVOKED", day_date(upgrade_day - 20))

    # Nano: 8 holders, six of them trust holders (the last six, holders with
    # few licenses in every shape but few).
    nano_holders = holders[-6:] if len(holders) >= 8 else holders[:6]
    nano_holders = nano_holders + [addr("%s/nano/%d" % (shape, i)) for i in range(8 - len(nano_holders))]
    U = upgrade_day
    H = NANO_HOLD_DAYS
    nano_plan = [  # (holder index, start date, count, expected hold day)
        (0, day_date(U - 2), 18, U - 2 + H), (0, day_date(U - 8), 1, U - 8 + H),
        (1, day_date(U - 2), 19, U - 2 + H),
        (2, day_date(U - 146), 2, U - 146 + H),
        (3, day_date(U - 145), 2, U - 145 + H),
        (4, day_date(U - 71), 2, U - 71 + H),
        (5, day_date(U + 5), 1, U + 5 + H),  # after the upgrade day
        (6, "1970-01-01", 1, H),             # day 0: held 1970-04-01
        (7, "0001-01-01", 1, U),             # before 1970, no hold day: the upgrade day
    ]
    holds, held_ids = {}, []
    for hi, start, c, hold_day in nano_plan:
        for _ in range(c):
            held_ids.append(add_license(nano_holders[hi], NANO, start))
        key = (nano_holders[hi], hold_day)
        holds[key] = holds.get(key, 0) + c
    revoked_nano = add_license(nano_holders[4], NANO, day_date(U - 71), "LICENSE_STATUS_REVOKED", day_date(U - 30))
    # The ceiling's further nano licenses: one per trust holder in turn,
    # start dates over the 300 days before the upgrade day.
    extra_nano = max(0, nano_total - len(held_ids))
    for i in range(extra_nano):
        h, d = holders[i % len(holders)], U - 1 - (i * 7919) % 300
        held_ids.append(add_license(h, NANO, day_date(d)))
        holds[(h, d + H)] = holds.get((h, d + H), 0) + 1

    lic = app["license"]
    by_type = {}
    for l in licenses:
        t = by_type.setdefault(l["type"], [0, 0])
        t[0 if l["status"] == "LICENSE_STATUS_ACTIVE" else 1] += 1
    for lt in lic["license_types"]:
        a, r = by_type.get(lt["id"], [0, 0])
        lt["active_count"], lt["revoked_count"], lt["issued_count"] = str(a), str(r), str(a + r)
        # max_supply caps the active licenses; revoked ones do not count.
        if int(lt["max_supply"]) and int(lt["max_supply"]) < a:
            lt["max_supply"] = str(a)
    lic["licenses"] = licenses
    lic["next_license_id"] = str(next_id)

    # x/network: an activation key per holder with an active license, a node
    # per active license.
    net = app["network"]
    keys, nodes = [], []
    for h, (t, n) in active.items():
        key = addr("key/" + h)
        keys.append({"address": key, "operator": h, "created_at": genesis_time,
                     "status": "ACTIVATION_KEY_STATUS_ACTIVE"})
        for typ, cnt in ((TRUST_NODE, t), (NANO_NODE, n)):
            for i in range(cnt):
                nodes.append({"address": addr("node/%s/%s/%d" % (h, typ, i)), "operator": h,
                              "activated_by": key, "type": typ, "status": "NODE_STATUS_ACTIVE",
                              "last_active_time": genesis_time, "last_status_time": genesis_time})
    net["activation_keys"] = net.get("activation_keys", []) + keys
    net["nodes"] = net.get("nodes", []) + nodes

    # Accounts: every holder (1 TSC) and node (none), then the reserve.
    auth, bank = app["auth"], app["bank"]
    known = {a["address"] for a in auth["accounts"]}
    num = max(int(a["account_number"]) for a in auth["accounts"]) + 1

    def account(a):
        nonlocal num
        if a in known:
            return
        known.add(a)
        auth["accounts"].append({"@type": "/cosmos.auth.v1beta1.BaseAccount", "address": a,
                                 "pub_key": None, "account_number": str(num), "sequence": "0"})
        num += 1

    for h in dict.fromkeys(list(active) + rev_holders):
        account(h)
        bank["balances"].append({"address": h, "coins": [{"denom": DENOM, "amount": str(E18)}]})
    for n in nodes:
        account(n["address"])
    total = sum(int(c["amount"]) for b in bank["balances"] for c in b["coins"] if c["denom"] == DENOM)
    reserve = int(supply_tsc) * E18 - total
    if reserve <= 0:
        raise SystemExit("the balances already reach %d TSC; raise SUPPLY_TSC" % int(supply_tsc))
    reserve_addr = addr("reserve")
    account(reserve_addr)
    bank["balances"].append({"address": reserve_addr, "coins": [{"denom": DENOM, "amount": str(reserve)}]})
    bank["supply"] = [c for c in bank["supply"] if c["denom"] != DENOM] + [{"denom": DENOM, "amount": str(total + reserve)}]

    # No validator is jailed for downtime during a run: the validators that
    # do not run a node never sign.
    app["slashing"]["params"]["signed_blocks_window"] = "1000000"

    json.dump(g, open(gpath, "w"), separators=(",", ":"))

    stake = None
    if plan_path:
        outputs, stake = stake_plan(scale, [h for h in active if active[h][0]], upgrade_day)
        json.dump({**stake, "outputs": outputs}, open(plan_path, "w"))  # the list, not the count

    weights = {h: TRUST_WEIGHT * t + NANO_WEIGHT * n for h, (t, n) in active.items()}
    expected = {
        "shape": shape, "scale": scale,
        "trust_active": by_type[TRUST][0], "trust_revoked": by_type[TRUST][1],
        "nano_active": by_type[NANO][0], "nano_revoked": by_type[NANO][1],
        "holders": len(active), "trust_holders": sum(1 for t, _ in active.values() if t),
        "holders_above_cap": sum(1 for w in weights.values() if w > CAP),
        "nodes": len(nodes), "activation_keys": len(keys), "accounts": len(auth["accounts"]),
        "supply": str(total + reserve),
        "total_capped_vote_weight": sum(min(w, CAP) for w in weights.values()),
        "holds": sorted("%s|%d|%d" % (h, d, c) for (h, d), c in holds.items()),
        "held_ids": sorted(held_ids), "revoked_nano_id": revoked_nano,
        "nano_ids": sorted(int(l["id"]) for l in licenses if l["type"] == NANO),
        "stake": stake,
        "sample_weights": dict(sorted(weights.items(), key=lambda kv: -kv[1])[:10]
                               + [(h, weights[h]) for h in list(active)[::max(1, len(active) // 20)]]
                               + [(h, weights[h]) for h in nano_holders]),
    }
    json.dump(expected, open(epath, "w"), indent=1)
    print("%s x%g: %d trust (%d revoked) for %d holders, %d above the cap; %d nano (%d revoked); "
          "%d nodes, %d keys, %d accounts; supply %d TSC; capped vote weight %d" % (
              shape, scale, expected["trust_active"], expected["trust_revoked"], expected["trust_holders"],
              expected["holders_above_cap"], expected["nano_active"], expected["nano_revoked"],
              len(nodes), len(keys), len(auth["accounts"]), (total + reserve) // E18,
              expected["total_capped_vote_weight"]))
    if stake:
        print("stake plan: %(delegators)d delegators (%(delegators_holding_licenses)d hold licenses), "
              "%(delegations)d delegations, %(locks)d locks over %(lock_accounts)d accounts "
              "(%(lock_accounts_as_on_mainnet)d with mainnet's spread), %(outputs)d outputs" % stake)


if __name__ == "__main__":
    main()
