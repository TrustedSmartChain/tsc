package keeper_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"

	module "github.com/TrustedSmartChain/tsc/v4/x/lockup"
	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// storeRecords returns every key and value of the lockup store.
func (f *testFixture) storeRecords(t *testing.T) [][2][]byte {
	t.Helper()
	store := f.ctx.KVStore(f.storeKey)
	iter := store.Iterator(nil, nil)
	defer iter.Close()
	var out [][2][]byte
	for ; iter.Valid(); iter.Next() {
		out = append(out, [2][]byte{append([]byte(nil), iter.Key()...), append([]byte(nil), iter.Value()...)})
	}
	return out
}

// seedLocks writes locks the way the chain does: MsgLock (over two
// accounts and several dates, merging into an existing date) and MsgExtend
// (a partial and a full move), plus records earlier bugs could leave: a lock
// with no queue entry, a queue entry with no lock, an expired lock and a
// zero amount.
func (f *testFixture) seedLocks(t *testing.T) {
	t.Helper()
	denom := f.bondDenom(t)
	for _, del := range f.addrs[:2] {
		f.addDelegations(t, del, 3, 2_000) // 9,000 tokens
	}
	lock := func(del sdk.AccAddress, date string, amt int64) {
		_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: date, Amount: sdk.NewInt64Coin(denom, amt)})
		require.NoError(t, err)
	}
	lock(f.addrs[0], "2027-03-01", 1_000)
	lock(f.addrs[0], "2027-01-15", 2_000)
	lock(f.addrs[0], "2027-03-01", 500)
	lock(f.addrs[1], "2028-01-01", 4_000)
	lock(f.addrs[1], "2027-12-31", 1)
	_, err := f.msgServer.Extend(f.ctx, &types.MsgExtend{Address: f.addrs[0].String(), Extensions: []*types.Extension{
		{FromDate: "2027-03-01", ToDate: "2027-09-01", Amount: sdk.NewInt64Coin(denom, 700)},
	}})
	require.NoError(t, err)
	_, err = f.msgServer.Extend(f.ctx, &types.MsgExtend{Address: f.addrs[1].String(), Extensions: []*types.Extension{
		{FromDate: "2027-12-31", ToDate: "2028-01-01", Amount: sdk.NewInt64Coin(denom, 1)},
	}})
	require.NoError(t, err)

	other := f.addrs[2]
	require.NoError(t, f.k.SetLockByAddress(f.ctx, other, &types.Lock{UnlockDate: "2026-01-01", Amount: math.NewInt(5)}))
	require.NoError(t, f.k.SetLockByAddress(f.ctx, other, &types.Lock{UnlockDate: "2027-02-02", Amount: math.ZeroInt()}))
	require.NoError(t, f.k.AddToExpirationQueue(f.ctx, time.Date(2029, 4, 4, 0, 0, 0, 0, time.UTC), other, math.NewInt(9)))
	require.NoError(t, f.k.AddToExpirationQueue(f.ctx, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), other, math.ZeroInt()))
}

// TestGenesisExportImportKeepsEveryLock: an export imported into an empty
// store gives the module's store back byte for byte, every key and value
// under both prefixes, also through JSON.
func TestGenesisExportImportKeepsEveryLock(t *testing.T) {
	f := setupLockupTest(t)
	f.seedLocks(t)
	want := f.storeRecords(t)
	require.Len(t, want, 3+6, "three accounts' locks and six queue entries")

	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, gs.Validate())
	require.Len(t, gs.Locks, 3)
	require.Len(t, gs.ExpirationQueue, 6)

	// Straight into an empty store.
	g := setupLockupTest(t)
	require.Empty(t, g.storeRecords(t))
	require.NoError(t, g.k.InitGenesis(g.ctx, gs))
	require.Equal(t, want, g.storeRecords(t))
	again, err := g.k.ExportGenesis(g.ctx)
	require.NoError(t, err)
	require.Equal(t, gs, again)

	// Through the module's JSON, as `tscd export` and InitChain do.
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	bz := f.appModule.ExportGenesis(f.ctx, cdc)
	require.NoError(t, f.appModule.ValidateGenesis(cdc, nil, bz))
	var fromJSON types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(bz, &fromJSON))
	require.Equal(t, *gs, fromJSON)
	h := setupLockupTest(t)
	h.appModule.InitGenesis(h.ctx, cdc, bz)
	require.Equal(t, want, h.storeRecords(t))
}

func TestGenesisDefaultIsEmptyAndValid(t *testing.T) {
	gs := types.DefaultGenesis()
	require.NoError(t, gs.Validate())
	require.Empty(t, gs.Locks)
	require.Empty(t, gs.ExpirationQueue)

	f := setupLockupTest(t)
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	bz := module.AppModuleBasic{}.DefaultGenesis(cdc)
	require.NoError(t, module.AppModuleBasic{}.ValidateGenesis(cdc, nil, bz))
	f.appModule.InitGenesis(f.ctx, cdc, bz)
	require.Empty(t, f.storeRecords(t))
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Equal(t, gs, exported)
}

// InitGenesis, and the module's genesis validation, refuse a state Validate
// refuses.
func TestInitGenesisValidates(t *testing.T) {
	f := setupLockupTest(t)
	bad := &types.GenesisState{Locks: []types.AddressLocks{{
		Address: f.addrs[0].String(),
		Locks:   []*types.Lock{{UnlockDate: "2027-01-01", Amount: math.NewInt(-1)}},
	}}}
	require.ErrorContains(t, f.k.InitGenesis(f.ctx, bad), "negative amount")
	require.Empty(t, f.storeRecords(t))

	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	bz, err := cdc.MarshalJSON(bad)
	require.NoError(t, err)
	require.ErrorContains(t, module.AppModuleBasic{}.ValidateGenesis(cdc, nil, bz), "negative amount")
}

// A note of a delegation's shares (the staking hooks write one and delete it
// within one staking change) is never exported, and InitGenesis writes none:
// the genesis reads and writes only the two lock prefixes.
func TestGenesisCarriesNoNote(t *testing.T) {
	f := setupLockupTest(t)
	f.seedLocks(t)
	want, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)

	vals, _ := f.addDelegations(t, f.addrs[0], 1, 2)
	h := f.k.Hooks()
	require.NoError(t, h.BeforeDelegationSharesModified(f.inTx(), f.addrs[0], vals[0]))
	notes := func(f *testFixture) int {
		n := 0
		for _, r := range f.storeRecords(t) {
			if r[0][0] == types.SharesBeforeKey[0] {
				n++
			}
		}
		return n
	}
	require.Equal(t, 1, notes(f), "the Before hook wrote a note")

	got, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Equal(t, want, got)

	g := setupLockupTest(t)
	require.NoError(t, g.k.InitGenesis(g.ctx, got))
	require.Zero(t, notes(g))

	require.NoError(t, h.AfterDelegationModified(f.inTx(), f.addrs[0], vals[0]))
	require.Zero(t, notes(f), "the After hook deleted it")
}
