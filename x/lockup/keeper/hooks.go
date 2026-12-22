package keeper

import (
	"context"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// redelegatingKey is the context key under which a transaction carries its
// redelegation exemptions.
type redelegatingKey struct{}

// redelegationExemptions is one transaction's redelegation exemptions. The
// ante handler creates it for the transaction's top-level MsgBeginRedelegate
// messages; the hooks use it up. It lives in the transaction's context only:
// a block-level context (BeginBlock, EndBlock, genesis, an upgrade handler),
// a query and a governance proposal never have one.
type redelegationExemptions struct {
	// remaining counts, per (delegator, source validator) pair, the
	// source-side reductions of that delegation still exempt from the lock
	// check: one per top-level MsgBeginRedelegate of the pair.
	remaining map[string]int
}

func redelegateMapKey(delAddr sdk.AccAddress, valAddr sdk.ValAddress) string {
	return string(delAddr) + "\x00" + string(valAddr)
}

// WithRedelegating returns ctx carrying one more redelegation exemption for
// the (delegator, source validator) pair. The ante handler calls it once for
// each top-level MsgBeginRedelegate in a transaction, so each such message
// exempts exactly one source-side reduction of that delegation from the lock
// check: the redelegation unbonds from the source before it delegates to the
// destination, so the total is briefly lower, and the destination side is an
// increase. Any further reduction of the same delegation in the same
// transaction (an undelegation beside the redelegation, in either order) is
// checked.
//
// Only a top-level MsgBeginRedelegate gets an exemption. A redelegation of
// locked stake sent through authz MsgExec or the EVM staking precompile is
// checked on its source side like an undelegation, and so is refused when the
// stake is locked; the workaround is a top-level MsgBeginRedelegate. That is
// deliberate: the ante handler sees only the transaction's top-level messages.
func WithRedelegating(ctx context.Context, delAddr sdk.AccAddress, valSrcAddr sdk.ValAddress) context.Context {
	ex, ok := ctx.Value(redelegatingKey{}).(*redelegationExemptions)
	if !ok {
		ex = &redelegationExemptions{remaining: map[string]int{}}
		ctx = context.WithValue(ctx, redelegatingKey{}, ex)
	}
	ex.remaining[redelegateMapKey(delAddr, valSrcAddr)]++
	return ctx
}

// enforcing reports whether the lock check applies in ctx: inside a
// transaction (baseapp gives every transaction's context its bytes, in
// FinalizeBlock and in simulation, and every message inside it, through
// authz MsgExec or an EVM call into a precompile, runs in a context derived
// from that one), in a context that never commits (IsCheckTx: CheckTx and
// every query context, such as eth_call, eth_estimateGas and the EVM traces),
// and in a governance proposal's message (WithGovernanceMark). It does not
// apply in a block-level context (BeginBlock with its slashing, EndBlock,
// PreBlock with upgrade handlers, InitChain): there a refusal would fail the
// block and halt the chain.
func enforcing(ctx context.Context) bool {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	return len(sdkCtx.TxBytes()) > 0 || sdkCtx.IsCheckTx() || hasGovernanceMark(ctx)
}

// Hooks wraps the lockup keeper to implement the staking StakingHooks
// interface. Through them the lockup module refuses a change to a delegation
// that would leave the delegator's total delegated amount below its active
// locks, whatever path the change takes: a Cosmos SDK message, authz MsgExec,
// the EVM staking precompile, a governance proposal.
//
// The rules, where the check applies (see enforcing):
//
//   - A change that increases one delegation's shares (a delegation, the
//     destination side of a redelegation, a cancelled unbonding, a new
//     delegation) is never refused. After a slash an account's locks can be
//     above its delegations; it can still add stake and move it.
//   - A reduction (an undelegation, the source side of a redelegation, a
//     removal) is checked: the total delegated afterwards must cover the
//     active locks. The one exception is the source side of a top-level
//     MsgBeginRedelegate (see WithRedelegating).
//
// To tell an increase from a reduction, BeforeDelegationSharesModified notes
// the delegation's shares (BeforeDelegationCreated notes zero) in the
// module's store, and AfterDelegationModified compares the shares with the
// note; AfterDelegationModified and BeforeDelegationRemoved delete the note
// whatever they decide. The staking keeper calls a Before hook and then an
// After or Removed hook within one change, so a note lives only while that
// change runs: committed state never holds one. A note is written only where
// the check applies and only for an account that has stored locks, or whose
// (delegator, validator) pair still has a redelegation exemption to use up.
// A change with no note is treated as a reduction and checked; for an
// account with no active locks that check passes.
//
// Where the check does not apply (slashing in BeginBlock, EndBlock, genesis,
// an upgrade handler) the hooks never refuse: a refusal there would fail the
// block and halt the chain. After a slash an account's active locks can
// therefore exceed its delegations; the bank send restriction keeps the
// difference frozen in its balance, and the locks are not trimmed.
type Hooks struct {
	k Keeper
}

var _ stakingtypes.StakingHooks = Hooks{}

// Hooks returns the lockup module's staking hooks.
func (k Keeper) Hooks() Hooks {
	return Hooks{k}
}

// --------------------------------------------------------------------------
// Delegation hooks — enforce the lockup invariant
// --------------------------------------------------------------------------

// BeforeDelegationCreated is called when a new delegation is about to be
// created: its shares before the change are zero.
func (h Hooks) BeforeDelegationCreated(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) error {
	note, err := h.needsNote(ctx, delAddr, valAddr)
	if err != nil || !note {
		return err
	}
	return h.k.noteSharesBefore(ctx, delAddr, valAddr, math.LegacyZeroDec())
}

// BeforeDelegationSharesModified is called when an existing delegation's
// shares are about to change (by Unbond or Delegate). The delegation still
// holds its shares from before the change; they are noted so that
// AfterDelegationModified can tell a reduction from an increase.
func (h Hooks) BeforeDelegationSharesModified(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) error {
	note, err := h.needsNote(ctx, delAddr, valAddr)
	if err != nil || !note {
		return err
	}
	delegation, err := h.k.stakingKeeper.GetDelegation(ctx, delAddr, valAddr)
	if err != nil {
		// No delegation to note: leave no note, so the change is checked.
		return nil
	}
	return h.k.noteSharesBefore(ctx, delAddr, valAddr, delegation.Shares)
}

// needsNote reports whether a Before hook must note the delegation's shares:
// where the check applies, for an account with stored locks (a change of an
// account without locks passes the check whatever it is), or for a pair that
// still has a redelegation exemption (so that its reductions use the
// exemptions up in order, also before the account has locks).
func (h Hooks) needsNote(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) (bool, error) {
	if !enforcing(ctx) {
		return false, nil
	}
	if ex, ok := ctx.Value(redelegatingKey{}).(*redelegationExemptions); ok && ex.remaining[redelegateMapKey(delAddr, valAddr)] > 0 {
		return true, nil
	}
	return h.k.storeService.OpenKVStore(ctx).Has(h.k.GetLocksByAddressKey(delAddr))
}

// AfterDelegationModified fires after a delegation's shares have been changed
// but the delegation record still exists (a partial undelegation, either side
// of a redelegation, or a delegation). An increase is never refused. A
// reduction is checked (totalDelegated >= totalLocked), unless it uses up one
// of the pair's redelegation exemptions (see WithRedelegating).
func (h Hooks) AfterDelegationModified(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) error {
	if !enforcing(ctx) {
		return nil
	}
	before, noted, err := h.k.takeSharesBefore(ctx, delAddr, valAddr)
	if err != nil {
		return err
	}
	if noted {
		delegation, err := h.k.stakingKeeper.GetDelegation(ctx, delAddr, valAddr)
		if err == nil && delegation.Shares.GTE(before) {
			return nil
		}
		if h.useRedelegationExemption(ctx, delAddr, valAddr) {
			return nil
		}
	}
	return h.checkLockupInvariant(ctx, delAddr)
}

// BeforeDelegationRemoved fires when a delegation is about to be fully removed
// (shares reached zero), always a reduction. The delegation record still
// exists in the KV store at this point with its ORIGINAL shares (the SDK does
// not call SetDelegation before RemoveDelegation), so its value is subtracted
// from the total before checking the invariant. The check runs unless the
// removal uses up one of the pair's redelegation exemptions (see
// WithRedelegating).
func (h Hooks) BeforeDelegationRemoved(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) error {
	if !enforcing(ctx) {
		return nil
	}
	_, noted, err := h.k.takeSharesBefore(ctx, delAddr, valAddr)
	if err != nil {
		return err
	}
	if noted && h.useRedelegationExemption(ctx, delAddr, valAddr) {
		return nil
	}
	return h.checkLockupInvariantExcluding(ctx, delAddr, valAddr)
}

// useRedelegationExemption reports whether the pair still has a redelegation
// exemption for this reduction, and if so uses it up. Only a reduction calls
// it, so exemptions go to the pair's first reductions in the transaction.
func (h Hooks) useRedelegationExemption(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) bool {
	ex, ok := ctx.Value(redelegatingKey{}).(*redelegationExemptions)
	if !ok {
		return false
	}
	key := redelegateMapKey(delAddr, valAddr)
	if ex.remaining[key] == 0 {
		return false
	}
	ex.remaining[key]--
	return true
}

// sharesBeforeKey is the store key of the note of the (delegator, validator)
// delegation's shares before a change. Both addresses are length-prefixed,
// so the key is unambiguous for addresses of any length up to 255 bytes (the
// SDK's limit).
func sharesBeforeKey(delAddr sdk.AccAddress, valAddr sdk.ValAddress) []byte {
	key := make([]byte, 0, len(types.SharesBeforeKey)+2+len(delAddr)+len(valAddr))
	key = append(key, types.SharesBeforeKey...)
	key = append(key, byte(len(delAddr)))
	key = append(key, delAddr...)
	key = append(key, byte(len(valAddr)))
	return append(key, valAddr...)
}

// noteSharesBefore notes the delegation's shares before a change.
func (k Keeper) noteSharesBefore(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress, shares math.LegacyDec) error {
	bz, err := shares.Marshal()
	if err != nil {
		return err
	}
	return k.storeService.OpenKVStore(ctx).Set(sharesBeforeKey(delAddr, valAddr), bz)
}

// takeSharesBefore returns and deletes the note of the delegation's shares
// before the change; noted is false when there is none (or it does not
// decode).
func (k Keeper) takeSharesBefore(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) (shares math.LegacyDec, noted bool, err error) {
	store := k.storeService.OpenKVStore(ctx)
	key := sharesBeforeKey(delAddr, valAddr)
	bz, err := store.Get(key)
	if err != nil {
		return math.LegacyDec{}, false, err
	}
	if bz == nil {
		return math.LegacyDec{}, false, nil
	}
	if err := store.Delete(key); err != nil {
		return math.LegacyDec{}, false, err
	}
	if err := shares.Unmarshal(bz); err != nil {
		return math.LegacyDec{}, false, nil
	}
	return shares, true, nil
}

// checkLockupInvariant verifies that the delegator's total delegated amount is
// still >= their total locked amount. Returns an error if the invariant is
// violated, which causes the staking keeper to abort the operation.
func (h Hooks) checkLockupInvariant(ctx context.Context, delAddr sdk.AccAddress) error {
	return h.checkLockupInvariantExcluding(ctx, delAddr, nil)
}

// checkLockupInvariantExcluding is the core invariant check. If excludeVal is
// non-nil, the delegation to that validator is excluded from the total (used by
// BeforeDelegationRemoved where the KV store still has the old record).
func (h Hooks) checkLockupInvariantExcluding(ctx context.Context, delAddr sdk.AccAddress, excludeVal sdk.ValAddress) error {
	sdkCtx := sdk.UnwrapSDKContext(ctx)

	totalLocked, err := h.k.GetLockedAmountByAddress(sdkCtx, delAddr)
	if err != nil {
		return err
	}

	// No locks — nothing to enforce.
	if totalLocked.IsZero() {
		return nil
	}

	totalDelegated, err := h.k.GetTotalDelegatedAmount(sdkCtx, delAddr)
	if err != nil {
		return err
	}

	// If we're inside BeforeDelegationRemoved, the delegation being removed
	// is still in the KV store with its original shares. Subtract it.
	if excludeVal != nil {
		excludeAmount, err := h.k.GetDelegationAmount(sdkCtx, delAddr, excludeVal)
		if err != nil {
			return err
		}
		adjusted := totalDelegated.Sub(excludeAmount)
		totalDelegated = &adjusted
	}

	if totalDelegated.LT(*totalLocked) {
		incr(ctx, MetricDelegationRefused, 1)
		return types.ErrInsufficientDelegations.Wrapf(
			"undelegation would cause delegated amount to drop below locked amount: delegated %s < locked %s",
			totalDelegated.String(),
			totalLocked.String(),
		)
	}

	return nil
}

// --------------------------------------------------------------------------
// Validator hooks — no-ops for the lockup module
// --------------------------------------------------------------------------

func (h Hooks) AfterValidatorCreated(_ context.Context, _ sdk.ValAddress) error {
	return nil
}

func (h Hooks) BeforeValidatorModified(_ context.Context, _ sdk.ValAddress) error {
	return nil
}

func (h Hooks) AfterValidatorRemoved(_ context.Context, _ sdk.ConsAddress, _ sdk.ValAddress) error {
	return nil
}

func (h Hooks) AfterValidatorBonded(_ context.Context, _ sdk.ConsAddress, _ sdk.ValAddress) error {
	return nil
}

func (h Hooks) AfterValidatorBeginUnbonding(_ context.Context, _ sdk.ConsAddress, _ sdk.ValAddress) error {
	return nil
}

// BeforeValidatorSlashed is a no-op: a slash may leave an account's locks
// above its delegations (see Hooks).
func (h Hooks) BeforeValidatorSlashed(_ context.Context, _ sdk.ValAddress, _ math.LegacyDec) error {
	return nil
}

func (h Hooks) AfterUnbondingInitiated(_ context.Context, _ uint64) error {
	return nil
}
