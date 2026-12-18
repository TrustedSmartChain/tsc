package app

import (
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	sdkmath "cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/nodelabs-sdk/nodelabs/feeexempt"
	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/merkle"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetest "github.com/nodelabs-sdk/nodelabs/x/license/testutil/keeper"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"
)

// The measurement of the distro vote on this app, against the vote's
// fee-exempt figures, which x/distro publishes (x/distro/types/msgs.go) and
// measured on the nodelabs reference app. This app's transactions are a
// little larger (its bech32 prefix, its eth_secp256k1 keys), so the vote is
// measured again here, the same way: the largest valid vote in the stored
// state that makes it cost most, with the gate's limits lifted, less this
// app's own measured cost of a zero-fee transaction. Re-run it after any
// change to the ante chain or the distro module:
//
//	go test -tags='ledger test_ledger_mock test' -run TestDistroVoteMeasure -v ./app
//
// The largest valid vote:
//   - a distribution type id of 32 characters, the longest;
//   - MaxVoteRewardTypeTotals (32) reward-type totals, each for a reward type
//     with a 64-character id, each amount (2^256 - 1) / 32;
//   - summary_leaf_count 2^32 - 1, so the summary proof has
//     MaxSummaryProofAunts (32) aunts;
//   - reward_count merkle.MaxProofLeaves (limits.max_proof_depth at its
//     upper bound, 64), snapshot_height, the algorithm and the
//     implementation's version numbers at their largest varints, and an
//     implementation id of MaxImplementationIDBytes (64) characters
//     (limits.max_implementation_id_bytes at its upper bound);
//   - a reward denomination of MaxRewardDenomBytes (32) bytes;
//
// in the stored state that makes it cost most:
//   - limit rules that give the type an allocation on the date of 2^256 - 1
//     truncated to 8 decimal places, and a summary check that passes the
//     type (TSC's own, emission's, knows only network and staking; neither
//     reads state, so neither costs gas);
//   - algorithms in code at the largest numbers (2^32 - 2 for the date, and
//     2^32 - 1 after it);
//   - params with a 32-byte owner and a long challenge bond denom;
//   - a 32-byte operator and a node of a 64-character node type;
//   - the operator's first vote, a changed vote, and a vote from a second
//     agent for the same root after the first agent's node is deactivated.
//
// None of this is TSC's network: the test builds its own apps with a type
// added (distroAlgorithms, distroLimits, distroSummary) and a wider config
// (distroConfig).

// maxVoteType is the 32-character distribution type the measurement votes on.
var maxVoteType = strings.Repeat("t", 32)

// maxRewardTypeID is the 64-character id of the measured type's reward type
// i: the type's id, a dot and 31 characters.
func maxRewardTypeID(i int) string {
	return fmt.Sprintf("%s.r%02d%s", maxVoteType, i, strings.Repeat("x", 28))
}

// maxRewardDenom is a valid reward denomination of MaxRewardDenomBytes (32)
// bytes, the longest a summary leaf holds.
const maxRewardDenom = "ibc/0123456789ABCDEF0123456789AB"

// The vote's date: the first date of the apps the measurement builds, the
// day after the gasless env's first block.
const measureVoteDate = v4_3FirstDate

// useMaxVoteConfig makes the apps the test builds after it pay rewards in
// maxRewardDenom, with limits.max_proof_depth and
// limits.max_implementation_id_bytes at their upper bounds, and with reward
// type ids longer than 32 bytes allowed (limits.allow_long_reward_type_ids,
// the module's FB-4), which the measured type's 64-character ids need.
func useMaxVoteConfig(t *testing.T) {
	t.Helper()
	require.Len(t, maxRewardDenom, distrotypes.MaxRewardDenomBytes)
	prev := distroConfig
	t.Cleanup(func() { distroConfig = prev })
	distroConfig = func(chainID string) (distrotypes.Config, error) {
		c, err := prev(chainID)
		if err != nil {
			return c, err
		}
		c.RewardDenom = maxRewardDenom
		c.Limits.MaxProofDepth = 64
		c.Limits.MaxImplementationIdBytes = distrotypes.MaxImplementationIDBytes
		c.Limits.AllowLongRewardTypeIds = true
		return c, nil
	}
}

