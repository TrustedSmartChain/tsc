package keeper_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// testBlockTime is the block time the lockup tests run at.
var testBlockTime = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// setupLockupTest is SetupTest with the staking params set and a block time.
func setupLockupTest(t *testing.T) *testFixture {
	t.Helper()
	f := SetupTest(t)
	f.ctx = f.ctx.WithBlockTime(testBlockTime).WithBlockHeight(10)
	require.NoError(t, f.stakingKeeper.SetParams(f.ctx, stakingtypes.DefaultParams()))
	for _, addr := range f.addrs {
		f.accountkeeper.SetAccount(f.ctx, f.accountkeeper.NewAccountWithAddress(f.ctx, addr))
	}
	return f
}

func (f *testFixture) bondDenom(t *testing.T) string {
	t.Helper()
	d, err := f.stakingKeeper.BondDenom(f.ctx)
	require.NoError(t, err)
	return d
}

// inTx returns f.ctx as a transaction's context: baseapp gives every
// transaction's context the transaction's bytes.
func (f *testFixture) inTx() sdk.Context {
	return f.ctx.WithTxBytes([]byte("tx"))
}

// addDelegations gives del n delegations, one to each of n new bonded
// validators. Each validator holds 3 tokens for every 2 shares, so a
// delegation of 2*shares shares is worth 3*shares tokens, and one of an odd
// number of shares is worth a fraction that GetTotalDelegatedAmount rounds up.
// It returns the validators and the total GetTotalDelegatedAmount must report.
func (f *testFixture) addDelegations(t *testing.T, del sdk.AccAddress, n int, shares int64) ([]sdk.ValAddress, math.Int) {
	t.Helper()
	vals := make([]sdk.ValAddress, 0, n)
	total := math.ZeroInt()
	for i := 0; i < n; i++ {
		valAddr := sdk.ValAddress([]byte(fmt.Sprintf("val-%s-%011d", del.String()[len(del.String())-4:], i)))
		require.Len(t, valAddr, 20)
		v := stakingtypes.Validator{
			OperatorAddress: valAddr.String(),
			Status:          stakingtypes.Bonded,
			Tokens:          math.NewInt(3_000_000),
			DelegatorShares: math.LegacyNewDec(2_000_000),
		}
		require.NoError(t, f.stakingKeeper.SetValidator(f.ctx, v))
		d := stakingtypes.NewDelegation(del.String(), valAddr.String(), math.LegacyNewDec(shares))
		require.NoError(t, f.stakingKeeper.SetDelegation(f.ctx, d))
		vals = append(vals, valAddr)
		total = total.Add(v.TokensFromShares(d.Shares).Ceil().TruncateInt())
	}
	return vals, total
}

// totalDelegated runs GetTotalDelegatedAmount with a deadline, so that a
// loop that never ends fails the test instead of hanging it.
func (f *testFixture) totalDelegated(t *testing.T, ctx sdk.Context, addr sdk.AccAddress) math.Int {
	t.Helper()
	type result struct {
		total *math.Int
		err   error
	}
	done := make(chan result, 1)
	go func() {
		total, err := f.k.GetTotalDelegatedAmount(ctx, addr)
		done <- result{total, err}
	}()
	select {
	case r := <-done:
		require.NoError(t, r.err)
		return *r.total
	case <-time.After(30 * time.Second):
		t.Fatalf("GetTotalDelegatedAmount did not return within 30s")
		return math.Int{}
	}
}

// TestGetTotalDelegatedAmountReadsEveryDelegationOnce: with 100 or more
// delegations the old loop asked the staking keeper for the same first 100
// for ever. Every delegation is read once, and the rounding (each
// delegation's tokens rounded up) is unchanged.
func TestGetTotalDelegatedAmountReadsEveryDelegationOnce(t *testing.T) {
	for _, n := range []int{0, 1, 99, 100, 101, 250} {
		t.Run(fmt.Sprintf("%d delegations", n), func(t *testing.T) {
			f := setupLockupTest(t)
			del := f.addrs[0]
			// 3 shares each: 4.5 tokens, rounded up to 5.
			_, want := f.addDelegations(t, del, n, 3)
			require.Equal(t, math.NewInt(int64(5*n)), want)
			require.Equal(t, want, f.totalDelegated(t, f.ctx, del))
			// Another delegator's delegations are not counted.
			require.True(t, f.totalDelegated(t, f.ctx, f.addrs[1]).IsZero())
		})
	}
}

// The callers of GetTotalDelegatedAmount with more than 100 delegations:
// MsgLock, the staking hooks and the bank send restriction.
func TestTotalDelegatedCallersOver100Delegations(t *testing.T) {
	setup := func(t *testing.T) (*testFixture, sdk.AccAddress, []sdk.ValAddress, math.Int) {
		f := setupLockupTest(t)
		del := f.addrs[0]
		vals, total := f.addDelegations(t, del, 101, 2) // 3 tokens each
		require.Equal(t, math.NewInt(303), total)
		return f, del, vals, total
	}
	lock := func(f *testFixture, del sdk.AccAddress, amt math.Int) error {
		_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{
			Address: del.String(), UnlockDate: "2027-06-01", Amount: sdk.NewCoin(f.bondDenom(t), amt),
		})
		return err
	}

	t.Run("MsgLock", func(t *testing.T) {
		f, del, _, total := setup(t)
		err := lock(f, del, total.AddRaw(1))
		require.ErrorIs(t, err, types.ErrInsufficientDelegations)
		require.NoError(t, lock(f, del, total))
	})

	t.Run("staking hooks", func(t *testing.T) {
		f, del, vals, total := setup(t)
		require.NoError(t, lock(f, del, total))
		h := f.k.Hooks()
		// Delegations cover the locks.
		require.NoError(t, h.AfterDelegationModified(f.inTx(), del, vals[100]))
		// The last delegation (beyond the first 100) going away leaves them short.
		err := h.BeforeDelegationRemoved(f.inTx(), del, vals[100])
		require.ErrorIs(t, err, types.ErrInsufficientDelegations)
	})

	t.Run("send restriction", func(t *testing.T) {
		f, del, _, total := setup(t)
		require.NoError(t, lock(f, del, total))
		// Lock 3 more than is delegated: they stay frozen in the balance.
		require.NoError(t, f.k.SetLockByAddress(f.ctx, del, &types.Lock{UnlockDate: "2027-07-01", Amount: math.NewInt(3)}))
		coins := sdk.NewCoins(sdk.NewCoin(f.bondDenom(t), math.NewInt(10)))
		require.NoError(t, f.bankkeeper.MintCoins(f.ctx, "mint", coins))
		require.NoError(t, f.bankkeeper.SendCoinsFromModuleToAccount(f.ctx, "mint", del, coins))
		_, err := f.k.SendRestrictionFn(f.ctx, del, f.addrs[1], sdk.NewCoins(sdk.NewCoin(f.bondDenom(t), math.NewInt(8))))
		require.ErrorContains(t, err, "insufficient unlocked balance")
		_, err = f.k.SendRestrictionFn(f.ctx, del, f.addrs[1], sdk.NewCoins(sdk.NewCoin(f.bondDenom(t), math.NewInt(7))))
		require.NoError(t, err)
	})
}
