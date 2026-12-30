package app

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	distro "github.com/nodelabs-sdk/nodelabs/x/distro"
	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	license "github.com/nodelabs-sdk/nodelabs/x/license"
	licensetest "github.com/nodelabs-sdk/nodelabs/x/license/testutil/keeper"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"
	network "github.com/nodelabs-sdk/nodelabs/x/network"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
	"github.com/TrustedSmartChain/tsc/v4/emission"
	tscdistro "github.com/TrustedSmartChain/tsc/v4/x/tscdistro"
	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// The gasless env's blocks start on 2026-12-01 (gaslessTestBlockTime), the
// day the v4.3 tests upgrade on, so the distro types start the day after,
// the day TSC's algorithm 2 takes effect on these chains.
const (
	v4_3UpgradeDate = "2026-12-01"
	v4_3FirstDate   = "2026-12-02"
)

// useDistroLocalFirstDate builds the apps the test makes after it with their
// distro types starting on date.
func useDistroLocalFirstDate(t *testing.T, date string) {
	t.Helper()
	prev := DistroLocalFirstDate
	t.Cleanup(func() { DistroLocalFirstDate = prev })
	DistroLocalFirstDate = date
}

// v4_3Addr is a made-up account address for label, as a tsc1 string.
func v4_3Addr(label string) string {
	h := sha256.Sum256([]byte("v4.3 test/" + label))
	return sdk.AccAddress(h[:20]).String()
}

// v4_3TrustedOperators is two made-up trusted operators, throwaway addresses no
// test signs with, that tests add by MsgAddTrustedOperators after the upgrade
// (addTrustedOperatorsByGrant or addTrustedOperatorsByAuthority). A function, as the address prefix is set
// after package variables are.
func v4_3TrustedOperators() []string {
	return []string{
		sdk.AccAddress([]byte("v4.3 trusted operator 1")).String(),
		sdk.AccAddress([]byte("v4.3 trusted operator 2")).String(),
	}
}

// removedDistroParams is the removed distro module's params as mainnet holds
// them: start 2025-03-29, a 48-month halving period, aTSC, and a minting and
// a receiving address (the removed module's defaults).
func removedDistroParams() legacydistro.Params {
	return legacydistro.Params{
		MintingAddress:        "tsc1cd3de90g8ktz20qtyc945chwg8pg8xn9trwpz4",
		ReceivingAddress:      "tsc1grl8wuaj0yg6wvzvyxdtnnajp9em49m5fjz07v",
		Denom:                 "aTSC",
		DistributionStartDate: "2025-03-29",
		MonthsInHalvingPeriod: 48,
	}
}

func removedDistroParamsBytes(t *testing.T, p legacydistro.Params) []byte {
	t.Helper()
	bz, err := p.Marshal()
	require.NoError(t, err)
	return bz
}

// distroStoreKeys lists every key of the distro store.
func distroStoreKeys(t *testing.T, chainApp *ChainApp, ctx sdk.Context) map[string][]byte {
	t.Helper()
	return storeKeys(t, chainApp, ctx, distrotypes.StoreKey)
}

// storeKeys lists every key of the named store, with its value.
func storeKeys(t *testing.T, chainApp *ChainApp, ctx sdk.Context, storeKey string) map[string][]byte {
	t.Helper()
	store := ctx.KVStore(chainApp.GetKey(storeKey))
	it := store.Iterator(nil, nil)
	defer it.Close()
	out := map[string][]byte{}
	for ; it.Valid(); it.Next() {
		out[string(it.Key())] = append([]byte(nil), it.Value()...)
	}
	return out
}

// requireDistroStoresNoEmission checks that the distro module holds nothing
// of the supply or of emission after the v4.3 upgrade: no entry under the
// module's retired prefix 23, which held the emission settings before the
// chain stopped recording decimals, and nothing counted as minted by the
// module (the upgrade's remainder mint is not the module's).
func requireDistroStoresNoEmission(t *testing.T, chainApp *ChainApp, ctx sdk.Context) {
	t.Helper()
	for k := range distroStoreKeys(t, chainApp, ctx) {
		require.NotEqual(t, byte(23), k[0], "a key at the retired emission settings prefix: %x", k)
	}
	totals, err := chainApp.DistroKeeper.GetModuleTotals(ctx)
	require.NoError(t, err)
	require.True(t, totals.MintedTotal.IsZero(), "the module counts %s minted", totals.MintedTotal)
}

