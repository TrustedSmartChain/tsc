package app

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/bits"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	sdkmath "cosmossdk.io/math"

	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"

	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/merkle"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// The gas of a full MsgClaim (DistroConfig's max_claims_per_msg, 100 items)
// on this app, delivered in a real block as a fee-paying transaction, for a
// distribution of about 250,000 leaves (18 aunts per proof) and for the
// deepest proofs the config allows (max_proof_depth 32: a tree of 2^32
// leaves, 32 aunts per proof). The items are the costliest the handler
// allows within one distribution: 100 recipients with 32-byte addresses and
// no account yet, and indexes spread so that each item is in its own claim
// chunk. Run it with -v to see the figures:
//
//	go test -tags='ledger test_ledger_mock test' -run TestDistroClaimMeasure -v ./app
//
// It checks that each claim fits a block of the test consensus params
// (max_gas 100,000,000, as test_node.sh and the testnet genesis have).
func TestDistroClaimMeasure(t *testing.T) {
	require.Equal(t, uint32(100), DistroConfig().Limits.MaxClaimsPerMsg)
	require.Equal(t, uint32(32), DistroConfig().Limits.MaxProofDepth)
	for _, c := range []struct {
		name        string
		rewardCount uint64
		aunts       int
	}{
		{"about 250,000 leaves", 250_000, 18},
		{"2^32 leaves (max_proof_depth 32)", 1 << 32, 32},
	} {
		t.Run(c.name, func(t *testing.T) {
			gas, size := measureFullClaim(t, c.rewardCount, c.aunts)
			blockGas := simtestutil.DefaultConsensusParams.Block.MaxGas
			t.Logf("%d items, %d aunts each, reward_count %d: %d gas used, transaction %d bytes (block max_gas %d)",
				DistroConfig().Limits.MaxClaimsPerMsg, c.aunts, c.rewardCount, gas, size, blockGas)
			require.Less(t, int64(gas), blockGas, "a full claim fits a block")
		})
	}
}

// measureFullClaim approves and finalizes a network distribution whose
// rewards root is a tree of rewardCount leaves, claims 100 of its leaves in
// one transaction, and returns the gas the transaction used and its size.
func measureFullClaim(t *testing.T, rewardCount uint64, wantAunts int) (uint64, int) {
	t.Helper()
	useDistroLocalFirstDate(t, measureVoteDate)
	env := setupGaslessEnv(t)
	chainApp := env.app
	day := dayOf(t, measureVoteDate)
	n := int(DistroConfig().Limits.MaxClaimsPerMsg)

	// The claimed leaves, spread over the tree's left part (the deepest
	// leaves when rewardCount is not a power of two), each to its own
	// recipient.
	amount := sdkmath.NewInt(10_000_000_000_000_000) // 0.01 TSC
	step := (uint64(1) << (bits.Len64(rewardCount-1) - 1)) / uint64(n)
	leaves := map[uint64]merkle.RewardLeaf{}
	items := make([]distrotypes.ClaimItem, n)
	for i := 0; i < n; i++ {
		idx := uint64(i) * step
		recipient := randomAddress(t, 32)
		w, err := merkle.AddressWord(recipient)
		require.NoError(t, err)
		leaves[idx] = merkle.RewardLeaf{
			ChainIDHash: distrotypes.ChainIDHash(gaslessTestChainID), DistributionTypeID: merkle.TypeIDWord(DistroTypeNetwork),
			Day: uint64(day), Index: idx, Recipient: w, RewardTypeID: merkle.TypeIDWord(DistroRewardNodeTrust),
			Amount: amount.BigInt(),
		}
		items[i] = distrotypes.ClaimItem{DistributionType: DistroTypeNetwork, Day: measureVoteDate, Index: idx,
			Recipient: recipient.String(), RewardType: DistroRewardNodeTrust, Amount: amount}
	}
	root, aunts := sparseRewardsTree(t, rewardCount, leaves)
	for i := range items {
		a := aunts[items[i].Index]
		require.Len(t, a, wantAunts)
		require.NoError(t, merkle.VerifyRewardProof(root, rewardCount, leaves[items[i].Index], a))
		items[i].Proof = make([][]byte, len(a))
		for j, w := range a {
			items[i].Proof[j] = w.Bytes()
		}
	}

	// Blocks run to the day after the date: its distributions open.
	end := mustTime(t, measureVoteDate).Add(24*time.Hour + time.Minute)
	for env.ctx.BlockTime().Before(end) {
		env.nextBlock(6 * time.Hour)
	}
	env.nextBlock(time.Second)
	key := collections.Join(DistroTypeNetwork, day)
	d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)
	snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, day)
	require.NoError(t, err)

	// The launch groups approve it: every validator and the one trusted
	// member vote for its root.
	member := v4_3Addr("claim measure trusted member")
	require.NoError(t, chainApp.DistroKeeper.TrustedMembers.Set(env.ctx, member))
	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	voters := []string{member}
	for _, v := range vals {
		bz, err := sdk.ValAddressFromBech32(v.GetOperator())
		require.NoError(t, err)
		voters = append(voters, sdk.AccAddress(bz).String())
	}
	vote := votetest.New("", DistroTypeNetwork, measureVoteDate, d.Round, DistroAlgorithmVersion, snap.Height, "claim measure",
		votetest.Total(DistroRewardNodeTrust, amount.Int64()*int64(n)))
	vote.RewardsRoot = root.Bytes()
	vote.Summary.RewardCount = rewardCount
	vote.Summary.RewardDenom = DistroRewardDenom
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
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
	if env.ctx.BlockTime().Before(d.NextTallyTime) {
		env.nextBlock(d.NextTallyTime.Sub(env.ctx.BlockTime()) + time.Second)
	}
	env.nextBlock(5 * time.Second)
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusApproved, d.Status)

	// Past the challenge period: finalized.
	params, err := chainApp.DistroKeeper.GetParams(env.ctx)
	require.NoError(t, err)
	env.nextBlock(params.Finalization.ChallengePeriod + time.Minute)
	for i := 0; i < 5; i++ {
		env.nextBlock(5 * time.Second)
	}
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusFinalized, d.Status)

	// The claim, as a fee-paying transaction in a real block.
	const gasLimit = 90_000_000
	fee := sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(gasLimit).TruncateInt()))
	bz := env.encode(env.signTx(env.operatorPriv, fee, gasLimit, nil,
		&distrotypes.MsgClaim{Claimer: env.operator.String(), Items: items}))
	res := env.nextBlock(time.Second, bz)
	require.Len(t, res, 1)
	require.Zero(t, res[0].Code, res[0].Log)
	for _, it := range items {
		addr, err := sdk.AccAddressFromBech32(it.Recipient)
		require.NoError(t, err)
		require.Equal(t, amount, env.balance(addr), "recipient %s paid", it.Recipient)
	}
	return uint64(res[0].GasUsed), len(bz)
}

