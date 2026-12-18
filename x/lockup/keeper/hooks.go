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
// a block-level context (BeginBlock, EndBlock, genesis, an upgrade handler)
// never has one.
type redelegationExemptions struct {
	// remaining counts, per (delegator, source validator) pair, the
	// source-side reductions of that delegation still exempt from the lock
	// check: one per top-level MsgBeginRedelegate of the pair.
	remaining map[string]int
	// sharesBefore holds, per pair with an exemption left, the delegation's
	// shares when BeforeDelegationSharesModified last fired, so that
	// AfterDelegationModified can tell a reduction (the source side of a
	// redelegation or an undelegation) from an increase (a delegation, or
	// the destination side of a redelegation).
	sharesBefore map[string]math.LegacyDec
}

func redelegateMapKey(delAddr sdk.AccAddress, valAddr sdk.ValAddress) string {
	return string(delAddr) + "\x00" + string(valAddr)
}

// WithRedelegating returns ctx carrying one more redelegation exemption for
// the (delegator, source validator) pair. The ante handler calls it once for
// each top-level MsgBeginRedelegate in a transaction, so each such message
// exempts exactly one source-side reduction of that delegation from the lock
// check: the redelegation unbonds from the source before it delegates to the
// destination, so the total is briefly lower, and the destination side is
// checked once it is delegated. Any further reduction of the same delegation
// in the same transaction (an undelegation beside the redelegation, in either
// order) is checked.
//
// Only a top-level MsgBeginRedelegate gets an exemption. A redelegation of
// locked stake sent through authz MsgExec or the EVM staking precompile is
// checked on its source side like an undelegation, and so is refused when the
// stake is locked; the workaround is a top-level MsgBeginRedelegate. That is
// deliberate (the smallest safe fix): the ante handler sees only the
// transaction's top-level messages.
func WithRedelegating(ctx context.Context, delAddr sdk.AccAddress, valSrcAddr sdk.ValAddress) context.Context {
	ex, ok := ctx.Value(redelegatingKey{}).(*redelegationExemptions)
	if !ok {
		ex = &redelegationExemptions{
			remaining:    map[string]int{},
			sharesBefore: map[string]math.LegacyDec{},
		}
		ctx = context.WithValue(ctx, redelegatingKey{}, ex)
	}
	ex.remaining[redelegateMapKey(delAddr, valSrcAddr)]++
	return ctx
}

// inTransaction reports whether ctx belongs to a transaction. baseapp gives
// every transaction's context the transaction's bytes (getContextForTx), in
// every mode that runs messages (FinalizeBlock and simulation), and the
// context of every message inside it (authz MsgExec, an EVM call into a
// precompile) is derived from that one. A block-level context (BeginBlock,
// EndBlock, PreBlock with upgrade handlers, InitChain) has none.
func inTransaction(ctx context.Context) bool {
	return len(sdk.UnwrapSDKContext(ctx).TxBytes()) > 0
}

// Hooks wraps the lockup keeper to implement the staking StakingHooks interface.
// This allows the lockup module to reject undelegations that would cause the
// total delegated amount to drop below the total locked amount — regardless of
// whether the undelegation originates from a Cosmos SDK message or an EVM
// staking precompile call.
//
// The hooks refuse only inside a transaction. Outside one (slashing in
// BeginBlock, EndBlock, genesis, an upgrade handler) they never refuse: a
// refusal there would fail the block and halt the chain. After a slash an
// account's active locks can therefore exceed its delegations; the bank send
// restriction keeps the difference frozen in its balance, and the locks are
// not trimmed.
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

// BeforeDelegationCreated is called when a new delegation is about to be created.
func (h Hooks) BeforeDelegationCreated(_ context.Context, _ sdk.AccAddress, _ sdk.ValAddress) error {
	return nil
}

// BeforeDelegationSharesModified is called when an existing delegation's shares
// are about to be modified (by Unbond or Delegate). At this point the
// delegation still holds its original shares, so we cannot yet verify the
// post-modification invariant. The check is deferred to
// AfterDelegationModified / BeforeDelegationRemoved. If the pair still has a
// redelegation exemption, the shares are noted so AfterDelegationModified can
// tell whether the delegation was reduced.
func (h Hooks) BeforeDelegationSharesModified(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) error {
	ex, ok := ctx.Value(redelegatingKey{}).(*redelegationExemptions)
	if !ok {
		return nil
	}
	key := redelegateMapKey(delAddr, valAddr)
	if ex.remaining[key] == 0 {
		return nil
	}
	delegation, err := h.k.stakingKeeper.GetDelegation(ctx, delAddr, valAddr)
	if err != nil {
		delete(ex.sharesBefore, key)
		return nil
	}
	ex.sharesBefore[key] = delegation.Shares
	return nil
}

// AfterDelegationModified fires after a delegation's shares have been changed
// but the delegation record still exists (a partial undelegation, either side
// of a redelegation, or a delegation). Inside a transaction we re-check the
// lockup invariant: totalDelegated >= totalLocked, unless this is a reduction
// that uses up one of the pair's redelegation exemptions (see
// WithRedelegating).
func (h Hooks) AfterDelegationModified(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) error {
	if !inTransaction(ctx) {
		return nil
	}
	if h.useRedelegationExemption(ctx, delAddr, valAddr, false) {
		return nil
	}
	return h.checkLockupInvariant(ctx, delAddr)
}

// BeforeDelegationRemoved fires when a delegation is about to be fully removed
// (shares reached zero). The delegation record still exists in the KV store at
// this point with its ORIGINAL shares (the SDK does not call SetDelegation
// before RemoveDelegation). We must subtract this delegation's value from the
// total before checking the invariant. Inside a transaction the check runs
// unless the removal uses up one of the pair's redelegation exemptions (see
// WithRedelegating); outside one it never refuses.
func (h Hooks) BeforeDelegationRemoved(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) error {
	if !inTransaction(ctx) {
		return nil
	}
	if h.useRedelegationExemption(ctx, delAddr, valAddr, true) {
		return nil
	}
	return h.checkLockupInvariantExcluding(ctx, delAddr, valAddr)
}

// useRedelegationExemption reports whether this hook call is a source-side
// reduction of a delegation whose pair still has a redelegation exemption,
// and if so uses that exemption up. removed is true for BeforeDelegationRemoved
// (always a reduction); for AfterDelegationModified the delegation counts as
// reduced only if its shares fell since BeforeDelegationSharesModified.
func (h Hooks) useRedelegationExemption(ctx context.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress, removed bool) bool {
	ex, ok := ctx.Value(redelegatingKey{}).(*redelegationExemptions)
	if !ok {
		return false
	}
	key := redelegateMapKey(delAddr, valAddr)
	if ex.remaining[key] == 0 {
		return false
	}
	before, noted := ex.sharesBefore[key]
	delete(ex.sharesBefore, key)
	if !removed {
		if !noted {
			return false
		}
		delegation, err := h.k.stakingKeeper.GetDelegation(ctx, delAddr, valAddr)
		if err != nil || !delegation.Shares.LT(before) {
			return false
		}
	}
	ex.remaining[key]--
	return true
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
