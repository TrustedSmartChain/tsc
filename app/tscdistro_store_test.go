package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"

	"cosmossdk.io/log"
	"cosmossdk.io/store/metrics"
	"cosmossdk.io/store/rootmulti"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// requireReleasesOnlyInTSCDistro checks where TSC's records are: the
// tscdistro store holds exactly n keys, every one a Nano reward release at
// prefix 104, and the distro store holds no key at or above prefix 100, the
// range a network's own collections use.
func requireReleasesOnlyInTSCDistro(t *testing.T, chainApp *ChainApp, ctx sdk.Context, n int) {
	t.Helper()
	own := storeKeys(t, chainApp, ctx, tscdistrotypes.StoreKey)
	require.Len(t, own, n, "the tscdistro store's keys")
	for k := range own {
		require.Equal(t, byte(104), k[0], "a tscdistro key not at the releases' prefix 104: %x", k)
	}
	for k := range storeKeys(t, chainApp, ctx, distrotypes.StoreKey) {
		require.Less(t, k[0], byte(100), "a key of TSC's range in the distro store: %x", k)
	}
}

// The app mounts the tscdistro store, and no store's name is a whole prefix
// of another's (an app with such a pair does not start). tscdistro is
// checked against every store the app mounts, transient ones included.
func TestTSCDistroStoreMounted(t *testing.T) {
	chainApp := Setup(t, "chain-test", 9001)
	require.NotNil(t, chainApp.GetKey(tscdistrotypes.StoreKey), "the tscdistro store is not mounted")
	require.NotNil(t, chainApp.GetKey(distrotypes.StoreKey))
	byName := chainApp.CommitMultiStore().(*rootmulti.Store).StoreKeysByName()
	require.Contains(t, byName, tscdistrotypes.StoreKey)
	require.Greater(t, len(byName), 2)
	for a := range byName {
		for b := range byName {
			if a != b {
				require.False(t, strings.HasPrefix(b, a), "store %q is a whole prefix of store %q", a, b)
			}
		}
	}
}

// v4.3's store changes add tscdistro and nothing else; the loader is staged
// for v4.3's height by the plan route and the fork route alike.
func TestPendingStoreUpgradesV4_3(t *testing.T) {
	require.Equal(t, storetypes.StoreUpgrades{Added: []string{"tscdistro"}}, v4_3StoreUpgrades())
	v43 := v4_3StoreUpgrades()
	for _, tc := range []struct {
		name       string
		info       upgradetypes.Plan
		forkHeight int64
		wantHeight int64
		want       *storetypes.StoreUpgrades
	}{
		{name: "no upgrade info, no fork", info: upgradetypes.Plan{}},
		{name: "mainnet's v4.2 plan file, no fork", info: upgradetypes.Plan{Name: "v4.2", Height: 913300}},
		{name: "v4.3 through a plan", info: upgradetypes.Plan{Name: UpgradeNameV4_3, Height: 1_100_000}, wantHeight: 1_100_000, want: &v43},
		{name: "fork with mainnet's v4.2 plan file", info: upgradetypes.Plan{Name: "v4.2", Height: 913300}, forkHeight: 1_200_000, wantHeight: 1_200_000, want: &v43},
		{name: "fork with no plan file", info: upgradetypes.Plan{}, forkHeight: 1_200_000, wantHeight: 1_200_000, want: &v43},
		{name: "a plan file naming v4.3 beats the fork height", info: upgradetypes.Plan{Name: UpgradeNameV4_3, Height: 1_100_000}, forkHeight: 1_200_000, wantHeight: 1_100_000, want: &v43},
	} {
		t.Run(tc.name, func(t *testing.T) {
			height, got := pendingStoreUpgrades(tc.info, tc.forkHeight)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.wantHeight, height)
		})
	}
}

