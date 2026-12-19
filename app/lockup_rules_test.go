package app

// Full-app tests for the lockup rules: after a slash an account below its
// locks can still add and move stake but not take any out (Cosmos txs, authz,
// the EVM staking precompile); EVM queries (eth_estimateGas, eth_call) see
// the lock check; governance proposal messages are checked; expired locks
// are pruned at the end of the block. Txs are delivered in real blocks, and
// every block's committed lockup store is checked to hold no note of a
// delegation's shares (see requireNoNotes).

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	stakingprecompile "github.com/cosmos/evm/precompiles/staking"
	evmtypes "github.com/cosmos/evm/x/vm/types"

	abci "github.com/cometbft/cometbft/abci/types"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	lockupkeeper "github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
	lockuptypes "github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// evmSender signs Ethereum txs for one key.
type evmSender struct {
	key   *ecdsa.PrivateKey
	from  common.Address
	nonce uint64
}

// useEthDelegator makes env.del the account of a new Ethereum key, funded
// with 1000 TSC, and returns its sender.
func (env *lockupEnv) useEthDelegator() *evmSender {
	env.t.Helper()
	key, err := crypto.GenerateKey()
	require.NoError(env.t, err)
	s := &evmSender{key: key, from: crypto.PubkeyToAddress(key.PublicKey)}
	env.del = sdk.AccAddress(s.from.Bytes())
	env.fund(env.del, tsc(1000))
	return s
}

var (
	lockupTestEVMChainID = new(big.Int).SetUint64(9001)
	stakingPrecompile    = common.HexToAddress(evmtypes.StakingPrecompileAddress)
)

// evmTxBytes signs and encodes an Ethereum tx calling to with input.
func (env *lockupEnv) evmTxBytes(s *evmSender, to common.Address, input []byte, gas uint64) []byte {
	env.t.Helper()
	signer := ethtypes.LatestSignerForChainID(lockupTestEVMChainID)
	gasPrice := env.baseFee.MulInt64(2).TruncateInt().BigInt()
	ethTx, err := ethtypes.SignTx(ethtypes.NewTx(&ethtypes.DynamicFeeTx{
		ChainID: lockupTestEVMChainID, Nonce: s.nonce, GasTipCap: gasPrice, GasFeeCap: gasPrice,
		Gas: gas, To: &to, Data: input,
	}), signer, s.key)
	require.NoError(env.t, err)
	s.nonce++
	msg := &evmtypes.MsgEthereumTx{}
	require.NoError(env.t, msg.FromSignedEthereumTx(ethTx, signer))
	tx, err := msg.BuildTx(env.app.TxConfig().NewTxBuilder(), BaseDenom)
	require.NoError(env.t, err)
	bz, err := env.app.TxConfig().TxEncoder()(tx)
	require.NoError(env.t, err)
	return bz
}

// evmOutcome returns a delivered Ethereum tx's EVM error with its revert
// reason ("" when the call succeeded) and the most gas the call used (before
// the minimum the chain charges against the limit). A failed EVM call is a
// successful cosmos tx.
func (env *lockupEnv) evmOutcome(res *abci.ExecTxResult) (string, uint64) {
	env.t.Helper()
	require.Equal(env.t, uint32(0), res.Code, res.Log)
	var data sdk.TxMsgData
	require.NoError(env.t, env.app.AppCodec().Unmarshal(res.Data, &data))
	require.Len(env.t, data.MsgResponses, 1)
	var rsp evmtypes.MsgEthereumTxResponse
	require.NoError(env.t, env.app.AppCodec().Unmarshal(data.MsgResponses[0].Value, &rsp))
	if rsp.VmError == "" {
		return "", rsp.MaxUsedGas
	}
	reason, err := abi.UnpackRevert(rsp.Ret)
	if err != nil {
		return rsp.VmError, rsp.MaxUsedGas
	}
	return rsp.VmError + ": " + reason, rsp.MaxUsedGas
}

