package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	abci "github.com/cometbft/cometbft/abci/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	attestationtypes "github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
)

// The values today's Node Software reads and the messages it sends with them,
// written out (TSC's mainnet: max_gasless_gas 700,000, max_gasless_msgs 10).
const (
	oldNodeGas  uint64 = 700_000
	oldNodeMsgs uint64 = 10
)

func TestFeeExemptLegacyFigures(t *testing.T) {
	require.Equal(t, oldNodeGas, FeeExemptLegacyGas)
	require.Equal(t, oldNodeMsgs, FeeExemptLegacyMsgs)
	require.Equal(t, []string{
		"/network.v1.MsgActivateNode",
		"/network.v1.MsgDeactivateNode",
		"/network.v1.MsgUpdateNodeStatus",
		"/attestation.v1.MsgAttestRwa",
		"/attestation.v1.MsgAttestRwu",
	}, feeExemptLegacyTypeURLs())
}

// queryNetworkParams asks x/network's Params query through the app's gRPC
// query router, the querier the node's API serves, so the keeper copy the
// app registered is the one asked.
func queryNetworkParams(t *testing.T, app *ChainApp, ctx sdk.Context) networktypes.Params {
	t.Helper()
	route := app.GRPCQueryRouter().Route("/network.v1.Query/Params")
	require.NotNil(t, route)
	req, err := (&networktypes.QueryParamsRequest{}).Marshal()
	require.NoError(t, err)
	res, err := route(ctx, &abci.RequestQuery{Data: req, Path: "/network.v1.Query/Params"})
	require.NoError(t, err)
	var out networktypes.QueryParamsResponse
	require.NoError(t, out.Unmarshal(res.Value))
	return out.Params
}

// After the v4.3 upgrade from a chain whose stored x/network settings carry
// mainnet's max_gasless_gas (700,000), max_gasless_msgs (10) and
// max_gasless_tx_bytes (50,000), the Params query returns 700,000 and 10 in
// the deprecated fields, from code: the stored record carries none of the
// three, and x/network's invariants, which report a stored record carrying
// either old field, pass.
func TestV4_3LegacyGaslessParams(t *testing.T) {
	env, ctx, kept := setupV4_3(t)
	chainApp := env.app
	store := ctx.KVStore(chainApp.GetKey(networktypes.StoreKey))
	store.Set(networktypes.ParamsPrefix, networkParamsWithGaslessCaps(t, kept, oldNodeGas, oldNodeMsgs, 50_000))
	for _, field := range []protowire.Number{8, 9, 10} {
		require.True(t, hasProtoField(t, store.Get(networktypes.ParamsPrefix), field), "setup: field %d missing", field)
	}

	applyV4_3(t, chainApp, ctx)

	for _, field := range []protowire.Number{8, 9, 10} {
		require.False(t, hasProtoField(t, store.Get(networktypes.ParamsPrefix), field), "the stored settings still carry field %d", field)
	}
	keptBytes, err := kept.Marshal()
	require.NoError(t, err)
	require.Equal(t, keptBytes, store.Get(networktypes.ParamsPrefix), "the stored settings are the kept ones")
	require.NoError(t, chainApp.NetworkKeeper.CheckInvariants(ctx))

	got := queryNetworkParams(t, chainApp, ctx)
	require.Equal(t, oldNodeGas, got.MaxGaslessGas)   //nolint:staticcheck // the deprecated field old nodes read
	require.Equal(t, oldNodeMsgs, got.MaxGaslessMsgs) //nolint:staticcheck // the deprecated field old nodes read
	want := kept
	want.MaxGaslessGas, want.MaxGaslessMsgs = oldNodeGas, oldNodeMsgs //nolint:staticcheck // the deprecated fields
	require.Equal(t, want, got, "every other setting is the stored one")

	// The keeper's own read is the stored record, without them.
	stored, err := chainApp.NetworkKeeper.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, kept, stored)

	// The record stays clean in later blocks.
	env.nextBlock(5 * time.Second)
	require.False(t, hasProtoField(t, env.ctx.KVStore(chainApp.GetKey(networktypes.StoreKey)).Get(networktypes.ParamsPrefix), 8))
	require.NoError(t, chainApp.NetworkKeeper.CheckInvariants(env.ctx))
	require.Equal(t, oldNodeGas, queryNetworkParams(t, chainApp, env.ctx).MaxGaslessGas) //nolint:staticcheck // the deprecated field
}