// Replays the start at the v4.3 height against a real multistore: the last
// commit, v4.2's, has no tscdistro store, and this binary mounts one.
// Without the loader the node does not start. With it, the store is added
// empty and writable, the other stores keep their data, the next commit
// carries it, and the node starts again afterwards, with the loader still
// staged for the upgrade height (upgrade-info.json still names it) and
// without it.
func TestV4_3StoreLoadAddsTSCDistro(t *testing.T) {
	db := dbm.NewMemDB()
	distroKey := storetypes.NewKVStoreKey(distrotypes.StoreKey)
	bankKey := storetypes.NewKVStoreKey("bank")
	newStore := func(withTSCDistro bool) (*rootmulti.Store, *storetypes.KVStoreKey) {
		ms := rootmulti.NewStore(db, log.NewNopLogger(), metrics.NewNoOpMetrics())
		ms.MountStoreWithDB(distroKey, storetypes.StoreTypeIAVL, nil)
		ms.MountStoreWithDB(bankKey, storetypes.StoreTypeIAVL, nil)
		if !withTSCDistro {
			return ms, nil
		}
		key := storetypes.NewKVStoreKey(tscdistrotypes.StoreKey)
		ms.MountStoreWithDB(key, storetypes.StoreTypeIAVL, nil)
		return ms, key
	}

	// v4.2: two commits without the store.
	pre, _ := newStore(false)
	require.NoError(t, pre.LoadLatestVersion())
	pre.GetKVStore(distroKey).Set([]byte{0}, []byte("removed params"))
	pre.GetKVStore(bankKey).Set([]byte("balance"), []byte{2})
	pre.Commit()
	last := pre.Commit()
	upgradeHeight := last.Version + 1
	info := upgradetypes.Plan{Name: UpgradeNameV4_3, Height: upgradeHeight}

	// Without the loader the node stops.
	plain, _ := newStore(true)
	require.ErrorContains(t, plain.LoadLatestVersion(), "new stores should be added using StoreUpgrades")

	// With it, the store is added.
	post, key := newStore(true)
	height, upgrades := pendingStoreUpgrades(info, ForkHeightV4_3)
	require.Equal(t, upgradeHeight, height)
	require.NoError(t, upgradetypes.UpgradeStoreLoader(height, upgrades)(post))
	require.Equal(t, []byte{2}, post.GetKVStore(bankKey).Get([]byte("balance")))
	require.Equal(t, []byte("removed params"), post.GetKVStore(distroKey).Get([]byte{0}))
	it := post.GetKVStore(key).Iterator(nil, nil)
	require.False(t, it.Valid(), "the added store is not empty")
	require.NoError(t, it.Close())
	post.GetKVStore(key).Set([]byte{104, 1}, []byte("a release"))
	upgraded := post.Commit()
	require.Equal(t, upgradeHeight, upgraded.Version)
	ci, err := post.GetCommitInfo(upgraded.Version)
	require.NoError(t, err)
	var names []string
	for _, si := range ci.StoreInfos {
		names = append(names, si.Name)
	}
	require.Contains(t, names, tscdistrotypes.StoreKey, "the upgrade block's commit has no tscdistro store")

	// The node restarts after the upgrade block: with the loader staged as
	// upgrade-info.json still names v4.3, and with a plain load.
	for _, withLoader := range []bool{true, false} {
		again, key := newStore(true)
		if withLoader {
			require.NoError(t, upgradetypes.UpgradeStoreLoader(height, upgrades)(again))
		} else {
			require.NoError(t, again.LoadLatestVersion())
		}
		require.Equal(t, upgraded, again.LastCommitID())
		require.Equal(t, []byte("a release"), again.GetKVStore(key).Get([]byte{104, 1}))
	}
}