func stakingInput(t *testing.T, method string, args ...interface{}) []byte {
	t.Helper()
	input, err := stakingprecompile.ABI.Pack(method, args...)
	require.NoError(t, err)
	return input
}

// slashA has A double-sign at the current height and the evidence arrive two
// blocks later, in BeginBlock: A is slashed, jailed and tombstoned, and every
// delegation to it loses the double-sign fraction. It returns the fraction.
func (env *lockupEnv) slashA() math.LegacyDec {
	env.t.Helper()
	infractionHeight, infractionTime := env.ctx.BlockHeight(), env.ctx.BlockTime()
	env.deliver()
	env.deliver()
	valA, err := env.app.StakingKeeper.GetValidator(env.ctx, env.valA)
	require.NoError(env.t, err)
	powerA := valA.ConsensusPower(env.app.StakingKeeper.PowerReduction(env.ctx))
	_, err = env.finalize([]abci.Misbehavior{{
		Type:             abci.MisbehaviorType_DUPLICATE_VOTE,
		Validator:        abci.Validator{Address: env.valAConsAddr, Power: powerA},
		Height:           infractionHeight,
		Time:             infractionTime,
		TotalVotingPower: powerA,
	}})
	require.NoError(env.t, err, "the slash must not fail the block")
	require.True(env.t, env.app.SlashingKeeper.IsTombstoned(env.ctx, env.valAConsAddr))
	fraction, err := env.app.SlashingKeeper.SlashFractionDoubleSign(env.ctx)
	require.NoError(env.t, err)
	return fraction
}

func (env *lockupEnv) totalDelegated() math.Int {
	env.t.Helper()
	total, err := env.app.LockupKeeper.GetTotalDelegatedAmount(env.ctx, env.del)
	require.NoError(env.t, err)
	return *total
}

func (env *lockupEnv) delegate(val sdk.ValAddress, amt math.Int) sdk.Msg {
	return stakingtypes.NewMsgDelegate(env.del.String(), val.String(), sdk.NewCoin(env.bondDenom(), amt))
}

