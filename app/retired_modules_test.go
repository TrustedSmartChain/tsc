package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"

	storetypes "cosmossdk.io/store/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

// The binary must keep hashing the (empty) wasm store: the app hash commits
// to every mounted store, so dropping it would split this binary from the
// network.
func TestWasmStoreStaysMounted(t *testing.T) {
	chainApp := Setup(t, "wasm-mount-test", 9001)
	_, err := chainApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: chainApp.LastBlockHeight() + 1,
		Time:   time.Unix(1_790_000_000, 0).UTC(),
	})
	require.NoError(t, err)
	_, err = chainApp.Commit()
	require.NoError(t, err)

	require.NotNil(t, chainApp.GetKey(wasmStoreKey))
	type commitInfoGetter interface {
		GetCommitInfo(int64) (*storetypes.CommitInfo, error)
	}
	cms, ok := chainApp.CommitMultiStore().(commitInfoGetter)
	require.True(t, ok)
	info, err := cms.GetCommitInfo(chainApp.LastBlockHeight())
	require.NoError(t, err)
	var committed bool
	for _, si := range info.StoreInfos {
		if si.Name == wasmStoreKey {
			committed = true
		}
	}
	require.True(t, committed, "the wasm store is not in the commit")

	_, wired := chainApp.ModuleManager.Modules[wasmStoreKey]
	require.False(t, wired, "x/wasm must not be in the module manager")
}

// The wasm module account outlives the module, so it must stay blocked.
func TestRetiredWasmAccountStaysBlocked(t *testing.T) {
	_, inPerms := GetMaccPerms()[wasmStoreKey]
	require.False(t, inPerms)
	require.True(t, BlockedAddresses()[authtypes.NewModuleAddress(wasmStoreKey).String()])
}

// x/mint is gone: no module, no store, no permissions, and its module account
// stays blocked.
func TestMintIsRemoved(t *testing.T) {
	const mintStoreKey = "mint"
	chainApp := Setup(t, "mint-removed-test", 9001)

	_, wired := chainApp.ModuleManager.Modules[mintStoreKey]
	require.False(t, wired, "x/mint must not be in the module manager")
	require.Nil(t, chainApp.GetKey(mintStoreKey), "the mint store must not be mounted")
	_, inPerms := GetMaccPerms()[mintStoreKey]
	require.False(t, inPerms)
	require.True(t, BlockedAddresses()[authtypes.NewModuleAddress(mintStoreKey).String()])
}