// The app itself stages the loader: on a database whose last commit, v4.2's,
// has every store this app mounts but tscdistro, the app loads when
// upgrade-info.json names v4.3 at the next height, as the old binary writes
// it when it stops at the plan height, and does not load without the file.
// After the upgrade height is committed, it loads again with the file still
// there.
func TestV4_3AppStagesTheStoreLoader(t *testing.T) {
	ref := Setup(t, "chain-test", 9001)
	var kvNames []string
	for name, key := range ref.CommitMultiStore().(*rootmulti.Store).StoreKeysByName() {
		if _, ok := key.(*storetypes.KVStoreKey); ok && name != tscdistrotypes.StoreKey {
			kvNames = append(kvNames, name)
		}
	}
	require.NotEmpty(t, kvNames)

	v4_2DB := func(t *testing.T) (dbm.DB, int64) {
		t.Helper()
		db := dbm.NewMemDB()
		ms := rootmulti.NewStore(db, log.NewNopLogger(), metrics.NewNoOpMetrics())
		for _, name := range kvNames {
			ms.MountStoreWithDB(storetypes.NewKVStoreKey(name), storetypes.StoreTypeIAVL, nil)
		}
		require.NoError(t, ms.LoadLatestVersion())
		ms.Commit()
		return db, ms.Commit().Version
	}
	newApp := func(t *testing.T, db dbm.DB, home string) *ChainApp {
		t.Helper()
		opts := testAppOptions(t, testChainID)
		opts[flags.FlagHome] = home
		return NewChainApp(log.NewNopLogger(), db, nil, false, opts, baseapp.SetChainID(testChainID))
	}

	t.Run("without upgrade-info.json the node does not start", func(t *testing.T) {
		db, _ := v4_2DB(t)
		chainApp := newApp(t, db, t.TempDir())
		require.ErrorContains(t, chainApp.LoadLatestVersion(), "new stores should be added using StoreUpgrades")
	})
	t.Run("with v4.3 in upgrade-info.json the store is added", func(t *testing.T) {
		db, last := v4_2DB(t)
		home := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(home, "data"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(home, "data", upgradetypes.UpgradeInfoFilename),
			[]byte(fmt.Sprintf(`{"name":%q,"height":%d}`, UpgradeNameV4_3, last+1)), 0o600))
		chainApp := newApp(t, db, home)
		require.NoError(t, chainApp.LoadLatestVersion())
		cms := chainApp.CommitMultiStore()
		cms.GetKVStore(chainApp.GetKey(tscdistrotypes.StoreKey)).Set([]byte{104, 1}, []byte("a release"))
		require.Equal(t, last+1, cms.Commit().Version)

		restarted := newApp(t, db, home)
		require.NoError(t, restarted.LoadLatestVersion())
		require.Equal(t, last+1, restarted.LastBlockHeight())
		require.Equal(t, []byte("a release"), restarted.CommitMultiStore().GetKVStore(restarted.GetKey(tscdistrotypes.StoreKey)).Get([]byte{104, 1}))
	})
}

// After the v4.3 upgrade, releases made in real blocks are stored in the
// tscdistro store only, at prefix 104, and nothing of TSC's is in the
// distro store. The query answers at a past height as the chain was then:
// at the height of the first release it does not show a later one.
func TestV4_3ReleasesInTSCDistroStoreAndPastHeights(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	requireReleasesOnlyInTSCDistro(t, chainApp, ctx, 0)
	env.nextBlock(5 * time.Second)

	const startDate = "2026-09-01" // plus 90 days is 2026-11-30, before the block's date
	a, b := sdk.AccAddress([]byte("tscdistro operator a")), sdk.AccAddress([]byte("tscdistro operator b"))
	seedNano(t, chainApp, env.ctx, a, startDate, 1)
	seedNano(t, chainApp, env.ctx, b, startDate, 1)
	grantDistroAction(t, chainApp, env.ctx, env.operator.String(), tscdistrotypes.ActionRelease)
	env.nextBlock(5 * time.Second)

	const gas = 300_000
	fee := sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(gas).TruncateInt()))
	send := func(op sdk.AccAddress) int64 {
		t.Helper()
		h := env.ctx.BlockHeight()
		msg := &tscdistrotypes.MsgReleaseNanoRewards{Signer: env.operator.String(),
			Releases: []tscdistrotypes.NanoRewardReleaseItem{{Operator: op.String(), HoldStartDate: startDate}}}
		res := env.nextBlock(5*time.Second, env.encode(env.signTx(env.operatorPriv, fee, gas, nil, msg)))
		require.Len(t, res, 1)
		require.Zero(t, res[0].Code, res[0].Log)
		return h
	}
	first := send(a)
	second := send(b)
	require.Greater(t, second, first)
	requireReleasesOnlyInTSCDistro(t, chainApp, env.ctx, 2)

	query := func(height int64) []string {
		t.Helper()
		req := &tscdistrotypes.QueryNanoRewardReleasesRequest{}
		bz, err := req.Marshal()
		require.NoError(t, err)
		res, err := chainApp.Query(context.Background(), &abci.RequestQuery{
			Path: "/tscdistro.v1.Query/NanoRewardReleases", Data: bz, Height: height,
		})
		require.NoError(t, err)
		require.Zero(t, res.Code, res.Log)
		if height != 0 {
			require.Equal(t, height, res.Height)
		}
		var out tscdistrotypes.QueryNanoRewardReleasesResponse
		require.NoError(t, out.Unmarshal(res.Value))
		var ops []string
		for _, r := range out.Releases {
			ops = append(ops, r.Operator)
		}
		return ops
	}
	require.Empty(t, query(first-1), "before any release")
	require.Equal(t, []string{a.String()}, query(first), "at the first release's height, not the later one")
	require.ElementsMatch(t, []string{a.String(), b.String()}, query(second))
	require.ElementsMatch(t, []string{a.String(), b.String()}, query(0), "the latest height")
}