// TestLockupBelowLocksAfterSlash: a slash leaves the account's locks above
// its delegations (100 locked, 95 delegated). It can still delegate, move
// its stake away from the slashed validator and cancel an unbonding, by a
// Cosmos tx, through authz MsgExec and through the staking precompile; it
// still cannot take any stake out.
func TestLockupBelowLocksAfterSlash(t *testing.T) {
	type state struct{ a, b, locked math.Int }
	setup := func(t *testing.T, eth bool) (*lockupEnv, *evmSender) {
		env := setupLockupEnv(t)
		var s *evmSender
		if eth {
			s = env.useEthDelegator()
		}
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
		env.deliver()
		fraction := env.slashA()
		want := tsc(100).Sub(fraction.MulInt(tsc(100)).TruncateInt())
		require.True(t, env.delegation(env.valA).Sub(want).Abs().LTE(math.OneInt()))
		require.True(t, env.totalDelegated().LT(env.locked()), "the slash left the locks above the delegations")
		return env, s
	}
	snapshot := func(env *lockupEnv) state {
		return state{env.delegation(env.valA), env.delegation(env.valB), env.locked()}
	}
	ok := func(t *testing.T, res *abci.ExecTxResult) {
		t.Helper()
		require.Equal(t, uint32(0), res.Code, res.Log)
	}

	t.Run("a small delegation works", func(t *testing.T) {
		env, _ := setup(t, false)
		before := env.totalDelegated()
		ok(t, env.deliver(env.signedTx(env.delPriv, env.delegate(env.valB, tsc(1))))[0])
		require.Equal(t, before.Add(tsc(1)), env.totalDelegated())
		require.Equal(t, tsc(100), env.locked())
	})

	t.Run("a redelegation away from the slashed validator works", func(t *testing.T) {
		env, _ := setup(t, false)
		before := env.totalDelegated()
		all := env.delegation(env.valA)
		ok(t, env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, all)))[0])
		require.True(t, env.delegation(env.valA).IsZero())
		after := env.totalDelegated()
		require.True(t, before.Sub(after).Abs().LTE(math.NewInt(lockupRoundingBound)), "total %s -> %s", before, after)
		require.Equal(t, tsc(100), env.locked())
	})

	t.Run("an undelegation of 1 aTSC is refused", func(t *testing.T) {
		env, _ := setup(t, false)
		before := snapshot(env)
		lockupTxFailed(t, env.deliver(env.signedTx(env.delPriv, env.undelegate(env.valA, math.OneInt())))[0])
		require.Equal(t, before, snapshot(env))
	})

	t.Run("[redelegate A to B, undelegate] is refused", func(t *testing.T) {
		env, _ := setup(t, false)
		before := snapshot(env)
		lockupTxFailed(t, env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, tsc(50)), env.undelegate(env.valA, math.OneInt())))[0])
		require.Equal(t, before, snapshot(env))
		lockupTxFailed(t, env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, tsc(50)), env.undelegate(env.valB, math.OneInt())))[0])
		require.Equal(t, before, snapshot(env))
	})

	t.Run("[undelegate, redelegate A to B] is refused", func(t *testing.T) {
		env, _ := setup(t, false)
		before := snapshot(env)
		lockupTxFailed(t, env.deliver(env.signedTx(env.delPriv, env.undelegate(env.valA, math.OneInt()), env.redelegate(env.valA, env.valB, tsc(50))))[0])
		require.Equal(t, before, snapshot(env))
	})

	t.Run("a cancelled unbonding works", func(t *testing.T) {
		env := setupLockupEnv(t)
		env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100), env.valB.String(): tsc(10)})
		env.deliver()
		ok(t, env.deliver(env.signedTx(env.delPriv, env.undelegate(env.valB, tsc(10))))[0])
		env.slashA()
		require.True(t, env.totalDelegated().LT(tsc(100)))
		ubd, err := env.app.StakingKeeper.GetUnbondingDelegation(env.ctx, env.del, env.valB)
		require.NoError(t, err)
		require.Len(t, ubd.Entries, 1)
		before := env.totalDelegated()
		cancel := stakingtypes.NewMsgCancelUnbondingDelegation(env.del.String(), env.valB.String(), ubd.Entries[0].CreationHeight, sdk.NewCoin(env.bondDenom(), tsc(2)))
		ok(t, env.deliver(env.signedTx(env.delPriv, cancel))[0])
		require.Equal(t, before.Add(tsc(2)), env.totalDelegated())
		require.Equal(t, tsc(2), env.delegation(env.valB))
	})

	t.Run("through authz MsgExec a delegation works and a reduction is refused", func(t *testing.T) {
		env, _ := setup(t, false)
		exec := func(m sdk.Msg) sdk.Msg {
			e := authz.NewMsgExec(env.del, []sdk.Msg{m})
			return &e
		}
		ok(t, env.deliver(env.signedTx(env.delPriv, exec(env.delegate(env.valB, tsc(1)))))[0])
		require.Equal(t, tsc(1), env.delegation(env.valB))
		before := snapshot(env)
		lockupTxFailed(t, env.deliver(env.signedTx(env.delPriv, exec(env.undelegate(env.valB, math.OneInt()))))[0])
		lockupTxFailed(t, env.deliver(env.signedTx(env.delPriv, exec(env.redelegate(env.valA, env.valB, tsc(10)))))[0])
		require.Equal(t, before, snapshot(env))
	})

	t.Run("through the staking precompile a delegation works and a reduction is refused", func(t *testing.T) {
		env, s := setup(t, true)
		failure, _ := env.evmOutcome(env.deliver(env.evmTxBytes(s, stakingPrecompile,
			stakingInput(t, stakingprecompile.DelegateMethod, s.from, env.valB.String(), tsc(1).BigInt()), 1_000_000))[0])
		require.Empty(t, failure)
		require.Equal(t, tsc(1), env.delegation(env.valB))
		before := snapshot(env)
		for _, input := range [][]byte{
			stakingInput(t, stakingprecompile.UndelegateMethod, s.from, env.valB.String(), big.NewInt(1)),
			stakingInput(t, stakingprecompile.RedelegateMethod, s.from, env.valA.String(), env.valB.String(), tsc(10).BigInt()),
		} {
			failure, _ = env.evmOutcome(env.deliver(env.evmTxBytes(s, stakingPrecompile, input, 1_000_000))[0])
			require.Contains(t, failure, lockuptypes.ErrInsufficientDelegations.Error())
		}
		require.Equal(t, before, snapshot(env))
	})
}

