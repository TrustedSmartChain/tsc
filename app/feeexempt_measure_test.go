package app

import (
	"crypto/rand"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/evm/crypto/ethsecp256k1"

	"github.com/nodelabs-sdk/nodelabs/feeexempt"
	feeexemptante "github.com/nodelabs-sdk/nodelabs/feeexempt/ante"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	attestationtypes "github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
)

// The measurement behind the fee-exempt figures of the attestation msgs
// (x/attestation/types/msgs.go) and the check that this chain's transactions
// fit the base figures it passes the gate (FeeExemptBaseGas,
// FeeExemptBaseTxBytes). Re-run it after any change that could make an
// attestation or a transaction costlier:
//
//	go test -tags='ledger test_ledger_mock test' -run TestMeasureFeeExemptAttestations -v ./app
//
// It logs every measured figure and the values the headroom rule gives for
// them, and fails if a measurement exceeds what the code declares.

// largestNodeAttestations is the largest attestation list the node software
// (trust-node) sends in one msg: it caps a msg at MaxAttestationsPerMsg
// entries, reads contract addresses that pass go-ethereum's IsHexAddress (at
// most 42 characters, 0x-prefixed), and reports an ERC-20 totalSupply (a
// uint256, at most 78 decimal digits) with the block height it read it at.
// Each field is at its widest here.
func largestNodeAttestations() []attestationtypes.ContractAttestation {
	maxSupply := math.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
	out := make([]attestationtypes.ContractAttestation, attestationtypes.MaxAttestationsPerMsg)
	for i := range out {
		out[i] = attestationtypes.ContractAttestation{
			ContractAddress: "0x" + string(hexDigits(40, i)),
			CurrentSupply:   maxSupply,
			BlockHeight:     ^uint64(0),
		}
	}
	return out
}

// hexDigits returns n hex digits unique to i.
func hexDigits(n, i int) []byte {
	const digits = "0123456789abcdef"
	out := make([]byte, n)
	for j := range out {
		out[j] = 'f'
	}
	for j := n - 1; j >= 0 && i > 0; j-- {
		out[j] = digits[i%16]
		i /= 16
	}
	return out
}

// measureCost is what one delivered transaction used.
type measureCost struct{ gas, bytes uint64 }

func (c measureCost) less(o measureCost) measureCost {
	return measureCost{gas: c.gas - o.gas, bytes: c.bytes - o.bytes}
}

func (c *measureCost) atLeast(o measureCost) {
	c.gas = max(c.gas, o.gas)
	c.bytes = max(c.bytes, o.bytes)
}

// measureNode is a node signing with an eth_secp256k1 key, as the node
// software's are (node-sdk's SignerFromNodeKey).
type measureNode struct {
	priv cryptotypes.PrivKey
	addr sdk.AccAddress
}

func (env *gaslessEnv) newEthSigner() measureNode {
	env.t.Helper()
	priv, err := ethsecp256k1.GenerateKey()
	require.NoError(env.t, err)
	addr := sdk.AccAddress(priv.PubKey().Address())
	env.app.AccountKeeper.SetAccount(env.ctx, env.app.AccountKeeper.NewAccountWithAddress(env.ctx, addr))
	return measureNode{priv: priv, addr: addr}
}

// randomAddress returns a random address of n bytes. It has no key, so it
// can be an operator but never a signer.
func randomAddress(t *testing.T, n int) sdk.AccAddress {
	bz := make([]byte, n)
	_, err := rand.Read(bz)
	require.NoError(t, err)
	return bz
}