// setRemovedDistroState makes the distro store hold what the removed module
// left: its params at prefix 0 and nothing else.
func setRemovedDistroState(t *testing.T, chainApp *ChainApp, ctx sdk.Context, p legacydistro.Params) {
	t.Helper()
	store := ctx.KVStore(chainApp.GetKey(distrotypes.StoreKey))
	for k := range distroStoreKeys(t, chainApp, ctx) {
		store.Delete([]byte(k))
	}
	store.Set(removedDistroParamsKey, removedDistroParamsBytes(t, p))
}

// seedV4_3Licenses gives the env's operator one tsc.node.trust and two
// tsc.node.nano licenses, creating both license types.
func seedV4_3Licenses(t *testing.T, env *gaslessEnv, ctx sdk.Context) {
	t.Helper()
	lk := env.app.LicenseKeeper
	licensetest.SeedActiveLicenses(t, lk, ctx, env.operator.String(), DistroTrustLicenseType, 1)
	licensetest.SeedActiveLicenses(t, lk, ctx, env.operator.String(), DistroNanoLicenseType, 2)
}

// v4_3Snapshot is the state a refused v4.3 upgrade must leave as it was.
type v4_3Snapshot struct {
	distro        map[string][]byte
	tscdistro     map[string][]byte
	networkParams []byte
	versions      map[string]uint64
	license       map[string][]byte
	distroAccount sdk.AccountI
	doneHeight    int64
}

func takeV4_3Snapshot(t *testing.T, chainApp *ChainApp, ctx sdk.Context) v4_3Snapshot {
	t.Helper()
	vm, err := chainApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	done, err := chainApp.UpgradeKeeper.GetDoneHeight(ctx, UpgradeNameV4_3)
	require.NoError(t, err)
	return v4_3Snapshot{
		distro:        distroStoreKeys(t, chainApp, ctx),
		tscdistro:     storeKeys(t, chainApp, ctx, tscdistrotypes.StoreKey),
		networkParams: ctx.KVStore(chainApp.GetKey(networktypes.StoreKey)).Get(networktypes.ParamsPrefix),
		versions:      vm,
		license:       storeKeys(t, chainApp, ctx, licensetypes.StoreKey),
		distroAccount: chainApp.AccountKeeper.GetAccount(ctx, authtypes.NewModuleAddress(distrotypes.ModuleName)),
		doneHeight:    done,
	}
}

// requireV4_3Refused applies v4.3 and requires it to fail with an error
// containing want, leaving the state as it was.
func requireV4_3Refused(t *testing.T, chainApp *ChainApp, ctx sdk.Context, want string) error {
	t.Helper()
	before := takeV4_3Snapshot(t, chainApp, ctx)
	err := chainApp.UpgradeKeeper.ApplyUpgrade(ctx, upgradetypes.Plan{Name: UpgradeNameV4_3, Height: ctx.BlockHeight()})
	require.ErrorContains(t, err, want)
	require.Equal(t, before, takeV4_3Snapshot(t, chainApp, ctx), "a refused upgrade changed the state")
	return err
}

