package nanorewards

import (
	autocliv1 "cosmossdk.io/api/cosmos/autocli/v1"

	nanorewardsv1 "github.com/TrustedSmartChain/tsc/v4/api/nanorewards/v1"
)

// AutoCLIOptions implements the autocli.HasAutoCLIConfig interface.
func (AppModule) AutoCLIOptions() *autocliv1.ModuleOptions {
	return &autocliv1.ModuleOptions{
		Query: &autocliv1.ServiceCommandDescriptor{
			Service: nanorewardsv1.Query_ServiceDesc.ServiceName,
			RpcCommandOptions: []*autocliv1.RpcCommandOptions{
				{
					RpcMethod: "NanoRewardReleases",
					Use:       "releases [operator]",
					Short:     "Query the Nano reward releases, every one or one operator's",
					Long: "Query the Nano reward releases, ordered by operator and then hold start date. " +
						"With an operator, only that operator's. Use --height to read them at a past height.",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "operator", Optional: true}},
				},
			},
		},
		Tx: &autocliv1.ServiceCommandDescriptor{
			Service: nanorewardsv1.Msg_ServiceDesc.ServiceName,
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
			},
		},
	}
}
