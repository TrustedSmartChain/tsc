package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/types/module"

	"github.com/nodelabs-sdk/nodelabs/x/distro"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// The distro module reports consensus version 3 everywhere: its own version
// 1 plus distroConsensusVersionOffset, above the removed module's 2 on
// mainnet. The module manager, the basic manager (distroModuleBasic, which
// `tscd init` and the CLI use) and the version map a fresh chain's InitChain
// stores all agree.
func TestDistroConsensusVersion(t *testing.T) {
	require.Equal(t, uint64(1), uint64(distro.ConsensusVersion), "the module's own version")
	require.Equal(t, distro.ConsensusVersionOffset(2), distroConsensusVersionOffset)

	chainApp := Setup(t, gaslessTestChainID, 9001)
	require.Equal(t, uint64(3), chainApp.ModuleManager.GetVersionMap()[distrotypes.ModuleName], "module manager")

	basic, ok := chainApp.BasicModuleManager[distrotypes.ModuleName].(module.HasConsensusVersion)
	require.True(t, ok, "the basic manager's distro module reports a consensus version")
	require.Equal(t, uint64(3), basic.ConsensusVersion(), "basic manager")

	ctx := chainApp.NewContext(false)
	vm, err := chainApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(3), vm[distrotypes.ModuleName], "the version map a fresh chain stores")
}