// worstStateNode registers an active node of nodeType in the state that
// makes its next attestation cost most: its operator is a 32-byte address
// (the longest x/network's figures are sized for) holding only a license of
// the type bound to nodeType (so the daily license check walks the other
// license type first); the node was last active and attested yesterday, so
// its attestation counter rolls over (and runs the license check), its
// recent-activity entry moves between day windows, and its stats record
// already carries both attestation times; every counter is a wide varint.
func (env *gaslessEnv) worstStateNode(nodeType, licenseType string) measureNode {
	env.t.Helper()
	ctx := env.ctx
	nk, ak := env.app.NetworkKeeper, env.app.AttestationKeeper
	node := env.newEthSigner()
	operator := randomAddress(env.t, 32).String()
	env.seedLicense(operator, licenseType)

	yesterday := ctx.BlockTime().Add(-24 * time.Hour)
	require.NoError(env.t, nk.Nodes.Set(ctx, node.addr.String(), networktypes.Node{
		Address: node.addr.String(), Operator: operator, ActivatedBy: randomAddress(env.t, 20).String(),
		Type: nodeType, Status: networktypes.NodeActive,
		LastActiveTime: yesterday, LastStatusTime: yesterday,
	}))
	require.NoError(env.t, nk.OperatorNodes.Set(ctx, collections.Join(operator, node.addr.String())))
	require.NoError(env.t, nk.Operators.Set(ctx, operator))
	require.NoError(env.t, nk.OperatorNodeCounts.Set(ctx, collections.Join(operator, nodeType), networktypes.OperatorNodeCounts{Total: 1 << 40, Active: 1 << 40}))
	require.NoError(env.t, nk.RecentNodeCounts.Set(ctx, collections.Join(operator, nodeType), networktypes.RecentNodeWindow{
		Epoch: networktypes.DayEpoch(yesterday), Today: 1 << 40, Yesterday: 1 << 40,
	}))
	counter := attestationtypes.ActivityCounter{DailyCount: 1 << 40, LatestTime: yesterday, LatestHeight: 1 << 40}
	require.NoError(env.t, ak.RwaCounters.Set(ctx, node.addr.String(), counter))
	require.NoError(env.t, ak.RwuCounters.Set(ctx, node.addr.String(), counter))
	require.NoError(env.t, ak.NodeStats.Set(ctx, node.addr.String(), attestationtypes.AttestationStats{NodeAddress: node.addr.String(), LastRwaTime: &yesterday, LastRwuTime: &yesterday}))
	return node
}

// signNodeTx signs msgs from node with a zero fee and the declared gas, as
// the node software does: SIGN_MODE_DIRECT, no memo, and either ordered or
// unordered (a body-level timeout timestamp, sequence 0). The timeout takes
// the widest timestamp encoding.
func (env *gaslessEnv) signNodeTx(node measureNode, gas uint64, unordered bool, msgs ...sdk.Msg) []byte {
	env.t.Helper()
	txConfig := env.app.TxConfig()
	b := txConfig.NewTxBuilder()
	require.NoError(env.t, b.SetMsgs(msgs...))
	b.SetGasLimit(gas)
	b.SetFeeAmount(sdk.NewCoins())

	acc := env.app.AccountKeeper.GetAccount(env.ctx, node.addr)
	require.NotNil(env.t, acc)
	seq := acc.GetSequence()
	if unordered {
		seq = 0
		b.SetUnordered(true)
		b.SetTimeoutTimestamp(env.ctx.BlockTime().Add(9 * time.Minute))
	}
	require.NoError(env.t, b.SetSignatures(signingtypes.SignatureV2{
		PubKey:   node.priv.PubKey(),
		Data:     &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT},
		Sequence: seq,
	}))
	sig, err := clienttx.SignWithPrivKey(env.ctx, signingtypes.SignMode_SIGN_MODE_DIRECT, authsigning.SignerData{
		ChainID:       gaslessTestChainID,
		AccountNumber: acc.GetAccountNumber(),
		Sequence:      seq,
		PubKey:        node.priv.PubKey(),
		Address:       node.addr.String(),
	}, b, node.priv, txConfig, seq)
	require.NoError(env.t, err)
	require.NoError(env.t, b.SetSignatures(sig))
	return env.encode(b.GetTx())
}

// msgValuesAsSent returns the value of each msg's Any in the tx bytes bz:
// each msg's bytes as sent, which the gate's msg size limit checks.
func msgValuesAsSent(t *testing.T, bz []byte) [][]byte {
	t.Helper()
	var raw txtypes.TxRaw
	require.NoError(t, raw.Unmarshal(bz))
	var body txtypes.TxBody
	require.NoError(t, body.Unmarshal(raw.BodyBytes))
	values := make([][]byte, len(body.Messages))
	for i, m := range body.Messages {
		values[i] = m.Value
	}
	return values
}