// TestV4_3ReplacesTheDistroModule drives the v4.3 upgrade from state shaped
// like mainnet at v4.2 (setupV4_3) and checks what it leaves: the removed
// module's keys gone, the new module's genesis in place with TSC's emission
// settings and parameters, x/license exactly as it was, no Nano reward
// release, the version map (distro goes up from 2 to 3, license stays at 2,
// tscdistro is added at 1), the module account. Then,
// in real blocks: an old MsgMint fails cleanly, authorizing a voting agent
// needs a fee, the first distributions open when blocks reach the day after
// the first date, and a zero-fee vote from the authorized agent is admitted
// (with a memo it is refused).
func TestV4_3ReplacesTheDistroModule(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	firstDay := dayOf(t, v4_3FirstDate)
	require.Equal(t, firstDay, chainApp.distroFirstDay)

	supplyBefore := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
	// TSC's schedule total through the day before the first date, the
	// upgrade day 2026-12-01: 613 days at 7,186.85831622 TSC. The upgrade
	// mints the rest.
	oldLimit, ok := math.NewIntFromString(v4_3ScheduleThroughUpgradeDay)
	require.True(t, ok)
	require.True(t, oldLimit.GT(supplyBefore), "setup: a remainder to mint")
	licenseParams, err := chainApp.LicenseKeeper.GetParams(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, licenseParams.Owner)
	maddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	accBefore := chainApp.AccountKeeper.GetAccount(ctx, maddr)
	require.NotNil(t, accBefore)
	balanceBefore := chainApp.BankKeeper.GetAllBalances(ctx, maddr)
	vm, err := chainApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(2), vm[distrotypes.ModuleName], "setup: the removed module's version")
	require.Equal(t, uint64(2), vm[licensetypes.ModuleName], "setup: x/license at version 2, as on mainnet")
	_, hasNano := vm[tscdistrotypes.ModuleName]
	require.False(t, hasNano, "setup: tscdistro is new in v4.3")
	licenseBefore := storeKeys(t, chainApp, ctx, licensetypes.StoreKey)
	require.NotEmpty(t, licenseBefore)
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	// The removed module's params are gone; the new module's state is its
	// genesis.
	require.Nil(t, ctx.KVStore(chainApp.GetKey(distrotypes.StoreKey)).Get(removedDistroParamsKey))
	requireDistroStoresNoEmission(t, chainApp, ctx)
	require.Equal(t, oldLimit.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String(), "the supply is the schedule's total")
	// The maximum supply, 21,000,000 TSC, is coded config, on every chain.
	require.Equal(t, "21000000000000000000000000", chainApp.DistroKeeper.GetConfig().Supply.MaxSupply.String())
	params, err := chainApp.DistroKeeper.GetParams(ctx)
	require.NoError(t, err)
	want := DistroParams()
	want.Owner = licenseParams.Owner
	require.Equal(t, want, params)
	require.Equal(t, "100000000000000000000aTSC", params.Challenges.Bond.String(), "the challenge bond is 100 TSC")
	require.Equal(t, distrotypes.SlashDestination_SLASH_DESTINATION_COMMUNITY_POOL, params.Challenges.Slashing.Destination)
	// The upgrade grants no distro action: grants are given by message
	// after it.
	grants, err := chainApp.DistroKeeper.Grants.Export(ctx)
	require.NoError(t, err)
	require.Empty(t, grants, "no distro grant after the upgrade")
	exported, err := chainApp.DistroKeeper.ExportGenesis(ctx)
	require.NoError(t, err)
	require.Empty(t, exported.Grants)
	require.Empty(t, exported.TrustedOperators, "no trusted operator: they are added by message after the upgrade")
	require.Equal(t, 4*time.Hour, params.Approval.VotingPeriod)
	require.Equal(t, 48*time.Hour, params.Finalization.ChallengePeriod)
	require.Equal(t, 72*time.Hour, params.Finalization.MinChallengeWindow)
	require.Equal(t, uint32(5), params.Voting.Agents.MaxVotesPerRound)
	require.Equal(t, uint32(5), params.Voting.Agents.MaxChangesPerDay)
	// Algorithm 2 from the first date, in the app's code; no algorithm 1,
	// and none before the first date. Tree format
	// version 1, in code (DistroTreeFormats).
	dq := distrokeeper.NewQuerier(chainApp.DistroKeeper)
	algs, err := dq.Algorithms(ctx, &distrotypes.QueryAlgorithmsRequest{})
	require.NoError(t, err)
	require.Len(t, algs.Algorithms, 1)
	alg := distrotypes.NormalizeAlgorithms(DistroAlgorithms(firstDay))[0]
	require.Equal(t, distrotypes.AlgorithmView{Number: alg.Number, EffectiveDate: v4_3FirstDate, DistributionTypes: alg.DistributionTypes},
		algs.Algorithms[0], "TSC's algorithm in code, in id order")
	one, err := dq.Algorithm(ctx, &distrotypes.QueryAlgorithmRequest{Number: 2})
	require.NoError(t, err)
	require.Equal(t, algs.Algorithms[0], one.Algorithm)
	rewardTypes := 0
	for _, dt := range one.Algorithm.DistributionTypes {
		rewardTypes += len(dt.RewardTypes)
	}
	require.Equal(t, 5, rewardTypes, "algorithm 2 defines TSC's five reward types")
	_, err = dq.Algorithm(ctx, &distrotypes.QueryAlgorithmRequest{Number: 1})
	require.Error(t, err, "no algorithm 1")
	_, err = dq.Allocations(ctx, &distrotypes.QueryAllocationsRequest{Date: distrotypes.DateFromDay(firstDay - 1)})
	require.Error(t, err, "no algorithm before the first date")
	al, err := dq.Allocations(ctx, &distrotypes.QueryAllocationsRequest{Date: v4_3FirstDate})
	require.NoError(t, err)
	require.Equal(t, DistroAlgorithm, al.Algorithm)
	tf, err := dq.TreeFormats(ctx, &distrotypes.QueryTreeFormatsRequest{})
	require.NoError(t, err)
	require.Equal(t, []distrotypes.TreeFormatView{{Number: 1, EffectiveDate: v4_3FirstDate}}, tf.TreeFormats, "version 1 from the first date")
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))

	// The version map: distro is what the new module reports, 3 (its version
	// 1 plus distroConsensusVersionOffset), above the removed module's 2;
	// network is migrated; license stays at 2, the version mainnet runs;
	// tscdistro is new, at 1.
	vm, err = chainApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(3), vm[distrotypes.ModuleName])
	require.Equal(t, uint64(distro.ConsensusVersion)+uint64(distroConsensusVersionOffset), vm[distrotypes.ModuleName])
	require.Equal(t, chainApp.ModuleManager.GetVersionMap()[distrotypes.ModuleName], vm[distrotypes.ModuleName])
	require.Equal(t, uint64(network.ConsensusVersion), vm[networktypes.ModuleName])
	require.Equal(t, uint64(2), vm[licensetypes.ModuleName])
	require.Equal(t, uint64(license.ConsensusVersion), vm[licensetypes.ModuleName])
	require.Equal(t, uint64(1), vm[tscdistrotypes.ModuleName])
	require.Equal(t, uint64(tscdistro.ConsensusVersion), vm[tscdistrotypes.ModuleName])

	// x/license is not touched: no license, count or setting changes, and
	// no license event.
	require.Equal(t, licenseBefore, storeKeys(t, chainApp, ctx, licensetypes.StoreKey), "the upgrade changed x/license")
	require.NoError(t, chainApp.LicenseKeeper.CheckInvariants(ctx))
	for _, e := range ctx.EventManager().Events() {
		require.NotContains(t, e.Type, "license", "the upgrade emitted a license event: %s", e.Type)
	}

	// No Nano reward release, and the tscdistro store is empty; the distro
	// store holds nothing at prefix 100 or above.
	nanoGenesis, err := chainApp.TSCDistroKeeper.ExportGenesis(ctx)
	require.NoError(t, err)
	require.Empty(t, nanoGenesis.Releases)
	requireReleasesOnlyInTSCDistro(t, chainApp, ctx, 0)

	// The module account already had both permissions: left as it was.
	require.Equal(t, accBefore, chainApp.AccountKeeper.GetAccount(ctx, maddr))
	require.Equal(t, balanceBefore, chainApp.BankKeeper.GetAllBalances(ctx, maddr))

	done, err := chainApp.UpgradeKeeper.GetDoneHeight(ctx, UpgradeNameV4_3)
	require.NoError(t, err)
	require.Equal(t, ctx.BlockHeight(), done)

	// Commit the upgrade block.
	env.nextBlock(5 * time.Second)

	// An old MsgMint still decodes and is charged its fee, then fails in
	// delivery: nothing handles it any more.
	const paidGas = 300_000
	fee := sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(paidGas).TruncateInt()))
	supplyBefore = chainApp.BankKeeper.GetSupply(env.ctx, BaseDenom).Amount
	mint := &legacydistro.MsgMint{Amount: "1000000000000000000", Minter: env.operator.String()}
	res := env.nextBlock(5*time.Second, env.encode(env.signTx(env.operatorPriv, fee, paidGas, nil, mint)))
	require.Equal(t, sdkerrors.ErrUnknownRequest.Codespace(), res[0].Codespace, res[0].Log)
	require.Equal(t, sdkerrors.ErrUnknownRequest.ABCICode(), res[0].Code, res[0].Log)
	require.Contains(t, res[0].Log, "no message handler found")
	require.Equal(t, supplyBefore, chainApp.BankKeeper.GetSupply(env.ctx, BaseDenom).Amount, "MsgMint minted")

	// Authorizing a voting agent pays a fee on TSC: with none it is refused,
	// with one it goes through.
	auth := &distrotypes.MsgAuthorizeVotingAgent{Operator: env.operator.String(), Agent: env.node.String()}
	res = env.nextBlock(5*time.Second, env.encode(env.signTx(env.operatorPriv, nil, paidGas, nil, auth)))
	require.Equal(t, sdkerrors.ErrInsufficientFee.ABCICode(), res[0].Code, res[0].Log)
	res = env.nextBlock(5*time.Second, env.encode(env.signTx(env.operatorPriv, fee, paidGas, nil, auth)))
	require.Zero(t, res[0].Code, res[0].Log)

	// Blocks run up to the day after the first date: the first date's
	// distributions open for voting.
	env.runToDayAfter(v4_3FirstDate, 5*time.Second)
	for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
		d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(typ, firstDay))
		require.NoError(t, err, typ)
		require.Equal(t, distrotypes.StatusVoting, d.Status, typ)
		require.Equal(t, uint32(1), d.Round, typ)
	}
	snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, firstDay)
	require.NoError(t, err)

	// A zero-fee vote from the authorized agent is admitted; with a memo it
	// is refused.
	vote := votetest.New(env.node.String(), DistroTypeNetwork, v4_3FirstDate, 1, DistroAlgorithm, snap.Height, "tsc",
		votetest.Total(DistroRewardNodeTrust, 700), votetest.Total(DistroRewardNodeNano, 300))
	vote.Summary.RewardDenom = DistroRewardDenom
	votetest.Seal(vote, gaslessTestChainID, 3)
	res = env.nextBlock(5*time.Second, env.encode(env.signTxMemo(env.nodePriv, "memo", env.gasLimit(vote), vote)))
	require.Equal(t, distrotypes.ErrMemoNotAllowed.Codespace(), res[0].Codespace, res[0].Log)
	require.Equal(t, distrotypes.ErrMemoNotAllowed.ABCICode(), res[0].Code, res[0].Log)
	res = env.nextBlock(5*time.Second, env.encode(env.signTx(env.nodePriv, nil, env.gasLimit(vote), nil, vote)))
	require.Zero(t, res[0].Code, res[0].Log)
	require.True(t, env.balance(env.node).IsZero(), "the zero-fee vote paid nothing")
	_, err = chainApp.DistroKeeper.Votes.Get(env.ctx, collections.Join4(DistroTypeNetwork, firstDay, uint32(1), env.operator.String()))
	require.NoError(t, err, "the vote is recorded")
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
}