// sparseRewardsTree returns the root of a rewards subtree of total leaves
// (RFC 6962, as the claim handler verifies) in which only the given leaves
// are real, and each given leaf's aunts, bottom first. Every subtree with no
// given leaf stands in as a made-up hash, which the handler cannot tell from
// a real one.
func sparseRewardsTree(t *testing.T, total uint64, leaves map[uint64]merkle.RewardLeaf) (merkle.Word, map[uint64][]merkle.Word) {
	t.Helper()
	idx := make([]uint64, 0, len(leaves))
	for i := range leaves {
		idx = append(idx, i)
	}
	sort.Slice(idx, func(a, b int) bool { return idx[a] < idx[b] })
	aunts := map[uint64][]merkle.Word{}
	var node func(lo, n uint64) merkle.Word
	node = func(lo, n uint64) merkle.Word {
		from := sort.Search(len(idx), func(i int) bool { return idx[i] >= lo })
		if from == len(idx) || idx[from] >= lo+n {
			var b [16]byte
			binary.BigEndian.PutUint64(b[:8], lo)
			binary.BigEndian.PutUint64(b[8:], n)
			return sha256.Sum256(append([]byte("filler/"), b[:]...))
		}
		if n == 1 {
			enc, err := leaves[lo].Encode()
			require.NoError(t, err)
			return merkle.LeafHash(enc)
		}
		split := uint64(1) << (bits.Len64(n-1) - 1)
		left, right := node(lo, split), node(lo+split, n-split)
		for _, i := range idx[from:] {
			switch {
			case i >= lo+n:
			case i < lo+split:
				aunts[i] = append(aunts[i], right)
			default:
				aunts[i] = append(aunts[i], left)
			}
		}
		var buf [1 + 2*merkle.WordSize]byte
		buf[0] = 0x01
		copy(buf[1:], left[:])
		copy(buf[1+merkle.WordSize:], right[:])
		return sha256.Sum256(buf[:])
	}
	root := node(0, total)
	require.Equal(t, len(leaves), len(aunts), fmt.Sprintf("aunts for %d of %d leaves", len(aunts), len(leaves)))
	return root, aunts
}