// measureDeliver delivers msgs from node in a real block with a generous
// declared gas and returns what the tx used. It must succeed. It records the
// largest msg of each type by its bytes as sent in sizes, and requires those
// to be what the binary re-encodes (the gate checks both).
func (env *gaslessEnv) measureDeliver(sizes map[string]uint64, node measureNode, unordered bool, msgs ...sdk.Msg) measureCost {
	env.t.Helper()
	bz := env.signNodeTx(node, 5_000_000, unordered, msgs...)
	for i, value := range msgValuesAsSent(env.t, bz) {
		url := sdk.MsgTypeURL(msgs[i])
		require.Equal(env.t, feeexemptante.MsgSize(msgs[i]), uint64(len(value)), "%s as sent and re-encoded", url)
		sizes[url] = max(sizes[url], uint64(len(value)))
	}
	res := env.nextBlock(time.Second, bz)
	require.Zero(env.t, res[0].Code, res[0].Log)
	return measureCost{gas: uint64(res[0].GasUsed), bytes: uint64(len(bz))}
}

// liftLimits swaps the app's gate, in place, for one with the same
// registrations but base figures so large, and attestation and distro
// figures so generous, that no measured tx reaches a limit, so a measurement can declare
// generous gas and carry several attestations. The ante handler holds the
// gate by pointer, so it sees the swap. The returned function puts the app's
// own gate back.
func (env *gaslessEnv) liftLimits() func() {
	env.t.Helper()
	saved := *env.app.FeeExemptGate
	att := attestationtypes.FeeExemptMessages()
	for i := range att {
		att[i].MaxGas, att[i].MaxBytes, att[i].MaxPerTx = 10_000_000, 10_000_000, 10
	}
	distro := distrotypes.FeeExemptMessages(env.app.DistroKeeper.GetConfig().FeeExemptions)
	for i := range distro {
		distro[i].MaxGas, distro[i].MaxBytes = 10_000_000, 10_000_000
	}
	lifted, err := feeexemptante.NewGate(
		feeexemptante.Options{BaseGas: 100_000_000, BaseTxBytes: 10_000_000},
		feeexemptante.Registration{Messages: networktypes.FeeExemptMessages(), Admission: env.app.NetworkKeeper},
		feeexemptante.Registration{Messages: att, Admission: env.app.AttestationKeeper},
		feeexemptante.Registration{Messages: distro, Admission: env.app.DistroKeeper},
	)
	require.NoError(env.t, err)
	*env.app.FeeExemptGate = *lifted
	return func() { *env.app.FeeExemptGate = saved }
}

// measureTxOwnCost measures, per mode (ordered and unordered), a zero-fee
// tx's own cost on this app: from one small attestation and ten, of a node
// that already attested today (each msg then does the same work), less ten
// times the cost of one msg. It returns each mode's cost and the larger of
// the two. It sets the block time to its widest timestamp encoding and
// raises the attestation daily limits, and must run with the gate's limits
// lifted (liftLimits).
func (env *gaslessEnv) measureTxOwnCost(sizes map[string]uint64) (map[bool]measureCost, measureCost) {
	t := env.t
	t.Helper()
	env.ctx = env.ctx.WithBlockTime(env.ctx.BlockTime().Truncate(time.Second).Add(999_999_999 * time.Nanosecond))
	params := attestationtypes.Params{RwaDailyLimit: 1_000, RwuDailyLimit: 1_000}
	require.NoError(t, env.app.AttestationKeeper.Params.Set(env.ctx, params))
	env.nextBlock(time.Second)

	small := func(node measureNode) sdk.Msg {
		return &attestationtypes.MsgAttestRwu{NodeAddress: node.addr.String(), Attestations: attestations(1)}
	}
	baseNode := env.worstStateNode(trustNodeType, trustLicenseType)
	env.nextBlock(time.Second)
	env.measureDeliver(sizes, baseNode, false, small(baseNode)) // first of the day
	base := map[bool]measureCost{}
	var worstBase measureCost
	for _, unordered := range []bool{false, true} {
		one := env.measureDeliver(sizes, baseNode, unordered, small(baseNode))
		tenMsgs := make([]sdk.Msg, 10)
		for i := range tenMsgs {
			tenMsgs[i] = small(baseNode)
		}
		ten := env.measureDeliver(sizes, baseNode, unordered, tenMsgs...)
		perMsg := measureCost{gas: (ten.gas - one.gas) / 9, bytes: (ten.bytes - one.bytes) / 9}
		base[unordered] = one.less(perMsg)
		worstBase.atLeast(base[unordered])
		t.Logf("unordered=%v: 1 small attestation %d gas %d B; 10 %d gas %d B; per msg %d gas %d B; tx's own cost %d gas %d B",
			unordered, one.gas, one.bytes, ten.gas, ten.bytes, perMsg.gas, perMsg.bytes, base[unordered].gas, base[unordered].bytes)
	}
	return base, worstBase
}

