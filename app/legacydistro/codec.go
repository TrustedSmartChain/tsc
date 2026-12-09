// Package legacydistro keeps the message types of TSC's first distro module
// (proto package distro.v1, removed in v4.3) decodable, so transactions and
// blocks from before v4.3 can still be read: MsgMint, MsgUpdateParams, their
// responses, Params and GenesisState.
//
// It is the counterpart of app/legacy_ethtx.go for old EVM transactions:
// decoding only, plus the removed module's minting limit (limit.go), which
// the v4.3 upgrade uses to mint the rest of the old schedule. Nothing here
// runs a message. No message server is
// registered for these types, so a transaction carrying one after v4.3 is
// decoded, signed and charged its fee like any other, and then fails in
// delivery with ErrUnknownRequest ("no message handler found"), without a
// panic. CheckTx does not run messages, so such a transaction can still
// enter the mempool; it fails in the block.
//
// tx.pb.go and genesis.pb.go are the files protoc-gen-gogo generated from
// proto/distro/v1/tx.proto and proto/distro/v1/genesis.proto as they stood in
// v4.2.0, unchanged but for their package clause. The .proto sources were
// removed with the module and live in git history (tag v4.2.0); nothing
// regenerates these files, and they must not change: their proto package,
// message names and type URLs ("/distro.v1.MsgMint" and so on) are what the
// historical transactions carry.
//
// The new distro module (github.com/nodelabs-sdk/nodelabs/x/distro) uses
// proto package distro.v2, files distro/v2/*.proto, amino names
// "nodelabs/x/distro/..." and REST routes under /nodelabs/distro/, so none
// of these names clash with it.
package legacydistro

import (
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/msgservice"
)

// Amino names the removed module registered its messages under.
const (
	AminoNameMsgUpdateParams = "distro/MsgUpdateParams"
	AminoNameMsgMint         = "distro/MsgMint"
)

// RegisterLegacyAminoCodec registers the messages under the amino names the
// removed module used, so their amino JSON reads as it did.
func RegisterLegacyAminoCodec(cdc *codec.LegacyAmino) {
	cdc.RegisterConcrete(&MsgUpdateParams{}, AminoNameMsgUpdateParams, nil)
	cdc.RegisterConcrete(&MsgMint{}, AminoNameMsgMint, nil)
}

// RegisterInterfaces registers MsgMint and MsgUpdateParams as sdk.Msg and
// their responses as tx.MsgResponse, as the removed module did, so the
// interface registry resolves their type URLs. It registers no handler.
func RegisterInterfaces(registry types.InterfaceRegistry) {
	registry.RegisterImplementations((*sdk.Msg)(nil),
		&MsgUpdateParams{},
		&MsgMint{},
	)
	msgservice.RegisterMsgServiceDesc(registry, &_Msg_serviceDesc)
}