// Transactions built the way today's Node Software builds them
// (node-sdk network/build.go: unordered with a timeout, an empty fee, the
// gas limit max_gasless_gas from the Params query, 700,000, signed with the
// node's key, or the activation key for an activation) are admitted and
// executed after v4.3: one status update, one activation, one deactivation,
// and MsgAttestRwa with MsgAttestRwu together. Declared at 700,001 each is
// rejected. A vote declaring 700,000 is rejected with its own limit, and so
// is a transaction carrying a vote beside a status update.
func TestV4_3OldNodeTransactions(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	env.nextBlock(5 * time.Second)
	gas := queryNetworkParams(t, chainApp, env.ctx).MaxGaslessGas //nolint:staticcheck // the deprecated field old nodes read
	require.Equal(t, oldNodeGas, gas)

	node := measureNode{priv: env.nodePriv, addr: env.node}
	key := measureNode{priv: env.keyPriv, addr: env.key}
	requireRejectedGas := func(res []*abci.ExecTxResult, what string) {
		t.Helper()
		require.Equal(t, sdkerrors.ErrInvalidGasLimit.Codespace(), res[0].Codespace, "%s: %s", what, res[0].Log)
		require.Equal(t, sdkerrors.ErrInvalidGasLimit.ABCICode(), res[0].Code, "%s: %s", what, res[0].Log)
	}

	// One status update.
	status := env.statusMsg(env.node)
	requireRejectedGas(env.nextBlock(5*time.Second, env.signNodeTx(node, gas+1, true, status)), "status at 700,001")
	res := env.nextBlock(5*time.Second, env.signNodeTx(node, gas, true, status))
	require.Zero(t, res[0].Code, res[0].Log)
	require.Equal(t, uint64(1), env.statusCounter(env.node))

	// MsgAttestRwa and MsgAttestRwu together, each at its largest.
	rwa := &attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
	rwu := &attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
	requireRejectedGas(env.nextBlock(5*time.Second, env.signNodeTx(node, gas+1, true, rwa, rwu)), "attestations at 700,001")
	res = env.nextBlock(5*time.Second, env.signNodeTx(node, gas, true, rwa, rwu))
	require.Zero(t, res[0].Code, res[0].Log)
	require.Equal(t, uint64(1), env.rwaCounter(env.node))
	require.Equal(t, uint64(1), env.rwuCounter(env.node))

	// One activation, signed by the activation key.
	_, newNode := env.newSigner()
	activate := &networktypes.MsgActivateNode{
		ActivationAddress: env.key.String(), Operator: env.operator.String(),
		NodeAddress: newNode.String(), NodeType: trustNodeType,
	}
	requireRejectedGas(env.nextBlock(5*time.Second, env.signNodeTx(key, gas+1, true, activate)), "activation at 700,001")
	res = env.nextBlock(5*time.Second, env.signNodeTx(key, gas, true, activate))
	require.Zero(t, res[0].Code, res[0].Log)
	activated, err := chainApp.NetworkKeeper.Nodes.Get(env.ctx, newNode.String())
	require.NoError(t, err)
	require.Equal(t, networktypes.NodeActive, activated.Status)

	// One deactivation, the node deactivating itself.
	deactivate := &networktypes.MsgDeactivateNode{Signer: env.node.String(), NodeAddress: env.node.String()}
	requireRejectedGas(env.nextBlock(5*time.Second, env.signNodeTx(node, gas+1, true, deactivate)), "deactivation at 700,001")
	res = env.nextBlock(5*time.Second, env.signNodeTx(node, gas, true, deactivate))
	require.Zero(t, res[0].Code, res[0].Log)
	deactivated, err := chainApp.NetworkKeeper.Nodes.Get(env.ctx, env.node.String())
	require.NoError(t, err)
	require.Equal(t, networktypes.NodeDeactivated, deactivated.Status)
	require.True(t, env.balance(env.node).IsZero(), "the zero-fee txs paid nothing")
	require.True(t, env.balance(env.key).IsZero(), "the zero-fee activation paid nothing")

	// A vote keeps its own limit: 80,000 + 318,000 = 398,000, and with a
	// status update beside it 466,000. Declared at 700,000 both are
	// rejected, before admission.
	vote := votetest.New(env.node2.String(), DistroTypeNetwork, v4_3FirstDate, 1, DistroAlgorithm, 1, "old node",
		votetest.Total(DistroRewardNodeTrust, 700), votetest.Total(DistroRewardNodeNano, 300))
	vote.Summary.RewardDenom = DistroRewardDenom
	votetest.Seal(vote, gaslessTestChainID, 3)
	node2 := measureNode{priv: env.node2Priv, addr: env.node2}
	require.Equal(t, uint64(398_000), env.gasLimit(vote))
	res = env.nextBlock(5*time.Second, env.signNodeTx(node2, gas, true, vote))
	requireRejectedGas(res, "a vote at 700,000")
	require.Contains(t, res[0].Log, "zero-fee tx declares 700000 gas, its limit is 398000")
	status2 := env.statusMsg(env.node2)
	require.Equal(t, uint64(466_000), env.gasLimit(vote, status2))
	res = env.nextBlock(5*time.Second, env.signNodeTx(node2, gas, true, status2, vote))
	requireRejectedGas(res, "a vote beside a status update at 700,000")
	require.Contains(t, res[0].Log, "zero-fee tx declares 700000 gas, its limit is 466000")
	require.Zero(t, env.statusCounter(env.node2), "nothing of the refused tx ran")
}

