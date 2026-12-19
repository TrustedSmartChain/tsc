package app

// Full-app tests for x/lockup's lock check in the staking hooks: slashing in
// a block's BeginBlock, the once-only redelegation exemption, and the paths
// (authz, the EVM staking precompile) that never get the exemption. Txs are
// signed, encoded and delivered in real blocks through FinalizeBlock, so the
// ante chain (with the redelegation marker) and baseapp's tx context run as
// they do on a node.

import (
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	stakingprecompile "github.com/cosmos/evm/precompiles/staking"
	evmtypes "github.com/cosmos/evm/x/vm/types"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/authz"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	lockupkeeper "github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
	lockuptypes "github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

const lockupTestChainID = "chain-test"

var lockupTestBlockTime = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// lockupTestUnlockDate is a date the test locks run to: after every block
// the tests make, and within MsgLock's two-year limit.
const lockupTestUnlockDate = "2027-06-01"

func tsc(n int64) math.Int { return math.NewIntWithDecimal(n, 18) }

type lockupEnv struct {
	t   *testing.T
	app *ChainApp
	ctx sdk.Context

	baseFee math.LegacyDec

	// valA is created by the env (and is the one the slashing test
	// slashes); valB is the genesis validator.
	valA, valB   sdk.ValAddress
	valAConsAddr sdk.ConsAddress
	// opPriv is A's operator key.
	opPriv cryptotypes.PrivKey
	// proposer is the blocks' proposer (A unless a test changes it).
	proposer sdk.ConsAddress

	delPriv cryptotypes.PrivKey
	del     sdk.AccAddress
}

// setupLockupEnv builds the app with one genesis validator (B), creates a
// second validator (A), and funds a delegator with 1000 TSC.
func setupLockupEnv(t *testing.T) *lockupEnv {
	t.Helper()

	chainApp := Setup(t, lockupTestChainID, 9001)
	_, err := chainApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: chainApp.LastBlockHeight() + 1,
		Time:   lockupTestBlockTime.Add(-time.Minute),
	})
	require.NoError(t, err)
	_, err = chainApp.Commit()
	require.NoError(t, err)

	env := &lockupEnv{
		t:       t,
		app:     chainApp,
		baseFee: math.LegacyNewDec(1_000_000_000),
		ctx: chainApp.NewUncachedContext(false, cmtproto.Header{
			Height: chainApp.LastBlockHeight() + 1, ChainID: lockupTestChainID, Time: lockupTestBlockTime,
		}),
	}

	fmParams := chainApp.FeeMarketKeeper.GetParams(env.ctx)
	fmParams.NoBaseFee = false
	fmParams.BaseFee = env.baseFee
	fmParams.MinGasPrice = env.baseFee
	require.NoError(t, chainApp.FeeMarketKeeper.SetParams(env.ctx, fmParams))

	// B is the genesis validator. A is created here, so it has the signing
	// info and public key the slashing module keeps for every validator a
	// chain bonds (the test genesis gives its validator neither); it bonds at
	// the end of the next block.
	vals, err := chainApp.StakingKeeper.GetAllValidators(env.ctx)
	require.NoError(t, err)
	require.Len(t, vals, 1)
	env.valB, err = sdk.ValAddressFromBech32(vals[0].OperatorAddress)
	require.NoError(t, err)

	opPriv := secp256k1.GenPrivKey()
	op := sdk.AccAddress(opPriv.PubKey().Address())
	env.fund(op, tsc(1000))
	env.valA = sdk.ValAddress(op)
	consPub := ed25519.GenPrivKey().PubKey()
	env.valAConsAddr = sdk.ConsAddress(consPub.Address())
	env.opPriv = opPriv
	env.proposer = env.valAConsAddr
	createA, err := stakingtypes.NewMsgCreateValidator(
		env.valA.String(), consPub,
		sdk.NewCoin(env.bondDenom(), tsc(500)),
		stakingtypes.NewDescription("a", "", "", "", ""),
		stakingtypes.NewCommissionRates(math.LegacyNewDecWithPrec(1, 1), math.LegacyNewDecWithPrec(2, 1), math.LegacyNewDecWithPrec(1, 2)),
		tsc(500),
	)
	require.NoError(t, err)
	_, err = stakingkeeper.NewMsgServerImpl(chainApp.StakingKeeper).CreateValidator(env.ctx, createA)
	require.NoError(t, err)

	env.delPriv = secp256k1.GenPrivKey()
	env.del = sdk.AccAddress(env.delPriv.PubKey().Address())
	env.fund(env.del, tsc(1000))

	return env
}