// lockupRoundingBound is the most, in aTSC, the account's total delegated
// amount may change by in one redelegation: the source returns its tokens
// rounded down, and each delegation's tokens are counted rounded up
// (GetTotalDelegatedAmount). It is measured by TestLockupRedelegationRounding.
const lockupRoundingBound = 2

// TestLockupRedelegationRounding measures what a redelegation does to the
// account's total delegated amount, out of a validator whose exchange rate
// is no longer one (A after a slash), for amounts that do not divide evenly.
// The total changes by at most lockupRoundingBound either way; the lock does
// not move and the bank balance does not change.
func TestLockupRedelegationRounding(t *testing.T) {
	env := setupLockupEnv(t)
	env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(100)})
	env.deliver()
	env.slashA()
	bondDenom := env.bondDenom()
	maxLoss, maxGain := math.ZeroInt(), math.ZeroInt()
	// Staking keeps at most 7 entries per redelegation pair.
	for _, amt := range []math.Int{
		math.NewInt(1), math.NewInt(3), math.NewInt(19), tsc(1).AddRaw(1),
		math.NewInt(7_777_777_777_777_777_777), tsc(3).AddRaw(333_333_333_333_333_333),
	} {
		before, balance := env.totalDelegated(), env.app.BankKeeper.GetBalance(env.ctx, env.del, bondDenom).Amount
		res := env.deliver(env.signedTx(env.delPriv, env.redelegate(env.valA, env.valB, amt)))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		after := env.totalDelegated()
		if d := before.Sub(after); d.GT(maxLoss) {
			maxLoss = d
		}
		if d := after.Sub(before); d.GT(maxGain) {
			maxGain = d
		}
		require.Equal(t, balance, env.app.BankKeeper.GetBalance(env.ctx, env.del, bondDenom).Amount)
		require.Equal(t, tsc(100), env.locked())
	}
	t.Logf("redelegation rounding: per redelegation the total fell by at most %s aTSC and rose by at most %s aTSC", maxLoss, maxGain)
	require.True(t, maxLoss.LTE(math.NewInt(lockupRoundingBound)), "loss %s", maxLoss)
	require.True(t, maxGain.LTE(math.NewInt(lockupRoundingBound)), "gain %s", maxGain)
}

// queryEVM runs an EVM query (EstimateGas, EthCall) through the app's ABCI
// query path, as the JSON-RPC server's queries reach it: baseapp builds the
// query context (CreateQueryContext), which never commits.
func (env *lockupEnv) queryEVM(method string, from, to common.Address, input []byte) (*abci.ResponseQuery, []byte) {
	env.t.Helper()
	in := hexutil.Bytes(input)
	args, err := json.Marshal(evmtypes.TransactionArgs{From: &from, To: &to, Input: &in})
	require.NoError(env.t, err)
	req := &evmtypes.EthCallRequest{Args: args, GasCap: 25_000_000, ProposerAddress: env.proposer, ChainId: lockupTestEVMChainID.Int64()}
	bz, err := req.Marshal()
	require.NoError(env.t, err)
	res, err := env.app.Query(context.Background(), &abci.RequestQuery{Path: "/cosmos.evm.vm.v1.Query/" + method, Data: bz})
	require.NoError(env.t, err)
	return res, res.Value
}

