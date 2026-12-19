//go:build sizetest

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log"
	sdkmath "cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/client/flags"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	lockuptypes "github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// TestSizeRunInvariants opens the state of a stopped node of
// scripts/test_upgrade_v4_3_size.sh (SIZE_RUN_HOME, its home; SIZE_RUN_FIRST_DATE,
// the first date its binary was built with) and runs, on the last committed
// height: the license, network and distro modules' CheckInvariants, and the
// bank total supply and the staking bonded pool. It writes
// nothing. Built only with the sizetest tag, so not part of the test suite.
func TestSizeRunInvariants(t *testing.T) {
	home := os.Getenv("SIZE_RUN_HOME")
	if home == "" {
		t.Skip("SIZE_RUN_HOME is not set")
	}
	useDistroLocalFirstDate(t, os.Getenv("SIZE_RUN_FIRST_DATE"))

	db, err := dbm.NewDB("application", dbm.GoLevelDBBackend, filepath.Join(home, "data"))
	require.NoError(t, err)
	defer db.Close()
	opts := viper.New()
	opts.Set(flags.FlagHome, home)
	chainApp := NewChainApp(log.NewNopLogger(), db, nil, true, opts)
	chainID, err := ChainIDFromOpts(opts)
	require.NoError(t, err)

	height := chainApp.LastBlockHeight()
	ctx := chainApp.NewUncachedContext(false, cmtproto.Header{Height: height, ChainID: chainID, Time: time.Now().UTC()})
	t.Logf("size_run state at height %d, chain %s", height, chainID)

	run := func(name string, f func(sdk.Context) error) {
		start := time.Now()
		require.NoError(t, f(ctx), name)
		t.Logf("size_run invariant %-28s ok in %v", name, time.Since(start).Round(time.Millisecond))
	}
	run("license CheckInvariants", func(c sdk.Context) error { return chainApp.LicenseKeeper.CheckInvariants(c) })
	run("network CheckInvariants", func(c sdk.Context) error { return chainApp.NetworkKeeper.CheckInvariants(c) })
	run("distro CheckInvariants", func(c sdk.Context) error { return chainApp.DistroKeeper.CheckInvariants(c) })
	// The SDK at v0.53 no longer ships the bank and staking invariants (x/crisis
	// is deprecated), so the two that matter here are written out.
	run("bank total supply", func(c sdk.Context) error {
		sum := sdk.NewCoins()
		chainApp.BankKeeper.IterateAllBalances(c, func(_ sdk.AccAddress, coin sdk.Coin) bool {
			sum = sum.Add(coin)
			return false
		})
		supply, _, err := chainApp.BankKeeper.GetPaginatedTotalSupply(c, &query.PageRequest{Limit: 1_000_000})
		if err != nil {
			return err
		}
		if !sum.Equal(supply) {
			return fmt.Errorf("the balances add up to %s, the total supply is %s", sum, supply)
		}
		return nil
	})
	run("staking bonded pool", func(c sdk.Context) error {
		bonded := sdkmath.ZeroInt()
		vals, err := chainApp.StakingKeeper.GetAllValidators(c)
		if err != nil {
			return err
		}
		for _, v := range vals {
			if v.IsBonded() {
				bonded = bonded.Add(v.Tokens)
			}
		}
		bondDenom, err := chainApp.StakingKeeper.BondDenom(c)
		if err != nil {
			return err
		}
		pool := chainApp.BankKeeper.GetBalance(c, chainApp.AccountKeeper.GetModuleAddress(stakingtypes.BondedPoolName), bondDenom).Amount
		if !pool.Equal(bonded) {
			return fmt.Errorf("the bonded pool holds %s, the bonded validators' tokens add up to %s", pool, bonded)
		}
		t.Logf("size_run %d validators, %d bonded, bonded tokens %s", len(vals), countBonded(vals), bonded)
		return nil
	})

	run("staking delegation shares", func(c sdk.Context) error {
		vals, err := chainApp.StakingKeeper.GetAllValidators(c)
		if err != nil {
			return err
		}
		n := 0
		for _, v := range vals {
			va, err := sdk.ValAddressFromBech32(v.GetOperator())
			if err != nil {
				return err
			}
			dels, err := chainApp.StakingKeeper.GetValidatorDelegations(c, va)
			if err != nil {
				return err
			}
			sum := sdkmath.LegacyZeroDec()
			for _, d := range dels {
				sum = sum.Add(d.Shares)
			}
			if !sum.Equal(v.DelegatorShares) {
				return fmt.Errorf("validator %s: delegations hold %s shares, the validator records %s", v.GetOperator(), sum, v.DelegatorShares)
			}
			n += len(dels)
		}
		t.Logf("size_run %d delegations", n)
		return nil
	})
	if os.Getenv("SIZE_RUN_STAKE") == "true" {
		// x/lockup has no invariants of its own; these are its stores'
		// agreements: the expiration queue (by date) against each account's
		// locks (by address), and each account's locks covered by its
		// delegations.
		run("lockup stores and cover", func(c sdk.Context) error {
			lk := chainApp.LockupKeeper
			byAddr := map[string]sdkmath.Int{}
			queue := sdkmath.ZeroInt()
			if err := lk.IterateActiveLocks(c, c.BlockTime(), func(addr sdk.AccAddress, _ time.Time, amount sdkmath.Int) error {
				cur, ok := byAddr[addr.String()]
				if !ok {
					cur = sdkmath.ZeroInt()
				}
				byAddr[addr.String()] = cur.Add(amount)
				queue = queue.Add(amount)
				return nil
			}); err != nil {
				return err
			}
			// No stored total to compare: x/lockup keeps none, and the
			// total_locked_amount query sums the expiration queue, as here.
			total := queue
			for a, q := range byAddr {
				addr := sdk.MustAccAddressFromBech32(a)
				locked, err := lk.GetLockedAmountByAddress(c, addr)
				if err != nil {
					return err
				}
				if !locked.Equal(q) {
					return fmt.Errorf("%s: its locks hold %s, the expiration queue %s", a, locked, q)
				}
				delegated, err := lk.GetTotalDelegatedAmount(c, addr)
				if err != nil {
					return err
				}
				if locked.GT(*delegated) {
					return fmt.Errorf("%s: %s locked, only %s delegated", a, locked, delegated)
				}
			}
			if len(byAddr) == 0 {
				return fmt.Errorf("SIZE_RUN_STAKE=true but no lock is active")
			}
			t.Logf("size_run %d lock accounts, total locked %s", len(byAddr), total)
			return nil
		})
		// Every stored lock has its expiration queue entry (the same amount,
		// at the start of its date) and every entry its lock. A lock with no
		// entry is never pruned; an entry with no lock is pruned with nothing
		// to remove. The note prefix of the staking hooks is empty.
		run("lockup stores agree", func(c sdk.Context) error {
			gs, err := chainApp.LockupKeeper.ExportGenesis(c)
			if err != nil {
				return err
			}
			queue := map[string]sdkmath.Int{}
			for _, e := range gs.ExpirationQueue {
				k := e.Address + "/" + e.UnlockTime.UTC().Format(time.RFC3339)
				cur, ok := queue[k]
				if !ok {
					cur = sdkmath.ZeroInt()
				}
				queue[k] = cur.Add(e.Amount)
			}
			noEntry := 0
			for _, al := range gs.Locks {
				for _, l := range al.Locks {
					k := al.Address + "/" + l.UnlockDate + "T00:00:00Z"
					q, ok := queue[k]
					if !ok || !q.Equal(l.Amount) {
						noEntry++
						continue
					}
					delete(queue, k)
				}
			}
			noLock := len(queue)
			iter := storetypes.KVStorePrefixIterator(c.KVStore(chainApp.GetKey(lockuptypes.StoreKey)), lockuptypes.SharesBeforeKey)
			notes := 0
			for ; iter.Valid(); iter.Next() {
				notes++
			}
			iter.Close()
			t.Logf("size_run lockup: %d accounts with locks, %d queue entries; %d locks without their queue entry, %d queue entries without their lock, %d notes",
				len(gs.Locks), len(gs.ExpirationQueue), noEntry, noLock, notes)
			if noEntry != 0 || noLock != 0 || notes != 0 {
				return fmt.Errorf("the lockup stores disagree")
			}
			return nil
		})
	}

	run("nanorewards genesis", func(c sdk.Context) error {
		gs, err := chainApp.NanoRewardsKeeper.ExportGenesis(c)
		if err != nil {
			return err
		}
		if err := gs.Validate(); err != nil {
			return err
		}
		t.Logf("size_run %d nano reward releases", len(gs.Releases))
		return nil
	})
}

func countBonded(vals []stakingtypes.Validator) int {
	n := 0
	for _, v := range vals {
		if v.IsBonded() {
			n++
		}
	}
	return n
}