func (env *lockupEnv) bondDenom() string {
	d, err := env.app.StakingKeeper.BondDenom(env.ctx)
	require.NoError(env.t, err)
	return d
}

func (env *lockupEnv) fund(addr sdk.AccAddress, amt math.Int) {
	env.t.Helper()
	// The bond denom of the test genesis is not the fee denom: fund both.
	coins := sdk.NewCoins(sdk.NewCoin(BaseDenom, amt), sdk.NewCoin(env.bondDenom(), amt))
	require.NoError(env.t, env.app.BankKeeper.MintCoins(env.ctx, distrotypes.ModuleName, coins))
	require.NoError(env.t, env.app.BankKeeper.SendCoinsFromModuleToAccount(env.ctx, distrotypes.ModuleName, addr, coins))
}

// delegateAndLock delegates amounts to validators (directly, outside a tx)
// and locks lock until lockupTestUnlockDate through the lockup msg server.
func (env *lockupEnv) delegateAndLock(lock math.Int, delegations map[string]math.Int) {
	env.t.Helper()
	sms := stakingkeeper.NewMsgServerImpl(env.app.StakingKeeper)
	for val, amt := range delegations {
		_, err := sms.Delegate(env.ctx, stakingtypes.NewMsgDelegate(env.del.String(), val, sdk.NewCoin(env.bondDenom(), amt)))
		require.NoError(env.t, err)
	}
	if lock.IsPositive() {
		_, err := lockupkeeper.NewMsgServerImpl(env.app.LockupKeeper).Lock(env.ctx, &lockuptypes.MsgLock{
			Address: env.del.String(), UnlockDate: lockupTestUnlockDate, Amount: sdk.NewCoin(env.bondDenom(), lock),
		})
		require.NoError(env.t, err)
	}
}

// signedTx builds, signs and encodes a paid SIGN_MODE_DIRECT tx from priv.
func (env *lockupEnv) signedTx(priv cryptotypes.PrivKey, msgs ...sdk.Msg) []byte {
	env.t.Helper()
	const gas = 2_000_000
	txConfig := env.app.TxConfig()
	b := txConfig.NewTxBuilder()
	require.NoError(env.t, b.SetMsgs(msgs...))
	b.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(gas).TruncateInt())))
	b.SetGasLimit(gas)

	addr := sdk.AccAddress(priv.PubKey().Address())
	acc := env.app.AccountKeeper.GetAccount(env.ctx, addr)
	require.NotNil(env.t, acc)
	require.NoError(env.t, b.SetSignatures(signingtypes.SignatureV2{
		PubKey:   priv.PubKey(),
		Data:     &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT},
		Sequence: acc.GetSequence(),
	}))
	sig, err := clienttx.SignWithPrivKey(env.ctx, signingtypes.SignMode_SIGN_MODE_DIRECT,
		authsigning.SignerData{
			ChainID: lockupTestChainID, AccountNumber: acc.GetAccountNumber(), Sequence: acc.GetSequence(),
			PubKey: priv.PubKey(), Address: addr.String(),
		}, b, priv, txConfig, acc.GetSequence())
	require.NoError(env.t, err)
	require.NoError(env.t, b.SetSignatures(sig))
	bz, err := txConfig.TxEncoder()(b.GetTx())
	require.NoError(env.t, err)
	return bz
}

// finalize delivers a block at env.ctx's height and time with txs and
// misbehavior, and returns FinalizeBlock's response and error. On success it
// commits and moves env.ctx to the next height, a minute later.
func (env *lockupEnv) finalize(misbehavior []abci.Misbehavior, txs ...[]byte) (*abci.ResponseFinalizeBlock, error) {
	env.t.Helper()
	h, tm := env.ctx.BlockHeight(), env.ctx.BlockTime()
	res, err := env.app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: h, Time: tm, Txs: txs, Misbehavior: misbehavior,
		// The EVM reads the block's proposer as its coinbase.
		ProposerAddress: env.proposer,
	})
	if err != nil {
		return res, err
	}
	_, err = env.app.Commit()
	require.NoError(env.t, err)
	env.ctx = env.app.NewUncachedContext(false, cmtproto.Header{Height: h + 1, ChainID: lockupTestChainID, Time: tm.Add(time.Minute)})
	env.requireNoNotes()
	return res, nil
}