// TestLockupEVMQueriesSeeTheLockCheck: eth_estimateGas and eth_call run in a
// query context, outside any transaction. The lock check applies there too,
// so a precompile undelegation of locked stake fails in the estimate as it
// would on chain, an undelegation of unlocked stake estimates fine, and a
// delegation by an account below its locks estimates fine.
func TestLockupEVMQueriesSeeTheLockCheck(t *testing.T) {
	env := setupLockupEnv(t)
	s := env.useEthDelegator()
	env.delegateAndLock(tsc(60), map[string]math.Int{env.valA.String(): tsc(100)})
	env.deliver()
	undelegate := func(amt math.Int) []byte {
		return stakingInput(t, stakingprecompile.UndelegateMethod, s.from, env.valA.String(), amt.BigInt())
	}

	env.requireEstimateReverts(s.from, undelegate(tsc(41)))

	res, bz := env.queryEVM("EthCall", s.from, stakingPrecompile, undelegate(tsc(41)))
	require.Equal(t, uint32(0), res.Code, res.Log)
	var call evmtypes.MsgEthereumTxResponse
	require.NoError(t, call.Unmarshal(bz))
	require.NotEmpty(t, call.VmError)
	reason, err := abi.UnpackRevert(call.Ret)
	require.NoError(t, err)
	require.Contains(t, reason, lockuptypes.ErrInsufficientDelegations.Error())

	res, bz = env.queryEVM("EstimateGas", s.from, stakingPrecompile, undelegate(tsc(40)))
	require.Equal(t, uint32(0), res.Code, res.Log)
	var est evmtypes.EstimateGasResponse
	require.NoError(t, est.Unmarshal(bz))
	require.Empty(t, est.VmError)
	require.NotZero(t, est.Gas)
	// The tx succeeds on chain. (It is sent with a fixed gas limit: in this
	// test app the estimate of a staking precompile call is below what the
	// call uses in a block, with or without locks, as it was before the
	// lockup changes.)
	failure, _ := env.evmOutcome(env.deliver(env.evmTxBytes(s, stakingPrecompile, undelegate(tsc(40)), 1_000_000))[0])
	require.Empty(t, failure)
	require.Equal(t, tsc(60), env.delegation(env.valA))

	// Below its locks after a slash: a delegation estimates fine.
	env.slashA()
	require.True(t, env.totalDelegated().LT(env.locked()))
	res, bz = env.queryEVM("EstimateGas", s.from, stakingPrecompile,
		stakingInput(t, stakingprecompile.DelegateMethod, s.from, env.valB.String(), tsc(1).BigInt()))
	require.Equal(t, uint32(0), res.Code, res.Log)
	require.NoError(t, est.Unmarshal(bz))
	require.Empty(t, est.VmError)
	require.NotZero(t, est.Gas)
	failure, _ = env.evmOutcome(env.deliver(env.evmTxBytes(s, stakingPrecompile,
		stakingInput(t, stakingprecompile.DelegateMethod, s.from, env.valB.String(), tsc(1).BigInt()), 1_000_000))[0])
	require.Empty(t, failure)
	env.requireEstimateReverts(s.from, stakingInput(t, stakingprecompile.UndelegateMethod, s.from, env.valB.String(), big.NewInt(1)))
}

// requireEstimateReverts checks that eth_estimateGas of a staking precompile
// call reverts with the lockup error. The EVM keeper answers a call that
// reverts even at the gas cap with the revert (VmError and its data), which
// the JSON-RPC server returns as the estimate's error.
func (env *lockupEnv) requireEstimateReverts(from common.Address, input []byte) {
	env.t.Helper()
	res, bz := env.queryEVM("EstimateGas", from, stakingPrecompile, input)
	require.Equal(env.t, uint32(0), res.Code, res.Log)
	var est evmtypes.EstimateGasResponse
	require.NoError(env.t, est.Unmarshal(bz))
	require.NotEmpty(env.t, est.VmError, "the estimate must revert (it estimated %d gas)", est.Gas)
	reason, err := abi.UnpackRevert(est.Ret)
	require.NoError(env.t, err)
	require.Contains(env.t, reason, lockuptypes.ErrInsufficientDelegations.Error())
}