// TestMeasureFeeExemptAttestations measures, in real blocks on this app with
// the chain's bech32 prefix and x/auth's settings, eth_secp256k1 node keys
// and block times whose timestamps take their widest encoding:
//
//   - a zero-fee tx's own cost, from one and ten small attestations of a
//     node that already attested today, ordered and unordered (the node
//     software can send either);
//   - each attestation msg at the largest the node software sends
//     (largestNodeAttestations), less the tx's own cost in the same mode,
//     sent by a node in the state that makes it cost most (worstStateNode)
//     and again later the same day: MsgAttestRwa from a trust node,
//     MsgAttestRwu from a trust and a nano node.
//
// It fails if the tx's own cost, with headroom, exceeds the base figures
// this app passes the gate, if an attestation costs more than the
// measured figure recorded in x/attestation/types/msgs.go, if the recorded
// figures are not what the headroom rule gives the allowances, or if the
// node software's largest window tx (one RWA and one RWU) does not succeed
// in a block when it declares exactly its gas limit.
func TestMeasureFeeExemptAttestations(t *testing.T) {
	env := setupGaslessEnv(t)
	require.Equal(t, Bech32Prefix, sdk.GetConfig().GetBech32AccountAddrPrefix())

	restore := env.liftLimits()
	sizes := map[string]uint64{}
	rwaURL := sdk.MsgTypeURL(&attestationtypes.MsgAttestRwa{})
	rwuURL := sdk.MsgTypeURL(&attestationtypes.MsgAttestRwu{})
	base, worstBase := env.measureTxOwnCost(sizes)

	// The largest attestations, per kind and sending tier, first of the
	// day in the costliest state and again later the same day.
	worst := map[string]measureCost{}
	for _, tc := range []struct {
		url         string
		nodeType    string
		licenseType string
		msg         func(node measureNode) sdk.Msg
	}{
		{rwaURL, trustNodeType, trustLicenseType, func(n measureNode) sdk.Msg {
			return &attestationtypes.MsgAttestRwa{NodeAddress: n.addr.String(), Attestations: largestNodeAttestations()}
		}},
		{rwuURL, trustNodeType, trustLicenseType, func(n measureNode) sdk.Msg {
			return &attestationtypes.MsgAttestRwu{NodeAddress: n.addr.String(), Attestations: largestNodeAttestations()}
		}},
		{rwuURL, attestationtypes.NodeTypeNano, nanoLicenseType, func(n measureNode) sdk.Msg {
			return &attestationtypes.MsgAttestRwu{NodeAddress: n.addr.String(), Attestations: largestNodeAttestations()}
		}},
	} {
		for _, unordered := range []bool{false, true} {
			node := env.worstStateNode(tc.nodeType, tc.licenseType)
			env.nextBlock(time.Second)
			first := env.measureDeliver(sizes, node, unordered, tc.msg(node))
			later := env.measureDeliver(sizes, node, unordered, tc.msg(node))
			c := first.less(base[unordered])
			c.atLeast(later.less(base[unordered]))
			worst[tc.url] = func() measureCost { w := worst[tc.url]; w.atLeast(c); return w }()
			t.Logf("%s from %s (unordered=%v): first of the day %d gas %d B, later %d gas %d B; less the tx's own cost %d gas %d B",
				tc.url, tc.nodeType, unordered, first.gas, first.bytes, later.gas, later.bytes, c.gas, c.bytes)
		}
	}
	restore()

	gas := func(measured uint64) uint64 { return feeexempt.WithHeadroom(measured, feeexempt.GasUnit) }
	size := func(measured uint64) uint64 { return feeexempt.WithHeadroom(measured, feeexempt.BytesUnit) }

	// The base figures: this chain's tx, with headroom, costs no more than
	// the base figures it passes the gate (the nodelabs defaults).
	t.Logf("tx's own cost, worst of ordered and unordered: %d gas %d B; with headroom %d gas %d B; passed to the gate %d gas %d B",
		worstBase.gas, worstBase.bytes, gas(worstBase.gas), size(worstBase.bytes), FeeExemptBaseGas, FeeExemptBaseTxBytes)
	require.LessOrEqual(t, gas(worstBase.gas), FeeExemptBaseGas)
	require.LessOrEqual(t, size(worstBase.bytes), FeeExemptBaseTxBytes)

	// The attestation figures: the recorded measurements cover what was
	// measured, and the allowances are those measurements plus headroom.
	recorded := map[string]measureCost{
		rwaURL: {gas: attestationtypes.MeasuredAttestRwaGas, bytes: attestationtypes.MeasuredAttestRwaBytes},
		rwuURL: {gas: attestationtypes.MeasuredAttestRwuGas, bytes: attestationtypes.MeasuredAttestRwuBytes},
	}
	for _, m := range attestationtypes.FeeExemptMessages() {
		w, r := worst[m.TypeURL], recorded[m.TypeURL]
		t.Logf("%s: measured %d gas %d B (largest msg as sent %d B); recorded %d gas %d B; allowance %d gas %d B",
			m.TypeURL, w.gas, w.bytes, sizes[m.TypeURL], r.gas, r.bytes, m.MaxGas, m.MaxBytes)
		require.LessOrEqual(t, w.gas, r.gas, "%s costs more gas than recorded", m.TypeURL)
		require.LessOrEqual(t, w.bytes, r.bytes, "%s takes more bytes than recorded", m.TypeURL)
		require.Equal(t, gas(r.gas), m.MaxGas, m.TypeURL)
		require.Equal(t, size(r.bytes), m.MaxBytes, m.TypeURL)
		require.LessOrEqual(t, sizes[m.TypeURL], m.MaxBytes, "%s: the largest msg as sent is over its max bytes", m.TypeURL)
	}

	// Under the app's own gate: the node software's largest window tx, one
	// RWA and one RWU from a trust node in the costliest state, declaring
	// exactly its gas limit, succeeds in a block, ordered and unordered.
	for _, unordered := range []bool{false, true} {
		node := env.worstStateNode(trustNodeType, trustLicenseType)
		env.nextBlock(time.Second)
		rwa := &attestationtypes.MsgAttestRwa{NodeAddress: node.addr.String(), Attestations: largestNodeAttestations()}
		rwu := &attestationtypes.MsgAttestRwu{NodeAddress: node.addr.String(), Attestations: largestNodeAttestations()}
		limits := env.app.FeeExemptGate.LimitsFor([]sdk.Msg{rwa, rwu})
		bz := env.signNodeTx(node, limits.Gas, unordered, rwa, rwu)
		require.LessOrEqual(t, uint64(len(bz)), limits.Bytes)
		res := env.nextBlock(time.Second, bz)
		require.Zero(t, res[0].Code, res[0].Log)
		t.Logf("window tx (unordered=%v): declared %d gas, used %d; %d of %d B", unordered, limits.Gas, res[0].GasUsed, len(bz), limits.Bytes)
	}
}
