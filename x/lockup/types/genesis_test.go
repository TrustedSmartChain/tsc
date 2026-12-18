package types_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

var (
	addr1 = sdk.AccAddress([]byte("addr1_______________")).String()
	addr2 = sdk.AccAddress([]byte("addr2_______________")).String()
	day1  = time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	day2  = time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
)

func lock(date string, amt math.Int) *types.Lock {
	return &types.Lock{UnlockDate: date, Amount: amt}
}

// validGenesis has two accounts' locks and a queue that does not agree with
// them (an extra entry, a missing one): only structure is checked.
func validGenesis() *types.GenesisState {
	return &types.GenesisState{
		Locks: []types.AddressLocks{
			{Address: addr1, Locks: []*types.Lock{lock("2027-01-15", math.NewInt(5)), lock("2027-06-01", math.ZeroInt())}},
			{Address: addr2, Locks: []*types.Lock{lock("2026-01-01", math.NewInt(1))}},
		},
		ExpirationQueue: []types.ExpirationQueueEntry{
			{UnlockTime: day1, Address: addr1, Amount: math.NewInt(5)},
			{UnlockTime: day2, Address: addr1, Amount: math.ZeroInt()},
			{UnlockTime: day1, Address: addr2, Amount: math.NewInt(99)},
		},
	}
}

func TestGenesisState_Validate(t *testing.T) {
	tests := []struct {
		desc   string
		mutate func(gs *types.GenesisState)
		errMsg string
	}{
		{desc: "valid, the lists need not agree", mutate: func(*types.GenesisState) {}},
		{desc: "empty", mutate: func(gs *types.GenesisState) { *gs = types.GenesisState{} }},
		{desc: "an address with no locks", mutate: func(gs *types.GenesisState) { gs.Locks[1].Locks = nil }},
		{
			desc:   "invalid lock address",
			mutate: func(gs *types.GenesisState) { gs.Locks[0].Address = "tsc1notanaddress" },
			errMsg: "invalid address",
		},
		{
			desc:   "empty lock address",
			mutate: func(gs *types.GenesisState) { gs.Locks[0].Address = "" },
			errMsg: "invalid address",
		},
		{
			desc:   "address twice",
			mutate: func(gs *types.GenesisState) { gs.Locks[1].Address = addr1 },
			errMsg: "appears twice",
		},
		{
			desc:   "nil lock",
			mutate: func(gs *types.GenesisState) { gs.Locks[0].Locks[1] = nil },
			errMsg: "is empty",
		},
		{
			desc:   "unlock date that does not parse",
			mutate: func(gs *types.GenesisState) { gs.Locks[0].Locks[1].UnlockDate = "2027-6-01" },
			errMsg: "invalid unlock date",
		},
		{
			desc: "locks out of date order",
			mutate: func(gs *types.GenesisState) {
				gs.Locks[0].Locks[0], gs.Locks[0].Locks[1] = gs.Locks[0].Locks[1], gs.Locks[0].Locks[0]
			},
			errMsg: "is not after",
		},
		{
			desc:   "two locks on one date",
			mutate: func(gs *types.GenesisState) { gs.Locks[0].Locks[1].UnlockDate = "2027-01-15" },
			errMsg: "is not after",
		},
		{
			desc:   "lock amount not set",
			mutate: func(gs *types.GenesisState) { gs.Locks[0].Locks[0].Amount = math.Int{} },
			errMsg: "amount is not set",
		},
		{
			desc:   "negative lock amount",
			mutate: func(gs *types.GenesisState) { gs.Locks[0].Locks[0].Amount = math.NewInt(-1) },
			errMsg: "negative amount",
		},
		{
			desc:   "invalid queue address",
			mutate: func(gs *types.GenesisState) { gs.ExpirationQueue[0].Address = "x" },
			errMsg: "invalid address",
		},
		{
			desc:   "queue entry twice",
			mutate: func(gs *types.GenesisState) { gs.ExpirationQueue[1].UnlockTime = day1 },
			errMsg: "appears twice",
		},
		{
			desc:   "queue time before 1970",
			mutate: func(gs *types.GenesisState) { gs.ExpirationQueue[0].UnlockTime = time.Time{} },
			errMsg: "whole second",
		},
		{
			desc:   "queue time not a whole second",
			mutate: func(gs *types.GenesisState) { gs.ExpirationQueue[0].UnlockTime = day1.Add(time.Millisecond) },
			errMsg: "whole second",
		},
		{
			desc:   "queue amount not set",
			mutate: func(gs *types.GenesisState) { gs.ExpirationQueue[2].Amount = math.Int{} },
			errMsg: "amount is not set",
		},
		{
			desc:   "negative queue amount",
			mutate: func(gs *types.GenesisState) { gs.ExpirationQueue[2].Amount = math.NewInt(-5) },
			errMsg: "negative amount",
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			gs := validGenesis()
			tc.mutate(gs)
			err := gs.Validate()
			if tc.errMsg == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.errMsg)
			}
		})
	}
}

func TestDefaultGenesisIsEmptyAndValid(t *testing.T) {
	gs := types.DefaultGenesis()
	require.NoError(t, gs.Validate())
	require.Empty(t, gs.Locks)
	require.Empty(t, gs.ExpirationQueue)
}

// A round trip through JSON keeps every field.
func TestGenesisStateJSONRoundTrip(t *testing.T) {
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	gs := validGenesis()
	bz, err := cdc.MarshalJSON(gs)
	require.NoError(t, err)
	var got types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(bz, &got))
	require.Equal(t, *gs, got)
}
