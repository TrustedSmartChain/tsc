package tscdistro

import (
	autocliv1 "cosmossdk.io/api/cosmos/autocli/v1"

	tscdistrov1 "github.com/TrustedSmartChain/tsc/v4/api/tscdistro/v1"
)

// AutoCLIOptions implements the autocli.HasAutoCLIConfig interface.
func (AppModule) AutoCLIOptions() *autocliv1.ModuleOptions {
	return &autocliv1.ModuleOptions{
		Query: &autocliv1.ServiceCommandDescriptor{
			Service: tscdistrov1.Query_ServiceDesc.ServiceName,
			RpcCommandOptions: []*autocliv1.RpcCommandOptions{
				{
					RpcMethod: "NanoRewardReleases",
					Use:       "releases [operator]",
					Short:     "Query the Nano reward releases, every one or one operator's",
					Long: "Query the Nano reward releases, ordered by operator and then hold start date. " +
						"With an operator, only that operator's. Use --height to read them at a past height.",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "operator", Optional: true}},
				},
				{
					RpcMethod: "WalletHold",
					Use:       "wallet-hold [wallet]",
					Short:     "Query one wallet's hold",
					Long: "Query one wallet's hold: its reason, who placed it, and in which block and when. " +
						"A wallet that is not on hold is a NotFound error. Use --height to read it at a past height.",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "wallet"}},
				},
				{
					RpcMethod: "WalletHolds",
					Use:       "wallet-holds",
					Short:     "Query every wallet on hold",
					Long:      "Query every wallet hold, ordered by wallet. Use --height to read them at a past height.",
				},
			},
		},
		Tx: &autocliv1.ServiceCommandDescriptor{
			Service: tscdistrov1.Msg_ServiceDesc.ServiceName,
			RpcCommandOptions: []*autocliv1.RpcCommandOptions{
				{
					RpcMethod: "ReleaseNanoRewards",
					Use:       "release [release-json]...",
					Short:     "Release Nano rewards: pairs of operator and hold start date",
					Long: "Release one to 100 pairs of operator and hold start date, each given as JSON, for example " +
						`'{"operator":"tsc1...","hold_start_date":"2026-08-02"}'. ` +
						"The signer must hold the distro action tsc.rewards.nano.release. Each pair not yet released must have " +
						"its date at least 90 days ago and an active tsc.node.nano license of the operator with that start date; " +
						"if any pair fails, nothing is released. The message pays the normal fee. A release cannot be undone.",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "releases", Varargs: true}},
				},
				{
					RpcMethod: "HoldWallets",
					Use:       "hold-wallets [reason] [wallet]...",
					Short:     "Put wallets on hold: none of their rewards is paid until they are released",
					Long: "Put one to 100 wallets on hold, with a reason of at most 512 bytes. No reward of a held wallet is paid, " +
						"for any date, distribution type or reward type, until it is released: a claim fails for it with the reason " +
						"tsc.claim.wallet_hold unless the claim skips that reason. The signer must hold the distro action " +
						"tsc.rewards.wallet.hold. If any wallet is already on hold, none is held. The message pays the normal fee.",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "reason"}, {ProtoField: "wallets", Varargs: true}},
				},
				{
					RpcMethod: "ReleaseWallets",
					Use:       "release-wallets [reason] [wallet]...",
					Short:     "Release wallets' holds, so their rewards are paid again",
					Long: "Release the holds of one to 100 wallets, with a reason of at most 512 bytes. The signer must hold the " +
						"distro action tsc.rewards.wallet.release. If any wallet is not on hold, none is released. The message " +
						"pays the normal fee.",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "reason"}, {ProtoField: "wallets", Varargs: true}},
				},
			},
		},
	}
}