func mustTime(t *testing.T, date string) time.Time {
	t.Helper()
	tm, err := time.Parse("2006-01-02", date)
	require.NoError(t, err)
	return tm.UTC()
}

func dayOf(t *testing.T, date string) uint32 {
	t.Helper()
	d, err := distrotypes.DayFromDate(date)
	require.NoError(t, err)
	return d
}

// runToDayAfter runs blocks six hours apart until the block time is past
// one minute after the midnight that ends date, then one more block last
// later: date's distributions are open for voting after it.
func (env *gaslessEnv) runToDayAfter(date string, last time.Duration) {
	env.t.Helper()
	end := mustTime(env.t, date).Add(24*time.Hour + time.Minute)
	for env.ctx.BlockTime().Before(end) {
		env.nextBlock(6 * time.Hour)
	}
	env.nextBlock(last)
}

// voteThroughAgentsAndTally has each of voters authorise a voting agent (an
// active trust node it operates, seedActiveAgentNode) and cast vote through
// it, sealed for the test chain, then runs blocks past d's next tally time
// and one more, so the tally has run.
func voteThroughAgentsAndTally(t *testing.T, env *gaslessEnv, voters []string, vote *distrotypes.MsgVote, d distrotypes.Distribution) {
	t.Helper()
	ms := distrokeeper.NewMsgServerImpl(env.app.DistroKeeper)
	for _, op := range voters {
		agent := seedActiveAgentNode(t, env, op)
		_, err := ms.AuthorizeVotingAgent(env.ctx, &distrotypes.MsgAuthorizeVotingAgent{Operator: op, Agent: agent})
		require.NoError(t, err)
		m := *vote
		m.Agent = agent
		votetest.Seal(&m, gaslessTestChainID, 3)
		_, err = ms.Vote(env.ctx, &m)
		require.NoError(t, err, "vote of %s", op)
	}
	env.nextBlock(time.Minute)
	require.NotNil(t, d.NextTallyTime)
	if env.ctx.BlockTime().Before(*d.NextTallyTime) {
		env.nextBlock(d.NextTallyTime.Sub(env.ctx.BlockTime()) + time.Second)
	}
	env.nextBlock(5 * time.Second)
}