// What today's Node Software puts in one zero-fee transaction fits every
// limit the exception leaves in force: each message type's quantity per
// transaction (MaxPerTx), its size (MaxBytes) and the transaction's size,
// at 700,000 declared gas. The software sends one message per transaction,
// except a Trust node's attestation transaction, which carries one
// MsgAttestRwa and one MsgAttestRwu with at most MaxAttestationsPerMsg
// entries each (node-sdk network/status.go, activate.go, deactivate.go;
// trust-node attestation/chain.go).
func TestOldNodeTransactionsFitTheOtherLimits(t *testing.T) {
	env := setupGaslessEnv(t)
	gate := env.app.FeeExemptGate
	figures := map[string]uint64{}
	sizes := map[string]uint64{}
	for _, m := range gate.Messages() {
		figures[m.TypeURL] = m.MaxPerTx
		sizes[m.TypeURL] = m.MaxBytes
	}
	opts := gate.Options()
	for _, tc := range []struct {
		name string
		msgs []sdk.Msg
	}{
		{"status update", []sdk.Msg{&networktypes.MsgUpdateNodeStatus{NodeAddress: env.node.String()}}},
		{"activation", []sdk.Msg{&networktypes.MsgActivateNode{ActivationAddress: env.key.String(), Operator: env.operator.String(),
			NodeAddress: env.node2.String(), NodeType: trustNodeType}}},
		{"deactivation", []sdk.Msg{&networktypes.MsgDeactivateNode{Signer: env.node.String(), NodeAddress: env.node.String()}}},
		{"attestations", []sdk.Msg{
			&attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()},
			&attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()},
		}},
		{"nano attestation", []sdk.Msg{
			&attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()},
		}},
	} {
		require.LessOrEqual(t, uint64(len(tc.msgs)), oldNodeMsgs, tc.name)
		count := map[string]uint64{}
		for _, m := range tc.msgs {
			url := sdk.MsgTypeURL(m)
			count[url]++
			require.LessOrEqual(t, count[url], figures[url], "%s: %s per tx", tc.name, url)
		}
		bz := env.signNodeTx(measureNode{priv: env.nodePriv, addr: env.node}, oldNodeGas, true, tc.msgs...)
		for i, v := range msgValuesAsSent(t, bz) {
			url := sdk.MsgTypeURL(tc.msgs[i])
			require.LessOrEqual(t, uint64(len(v)), sizes[url], "%s: %s size", tc.name, url)
		}
		l := gate.LimitsFor(tc.msgs)
		require.LessOrEqual(t, uint64(len(bz)), l.Bytes, "%s: tx size", tc.name)
		require.LessOrEqual(t, uint64(len(bz)), opts.MaxTxBytes, "%s: tx size ceiling", tc.name)
		t.Logf("%s: %d msgs, %d of %d B (ceiling %d B), own gas limit %d, declared %d", tc.name, len(tc.msgs), len(bz), l.Bytes, opts.MaxTxBytes, l.Gas, oldNodeGas)
	}
}