// govProposal submits a proposal of msgs from env.del, has A's operator
// (nearly all the bonded stake) vote yes, and runs blocks until the voting
// period has ended. It returns the proposal as it ended.
func (env *lockupEnv) govProposal(msgs ...sdk.Msg) govv1.Proposal {
	env.t.Helper()
	bondDenom := env.bondDenom()
	submit, err := govv1.NewMsgSubmitProposal(msgs, sdk.NewCoins(sdk.NewCoin(bondDenom, tsc(1))), env.del.String(), "", "lockup test", "lockup test", false)
	require.NoError(env.t, err)
	res := env.deliver(env.signedTx(env.delPriv, submit))
	require.Equal(env.t, uint32(0), res[0].Code, res[0].Log)
	id, err := env.app.GovKeeper.ProposalID.Peek(env.ctx)
	require.NoError(env.t, err)
	id--
	op := sdk.AccAddress(env.opPriv.PubKey().Address())
	res = env.deliver(env.signedTx(env.opPriv, govv1.NewMsgVote(op, id, govv1.OptionYes, "")))
	require.Equal(env.t, uint32(0), res[0].Code, res[0].Log)
	for i := 0; i < 5; i++ {
		env.deliver()
	}
	p, err := env.app.GovKeeper.Proposals.Get(env.ctx, id)
	require.NoError(env.t, err)
	require.NotEqual(env.t, govv1.StatusVotingPeriod, p.Status, "the voting period has ended")
	return p
}

