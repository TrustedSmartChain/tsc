package types

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/nodelabs-sdk/nodelabs/feeexempt"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"
)

var (
	_ sdk.Msg = &MsgAttestRwa{}
	_ sdk.Msg = &MsgAttestRwu{}
	_ sdk.Msg = &MsgUpdateParams{}
)

// AttestationMsg is an attestation message that names the node types allowed
// to send it.
//
// The rule lives on the message, one line each, rather than in the handlers: a
// new attestation kind that forgets to declare its node types will not compile
// as an AttestationMsg, so it cannot reach checkNode and be admitted by
// omission.
//
// These lists are compiled in. A node type registered in x/network that is not
// named here cannot attest, and adding one is a binary release — the node type
// registry is runtime configuration but this authorization is not.
type AttestationMsg interface {
	sdk.Msg

	// GetNodeAddress is the signing node, satisfied by the generated getter.
	GetNodeAddress() string

	// AllowedNodeTypes are the x/network node type ids permitted to send this
	// message. Empty would admit nothing, so every message names at least one.
	AllowedNodeTypes() []string
}

var (
	_ AttestationMsg = &MsgAttestRwa{}
	_ AttestationMsg = &MsgAttestRwu{}
)

// AllowedNodeTypes implements AttestationMsg. RWA attestations make claims
// about real-world assets, so only the trust tier may send them.
func (msg *MsgAttestRwa) AllowedNodeTypes() []string { return []string{NodeTypeTrust} }

// AllowedNodeTypes implements AttestationMsg. Usage reporting is open to both
// tiers, but named rather than assumed: a node type absent from this list is
// denied, so a tier added later reports nothing until it is added here too.
func (msg *MsgAttestRwu) AllowedNodeTypes() []string { return []string{NodeTypeTrust, NodeTypeNano} }

// MeasuredAttestRwaGas, MeasuredAttestRwaBytes, MeasuredAttestRwuGas and
// MeasuredAttestRwuBytes are what one attestation msg adds to a zero-fee tx
// beyond the tx's own cost, measured by the app's measurement test
// (app/feeexempt_measure_test.go, TestMeasureFeeExemptAttestations), which
// fails if an attestation comes to cost more. They were measured in real
// blocks with the largest msg the node software sends (MaxAttestationsPerMsg
// entries, each a 0x-prefixed 20-byte hex contract address, a 256-bit supply
// and a block height at its widest varint), signed with a node's
// eth_secp256k1 key, from a node in the state that makes it cost most (its
// first attestation of the day: the counter rolls over and runs the daily
// license check, the node moves between recent-activity windows), ordered
// and unordered. Both kinds cost the same: 192,495 gas and 13,880 bytes, of
// which about 138,800 gas is x/auth's charge of 10 gas per tx byte.
//
// An attestation larger than this (longer contract addresses, up to the
// chain's MaxContractAddressLen) is valid but over its zero-fee size, and
// must be sent with a fee.
const (
	MeasuredAttestRwaGas   = 192_495
	MeasuredAttestRwaBytes = 13_880
	MeasuredAttestRwuGas   = 192_495
	MeasuredAttestRwuBytes = 13_880

	// The most messages of each type one zero-fee transaction may carry. A
	// node sends at most one of each per transaction: each attestation
	// window's transaction holds one MsgAttestRwa (trust tier only) and one
	// MsgAttestRwu, each carrying every reading of its kind.
	attestRwaMaxPerTx = 1
	attestRwuMaxPerTx = 1
)

// FeeExemptMessages returns the msgs this module admits in a zero-fee
// transaction, with their allowances, for building the app's fee-exemption
// gate beside x/network's list. Each is vetted by Keeper.AdmitFeeExempt.
// The gas and size figures are the measured costs above plus the headroom
// rule (feeexempt.WithHeadroom): 241,000 gas and 17,408 bytes for each.
func FeeExemptMessages() []feeexempt.Message {
	gas := func(measured uint64) uint64 { return feeexempt.WithHeadroom(measured, feeexempt.GasUnit) }
	size := func(measured uint64) uint64 { return feeexempt.WithHeadroom(measured, feeexempt.BytesUnit) }
	return []feeexempt.Message{
		{TypeURL: sdk.MsgTypeURL(&MsgAttestRwa{}), MaxGas: gas(MeasuredAttestRwaGas), MaxBytes: size(MeasuredAttestRwaBytes), MaxPerTx: attestRwaMaxPerTx},
		{TypeURL: sdk.MsgTypeURL(&MsgAttestRwu{}), MaxGas: gas(MeasuredAttestRwuGas), MaxBytes: size(MeasuredAttestRwuBytes), MaxPerTx: attestRwuMaxPerTx},
	}
}

func (msg *MsgAttestRwa) ValidateBasic() error {
	return validateAttestMsg(msg.NodeAddress, msg.Attestations)
}

func (msg *MsgAttestRwu) ValidateBasic() error {
	return validateAttestMsg(msg.NodeAddress, msg.Attestations)
}

func validateAttestMsg(nodeAddress string, attestations []ContractAttestation) error {
	// Canonical form, not merely decodable: the node address is a store key
	// for this module's daily counters, and a non-canonical bech32 alias
	// would be a second identity for the same account.
	if err := networktypes.ValidateCanonicalAddress("node", nodeAddress); err != nil {
		return err
	}
	if len(attestations) == 0 {
		return ErrInvalidAttestation.Wrap("attestations must not be empty")
	}
	if len(attestations) > MaxAttestationsPerMsg {
		return ErrInvalidAttestation.Wrapf("attestations length %d exceeds max %d", len(attestations), MaxAttestationsPerMsg)
	}
	for i, a := range attestations {
		if a.ContractAddress == "" {
			return ErrInvalidAttestation.Wrapf("attestation %d: contract_address must not be empty", i)
		}
		if len(a.ContractAddress) > MaxContractAddressLen {
			return ErrInvalidAttestation.Wrapf("attestation %d: contract_address exceeds %d bytes", i, MaxContractAddressLen)
		}
		if a.CurrentSupply.IsNil() {
			return ErrInvalidAttestation.Wrapf("attestation %d: current_supply must be set", i)
		}
		if a.CurrentSupply.IsNegative() {
			return ErrInvalidAttestation.Wrapf("attestation %d: current_supply must not be negative", i)
		}
	}
	return nil
}

func (msg *MsgUpdateParams) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(msg.Authority); err != nil {
		return ErrInvalidSigner.Wrapf("invalid authority address: %s", err)
	}
	return msg.Params.Validate()
}
