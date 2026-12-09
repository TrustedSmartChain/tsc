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
// the EVM keeper's SetAccount, creating an ordinary account where none is
// stored).
//
// A credit of value is refused whether or not an account is stored: the
// EVM keeper refuses to credit a module account, and the bank refuses to
// send to the blocked module address. A zero-value credit (a SELFDESTRUCT
// with no balance naming the address as beneficiary, say) is not: with no
// account stored, it stores an ordinary account there, one that would make
// claims and challenges fail; v4.3's ensureDistroModuleAccount rewrites it.
// With the module account stored (genesis and v4.3 now store it), it leaves
// the module account as it is.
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
		require.NoError(t, credit(env, ctx, 0))
		acc := env.app.AccountKeeper.GetAccount(ctx, maddr)
		require.NotNil(t, acc)
		_, isModule := acc.(sdk.ModuleAccountI)
		require.False(t, isModule, "the credit stored an ordinary account: %T", acc)

		require.NoError(t, env.app.ensureDistroModuleAccount(ctx))
		macc := requireModuleAccount(t, env, ctx)
		require.Equal(t, acc.GetAccountNumber(), macc.GetAccountNumber())
		require.True(t, macc.HasPermission(authtypes.Minter))
	})
}