// TestLockupGovernanceProposalChecked: anyone can lock stake on the
// governance module account (MsgSendDelegateAndLock to its address). A
// proposal that undelegates that locked stake passes its vote and then fails
// on execution: the block is produced, the delegation and the lock are
// unchanged. A proposal that undelegates the unlocked rest executes.
func TestLockupGovernanceProposalChecked(t *testing.T) {
	env := setupLockupEnv(t)
	params, err := env.app.GovKeeper.Params.Get(env.ctx)
	require.NoError(t, err)
	bondDenom := env.bondDenom()
	voting, expedited := 3*time.Minute, 2*time.Minute
	params.VotingPeriod, params.ExpeditedVotingPeriod, params.MaxDepositPeriod = &voting, &expedited, &voting
	params.MinDeposit = sdk.NewCoins(sdk.NewCoin(bondDenom, tsc(1)))
	params.ExpeditedMinDeposit = sdk.NewCoins(sdk.NewCoin(bondDenom, tsc(2)))
	params.MinInitialDepositRatio = "0"
	require.NoError(t, env.app.GovKeeper.Params.Set(env.ctx, params))
	env.deliver()

	gov := authtypes.NewModuleAddress(govtypes.ModuleName)
	res := env.deliver(env.signedTx(env.delPriv, &lockuptypes.MsgSendDelegateAndLock{
		FromAddress: env.del.String(), ToAddress: gov.String(), ValidatorAddress: env.valA.String(),
		UnlockDate: lockupTestUnlockDate, Amount: sdk.NewCoin(bondDenom, tsc(100)),
	}))
	require.Equal(t, uint32(0), res[0].Code, res[0].Log)
	res = env.deliver(env.signedTx(env.delPriv, &lockuptypes.MsgSendDelegateAndLock{
		FromAddress: env.del.String(), ToAddress: gov.String(), ValidatorAddress: env.valA.String(),
		UnlockDate: lockupTestUnlockDate, Amount: sdk.NewCoin(bondDenom, tsc(1)),
	}))
	require.Equal(t, uint32(0), res[0].Code, res[0].Log)
	// 101 delegated, 101 locked; one more delegation leaves 1 unlocked.
	require.NoError(t, env.app.BankKeeper.SendCoins(env.ctx, env.del, gov, sdk.NewCoins(sdk.NewCoin(bondDenom, tsc(1)))))
	env.deliver()
	govDelegation := func() math.Int {
		d, err := env.app.StakingKeeper.GetDelegation(env.ctx, gov, env.valA)
		require.NoError(t, err)
		v, err := env.app.StakingKeeper.GetValidator(env.ctx, env.valA)
		require.NoError(t, err)
		return v.TokensFromShares(d.Shares).TruncateInt()
	}
	govLocked := func() math.Int {
		l, err := env.app.LockupKeeper.GetLockedAmountByAddress(env.ctx, gov)
		require.NoError(t, err)
		return *l
	}
	require.Equal(t, tsc(101), govDelegation())
	require.Equal(t, tsc(101), govLocked())

	undelegate := func(amt math.Int) sdk.Msg {
		return stakingtypes.NewMsgUndelegate(gov.String(), env.valA.String(), sdk.NewCoin(bondDenom, amt))
	}
	delegate := func(amt math.Int) sdk.Msg {
		return stakingtypes.NewMsgDelegate(gov.String(), env.valA.String(), sdk.NewCoin(bondDenom, amt))
	}

	p := env.govProposal(undelegate(tsc(50)))
	require.Equal(t, govv1.StatusFailed, p.Status, "the locked stake must not leave: %s", p.FailedReason)
	require.Contains(t, p.FailedReason, lockuptypes.ErrInsufficientDelegations.Error())
	require.Equal(t, tsc(101), govDelegation())
	require.Equal(t, tsc(101), govLocked())

	// The unlocked TSC: delegated by one proposal, undelegated by another.
	p = env.govProposal(delegate(tsc(1)))
	require.Equal(t, govv1.StatusPassed, p.Status, p.FailedReason)
	require.Equal(t, tsc(102), govDelegation())
	p = env.govProposal(undelegate(tsc(1)))
	require.Equal(t, govv1.StatusPassed, p.Status, p.FailedReason)
	require.Equal(t, tsc(101), govDelegation())
	require.Equal(t, tsc(101), govLocked())
}