// maxVoteRules is TSC's limit rules with maxVoteType added: from voteDay an
// allocation of maxTruncated, and before it the network type's, which the
// start-up checks read for the type's first date when that is earlier.
type maxVoteRules struct {
	distrotypes.LimitRules
	voteDay uint32
}

// DistributionTypeAllocationForDay implements distrotypes.LimitRules.
func (r maxVoteRules) DistributionTypeAllocationForDay(id string, day uint32) (sdkmath.Int, error) {
	switch {
	case id != maxVoteType:
		return r.LimitRules.DistributionTypeAllocationForDay(id, day)
	case day >= r.voteDay:
		return maxTruncated(), nil
	default:
		return r.LimitRules.DistributionTypeAllocationForDay(DistroTypeNetwork, day)
	}
}

// maxVoteSummary is TSC's summary check with maxVoteType added: no reason
// for it, TSC's check for every other type.
type maxVoteSummary struct{ distrotypes.SummaryCheck }

// CheckSummary implements distrotypes.SummaryCheck.
func (c maxVoteSummary) CheckSummary(id string, day uint32, s distrotypes.DistributionSummary) ([]string, error) {
	if id == maxVoteType {
		return nil, nil
	}
	return c.SummaryCheck.CheckSummary(id, day, s)
}

// useMaxVoteType adds maxVoteType to the algorithms of the apps the test
// builds after it, with MaxRewardTypesPerDistributionType reward types, and
// gives it limit rules and a summary check of its own (maxVoteRules,
// maxVoteSummary). The app's algorithm, which takes effect on the app's
// first date, the vote's date, is numbered 2^32 - 2, the largest a vote can
// name with a later one defined, and 2^32 - 1 follows it 1,000 days later,
// both listing the types TSC's algorithm 2 does plus the measured type.
func useMaxVoteType(t *testing.T) {
	t.Helper()
	prevAlgorithms, prevLimits, prevSummary := distroAlgorithms, distroLimits, distroSummary
	t.Cleanup(func() {
		distroAlgorithms, distroLimits, distroSummary = prevAlgorithms, prevLimits, prevSummary
	})
	vday := dayOf(t, measureVoteDate)
	distroLimits = func() distrotypes.LimitRules { return maxVoteRules{LimitRules: prevLimits(), voteDay: vday} }
	distroSummary = func() distrotypes.SummaryCheck { return maxVoteSummary{SummaryCheck: prevSummary()} }
	distroAlgorithms = func(firstDay uint32) []distrotypes.Algorithm {
		require.Equal(t, vday, firstDay, "the app's algorithm starts on the vote's date")
		g := distrotypes.AlgorithmDistributionType{Id: maxVoteType}
		for i := range distrotypes.MaxRewardTypesPerDistributionType {
			g.RewardTypes = append(g.RewardTypes, distrotypes.AlgorithmRewardType{Id: maxRewardTypeID(i)})
		}
		as := prevAlgorithms(firstDay)
		require.Len(t, as, 1)
		as[0].DistributionTypes = append(as[0].DistributionTypes, g)
		as[0].Number = math.MaxUint32 - 1
		next := as[0]
		next.Number, next.EffectiveDay = math.MaxUint32, firstDay+1000
		return append(as, next)
	}
}

// maxAllocation is 2^256 - 1, the largest amount.
func maxAllocation() sdkmath.Int {
	return sdkmath.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
}

// maxTruncated is 2^256 - 1 truncated to 8 decimal places of TSC, the
// precision of the vote's date.
func maxTruncated() sdkmath.Int {
	unit := sdkmath.NewIntWithDecimal(1, 10)
	return maxAllocation().Quo(unit).Mul(unit)
}

