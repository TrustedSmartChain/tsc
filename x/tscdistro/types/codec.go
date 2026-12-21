package types

import (
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/msgservice"
)

// RegisterLegacyAminoCodec registers the module's messages on the
// LegacyAmino codec, under their amino names (tx.proto).
func RegisterLegacyAminoCodec(cdc *codec.LegacyAmino) {
	cdc.RegisterConcrete(&MsgReleaseNanoRewards{}, ModuleName+"/MsgReleaseNanoRewards", nil)
	cdc.RegisterConcrete(&MsgHoldWallets{}, ModuleName+"/MsgHoldWallets", nil)
	cdc.RegisterConcrete(&MsgReleaseWallets{}, ModuleName+"/MsgReleaseWallets", nil)
}

// RegisterInterfaces registers the module's messages and Msg service.
func RegisterInterfaces(registry types.InterfaceRegistry) {
	registry.RegisterImplementations((*sdk.Msg)(nil), &MsgReleaseNanoRewards{}, &MsgHoldWallets{}, &MsgReleaseWallets{})
	msgservice.RegisterMsgServiceDesc(registry, &_Msg_serviceDesc)
}