// requireNoNotes checks that the committed lockup store holds no note of a
// delegation's shares: the staking hooks write one and delete it within one
// staking change.
func (env *lockupEnv) requireNoNotes() {
	env.t.Helper()
	store := env.ctx.KVStore(env.app.GetKey(lockuptypes.StoreKey))
	iter := storetypes.KVStorePrefixIterator(store, lockuptypes.SharesBeforeKey)
	defer iter.Close()
	if iter.Valid() {
		require.Failf(env.t, "a note was committed", "a note of a delegation's shares is in committed state: %X", iter.Key())
	}
}

// deliver runs txs in a block that must not fail, and returns each tx's result.
func (env *lockupEnv) deliver(txs ...[]byte) []*abci.ExecTxResult {
	env.t.Helper()
	res, err := env.finalize(nil, txs...)
	require.NoError(env.t, err)
	return res.TxResults
}

func (env *lockupEnv) delegation(val sdk.ValAddress) math.Int {
	env.t.Helper()
	d, err := env.app.StakingKeeper.GetDelegation(env.ctx, env.del, val)
	if err != nil {
		return math.ZeroInt()
	}
	v, err := env.app.StakingKeeper.GetValidator(env.ctx, val)
	require.NoError(env.t, err)
	return v.TokensFromShares(d.Shares).TruncateInt()
}

func (env *lockupEnv) locked() math.Int {
	env.t.Helper()
	l, err := env.app.LockupKeeper.GetLockedAmountByAddress(env.ctx, env.del)
	require.NoError(env.t, err)
	return *l
}

func (env *lockupEnv) redelegate(src, dst sdk.ValAddress, amt math.Int) sdk.Msg {
	return stakingtypes.NewMsgBeginRedelegate(env.del.String(), src.String(), dst.String(), sdk.NewCoin(env.bondDenom(), amt))
}

func (env *lockupEnv) undelegate(val sdk.ValAddress, amt math.Int) sdk.Msg {
	return stakingtypes.NewMsgUndelegate(env.del.String(), val.String(), sdk.NewCoin(env.bondDenom(), amt))
}

// TestLockupSlashAfterRedelegationDoesNotHaltChain: an account whose lock
// equals its delegation redelegates from A to B (a top-level
// MsgBeginRedelegate), then A is slashed for a double sign at a height before
// the redelegation. The slash reaches the redelegation (SlashRedelegation
// unbonds from the delegation at B) in the evidence module's BeginBlock. The
// lockup hooks must not refuse it: a refusal there fails FinalizeBlock and
// halts the chain. The slash is applied, the delegation shrinks, the lock is
// unchanged, and the difference stays frozen in the bank balance.
func TestLockupSlashAfterRedelegationDoesNotHaltChain(t *testing.T) {
	env := setupLockupEnv(t)
	env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
	env.deliver() // commit the setup

	// The infraction: a double sign by A at this height, before the redelegation.
	infractionHeight, infractionTime := env.ctx.BlockHeight(), env.ctx.BlockTime()
	env.deliver()
	env.deliver()

	res := env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, tsc(100))))
	require.Equal(t, uint32(0), res[0].Code, res[0].Log)
	require.True(t, env.delegation(env.valA).IsZero())
	require.Equal(t, tsc(100), env.delegation(env.valB))
	require.Equal(t, tsc(100), env.locked())

	valA, err := env.app.StakingKeeper.GetValidator(env.ctx, env.valA)
	require.NoError(t, err)
	powerA := valA.ConsensusPower(env.app.StakingKeeper.PowerReduction(env.ctx))
	bondDenom := env.bondDenom()
	balanceBefore := env.app.BankKeeper.GetBalance(env.ctx, env.del, bondDenom).Amount

	// The evidence arrives in a later block, in BeginBlock.
	_, err = env.finalize([]abci.Misbehavior{{
		Type:             abci.MisbehaviorType_DUPLICATE_VOTE,
		Validator:        abci.Validator{Address: env.valAConsAddr, Power: powerA},
		Height:           infractionHeight,
		Time:             infractionTime,
		TotalVotingPower: powerA,
	}})
	require.NoError(t, err, "the slash must not fail the block")

	// Slashed: A is tombstoned, the delegation at B lost the double-sign
	// fraction, and the lock is unchanged.
	require.True(t, env.app.SlashingKeeper.IsTombstoned(env.ctx, env.valAConsAddr))
	fraction, err := env.app.SlashingKeeper.SlashFractionDoubleSign(env.ctx)
	require.NoError(t, err)
	delegated := env.delegation(env.valB)
	want := tsc(100).Sub(fraction.MulInt(tsc(100)).TruncateInt())
	require.True(t, delegated.Sub(want).Abs().LTE(math.OneInt()), "delegation at B: got %s, want about %s", delegated, want)
	require.True(t, delegated.LT(tsc(100)))
	require.Equal(t, tsc(100), env.locked(), "the lock is not trimmed")

	// The send restriction keeps the difference (locks above delegations)
	// frozen in the bank balance: everything above it can be sent, one more
	// aTSC cannot.
	balance := env.app.BankKeeper.GetBalance(env.ctx, env.del, bondDenom).Amount
	require.Equal(t, balanceBefore, balance)
	totalDelegated, err := env.app.LockupKeeper.GetTotalDelegatedAmount(env.ctx, env.del)
	require.NoError(t, err)
	frozen := env.locked().Sub(*totalDelegated)
	require.True(t, frozen.IsPositive())
	other := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	cache, _ := env.ctx.CacheContext()
	err = env.app.BankKeeper.SendCoins(cache, env.del, other, sdk.NewCoins(sdk.NewCoin(bondDenom, balance.Sub(frozen).AddRaw(1))))
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "insufficient unlocked balance"), err.Error())
	require.NoError(t, env.app.BankKeeper.SendCoins(env.ctx, env.del, other, sdk.NewCoins(sdk.NewCoin(bondDenom, balance.Sub(frozen)))))
	require.Equal(t, frozen, env.app.BankKeeper.GetBalance(env.ctx, env.del, bondDenom).Amount)
	require.Equal(t, tsc(100), env.locked())
}