// maxAmount is the date's allocation over 32, truncated to 8 decimal
// places: 32 of them add up to no more than it.
func maxAmount() sdkmath.Int {
	unit := sdkmath.NewIntWithDecimal(1, 10)
	return maxTruncated().QuoRaw(32).Quo(unit).Mul(unit)
}

// setMaxVoteState writes the stored state described above.
func (env *gaslessEnv) setMaxVoteState() {
	t := env.t
	t.Helper()
	ctx, k := env.ctx, env.app.DistroKeeper

	p, err := k.Params.Get(ctx)
	require.NoError(t, err)
	p.Owner = randomAddress(t, 32).String()
	p.Challenges.Bond = sdk.NewCoin(strings.Repeat("b", 128), maxAmount())
	require.NoError(t, k.Params.Set(ctx, p))
	env.nextBlock(time.Second)
}

// maxVote is the largest valid vote of agent, labelled.
func (env *gaslessEnv) maxVote(agent sdk.AccAddress, label string) *distrotypes.MsgVote {
	t := env.t
	t.Helper()
	totals := make([]distrotypes.RewardTypeAmount, distrotypes.MaxVoteRewardTypeTotals)
	for i := range totals {
		totals[i] = distrotypes.RewardTypeAmount{RewardType: maxRewardTypeID(i), Amount: maxAmount()}
	}
	m := votetest.New(agent.String(), maxVoteType, measureVoteDate, 1, math.MaxUint32-1, math.MaxInt64, label, totals...)
	m.Summary.RewardCount = merkle.MaxProofLeaves
	m.Summary.RewardDenom = env.app.DistroKeeper.GetConfig().RewardDenom
	require.Len(t, m.Summary.RewardDenom, distrotypes.MaxRewardDenomBytes)
	m.Implementation = &distrotypes.Implementation{Id: strings.Repeat("i", distrotypes.MaxImplementationIDBytes),
		Major: math.MaxUint32, Minor: math.MaxUint32, Patch: math.MaxUint32}
	votetest.SealLarge(m, gaslessTestChainID, math.MaxUint32)
	require.Len(t, m.SummaryProof, distrotypes.MaxSummaryProofAunts)
	require.NoError(t, m.ValidateBasic())
	return m
}

// newSecpSigner is a signer with a Cosmos secp256k1 key, the other
// single-key type the ante chain accepts.
func (env *gaslessEnv) newSecpSigner() measureNode {
	env.t.Helper()
	priv := secp256k1.GenPrivKey()
	addr := sdk.AccAddress(priv.PubKey().Address())
	env.app.AccountKeeper.SetAccount(env.ctx, env.app.AccountKeeper.NewAccountWithAddress(env.ctx, addr))
	return measureNode{priv: priv, addr: addr}
}

// activateAgent registers agent as an active node of nodeType under
// operator and has operator authorize it as its voting agent.
func (env *gaslessEnv) activateAgent(operator string, agent sdk.AccAddress, nodeType string) {
	t := env.t
	t.Helper()
	nk, ctx := env.app.NetworkKeeper, env.ctx
	now := ctx.BlockTime()
	require.NoError(t, nk.Nodes.Set(ctx, agent.String(), networktypes.Node{
		Address: agent.String(), Operator: operator, ActivatedBy: randomAddress(t, 20).String(),
		Type: nodeType, Status: networktypes.NodeActive, LastActiveTime: now, LastStatusTime: now,
	}))
	require.NoError(t, nk.OperatorNodes.Set(ctx, collections.Join(operator, agent.String())))
	require.NoError(t, nk.Operators.Set(ctx, operator))
	_, err := distrokeeper.NewMsgServerImpl(env.app.DistroKeeper).AuthorizeVotingAgent(ctx,
		&distrotypes.MsgAuthorizeVotingAgent{Operator: operator, Agent: agent.String()})
	require.NoError(t, err)
	env.nextBlock(time.Second)
}