// TestLockupExpiredLocksPruned: the EndBlocker removes a lock from the first
// block of its unlock date (UTC), not a second earlier, from both stores; the
// queries at every height show the same active locks with or without it.
func TestLockupExpiredLocksPruned(t *testing.T) {
	env := setupLockupEnv(t)
	bondDenom := env.bondDenom()
	env.delegateAndLock(tsc(10), map[string]math.Int{env.valA.String(): tsc(100)})
	_, err := lockupTestMsgServer(env).Lock(env.ctx, &lockuptypes.MsgLock{
		Address: env.del.String(), UnlockDate: "2026-12-02", Amount: sdk.NewCoin(bondDenom, tsc(5)),
	})
	require.NoError(t, err)
	env.deliver()
	locks := func() []*lockuptypes.Lock {
		l, err := env.app.LockupKeeper.GetLocksByAddress(env.ctx, env.del)
		require.NoError(t, err)
		return l
	}
	queue := func() int {
		gs, err := env.app.LockupKeeper.ExportGenesis(env.ctx)
		require.NoError(t, err)
		return len(gs.ExpirationQueue)
	}
	require.Len(t, locks(), 2)
	require.Equal(t, 2, queue())
	require.Equal(t, tsc(15), env.locked())

	env.ctx = env.ctx.WithBlockTime(time.Date(2026, 12, 1, 23, 59, 59, 0, time.UTC))
	env.deliver()
	require.Len(t, locks(), 2)
	require.Equal(t, 2, queue())

	env.ctx = env.ctx.WithBlockTime(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	locked := env.locked()
	env.deliver()
	require.Equal(t, []*lockuptypes.Lock{{UnlockDate: lockupTestUnlockDate, Amount: tsc(10)}}, locks())
	require.Equal(t, 1, queue())
	require.Equal(t, tsc(10), locked)
	require.Equal(t, tsc(10), env.locked())
}

func lockupTestMsgServer(env *lockupEnv) lockuptypes.MsgServer {
	return lockupkeeper.NewMsgServerImpl(env.app.LockupKeeper)
}

// TestLockupExemptionsUsedBeforeTheAccountLocks: a pair's redelegation
// exemptions go to its first reductions in the transaction, also those made
// before the account has a lock (the hooks note the shares of a pair that
// still has an exemption, locks or not). Here the first redelegation runs
// before MsgLock and uses the first exemption; the undelegation of the
// locked stake takes the second, and the last redelegation is checked on its
// source side and refused. Were the first redelegation to leave its
// exemption unused, the undelegation and the last redelegation would both be
// exempt and the locked stake would leave.
func TestLockupExemptionsUsedBeforeTheAccountLocks(t *testing.T) {
	env := setupLockupEnv(t)
	env.delegateAndLock(math.ZeroInt(), map[string]math.Int{env.valA.String(): tsc(150)})
	env.deliver()
	before := []math.Int{env.delegation(env.valA), env.delegation(env.valB), env.locked()}
	lock := &lockuptypes.MsgLock{Address: env.del.String(), UnlockDate: lockupTestUnlockDate, Amount: sdk.NewCoin(env.bondDenom(), tsc(100))}
	res := env.deliver(env.signedTx(env.delPriv,
		env.redelegate(env.valA, env.valB, tsc(10)),
		lock,
		env.undelegate(env.valA, tsc(100)),
		env.redelegate(env.valA, env.valB, tsc(10)),
	))
	lockupTxFailed(t, res[0])
	require.Equal(t, before, []math.Int{env.delegation(env.valA), env.delegation(env.valB), env.locked()})

	// Without the undelegation the same tx is fine.
	res = env.deliver(env.signedTx(env.delPriv,
		env.redelegate(env.valA, env.valB, tsc(10)),
		lock,
		env.redelegate(env.valA, env.valB, tsc(10)),
	))
	require.Equal(t, uint32(0), res[0].Code, res[0].Log)
	require.Equal(t, []math.Int{tsc(130), tsc(20), tsc(100)}, []math.Int{env.delegation(env.valA), env.delegation(env.valB), env.locked()})
}

// TestLockupNoteLeavesNoTrace: a block whose only lockup effect is a note of
// a delegation's shares, written and deleted within the staking change,
// leaves the lockup store's commit hash as it was; a block that changes a
// lock changes it.
func TestLockupNoteLeavesNoTrace(t *testing.T) {
	env := setupLockupEnv(t)
	env.delegateAndLock(tsc(100), map[string]math.Int{env.valA.String(): tsc(150)})
	env.deliver()
	store := env.app.CommitMultiStore().GetCommitKVStore(env.app.GetKey(lockuptypes.StoreKey))
	hash := func() []byte { return store.LastCommitID().Hash }

	for _, msg := range []sdk.Msg{
		env.delegate(env.valA, tsc(10)),
		env.undelegate(env.valA, tsc(10)),
		env.redelegate(env.valA, env.valB, tsc(10)),
	} {
		h0, v0 := hash(), store.LastCommitID().Version
		res := env.deliver(env.signedTx(env.delPriv, msg))
		require.Equal(t, uint32(0), res[0].Code, res[0].Log)
		require.Equal(t, v0+1, store.LastCommitID().Version)
		require.Equal(t, h0, hash(), "%T", msg)
	}

	h0 := hash()
	res := env.deliver(env.signedTx(env.delPriv, &lockuptypes.MsgLock{
		Address: env.del.String(), UnlockDate: lockupTestUnlockDate, Amount: sdk.NewCoin(env.bondDenom(), tsc(1)),
	}))
	require.Equal(t, uint32(0), res[0].Code, res[0].Log)
	require.NotEqual(t, h0, hash())
}