// v4.3 refuses a chain whose removed distro module ran another schedule, or
// has no params at all, and leaves the state as it was.
func TestV4_3RefusesAnotherSchedule(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*legacydistro.Params)
		want   string
	}{
		{"start date", func(p *legacydistro.Params) { p.DistributionStartDate = "2025-07-22" }, "distribution_start_date is 2025-07-22"},
		{"halving period", func(p *legacydistro.Params) { p.MonthsInHalvingPeriod = 36 }, "months_in_halving_period is 36"},
		{"denom", func(p *legacydistro.Params) { p.Denom = "uTSC" }, `denom is "uTSC"`},
		{"no params", nil, "params are not in the distro store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, ctx, _ := setupV4_3(t)
			if tc.change == nil {
				ctx.KVStore(env.app.GetKey(distrotypes.StoreKey)).Delete(removedDistroParamsKey)
			} else {
				p := removedDistroParams()
				tc.change(&p)
				setRemovedDistroState(t, env.app, ctx, p)
			}
			requireV4_3Refused(t, env.app, ctx, tc.want)
		})
	}
}

// On a chain not in distroNetworks, a first date before the upgrade day
// with no snapshot heights built in is refused (with them, see
// upgrades_v4_3_backfill_test.go; a table network refuses such a date
// whatever the build, TestV4_3TableNetworksIgnoreLocalValues).
func TestV4_3RefusesFirstDateBeforeUpgradeDay(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	env.app.distroFirstDay = dayOf(t, "2026-11-30")
	requireV4_3Refused(t, env.app, ctx, "the distro first date is 2026-11-30, but the upgrade runs on 2026-12-01: a first date before the upgrade day needs a snapshot height for each date from 2026-11-30 through 2026-11-30 (1 in all)")
	env.app.distroFirstDay = dayOf(t, "2026-11-19")
	requireV4_3Refused(t, env.app, ctx, "the distro first date is 2026-11-19, but the upgrade runs on 2026-12-01: a first date before the upgrade day needs a snapshot height for each date from 2026-11-19 through 2026-11-30 (12 in all)")
}

