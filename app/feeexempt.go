package app

import (
	"fmt"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/nodelabs-sdk/nodelabs/feeexempt"
	feeexemptante "github.com/nodelabs-sdk/nodelabs/feeexempt/ante"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	attestationtypes "github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
)

// FeeExemptMaxGas and FeeExemptMaxTxBytes are this chain's ceilings on the
// declared gas and the encoded size of any zero-fee transaction. They are the
// values x/network's max_gasless_gas and max_gasless_tx_bytes held before
// v4.3 dropped those settings: 700,000 gas (set by the v4.2 upgrade) and
// 50,000 bytes (the x/network default, never changed on mainnet). Below them
// a zero-fee transaction's limits come from its messages' figures and the
// base figures (see feeexempt/README.md in the nodelabs SDK).
//
// With today's lists, the largest zero-fee transaction (every listed type at
// its max per tx) has a size limit of 256 + 10*384 + 10*256 + 2,048 + 17,408
// + 17,408 = 43,520 bytes, so the 50,000-byte ceiling is a backstop that does
// not currently apply. The gas ceiling does: ten activations alone add up to
// 1,020,000 gas with the base, so their tx's limit is 700,000.
//
// These figures, the base figures and every module's list are consensus
// rules: changing one needs a coordinated upgrade at a set height.
const (
	FeeExemptMaxGas     uint64 = 700_000
	FeeExemptMaxTxBytes uint64 = 50_000
)

// FeeExemptLegacyGas and FeeExemptLegacyMsgs keep nodes on today's Node
// Software working after v4.3. That software reads max_gasless_gas and
// max_gasless_msgs from x/network's Params query before every zero-fee
// transaction, declares max_gasless_gas as its gas, and sends nothing when
// max_gasless_msgs is 0. v4.3 removes both settings, so:
//
//   - x/network's keeper is given these two values to return in the query's
//     deprecated fields (networkkeeper.WithLegacyGaslessParams, app.go); they
//     are never stored;
//   - the fee-exemption gate lets a zero-fee transaction made only of the
//     messages old nodes send (feeExemptLegacyTypeURLs) declare up to
//     FeeExemptLegacyGas, even where its own figures add up to less. Every
//     other limit (quantity per type, message size, transaction size,
//     admission) is unchanged, and a transaction with any other message, a
//     distro vote among them, keeps its own gas limit.
//
// They are mainnet's max_gasless_gas (700,000, set by the v4.2 upgrade) and
// max_gasless_msgs (10), and the same on every TSC network. They have no end
// date: a later release removes them, with the exception, once the nodes
// declare gas within each transaction's own limit.
const (
	FeeExemptLegacyGas  uint64 = 700_000
	FeeExemptLegacyMsgs uint64 = 10
)

// feeExemptLegacyTypeURLs are the messages today's Node Software sends with
// zero fee and FeeExemptLegacyGas declared: x/network's node activation,
// deactivation and status update, and x/attestation's two attestations. A
// distro vote is not among them.
func feeExemptLegacyTypeURLs() []string {
	return []string{
		sdk.MsgTypeURL(&networktypes.MsgActivateNode{}),
		sdk.MsgTypeURL(&networktypes.MsgDeactivateNode{}),
		sdk.MsgTypeURL(&networktypes.MsgUpdateNodeStatus{}),
		sdk.MsgTypeURL(&attestationtypes.MsgAttestRwa{}),
		sdk.MsgTypeURL(&attestationtypes.MsgAttestRwu{}),
	}
}

// FeeExemptBaseGas and FeeExemptBaseTxBytes are what a zero-fee transaction
// costs before any message runs: the nodelabs SDK's defaults (80,000 gas and
// 256 bytes), measured with an eth_secp256k1 signer on its reference app.
// Measured on this app with a node's eth_secp256k1 key and no memo, a TSC
// transaction's own cost is at most 48,090 gas (ordered) and 185 bytes
// (unordered), which the headroom rule takes to 61,000 gas and 256 bytes, so
// the defaults cover it. The measurement (app/feeexempt_measure_test.go)
// fails if that stops being true.
var (
	FeeExemptBaseGas     = feeexempt.DefaultBaseGas
	FeeExemptBaseTxBytes = feeexempt.DefaultBaseTxBytes
)

// feeExemptRegistrations are the modules whose messages a zero-fee
// transaction may carry, each with the keeper that admits them. The distro
// module's list follows the distro keeper's coded config
// (fee_exemptions): on TSC both values are off, so the list is the vote
// alone, and authorizing and revoking a voting agent, and every claim, pay
// a fee. The distro keeper refuses to start if the gate and its config
// differ.
func (app *ChainApp) feeExemptRegistrations() []feeexemptante.Registration {
	return []feeexemptante.Registration{
		{Messages: networktypes.FeeExemptMessages(), Admission: app.NetworkKeeper},
		{Messages: attestationtypes.FeeExemptMessages(), Admission: app.AttestationKeeper},
		{Messages: distrotypes.FeeExemptMessages(app.DistroKeeper.GetConfig().FeeExemptions), Admission: app.DistroKeeper},
	}
}

// newFeeExemptGate builds the fee-exemption gate from this chain's options
// and every module's registration. It fails on a bad list (a duplicate, a
// zero figure, a ceiling no transaction could fit) or a bad legacy exception
// (a type URL not listed or listed twice, a legacy gas above the ceiling).
func (app *ChainApp) newFeeExemptGate() (*feeexemptante.Gate, error) {
	return feeexemptante.NewGate(
		feeexemptante.Options{
			BaseGas:        FeeExemptBaseGas,
			BaseTxBytes:    FeeExemptBaseTxBytes,
			MaxGas:         FeeExemptMaxGas,
			MaxTxBytes:     FeeExemptMaxTxBytes,
			LegacyGas:      FeeExemptLegacyGas,
			LegacyTypeURLs: feeExemptLegacyTypeURLs(),
		},
		app.feeExemptRegistrations()...,
	)
}

// checkFeeExemptHandlers fails if a message the fee-exemption gate lists has
// no message handler: a zero-fee transaction carrying it would pass the gate
// and fail in delivery, so a listed type URL with a typo or of a module the
// app does not run is caught at start-up instead.
func checkFeeExemptHandlers(gate *feeexemptante.Gate, router *baseapp.MsgServiceRouter) error {
	for _, m := range gate.Messages() {
		if router.HandlerByTypeURL(m.TypeURL) == nil {
			return fmt.Errorf("fee-exempt message %s has no message handler", m.TypeURL)
		}
	}
	return nil
}