// A record of TSC's range left in the distro store before the upgrade is
// deleted with the rest of that store (ReplaceEarlierModule), and a
// release already in the tscdistro store when the upgrade runs refuses it,
// leaving the state as it was: the upgrade starts the module with none.
func TestV4_3StartsWithNoNanoRewardRelease(t *testing.T) {
	t.Run("a stale key in the distro store is deleted", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		ctx.KVStore(chainApp.GetKey(distrotypes.StoreKey)).Set([]byte{104, 1, 2}, []byte("stale"))
		ctx.KVStore(chainApp.GetKey(distrotypes.StoreKey)).Set([]byte{128, 1, 2}, []byte("stale"))
		applyV4_3(t, chainApp, ctx)
		requireReleasesOnlyInTSCDistro(t, chainApp, ctx, 0)
	})
	t.Run("a stored release refuses the upgrade", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		op := v4_3Addr("a stale release")
		require.NoError(t, chainApp.TSCDistroKeeper.InitGenesis(ctx, &tscdistrotypes.GenesisState{Releases: []tscdistrotypes.NanoRewardRelease{{
			Operator: op, HoldStartDate: 20600, ReleasedHeight: 1,
			ReleasedTime: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), ReleasedBy: op,
		}}}))
		require.ErrorContains(t, chainApp.checkTSCDistroStoreEmpty(ctx), "1 Nano reward releases and 0 wallet holds are stored")
		requireV4_3Refused(t, chainApp, ctx, "1 Nano reward releases and 0 wallet holds are stored after the upgrade, want none")
		require.Len(t, storeKeys(t, chainApp, ctx, tscdistrotypes.StoreKey), 1)
	})
	t.Run("a stored wallet hold refuses the upgrade", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		op := v4_3Addr("a stale hold signer")
		require.NoError(t, chainApp.TSCDistroKeeper.InitGenesis(ctx, &tscdistrotypes.GenesisState{WalletHolds: []tscdistrotypes.WalletHold{{
			Wallet: v4_3Addr("a stale held wallet"), Reason: "stale", HeldBy: op, HeldHeight: 1,
			HeldTime: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		}}}))
		require.ErrorContains(t, chainApp.checkTSCDistroStoreEmpty(ctx), "0 Nano reward releases and 1 wallet holds are stored")
		requireV4_3Refused(t, chainApp, ctx, "0 Nano reward releases and 1 wallet holds are stored after the upgrade, want none")
		require.Len(t, storeKeys(t, chainApp, ctx, tscdistrotypes.StoreKey), 1)
	})
	t.Run("any other key in the tscdistro store refuses the upgrade", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		ctx.KVStore(chainApp.GetKey(tscdistrotypes.StoreKey)).Set([]byte{102, 1}, []byte("stale"))
		require.ErrorContains(t, chainApp.checkTSCDistroStoreEmpty(ctx), "the tscdistro store holds key 6601 after the upgrade, want none")
		requireV4_3Refused(t, chainApp, ctx, "the tscdistro store holds key 6601 after the upgrade, want none")
	})
	t.Run("the upgrade starts with no wallet hold", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		applyV4_3(t, chainApp, ctx)
		res, err := chainApp.TSCDistroKeeper.ExportGenesis(ctx)
		require.NoError(t, err)
		require.Empty(t, res.WalletHolds)
		require.Empty(t, res.Releases)
	})
}