// ReplaceEarlierModule keeps refusing limit rules that fail on a type's
// first date, with ErrInvalidTypeConfig as the module's genesis import gives
// it: here the rules know no staking type (distroRulesWithout).
func TestV4_3ReplaceRefusesBadLimitRules(t *testing.T) {
	// The rules fail only once the chain before the upgrade is set up, as
	// the setup's own genesis runs the module too.
	prev := distroLimits
	t.Cleanup(func() { distroLimits = prev })
	failing := new(bool)
	distroLimits = func() distrotypes.LimitRules {
		return distroRulesWithout{LimitRules: DistroLimitRules, distributionType: DistroTypeStaking, on: failing}
	}
	env, ctx, _ := setupV4_3(t)
	*failing = true
	err := requireV4_3Refused(t, env.app, ctx, "replace the distro module")
	require.ErrorIs(t, err, distrotypes.ErrInvalidTypeConfig)
	require.ErrorContains(t, err, `the limit rules fail for distribution type "staking" on its first date not yet finalized, `+v4_3FirstDate)
	require.ErrorContains(t, err, `unknown distribution type: "staking"`)
}

// distroRulesWithout is TSC's limit rules with one distribution type
// unknown, as emission answers a type it does not know, while *on is true.
type distroRulesWithout struct {
	distrotypes.LimitRules
	distributionType string
	on               *bool
}

// DistributionTypeAllocationForDay implements distrotypes.LimitRules.
func (r distroRulesWithout) DistributionTypeAllocationForDay(distributionType string, day uint32) (math.Int, error) {
	if *r.on && distributionType == r.distributionType {
		return math.Int{}, fmt.Errorf("%w: %q", emission.ErrUnknownDistributionType, distributionType)
	}
	return r.LimitRules.DistributionTypeAllocationForDay(distributionType, day)
}

