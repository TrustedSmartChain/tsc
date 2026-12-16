package app

import (
	"fmt"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/tracing"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/cosmos/evm/x/vm/statedb"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// An EVM credit to the distro module address, made with the EVM module's
// StateDB as a transaction's execution makes it (the sender's balance down,
// the recipient's up, then Commit, which writes each touched address with
// the EVM keeper's SetAccount).
//
// A credit of value is refused whether or not an account is stored. A
// zero-value credit (a SELFDESTRUCT with no balance naming the address as
// beneficiary, say) with no account stored is also refused since
// cosmos/evm v0.6.6 (GHSA-m8j9-7x4m-73vw), whose SetAccount refuses any
// address reserved for a module; before it, such a credit stored an
// ordinary account at the address. Such an account can still exist on a
// chain that ran the older EVM before the upgrade, which is why v4.3's
// ensureDistroModuleAccount still rewrites one. With the module account
// stored (genesis and v4.3 store it), a zero-value credit leaves it as it is.
func TestEVMCreditToDistroModuleAddress(t *testing.T) {
	maddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	credit := func(env *gaslessEnv, ctx sdk.Context, amount uint64) error {
		db := statedb.New(ctx, env.app.EVMKeeper, statedb.NewEmptyTxConfig())
		v := uint256.NewInt(amount)
		db.SubBalance(common.BytesToAddress(env.operator), v, tracing.BalanceChangeTransfer)
		db.AddBalance(common.BytesToAddress(maddr), v, tracing.BalanceChangeTransfer)
		return db.Commit()
	}
	requireModuleAccount := func(t *testing.T, env *gaslessEnv, ctx sdk.Context) sdk.ModuleAccountI {
		t.Helper()
		acc := env.app.AccountKeeper.GetAccount(ctx, maddr)
		macc, ok := acc.(sdk.ModuleAccountI)
		require.True(t, ok, "%T", acc)
		require.Equal(t, distrotypes.ModuleName, macc.GetName())
		return macc
	}

	for _, amount := range []uint64{0, 1} {
		t.Run(fmt.Sprintf("module account stored, value %d", amount), func(t *testing.T) {
			env := setupGaslessEnv(t)
			ctx := env.ctx
			requireModuleAccount(t, env, ctx)
			err := credit(env, ctx, amount)
			if amount > 0 {
				require.ErrorContains(t, err, "is not allowed to receive funds")
			} else {
				require.NoError(t, err)
			}
			requireModuleAccount(t, env, ctx)
			require.True(t, env.app.BankKeeper.GetAllBalances(ctx, maddr).IsZero())
		})
	}

	t.Run("no account stored, value 1", func(t *testing.T) {
		env := setupGaslessEnv(t)
		ctx := env.ctx
		env.app.AccountKeeper.RemoveAccount(ctx, env.app.AccountKeeper.GetAccount(ctx, maddr))
		require.ErrorContains(t, credit(env, ctx, 1), "is not allowed to receive funds")
		require.Nil(t, env.app.AccountKeeper.GetAccount(ctx, maddr))
	})

	t.Run("no account stored, value 0", func(t *testing.T) {
		env := setupGaslessEnv(t)
		ctx := env.ctx
		env.app.AccountKeeper.RemoveAccount(ctx, env.app.AccountKeeper.GetAccount(ctx, maddr))
		require.ErrorContains(t, credit(env, ctx, 0), "is not allowed to receive funds")
		require.Nil(t, env.app.AccountKeeper.GetAccount(ctx, maddr))
	})
}