// lockupTxFailed asserts that a delivered tx failed with the lockup error.
func lockupTxFailed(t *testing.T, res *abci.ExecTxResult) {
	t.Helper()
	require.NotEqual(t, uint32(0), res.Code, "the tx must fail")
	require.Contains(t, res.Log, lockuptypes.ErrInsufficientDelegations.Error())
}

// TestLockupRedelegationExemptionUsedOnce: each top-level MsgBeginRedelegate
// exempts one source-side reduction of its (delegator, source validator)
// delegation; a second reduction of the same delegation in the same tx is
// checked, and the tx is refused whenever it would leave delegations below
// active locks.
func TestLockupRedelegationExemptionUsedOnce(t *testing.T) {
	type state struct{ a, b, locked math.Int }
	snapshot := func(env *lockupEnv) state {
		return state{env.delegation(env.valA), env.delegation(env.valB), env.locked()}
	}
	noUnbonding := func(env *lockupEnv) {
		t.Helper()
		ubds, err := env.app.StakingKeeper.GetUnbondingDelegations(env.ctx, env.del, 10)
		require.NoError(t, err)
		require.Empty(t, ubds)
	}

	t.Run("redelegation alone of fully locked stake works", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		res := env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, tsc(100))))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		require.Equal(t, state{math.ZeroInt(), tsc(100), tsc(100)}, snapshot(env))
	})

	t.Run("partial redelegation of fully locked stake works", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		res := env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, tsc(40))))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		require.Equal(t, state{tsc(60), tsc(40), tsc(100)}, snapshot(env))
	})

	for _, tc := range []struct {
		name  string
		msgs  func(env *lockupEnv) []sdk.Msg
		after func(env *lockupEnv) state
	}{
		{
			name: "[redelegate A to B, undelegate A] below locks fails",
			msgs: func(env *lockupEnv) []sdk.Msg {
				return []sdk.Msg{env.redelegate(env.valA, env.valB, tsc(60)), env.undelegate(env.valA, tsc(40))}
			},
		},
		{
			name: "[undelegate A, redelegate A to B] below locks fails",
			msgs: func(env *lockupEnv) []sdk.Msg {
				return []sdk.Msg{env.undelegate(env.valA, tsc(40)), env.redelegate(env.valA, env.valB, tsc(60))}
			},
		},
		{
			name: "[redelegate A to B, undelegate A] of everything fails",
			msgs: func(env *lockupEnv) []sdk.Msg {
				return []sdk.Msg{env.redelegate(env.valA, env.valB, tsc(50)), env.undelegate(env.valA, tsc(50))}
			},
		},
	} {
		t.Run(tc.name+" and changes nothing", func(t *testing.T) {
			env := setupLockupEnv(t)
			env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
			env.deliver()
			before := snapshot(env)
			res := env.deliver(env.signedTx(env.delPriv, tc.msgs(env)...))
			lockupTxFailed(t, res[0])
			require.Equal(t, before, snapshot(env))
			noUnbonding(env)
		})
	}

	t.Run("two redelegations from the same validator in one tx both work", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		res := env.deliver(env.signedTx(env.delPriv,
			env.redelegate(env.valA, env.valB, tsc(30)),
			env.redelegate(env.valA, env.valB, tsc(70)),
		))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		require.Equal(t, state{math.ZeroInt(), tsc(100), tsc(100)}, snapshot(env))
	})

	// Only a reduction uses an exemption up: a delegation to A earlier in the
	// tx (an increase of the same delegation) does not, so the redelegation
	// of all of it, locked stake included, still gets its exemption.
	t.Run("[delegate to A, redelegate all of A to B] works", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		res := env.deliver(env.signedTx(env.delPriv,
			stakingtypes.NewMsgDelegate(env.del.String(), env.valA.String(), sdk.NewCoin(env.bondDenom(), tsc(10))),
			env.redelegate(env.valA, env.valB, tsc(110)),
		))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		require.Equal(t, state{math.ZeroInt(), tsc(110), tsc(100)}, snapshot(env))
	})

	// Delegations stay at or above locks throughout: 100 at A, 30 locked.
	for _, tc := range []struct {
		name string
		msgs func(env *lockupEnv) []sdk.Msg
	}{
		{
			name: "[redelegate A to B, undelegate A] above locks passes",
			msgs: func(env *lockupEnv) []sdk.Msg {
				return []sdk.Msg{env.redelegate(env.valA, env.valB, tsc(50)), env.undelegate(env.valA, tsc(20))}
			},
		},
		{
			name: "[undelegate A, redelegate A to B] above locks passes",
			msgs: func(env *lockupEnv) []sdk.Msg {
				return []sdk.Msg{env.undelegate(env.valA, tsc(20)), env.redelegate(env.valA, env.valB, tsc(50))}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupLockupEnv(t)
			env.delegateAndLock(tsc(30), map[string]math.Int{env.valA.String(): tsc(100)})
			env.deliver()
			res := env.deliver(env.signedTx(env.delPriv, tc.msgs(env)...))
			require.Equal(t, uint32(0), res[0].Code, res[0].Log)
			require.Equal(t, state{tsc(30), tsc(50), tsc(30)}, snapshot(env))
		})
	}

	t.Run("[redelegate A to B, undelegate A] to exactly the locks passes", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(60), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		res := env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, tsc(60)), env.undelegate(env.valA, tsc(40))))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		require.Equal(t, state{math.ZeroInt(), tsc(60), tsc(60)}, snapshot(env))
	})

	// The exemption goes to the first source-side reduction of the pair,
	// whichever message makes it. With the undelegation first, it takes the
	// exemption and the redelegation of the locked rest is checked on its
	// source side, before its destination is delegated, and refused, though
	// the end state would cover the locks. The other order passes (above).
	t.Run("[undelegate A, redelegate the locked rest A to B] is refused", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(60), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		before := snapshot(env)
		res := env.deliver(env.signedTx(env.delPriv, env.undelegate(env.valA, tsc(40)), env.redelegate(env.valA, env.valB, tsc(60))))
		lockupTxFailed(t, res[0])
		require.Equal(t, before, snapshot(env))
		noUnbonding(env)
	})

	// The exemption belongs to the (delegator, source validator) pair: a
	// reduction at another validator does not use it up. The unlocked excess
	// sits at B, the locked stake at A. The undelegation from B comes first and
	// is checked (100 still delegated, 100 locked), and the redelegation of A's
	// locked stake still gets A's exemption.
	t.Run("[undelegate B, redelegate A to B] keeps A's exemption and works", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100), env.valB.String(): tsc(50)})
		env.deliver()
		res := env.deliver(env.signedTx(env.delPriv, env.undelegate(env.valB, tsc(50)), env.redelegate(env.valA, env.valB, tsc(100))))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		require.Equal(t, state{math.ZeroInt(), tsc(100), tsc(100)}, snapshot(env))
		ubds, err := env.app.StakingKeeper.GetUnbondingDelegations(env.ctx, env.del, 10)
		require.NoError(t, err)
		require.Len(t, ubds, 1)
		require.Equal(t, env.valB.String(), ubds[0].ValidatorAddress)
		require.Len(t, ubds[0].Entries, 1)
		require.Equal(t, tsc(50), ubds[0].Entries[0].Balance)
	})

	// The mirror: the undelegation from B goes below the locks, and A's
	// exemption does not cover it.
	t.Run("[undelegate B below locks, redelegate A to B] is refused", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(150), map[string]math.Int{env.valA.String(): tsc(100), env.valB.String(): tsc(50)})
		env.deliver()
		before := snapshot(env)
		res := env.deliver(env.signedTx(env.delPriv, env.undelegate(env.valB, tsc(10)), env.redelegate(env.valA, env.valB, tsc(100))))
		lockupTxFailed(t, res[0])
		require.Equal(t, before, snapshot(env))
		noUnbonding(env)
	})

	t.Run("undelegation of locked stake alone fails", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		res := env.deliver(env.signedTx(env.delPriv, env.undelegate(env.valA, tsc(1))))
		lockupTxFailed(t, res[0])
		noUnbonding(env)
	})
}