// Where the stored distro account's permissions are not exactly Minter (the
// earlier build's Minter and Burner among them), or it is not a module
// account at all, v4.3 rewrites it as the distro module account with Minter
// only, keeping its account number, sequence and balance; an account that
// already has exactly Minter is left as it is. Burner belongs to
// distro_bonds, which the module's genesis sets up.
func TestV4_3RewritesTheDistroModuleAccount(t *testing.T) {
	for _, tc := range []struct {
		name string
		acc  func(base *authtypes.BaseAccount) sdk.AccountI
	}{
		{"minter only", func(base *authtypes.BaseAccount) sdk.AccountI {
			return authtypes.NewModuleAccount(base, distrotypes.ModuleName, authtypes.Minter)
		}},
		{"minter and burner", func(base *authtypes.BaseAccount) sdk.AccountI {
			return authtypes.NewModuleAccount(base, distrotypes.ModuleName, authtypes.Minter, authtypes.Burner)
		}},
		{"burner only", func(base *authtypes.BaseAccount) sdk.AccountI {
			return authtypes.NewModuleAccount(base, distrotypes.ModuleName, authtypes.Burner)
		}},
		{"no permissions", func(base *authtypes.BaseAccount) sdk.AccountI {
			return authtypes.NewModuleAccount(base, distrotypes.ModuleName)
		}},
		{"ordinary account", func(base *authtypes.BaseAccount) sdk.AccountI { return base }},
		{"another module's account", func(base *authtypes.BaseAccount) sdk.AccountI {
			return authtypes.NewModuleAccount(base, "other", authtypes.Minter, authtypes.Burner)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, ctx, _ := setupV4_3(t)
			chainApp := env.app
			maddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
			old := chainApp.AccountKeeper.GetAccount(ctx, maddr)
			require.NotNil(t, old)
			base := authtypes.NewBaseAccount(maddr, nil, old.GetAccountNumber(), 7)
			chainApp.AccountKeeper.SetAccount(ctx, tc.acc(base))
			balance := chainApp.BankKeeper.GetAllBalances(ctx, maddr)

			applyV4_3(t, chainApp, ctx)

			acc := chainApp.AccountKeeper.GetAccount(ctx, maddr)
			macc, ok := acc.(sdk.ModuleAccountI)
			require.True(t, ok, "%T", acc)
			require.Equal(t, distrotypes.ModuleName, macc.GetName())
			require.Equal(t, []string{authtypes.Minter}, macc.GetPermissions())
			require.Equal(t, old.GetAccountNumber(), macc.GetAccountNumber())
			require.Equal(t, uint64(7), macc.GetSequence())
			require.Equal(t, balance, chainApp.BankKeeper.GetAllBalances(ctx, maddr))
		})
	}
}

// The upgrade runs at the block's day from its header, as PreBlocker sets
// it; setupV4_3's context is on v4_3UpgradeDate.
func TestV4_3SetupIsOnTheUpgradeDay(t *testing.T) {
	_, ctx, _ := setupV4_3(t)
	require.Equal(t, v4_3UpgradeDate, ctx.BlockTime().UTC().Format("2006-01-02"))
	require.Equal(t, ctx.BlockTime(), ctx.HeaderInfo().Time)
}

// With no account stored at the distro module address, v4.3 leaves the
// distro module account stored with Minter only, whether or not there
// is a remainder to mint (the remainder mint or ReplaceEarlierModule creates
// it); claims work afterwards.
func TestV4_3WithNoDistroModuleAccount(t *testing.T) {
	requireDistroModuleAccount := func(t *testing.T, chainApp *ChainApp, ctx sdk.Context) {
		t.Helper()
		maddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
		macc, ok := chainApp.AccountKeeper.GetAccount(ctx, maddr).(sdk.ModuleAccountI)
		require.True(t, ok, "the distro module account is stored")
		require.Equal(t, distrotypes.ModuleName, macc.GetName())
		require.Equal(t, maddr, macc.GetAddress())
		require.Equal(t, []string{authtypes.Minter}, macc.GetPermissions())
	}
	removeDistroAccount := func(t *testing.T, chainApp *ChainApp, ctx sdk.Context) {
		t.Helper()
		maddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
		acc := chainApp.AccountKeeper.GetAccount(ctx, maddr)
		require.NotNil(t, acc)
		require.True(t, chainApp.BankKeeper.GetAllBalances(ctx, maddr).IsZero())
		chainApp.AccountKeeper.RemoveAccount(ctx, acc)
		require.Nil(t, chainApp.AccountKeeper.GetAccount(ctx, maddr))
	}

	for _, mint := range []bool{true, false} {
		t.Run(fmt.Sprintf("remainder to mint %v", mint), func(t *testing.T) {
			env, ctx, _ := setupV4_3(t)
			chainApp := env.app
			if !mint {
				limit := mustInt(t, v4_3ScheduleThroughUpgradeDay)
				raiseSupply(t, chainApp, ctx, limit.Sub(chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount))
			}
			removeDistroAccount(t, chainApp, ctx)
			ctx = ctx.WithEventManager(sdk.NewEventManager())

			applyV4_3(t, chainApp, ctx)

			if mint {
				require.Len(t, remainderMintEvents(ctx), 1)
			} else {
				require.Empty(t, remainderMintEvents(ctx))
			}
			requireDistroModuleAccount(t, chainApp, ctx)
			require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))
		})
	}
}