// TestDistroVoteMeasure measures the largest vote on this app (see above)
// for each signer key type the ante chain accepts and each mode (ordered
// and unordered). It logs what the transactions used, less this app's own
// cost of a zero-fee transaction (measureTxOwnCost), and fails if that is
// more than the vote's published figures, if a one-vote transaction's limit
// (the app's base figures plus the vote's) is over the app's ceilings, if a
// measured transaction is over that limit, or if the largest vote, under
// the app's own gate, is not admitted as a zero-fee transaction declaring
// its limit.
func TestDistroVoteMeasure(t *testing.T) {
	useDistroLocalFirstDate(t, measureVoteDate)
	useMaxVoteType(t)
	useMaxVoteConfig(t)
	env := setupGaslessEnv(t)
	require.Equal(t, dayOf(t, measureVoteDate), env.app.distroFirstDay)

	allowance := distrotypes.RequiredFeeExemptMessages()[0]
	require.Equal(t, sdk.MsgTypeURL(&distrotypes.MsgVote{}), allowance.TypeURL)
	require.Equal(t, uint64(1), allowance.MaxPerTx)

	// A node type with a 64-character id on its own license type.
	longNodeType := strings.Repeat("n", 64)
	const longLicenseType = "tsc.node.long"
	require.NoError(t, env.app.NetworkKeeper.NodeTypes.Set(env.ctx, longNodeType, networktypes.NodeType{Id: longNodeType, LicenseTypeId: longLicenseType}))
	require.NoError(t, env.app.NetworkKeeper.NodeTypeByLicenseType.Set(env.ctx, longLicenseType, longNodeType))

	restore := env.liftLimits()
	sizes := map[string]uint64{}
	base, worstBase := env.measureTxOwnCost(sizes)

	// Blocks run to the day after the vote's date: its distributions open.
	env.runToDayAfter(measureVoteDate, time.Second)
	d, err := env.app.DistroKeeper.Distributions.Get(env.ctx, collections.Join(maxVoteType, dayOf(t, measureVoteDate)))
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)
	env.setMaxVoteState()

	type measured struct {
		name string
		c    measureCost
	}
	var worst measureCost
	var txs []measured
	lastAgent := map[string]measureNode{}
	for _, kt := range []struct {
		name string
		gen  func() measureNode
	}{{"eth_secp256k1", env.newEthSigner}, {"secp256k1", env.newSecpSigner}} {
		for _, unordered := range []bool{false, true} {
			name := fmt.Sprintf("%s unordered=%v", kt.name, unordered)
			operator := randomAddress(t, 32).String()
			licensetest.SeedActiveLicenses(t, env.app.LicenseKeeper, env.ctx, operator, longLicenseType, 100)
			agent := kt.gen()
			env.activateAgent(operator, agent.addr, longNodeType)

			first := env.measureDeliver(sizes, agent, unordered, env.maxVote(agent.addr, name+" first"))
			changed := env.measureDeliver(sizes, agent, unordered, env.maxVote(agent.addr, name+" changed"))

			// The same root from a second agent after the first agent's node
			// is deactivated: the duplicate rule reads the standing vote's
			// voting agent and node to find it no longer counts.
			second := kt.gen()
			env.activateAgent(operator, second.addr, longNodeType)
			node, err := env.app.NetworkKeeper.Nodes.Get(env.ctx, agent.addr.String())
			require.NoError(t, err)
			node.Status = networktypes.NodeDeactivated
			require.NoError(t, env.app.NetworkKeeper.Nodes.Set(env.ctx, agent.addr.String(), node))
			env.nextBlock(time.Second)
			replaced := env.measureDeliver(sizes, second, unordered, env.maxVote(second.addr, name+" changed"))
			lastAgent[kt.name] = second

			for _, c := range []measureCost{first, changed, replaced} {
				worst.atLeast(c.less(base[unordered]))
			}
			txs = append(txs, measured{name + " first vote", first}, measured{name + " changed vote", changed},
				measured{name + " replacing an invalid vote", replaced})
			t.Logf("%s largest vote: first %d gas %d B; changed %d gas %d B; replacing an invalid vote %d gas %d B",
				name, first.gas, first.bytes, changed.gas, changed.bytes, replaced.gas, replaced.bytes)
		}
	}
	restore()

	opts := env.app.FeeExemptGate.Options()
	sentSize := sizes[allowance.TypeURL]
	t.Logf("tx's own cost on this app, worst mode: %d gas %d B", worstBase.gas, worstBase.bytes)
	t.Logf("largest vote less the tx's own cost: %d gas %d B; message as sent %d B; recorded upstream %d gas %d B",
		worst.gas, worst.bytes, sentSize, distrotypes.MeasuredVoteGas, distrotypes.MeasuredVoteBytes)
	t.Logf("headroom rule gives %d gas %d B; published %d gas %d B; one-vote limit %d gas %d B against ceilings %d gas %d B",
		feeexempt.WithHeadroom(worst.gas, feeexempt.GasUnit), feeexempt.WithHeadroom(worst.bytes, feeexempt.BytesUnit),
		allowance.MaxGas, allowance.MaxBytes, opts.BaseGas+allowance.MaxGas, opts.BaseTxBytes+allowance.MaxBytes,
		opts.MaxGas, opts.MaxTxBytes)

	// The vote on this app costs no more than its published figures.
	require.LessOrEqual(t, worst.gas, allowance.MaxGas, "the largest vote's gas is within the published MaxGas")
	require.LessOrEqual(t, worst.bytes, allowance.MaxBytes, "the largest vote's size is within the published MaxBytes")
	require.LessOrEqual(t, sentSize, allowance.MaxBytes, "message size")

	// A one-vote transaction's limit is within this app's ceilings, and every
	// measured transaction within that limit.
	require.Equal(t, uint64(FeeExemptMaxGas), opts.MaxGas)
	require.Equal(t, uint64(FeeExemptMaxTxBytes), opts.MaxTxBytes)
	limit := env.app.FeeExemptGate.LimitsFor([]sdk.Msg{&distrotypes.MsgVote{}})
	require.Equal(t, opts.BaseGas+allowance.MaxGas, limit.Gas)
	require.Equal(t, opts.BaseTxBytes+allowance.MaxBytes, limit.Bytes)
	require.LessOrEqual(t, limit.Gas, uint64(FeeExemptMaxGas), "a vote fits the gas ceiling")
	require.LessOrEqual(t, limit.Bytes, uint64(FeeExemptMaxTxBytes), "a vote fits the size ceiling")
	for _, m := range txs {
		require.LessOrEqual(t, m.c.gas, limit.Gas, "%s gas", m.name)
		require.LessOrEqual(t, m.c.bytes, limit.Bytes, "%s bytes", m.name)
		t.Logf("%s: %d of %d gas (%.0f%% spare), %d of %d B", m.name, m.c.gas, limit.Gas,
			100*float64(limit.Gas-m.c.gas)/float64(m.c.gas), m.c.bytes, limit.Bytes)
	}

	// Under the app's own gate, the largest vote is admitted as a zero-fee
	// transaction declaring its limit, ordered and unordered.
	for name, agent := range lastAgent {
		for _, unordered := range []bool{false, true} {
			m := env.maxVote(agent.addr, fmt.Sprintf("%s zero-fee %v", name, unordered))
			bz := env.signNodeTx(agent, limit.Gas, unordered, m)
			require.LessOrEqual(t, uint64(len(bz)), limit.Bytes)
			res := env.nextBlock(time.Second, bz)
			require.Zero(t, res[0].Code, "%s unordered=%v: %s", name, unordered, res[0].Log)
			t.Logf("%s unordered=%v largest vote, zero-fee: declared %d, used %d gas, %d B", name, unordered, limit.Gas, res[0].GasUsed, len(bz))
		}
	}
}