// TestLockupRedelegationThroughAuthzRefused pins a deliberate limit: only a
// top-level MsgBeginRedelegate gets the redelegation exemption, so
// redelegating locked stake inside authz MsgExec is refused. Unlocked stake
// redelegates through MsgExec as before.
func TestLockupRedelegationThroughAuthzRefused(t *testing.T) {
	env := setupLockupEnv(t)
	env.delegateAndLock(tsc(60), map[string]math.Int{env.valA.String(): tsc(100)})
	env.deliver()

	// The delegator executes for itself (no grant needed when granter and
	// grantee are the same account).
	exec := func(amt math.Int) sdk.Msg {
		m := authz.NewMsgExec(env.del, []sdk.Msg{env.redelegate(env.valA, env.valB, amt)})
		return &m
	}

	// 100 delegated to A, 60 locked: moving 41 would touch locked stake.
	res := env.deliver(env.signedTx(env.delPriv, exec(tsc(41))))
	lockupTxFailed(t, res[0])
	require.Equal(t, tsc(100), env.delegation(env.valA))
	require.True(t, env.delegation(env.valB).IsZero())

	res = env.deliver(env.signedTx(env.delPriv, exec(tsc(40))))
	require.Equal(t, uint32(0), res[0].Code, "unlocked stake: %s", res[0].Log)
	require.Equal(t, tsc(60), env.delegation(env.valA))
	require.Equal(t, tsc(40), env.delegation(env.valB))

	// The workaround: a top-level MsgBeginRedelegate.
	res = env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, tsc(60))))
	require.Equal(t, uint32(0), res[0].Code, res[0].Log)
	require.Equal(t, tsc(100), env.delegation(env.valB))
}