// The removed module's params may still carry max_supply (field 4), which
// its own v1 -> v2 migration dropped: v4.3 reads them all the same, skipping
// the field, and replaces the module.
func TestV4_3ReadsRemovedParamsWithMaxSupply(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	bz := removedDistroParamsBytes(t, removedDistroParams())
	bz = protowire.AppendTag(bz, 4, protowire.BytesType)
	bz = protowire.AppendString(bz, "21000000000000000000000000")
	store := ctx.KVStore(chainApp.GetKey(distrotypes.StoreKey))
	store.Set(removedDistroParamsKey, bz)

	p, err := chainApp.readRemovedDistroParams(ctx)
	require.NoError(t, err)
	require.Equal(t, removedDistroParams(), p)

	applyV4_3(t, chainApp, ctx)
	require.Nil(t, store.Get(removedDistroParamsKey))
	vm, err := chainApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(3), vm[distrotypes.ModuleName])
}

// v4.2 has no distro_bonds account. v4.3 sets it up, with Burner only,
// through the distro module's genesis in ReplaceEarlierModule: when nothing
// is stored at its address, and when an ordinary account holding coins is
// stored there (anyone can send coins to the address before the upgrade),
// which becomes the bond account with its account number, sequence and
// balance and does not stop the upgrade.
func TestV4_3SetsUpTheBondAccount(t *testing.T) {
	baddr := authtypes.NewModuleAddress(distrotypes.BondAccountName)
	for _, funded := range []bool{false, true} {
		t.Run(fmt.Sprintf("ordinary account with coins %v", funded), func(t *testing.T) {
			env, ctx, _ := setupV4_3(t)
			chainApp := env.app
			if acc := chainApp.AccountKeeper.GetAccount(ctx, baddr); acc != nil {
				require.True(t, chainApp.BankKeeper.GetAllBalances(ctx, baddr).IsZero())
				chainApp.AccountKeeper.RemoveAccount(ctx, acc)
			}
			require.Nil(t, chainApp.AccountKeeper.GetAccount(ctx, baddr))
			coins := sdk.NewCoins(sdk.NewCoin(BaseDenom, math.NewInt(12_345)))
			var number, sequence uint64
			if funded {
				// The bank keeper's own SendCoins, as a plain send to the
				// address does: it stores an ordinary account there.
				require.NoError(t, chainApp.BankKeeper.MintCoins(ctx, distrotypes.ModuleName, coins))
				require.NoError(t, chainApp.BankKeeper.SendCoins(ctx, authtypes.NewModuleAddress(distrotypes.ModuleName), baddr, coins))
				acc := chainApp.AccountKeeper.GetAccount(ctx, baddr)
				require.NotNil(t, acc)
				_, isModule := acc.(sdk.ModuleAccountI)
				require.False(t, isModule, "setup: %T", acc)
				require.NoError(t, acc.SetSequence(3))
				chainApp.AccountKeeper.SetAccount(ctx, acc)
				number, sequence = acc.GetAccountNumber(), 3
			}

			applyV4_3(t, chainApp, ctx)

			macc, ok := chainApp.AccountKeeper.GetAccount(ctx, baddr).(sdk.ModuleAccountI)
			require.True(t, ok, "the bond account is stored as a module account")
			require.Equal(t, distrotypes.BondAccountName, macc.GetName())
			require.Equal(t, []string{authtypes.Burner}, macc.GetPermissions())
			if funded {
				require.Equal(t, number, macc.GetAccountNumber())
				require.Equal(t, sequence, macc.GetSequence())
				require.Equal(t, coins, chainApp.BankKeeper.GetAllBalances(ctx, baddr))
			} else {
				require.True(t, chainApp.BankKeeper.GetAllBalances(ctx, baddr).IsZero())
			}
			dacc, ok := chainApp.AccountKeeper.GetAccount(ctx, authtypes.NewModuleAddress(distrotypes.ModuleName)).(sdk.ModuleAccountI)
			require.True(t, ok)
			require.Equal(t, []string{authtypes.Minter}, dacc.GetPermissions())
			require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))
		})
	}
}
