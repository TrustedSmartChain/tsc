package types

import (
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/msgservice"
)

// RegisterLegacyAminoCodec registers the module's message on the LegacyAmino
// codec, under its amino name (tx.proto).
func RegisterLegacyAminoCodec(cdc *codec.LegacyAmino) {
	cdc.RegisterConcrete(&MsgReleaseNanoRewards{}, ModuleName+"/MsgReleaseNanoRewards", nil)
}

// RegisterInterfaces registers the module's message and Msg service.
func RegisterInterfaces(registry types.InterfaceRegistry) {
	registry.RegisterImplementations((*sdk.Msg)(nil), &MsgReleaseNanoRewards{})
	msgservice.RegisterMsgServiceDesc(registry, &_Msg_serviceDesc)
}