// TestLockupRedelegationThroughPrecompileRefused pins the same limit for the
// EVM staking precompile: a signed Ethereum tx that calls redelegate moves
// unlocked stake, and is refused for locked stake.
func TestLockupRedelegationThroughPrecompileRefused(t *testing.T) {
	env := setupLockupEnv(t)

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	env.del = sdk.AccAddress(from.Bytes())
	env.fund(env.del, tsc(1000))
	env.delegateAndLock(tsc(60), map[string]math.Int{env.valA.String(): tsc(100)})
	env.deliver()

	stakingAddr := common.HexToAddress(evmtypes.StakingPrecompileAddress)
	evmChainID := new(big.Int).SetUint64(9001)
	signer := ethtypes.LatestSignerForChainID(evmChainID)
	nonce := uint64(0)
	redelegate := func(amt math.Int) *abci.ExecTxResult {
		t.Helper()
		input, err := stakingprecompile.ABI.Pack(stakingprecompile.RedelegateMethod, from, env.valA.String(), env.valB.String(), amt.BigInt())
		require.NoError(t, err)
		gasPrice := env.baseFee.MulInt64(2).TruncateInt().BigInt()
		ethTx, err := ethtypes.SignTx(ethtypes.NewTx(&ethtypes.DynamicFeeTx{
			ChainID: evmChainID, Nonce: nonce, GasTipCap: gasPrice, GasFeeCap: gasPrice,
			Gas: 1_000_000, To: &stakingAddr, Data: input,
		}), signer, key)
		require.NoError(t, err)
		nonce++
		msg := &evmtypes.MsgEthereumTx{}
		require.NoError(t, msg.FromSignedEthereumTx(ethTx, signer))
		tx, err := msg.BuildTx(env.app.TxConfig().NewTxBuilder(), BaseDenom)
		require.NoError(t, err)
		bz, err := env.app.TxConfig().TxEncoder()(tx)
		require.NoError(t, err)
		return env.deliver(bz)[0]
	}

	// 100 delegated to A, 60 locked: moving 41 would touch locked stake.
	// A failed EVM call is a successful cosmos tx; the failure is in the
	// EVM response, with the precompile's error as the revert reason.
	evmFailure := func(res *abci.ExecTxResult) string {
		t.Helper()
		require.Equal(t, uint32(0), res.Code, res.Log)
		var data sdk.TxMsgData
		require.NoError(t, env.app.AppCodec().Unmarshal(res.Data, &data))
		require.Len(t, data.MsgResponses, 1)
		var rsp evmtypes.MsgEthereumTxResponse
		require.NoError(t, env.app.AppCodec().Unmarshal(data.MsgResponses[0].Value, &rsp))
		if rsp.VmError == "" {
			return ""
		}
		reason, err := abi.UnpackRevert(rsp.Ret)
		require.NoError(t, err)
		return rsp.VmError + ": " + reason
	}

	res := redelegate(tsc(41))
	failure := evmFailure(res)
	require.Contains(t, failure, lockuptypes.ErrInsufficientDelegations.Error())
	require.Equal(t, tsc(100), env.delegation(env.valA))
	require.True(t, env.delegation(env.valB).IsZero())

	res = redelegate(tsc(40))
	require.Empty(t, evmFailure(res))
	require.Equal(t, tsc(60), env.delegation(env.valA))
	require.Equal(t, tsc(40), env.delegation(env.valB))
}

// TestLockupGas logs the gas a delegation, an undelegation and a
// redelegation use, by a Cosmos tx (the tx's gas) and through the staking
// precompile (the EVM call's gas), for an account with active locks and for
// one with none, for comparing the cost of the lockup hooks across changes.
// Every tx must succeed.
func TestLockupGas(t *testing.T) {
	for _, locked := range []bool{true, false} {
		lock := math.ZeroInt()
		if locked {
			lock = tsc(100)
		}
		env := setupLockupEnv(t)
		env.delegateAndLock(lock, map[string]math.Int{env.valA.String(): tsc(150)})
		env.deliver()
		for _, c := range []struct {
			name string
			msg  sdk.Msg
		}{
			{"delegation", env.delegate(env.valA, tsc(10))},
			{"undelegation", env.undelegate(env.valA, tsc(10))},
			{"redelegation", env.redelegate(env.valA, env.valB, tsc(10))},
		} {
			res := env.deliver(env.signedTx(env.delPriv, c.msg))
			require.Equal(t, uint32(0), res[0].Code, res[0].Log)
			t.Logf("gas: cosmos tx %s, locked account %v: %d", c.name, locked, res[0].GasUsed)
		}

		env = setupLockupEnv(t)
		s := env.useEthDelegator()
		env.delegateAndLock(lock, map[string]math.Int{env.valA.String(): tsc(150)})
		env.deliver()
		for _, c := range []struct {
			name  string
			input []byte
		}{
			{"delegation", stakingInput(t, stakingprecompile.DelegateMethod, s.from, env.valA.String(), tsc(10).BigInt())},
			{"undelegation", stakingInput(t, stakingprecompile.UndelegateMethod, s.from, env.valA.String(), tsc(10).BigInt())},
			{"redelegation", stakingInput(t, stakingprecompile.RedelegateMethod, s.from, env.valA.String(), env.valB.String(), tsc(10).BigInt())},
		} {
			failure, used := env.evmOutcome(env.deliver(env.evmTxBytes(s, stakingPrecompile, c.input, 1_000_000))[0])
			require.Empty(t, failure)
			t.Logf("gas: precompile %s, locked account %v: %d", c.name, locked, used)
		}
	}
}
