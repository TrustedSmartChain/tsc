package app

// Ante-level tests for zero-fee ("gasless") txs: the nodelabs fee-exemption
// gate (feeexempt/ante) composed into the chain's cosmos ante chain
// (app/ante/cosmos.go). The ante handler is built from the app's real
// keepers and gate exactly as setAnteHandler builds it, and txs are properly
// signed and encoded so the full decorator chain — including the gate's
// checks on the tx bytes, signature verification and fee deduction — runs.
// Fee-market floors are set non-zero throughout: the dev genesis's
// base_fee=0 masks fee-path bugs.

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtx "github.com/cosmos/cosmos-sdk/x/auth/tx"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	antetypes "github.com/cosmos/evm/ante/types"

	accesstypes "github.com/nodelabs-sdk/nodelabs/access/types"
	"github.com/nodelabs-sdk/nodelabs/feeexempt"
	feeexemptante "github.com/nodelabs-sdk/nodelabs/feeexempt/ante"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensekeeper "github.com/nodelabs-sdk/nodelabs/x/license/keeper"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"
	networkkeeper "github.com/nodelabs-sdk/nodelabs/x/network/keeper"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	chainante "github.com/TrustedSmartChain/tsc/v4/app/ante"
	attestationtypes "github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
)

const gaslessTestChainID = "chain-test"

var gaslessTestBlockTime = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

type gaslessEnv struct {
	t   *testing.T
	app *ChainApp
	ctx sdk.Context

	ante sdk.AnteHandler

	baseFee math.LegacyDec

	operatorPriv, keyPriv, nodePriv, node2Priv cryptotypes.PrivKey
	operator, key, node, node2                 sdk.AccAddress

	// State captured immediately after the v3 upgrade handler ran, before
	// bootstrapCatalog writes the catalog on top. The upgrade deliberately
	// registers neither license types nor node types, so assertions about what
	// it did have to be made against a snapshot rather than against live state.
	postUpgradeNetworkParams networktypes.Params
	postUpgradeLicenseTypes  []string
	postUpgradeNodeTypes     []string
	postUpgradeGrants        []accesstypes.Grant
}

// gaslessTestCatalog is the node tier vocabulary this test builds after the
// upgrade. Neither list is a module constant any more: license type ids belong
// to x/license, node type ids to x/network's registry, and the binding between
// them is a NodeType record rather than anything TSC compiles in. These are the
// test's own values, not production ones.
//
// The binding is one-to-one in both directions in x/network, so each entry
// names exactly one license type and no license type appears twice.
var gaslessTestCatalog = []struct {
	nodeType    string
	licenseType string
	maxSupply   math.Int
}{
	{nodeType: trustNodeType, licenseType: trustLicenseType, maxSupply: math.NewInt(240_000)},
	{nodeType: attestationtypes.NodeTypeNano, licenseType: nanoLicenseType, maxSupply: math.NewInt(200_000)},
}

// The node and license types backing the two catalog entries, named for the
// tests that reference one directly. None of these are module constants: node
// types live in x/network's registry and license types in x/license, so the
// test declares the vocabulary it registers.
const (
	trustNodeType    = attestationtypes.NodeTypeTrust
	trustLicenseType = "node.trust"
	nanoLicenseType  = "node.nano"
)

// countedLicenseTypes is the set x/network counts toward activation limits.
// It derives from the node type registry now rather than from a param, so the
// test reconstructs it from the same catalog it registered.
func countedLicenseTypes() []string {
	ids := make([]string, 0, len(gaslessTestCatalog))
	for _, entry := range gaslessTestCatalog {
		ids = append(ids, entry.licenseType)
	}
	return ids
}

func (env *gaslessEnv) newSigner() (cryptotypes.PrivKey, sdk.AccAddress) {
	env.t.Helper()
	priv := secp256k1.GenPrivKey()
	addr := sdk.AccAddress(priv.PubKey().Address())
	acc := env.app.AccountKeeper.NewAccountWithAddress(env.ctx, addr)
	env.app.AccountKeeper.SetAccount(env.ctx, acc)
	return priv, addr
}

// bootstrapCatalog performs every post-upgrade admin step, in the order a real
// operator would have to: the module owner grants itself the two module-wide
// create actions, creates the node license types, grants itself issue and
// revoke over them, and registers a node type bound to each.
//
// The upgrade seeds no grants at all, so the self-grants here are load-bearing
// rather than ceremonial — the only thing the upgrade establishes is the owner
// parameter, and ownership is what makes MsgGrantAccess signable. There is no
// params step: x/network derives the counted license set from the node type
// registry.
//
// Everything runs through the real msg servers rather than store writes, so
// this is the actual launch runbook rather than a fixture.
func (env *gaslessEnv) bootstrapCatalog() {
	env.t.Helper()

	licenseMsgServer := licensekeeper.NewMsgServerImpl(env.app.LicenseKeeper)
	networkMsgServer := networkkeeper.NewMsgServerImpl(env.app.NetworkKeeper)

	// Step one: the owner grants itself the two module-wide create actions.
	// Each module now serves its own grant message, so this is two calls rather
	// than two namespaces on one shared module. Both carry the empty scope —
	// the only key form an unscoped grant is stored under.
	_, err := licenseMsgServer.GrantAccess(env.ctx, &licensetypes.MsgGrantAccess{
		Owner:   LicenseModuleOwner,
		Grantee: LicenseModuleOwner,
		Grants:  []accesstypes.ActionScopes{{Action: licensetypes.ActionCreateType}},
	})
	require.NoError(env.t, err, "owner could not grant itself license/%s", licensetypes.ActionCreateType)

	_, err = networkMsgServer.GrantAccess(env.ctx, &networktypes.MsgGrantAccess{
		Owner:   NetworkModuleOwner,
		Grantee: NetworkModuleOwner,
		Grants:  []accesstypes.ActionScopes{{Action: networktypes.ActionNodeTypeCreate}},
	})
	require.NoError(env.t, err, "owner could not grant itself network/%s", networktypes.ActionNodeTypeCreate)

	var scopes []string
	for _, entry := range gaslessTestCatalog {
		_, err := licenseMsgServer.CreateLicenseType(env.ctx, &licensetypes.MsgCreateLicenseType{
			Creator: LicenseModuleOwner,
			Id:      entry.licenseType,
			// Non-transferrable: a node license stays with the operator it was
			// issued to, so the activation limit it feeds cannot be traded away.
			Transferrable: false,
			MaxSupply:     entry.maxSupply,
		})
		require.NoError(env.t, err, "owner could not create license type %s", entry.licenseType)
		scopes = append(scopes, entry.licenseType)
	}

	// issue and revoke are scoped per license type, so they can only be granted
	// now that the types exist — the ordering constraint that makes a single
	// blanket grant step impossible.
	_, err = licenseMsgServer.GrantAccess(env.ctx, &licensetypes.MsgGrantAccess{
		Owner:   LicenseModuleOwner,
		Grantee: LicenseModuleOwner,
		Grants: []accesstypes.ActionScopes{
			{Action: licensetypes.ActionIssue, Scopes: scopes},
			{Action: licensetypes.ActionRevoke, Scopes: scopes},
		},
	})
	require.NoError(env.t, err)

	// Node types last: each binds to a license type that must already exist.
	// Ordering is the constraint, not authorship — the nodetype.create grant
	// admits a binding to any registered license type.
	for _, entry := range gaslessTestCatalog {
		_, err := networkMsgServer.CreateNodeType(env.ctx, &networktypes.MsgCreateNodeType{
			Creator:       NetworkModuleOwner,
			Id:            entry.nodeType,
			LicenseTypeId: entry.licenseType,
		})
		require.NoError(env.t, err, "owner could not create node type %s", entry.nodeType)
	}

}

// seedLicense writes one active license of typeID for holder straight into
// license state.
func (env *gaslessEnv) seedLicense(holder, typeID string) {
	env.t.Helper()
	lk := env.app.LicenseKeeper
	// bootstrapLicenseCatalog already registered this type, so bump the existing
	// record's counters instead of replacing it — overwriting would discard the
	// supply cap and quietly make the type uncapped for the rest of the run.
	lt, err := lk.LicenseTypes.Get(env.ctx, typeID)
	require.NoError(env.t, err, "license type %s was not registered by the catalog bootstrap", typeID)
	lt.IssuedCount = lt.IssuedCount.Add(math.OneInt())
	lt.ActiveCount = lt.ActiveCount.Add(math.OneInt())
	require.NoError(env.t, lk.LicenseTypes.Set(env.ctx, typeID, lt))

	// Take the id from the chain-wide sequence and advance it, rather than
	// hardcoding one. Ids are unique across every license type, so a fixed id
	// here would be handed out again by the next real IssueLicenses and
	// overwrite this license — silently, since the holder index counts its own
	// entries and never dereferences Licenses.
	id, err := lk.NextLicenseID.Get(env.ctx)
	require.NoError(env.t, err, "license InitGenesis did not seed the id sequence")
	require.NoError(env.t, lk.NextLicenseID.Set(env.ctx, id+1))

	require.NoError(env.t, lk.Licenses.Set(env.ctx, id, licensetypes.License{
		Id: id, Type: typeID, Holder: holder, StartDate: "2025-01-01", Status: licensetypes.StatusActive,
	}))
	require.NoError(env.t, lk.LicensesByType.Set(env.ctx, collections.Join(typeID, id)))
	require.NoError(env.t, lk.ActiveLicensesByHolder.Set(env.ctx, collections.Join3(holder, typeID, id)))
	// CountActiveLicenses reads the denormalized per-holder counts, so keep
	// them in step with the index written above.
	require.NoError(env.t, lk.RebuildActiveLicenseCounts(env.ctx))
}

// seedNode writes an active trust node for the operator straight into
// network state.
func (env *gaslessEnv) seedNode(node sdk.AccAddress) {
	env.t.Helper()
	nk := env.app.NetworkKeeper
	now := env.ctx.BlockTime()
	require.NoError(env.t, nk.Nodes.Set(env.ctx, node.String(), networktypes.Node{
		Address: node.String(), Operator: env.operator.String(), ActivatedBy: env.key.String(),
		Type: trustNodeType, Status: networktypes.NodeActive, LastActiveTime: now,
	}))
	require.NoError(env.t, nk.OperatorNodes.Set(env.ctx, collections.Join(env.operator.String(), node.String())))
	// Count the node into today's slot of its recent-activity window, as
	// activation does.
	windowKey := collections.Join(env.operator.String(), trustNodeType)
	window, err := nk.RecentNodeCounts.Get(env.ctx, windowKey)
	if err != nil {
		window = networktypes.RecentNodeWindow{}
	}
	if day := networktypes.DayEpoch(now); window.Epoch != day {
		window = networktypes.RecentNodeWindow{Epoch: day}
	}
	window.Today++
	require.NoError(env.t, nk.RecentNodeCounts.Set(env.ctx, windowKey, window))
}

func setupGaslessEnv(t *testing.T) *gaslessEnv {
	t.Helper()

	chainApp := Setup(t, gaslessTestChainID, 9001)

	// Commit the genesis state so a context over the committed multistore
	// sees it (SetupWithGenesisValSet deliberately does not commit).
	_, err := chainApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: chainApp.LastBlockHeight() + 1,
		Time:   gaslessTestBlockTime.Add(-time.Minute),
	})
	require.NoError(t, err)
	_, err = chainApp.Commit()
	require.NoError(t, err)

	header := cmtproto.Header{
		Height:  chainApp.LastBlockHeight() + 1,
		ChainID: gaslessTestChainID,
		Time:    gaslessTestBlockTime,
	}
	env := &gaslessEnv{
		t:       t,
		app:     chainApp,
		ctx:     chainApp.NewUncachedContext(false, header),
		baseFee: math.LegacyNewDec(1_000_000_000),
	}

	// Non-zero fee floors so the paid path actually enforces fees.
	fmParams := chainApp.FeeMarketKeeper.GetParams(env.ctx)
	fmParams.NoBaseFee = false
	fmParams.BaseFee = env.baseFee
	fmParams.MinGasPrice = env.baseFee
	require.NoError(t, chainApp.FeeMarketKeeper.SetParams(env.ctx, fmParams))

	// Run the real v3 upgrade handler for the network/attestation param
	// seeding — not hand-seeded values. RunMigrations no-ops (the version
	// map is current), then the handler seeds module owners and params.
	// The handler enables the license precompile, which a fresh test genesis
	// already activates — deactivate it first to mimic the pre-v3 state.
	evmParams := chainApp.EVMKeeper.GetParams(env.ctx)
	withoutLicensePrecompile := make([]string, 0, len(evmParams.ActiveStaticPrecompiles))
	for _, addr := range evmParams.ActiveStaticPrecompiles {
		if addr != licensetypes.PrecompileAddress {
			withoutLicensePrecompile = append(withoutLicensePrecompile, addr)
		}
	}
	evmParams.ActiveStaticPrecompiles = withoutLicensePrecompile
	require.NoError(t, chainApp.EVMKeeper.SetParams(env.ctx, evmParams))
	require.NoError(t, chainApp.UpgradeKeeper.ApplyUpgrade(env.ctx, upgradetypes.Plan{
		Name:   UpgradeNameV3,
		Height: env.ctx.BlockHeight(),
	}))

	// Snapshot what the upgrade alone left behind, before the catalog bootstrap
	// writes on top of it. The upgrade seeds control, not catalog, so this is
	// the only point at which that distinction is still observable.
	env.postUpgradeNetworkParams, err = chainApp.NetworkKeeper.GetParams(env.ctx)
	require.NoError(t, err)
	require.NoError(t, chainApp.LicenseKeeper.LicenseTypes.Walk(env.ctx, nil, func(id string, _ licensetypes.LicenseType) (bool, error) {
		env.postUpgradeLicenseTypes = append(env.postUpgradeLicenseTypes, id)
		return false, nil
	}))
	require.NoError(t, chainApp.NetworkKeeper.NodeTypes.Walk(env.ctx, nil, func(id string, _ networktypes.NodeType) (bool, error) {
		env.postUpgradeNodeTypes = append(env.postUpgradeNodeTypes, id)
		return false, nil
	}))
	// Grants live in each module's own store now, so "no grants at all" is a
	// claim about both of them.
	licenseGrants, err := chainApp.LicenseKeeper.Grants.Export(env.ctx)
	require.NoError(t, err)
	networkGrants, err := chainApp.NetworkKeeper.Grants.Export(env.ctx)
	require.NoError(t, err)
	env.postUpgradeGrants = append(append(env.postUpgradeGrants, licenseGrants...), networkGrants...)

	// Everything the upgrade deliberately omits, done the way an admin would
	// after it lands.
	env.bootstrapCatalog()

	// One operator with one trust license, an active activation key, and two
	// active trust nodes (the second is quota fodder).
	env.operatorPriv, env.operator = env.newSigner()
	env.keyPriv, env.key = env.newSigner()
	env.nodePriv, env.node = env.newSigner()
	env.node2Priv, env.node2 = env.newSigner()

	env.seedLicense(env.operator.String(), trustLicenseType)

	nk := chainApp.NetworkKeeper
	require.NoError(t, nk.ActivationKeys.Set(env.ctx, env.key.String(), networktypes.ActivationKey{
		Address: env.key.String(), Operator: env.operator.String(), CreatedAt: env.ctx.BlockTime(), Status: networktypes.KeyActive,
	}))
	require.NoError(t, nk.OperatorActivationKeys.Set(env.ctx, collections.Join(env.operator.String(), env.key.String())))
	env.seedNode(env.node)
	env.seedNode(env.node2)
	require.NoError(t, nk.OperatorNodeCounts.Set(env.ctx, collections.Join(env.operator.String(), trustNodeType), networktypes.OperatorNodeCounts{Total: 2, Active: 2}))
	require.NoError(t, nk.Operators.Set(env.ctx, env.operator.String()))

	// Fund the operator for the paid-path cases.
	fund := sdk.NewCoins(sdk.NewCoin(BaseDenom, math.NewIntWithDecimal(1000, 18)))
	require.NoError(t, chainApp.BankKeeper.MintCoins(env.ctx, distrotypes.ModuleName, fund))
	require.NoError(t, chainApp.BankKeeper.SendCoinsFromModuleToAccount(env.ctx, distrotypes.ModuleName, env.operator, fund))

	// Build the ante handler exactly as setAnteHandler does.
	options := chainApp.anteHandlerOptions(chainApp.TxConfig(), 0)
	require.NoError(t, options.Validate())
	env.ante = chainante.NewAnteHandler(options)

	return env
}

// signTx builds a properly signed SIGN_MODE_DIRECT tx. A non-nil ext is set
// as a tx extension option.
func (env *gaslessEnv) signTx(priv cryptotypes.PrivKey, fee sdk.Coins, gas uint64, ext *codectypes.Any, msgs ...sdk.Msg) sdk.Tx {
	env.t.Helper()
	return env.buildTx(priv, fee, gas, ext, "", msgs...)
}

// signTxMemo is signTx for a zero-fee tx with a memo.
func (env *gaslessEnv) signTxMemo(priv cryptotypes.PrivKey, memo string, gas uint64, msgs ...sdk.Msg) sdk.Tx {
	env.t.Helper()
	return env.buildTx(priv, nil, gas, nil, memo, msgs...)
}

func (env *gaslessEnv) buildTx(priv cryptotypes.PrivKey, fee sdk.Coins, gas uint64, ext *codectypes.Any, memo string, msgs ...sdk.Msg) sdk.Tx {
	env.t.Helper()

	txConfig := env.app.TxConfig()
	b := txConfig.NewTxBuilder()
	require.NoError(env.t, b.SetMsgs(msgs...))
	b.SetFeeAmount(fee)
	b.SetGasLimit(gas)
	b.SetMemo(memo)
	if ext != nil {
		b.(authtx.ExtensionOptionsTxBuilder).SetExtensionOptions(ext)
	}

	addr := sdk.AccAddress(priv.PubKey().Address())
	acc := env.app.AccountKeeper.GetAccount(env.ctx, addr)
	require.NotNil(env.t, acc)

	// SIGN_MODE_DIRECT signs over AuthInfo, so the signer info must be in
	// place (with an empty signature) before the sign bytes are computed.
	require.NoError(env.t, b.SetSignatures(signingtypes.SignatureV2{
		PubKey: priv.PubKey(),
		Data: &signingtypes.SingleSignatureData{
			SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
		},
		Sequence: acc.GetSequence(),
	}))

	sigV2, err := clienttx.SignWithPrivKey(
		env.ctx,
		signingtypes.SignMode_SIGN_MODE_DIRECT,
		authsigning.SignerData{
			ChainID:       gaslessTestChainID,
			AccountNumber: acc.GetAccountNumber(),
			Sequence:      acc.GetSequence(),
			PubKey:        priv.PubKey(),
			Address:       addr.String(),
		},
		b, priv, txConfig, acc.GetSequence(),
	)
	require.NoError(env.t, err)
	require.NoError(env.t, b.SetSignatures(sigV2))

	return b.GetTx()
}

// encode returns tx's bytes as a client broadcasts them.
func (env *gaslessEnv) encode(tx sdk.Tx) []byte {
	env.t.Helper()
	bz, err := env.app.TxConfig().TxEncoder()(tx)
	require.NoError(env.t, err)
	return bz
}

// runAnte runs the ante handler on tx with its encoded bytes in the context,
// as baseapp does: the gate measures a zero-fee tx's msgs as sent.
func (env *gaslessEnv) runAnte(tx sdk.Tx) error {
	_, err := env.ante(env.ctx.WithTxBytes(env.encode(tx)), tx, false)
	return err
}

// gasLimit is the most gas a zero-fee tx carrying msgs may declare: the base
// gas plus its msgs' max gas, under the chain's ceiling.
func (env *gaslessEnv) gasLimit(msgs ...sdk.Msg) uint64 {
	return env.app.FeeExemptGate.LimitsFor(msgs).Gas
}

// nextBlock delivers txs in a real block at env.ctx's height and time,
// commits it, and moves env.ctx to the next height, step later. Writes made
// through env.ctx before the call are committed with the block.
func (env *gaslessEnv) nextBlock(step time.Duration, txs ...[]byte) []*abci.ExecTxResult {
	env.t.Helper()
	h, tm := env.ctx.BlockHeight(), env.ctx.BlockTime()
	res, err := env.app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: h, Time: tm, Txs: txs})
	require.NoError(env.t, err)
	_, err = env.app.Commit()
	require.NoError(env.t, err)
	env.ctx = env.app.NewUncachedContext(false, cmtproto.Header{Height: h + 1, ChainID: gaslessTestChainID, Time: tm.Add(step)})
	return res.TxResults
}

func (env *gaslessEnv) statusMsg(node sdk.AccAddress) *networktypes.MsgUpdateNodeStatus {
	return &networktypes.MsgUpdateNodeStatus{
		NodeAddress: node.String(),
		Payload:     networktypes.NodeStatusPayload{Os: "linux", Hostname: "node-1"},
	}
}

// attestations returns n entries of the shape the node software sends: a
// 0x-prefixed hex contract address, a supply and the block it was read at.
func attestations(n int) []attestationtypes.ContractAttestation {
	out := make([]attestationtypes.ContractAttestation, n)
	for i := range out {
		out[i] = attestationtypes.ContractAttestation{
			ContractAddress: fmt.Sprintf("0x%040x", i+1),
			CurrentSupply:   math.NewInt(1_000_000),
			BlockHeight:     100,
		}
	}
	return out
}

func (env *gaslessEnv) statusCounter(node sdk.AccAddress) uint64 {
	counter, err := env.app.NetworkKeeper.NodeStatusCounters.Get(env.ctx, node.String())
	if err != nil {
		return 0
	}
	return counter.DailyCount
}

func (env *gaslessEnv) rwaCounter(node sdk.AccAddress) uint64 {
	counter, err := env.app.AttestationKeeper.RwaCounters.Get(env.ctx, node.String())
	if err != nil {
		return 0
	}
	return counter.DailyCount
}

func (env *gaslessEnv) rwuCounter(node sdk.AccAddress) uint64 {
	counter, err := env.app.AttestationKeeper.RwuCounters.Get(env.ctx, node.String())
	if err != nil {
		return 0
	}
	return counter.DailyCount
}

func (env *gaslessEnv) balance(addr sdk.AccAddress) math.Int {
	return env.app.BankKeeper.GetBalance(env.ctx, addr, BaseDenom).Amount
}

// dynamicFeeExt returns an ExtensionOptionDynamicFeeTx{MaxPriorityPrice: 0}
// extension option.
func dynamicFeeExt(t *testing.T) *codectypes.Any {
	t.Helper()
	ext, err := codectypes.NewAnyWithValue(&antetypes.ExtensionOptionDynamicFeeTx{
		MaxPriorityPrice: math.LegacyZeroDec(),
	})
	require.NoError(t, err)
	return ext
}

func TestGaslessAnte(t *testing.T) {
	env := setupGaslessEnv(t)

	// The env's params came from executing the registered v3 upgrade
	// handler; pin what it seeded.
	t.Run("v3 upgrade handler seeded params", func(t *testing.T) {
		networkParams := env.postUpgradeNetworkParams
		// The upgrade ships machinery, not catalog. The vocabulary is no longer
		// in params at all — x/network reads it from the node type registry —
		// so what pins the fail-closed posture is the empty registry, asserted
		// in the sub-test below. Params carry only the knobs.
		require.Equal(t, sdk.NewCoins(sdk.NewCoin(BaseDenom, math.NewIntWithDecimal(1, 16))), networkParams.DeauthorizeFee)

		attestationParams, err := env.app.AttestationKeeper.Params.Get(env.ctx)
		require.NoError(t, err)
		require.Equal(t, attestationtypes.DefaultParams(), attestationParams)

		// Ownership rides in this same parameter set now, so the seed has to
		// have preserved it alongside the fee.
		require.Equal(t, NetworkModuleOwner, networkParams.Owner)
	})

	// The upgrade establishes ownership and nothing else: no catalog, and no
	// grants of any kind. Every action is granted by tx afterwards, so the
	// catalog operator is chosen live rather than fixed in the binary.
	t.Run("v3 upgrade handler seeded ownership only", func(t *testing.T) {
		require.Empty(t, env.postUpgradeLicenseTypes, "upgrade must not register license types")
		require.Empty(t, env.postUpgradeNodeTypes, "upgrade must not register node types")
		require.Empty(t, env.postUpgradeGrants, "upgrade must seed no grants at all")

		// Ownership is the one thing it must seed. MsgGrantAccess is signed by
		// the module owner, so without this the only route to a first grant is
		// the gov-gated MsgUpdateParams — the whole tx-driven path hangs off
		// these two parameters being set.
		licenseParams, err := env.app.LicenseKeeper.GetParams(env.ctx)
		require.NoError(t, err)
		require.Equal(t, LicenseModuleOwner, licenseParams.Owner, "upgrade must seed the license module owner")

		networkParams, err := env.app.NetworkKeeper.GetParams(env.ctx)
		require.NoError(t, err)
		require.Equal(t, NetworkModuleOwner, networkParams.Owner, "upgrade must seed the network module owner")

		// An empty node type registry is what fails activation closed now that
		// the vocabulary left params: MsgActivateNode resolves its node_type
		// through this registry, so nothing can activate until it is populated.
		//
		// Ownership alone confers nothing — both create handlers check the grant
		// table with no owner short-circuit — so a chain that upgrades and stops
		// here can neither issue a license nor activate a node.
		require.Contains(t, licensetypes.UnscopedActions, licensetypes.ActionCreateType)
	})

	// The catalog the upgrade omits is buildable by the owner it does seed.
	// bootstrapLicenseCatalog already drove this through the real msg servers,
	// so reaching here at all proves the type.create grant works; what follows
	// pins the result and the invariants that span app/ and x/attestation/.
	t.Run("owner bootstraps a working catalog", func(t *testing.T) {
		var registered []string
		supply := map[string]math.Int{}
		require.NoError(t, env.app.LicenseKeeper.LicenseTypes.Walk(env.ctx, nil, func(id string, lt licensetypes.LicenseType) (bool, error) {
			registered = append(registered, id)
			supply[id] = lt.MaxSupply
			require.False(t, lt.Transferrable, "node license %s should not be transferrable", id)
			return false, nil
		}))

		// Supply caps. Zero would mean uncapped in x/license, so a dropped or
		// mistyped entry must not read as "no cap intended".
		for _, entry := range gaslessTestCatalog {
			require.True(t, entry.maxSupply.IsPositive(), "supply cap for %s must be positive, got %s", entry.licenseType, entry.maxSupply)
			require.Equal(t, entry.maxSupply, supply[entry.licenseType], "created cap for %s does not match the declared table", entry.licenseType)
		}

		// The binding now lives in x/network's registry rather than in a mapping
		// compiled into x/attestation. Each node type resolves to the license
		// type it was created against, and that license type exists — the
		// invariant that used to span app/ and x/attestation/ as an unchecked
		// convention is now enforced by MsgCreateNodeType itself.
		for _, entry := range gaslessTestCatalog {
			nt, err := env.app.NetworkKeeper.NodeTypes.Get(env.ctx, entry.nodeType)
			require.NoError(t, err, "node type %s is not registered", entry.nodeType)
			require.Equal(t, entry.licenseType, nt.LicenseTypeId)
			require.Contains(t, registered, nt.LicenseTypeId)

			// One-to-one in both directions: the reverse map is what makes a
			// second node type on the same license type unrepresentable.
			bound, err := env.app.NetworkKeeper.NodeTypeByLicenseType.Get(env.ctx, entry.licenseType)
			require.NoError(t, err)
			require.Equal(t, entry.nodeType, bound)
		}

		// Which node types may attest is compiled into the messages, not stored,
		// so the catalog only has to register the tiers those messages name.
		require.Equal(t, []string{attestationtypes.NodeTypeTrust},
			(&attestationtypes.MsgAttestRwa{}).AllowedNodeTypes())
		for _, entry := range gaslessTestCatalog {
			require.Contains(t, (&attestationtypes.MsgAttestRwu{}).AllowedNodeTypes(), entry.nodeType,
				"registered tier %s cannot RWU-attest", entry.nodeType)
		}

		for _, entry := range gaslessTestCatalog {
			for _, action := range []string{licensetypes.ActionIssue, licensetypes.ActionRevoke} {
				has, err := env.app.LicenseKeeper.Grants.HasGrant(env.ctx, LicenseModuleOwner, action, entry.licenseType)
				require.NoError(t, err)
				require.True(t, has, "owner lacks %s grant for %s", action, entry.licenseType)
			}
		}

		// End to end through the real msg server: the owner issues a license of a
		// type it created. This is the assertion the earlier params-only test
		// could not make, and the one that fails if the type.create seed is
		// dropped.
		_, holder := env.newSigner()
		_, err := licensekeeper.NewMsgServerImpl(env.app.LicenseKeeper).IssueLicenses(env.ctx, &licensetypes.MsgIssueLicenses{
			Issuer: LicenseModuleOwner,
			Entries: []licensetypes.IssueLicenseEntry{{
				LicenseTypeId: nanoLicenseType,
				Holder:        holder.String(),
				StartDate:     "2025-01-01",
				Count:         1,
			}},
		})
		require.NoError(t, err)

		count, err := env.app.LicenseKeeper.CountActiveLicenses(env.ctx, holder.String(), countedLicenseTypes(), 0)
		require.NoError(t, err)
		require.Equal(t, uint64(1), count, "issued license is not counted toward activation")

		// The cap is live, not merely recorded. x/license checks supply before
		// writing anything, so an over-cap batch is rejected without issuing.
		_, err = licensekeeper.NewMsgServerImpl(env.app.LicenseKeeper).IssueLicenses(env.ctx, &licensetypes.MsgIssueLicenses{
			Issuer: LicenseModuleOwner,
			Entries: []licensetypes.IssueLicenseEntry{{
				LicenseTypeId: nanoLicenseType,
				Holder:        holder.String(),
				StartDate:     "2025-01-01",
				Count:         200_001,
			}},
		})
		require.ErrorIs(t, err, licensetypes.ErrMaxSupplyReached)

		stillOne, err := env.app.LicenseKeeper.CountActiveLicenses(env.ctx, holder.String(), countedLicenseTypes(), 0)
		require.NoError(t, err)
		require.Equal(t, count, stillOne, "rejected over-cap batch issued licenses anyway")

		// Chargeback: revoking the license frees its supply slot, so the node it
		// backed stops consuming supply and can be resold. The cap counts
		// outstanding licenses, not lifetime sales.
		nano, _, err := env.app.LicenseKeeper.GetLicenseType(env.ctx, nanoLicenseType)
		require.NoError(t, err)
		require.Equal(t, math.OneInt(), nano.ActiveCount)

		// Revocation is by explicit license id: collect the holder's active
		// ids for the type from the (holder, type, id) index.
		var revokeIDs []uint64
		err = env.app.LicenseKeeper.ActiveLicensesByHolder.Walk(env.ctx,
			collections.NewSuperPrefixedTripleRange[string, string, uint64](holder.String(), nanoLicenseType),
			func(key collections.Triple[string, string, uint64]) (bool, error) {
				revokeIDs = append(revokeIDs, key.K3())
				return false, nil
			})
		require.NoError(t, err)
		require.Len(t, revokeIDs, 1)

		_, err = licensekeeper.NewMsgServerImpl(env.app.LicenseKeeper).RevokeLicenses(env.ctx, &licensetypes.MsgRevokeLicenses{
			Revoker:       LicenseModuleOwner,
			LicenseTypeId: nanoLicenseType,
			LicenseIds:    revokeIDs,
		})
		require.NoError(t, err)

		nano, _, err = env.app.LicenseKeeper.GetLicenseType(env.ctx, nanoLicenseType)
		require.NoError(t, err)
		require.True(t, nano.ActiveCount.IsZero(), "revocation must free the slot")
		require.Equal(t, math.OneInt(), nano.IssuedCount, "lifetime issuance still records the sale")

		// The revoked license no longer backs activation or attestation.
		afterRevoke, err := env.app.LicenseKeeper.CountActiveLicenses(env.ctx, holder.String(), countedLicenseTypes(), 0)
		require.NoError(t, err)
		require.Zero(t, afterRevoke)
	})

	// The gate's figures: the chain's options, and which msgs a zero-fee tx
	// may carry and how many of each.
	t.Run("fee-exempt msgs and limits", func(t *testing.T) {
		gate := env.app.FeeExemptGate
		require.Equal(t, feeexemptante.Options{
			BaseGas:     FeeExemptBaseGas,
			BaseTxBytes: FeeExemptBaseTxBytes,
			MaxGas:      700_000,
			MaxTxBytes:  50_000,
		}, gate.Options())

		perTx := map[string]uint64{}
		for _, m := range gate.Messages() {
			perTx[m.TypeURL] = m.MaxPerTx
		}
		require.Equal(t, map[string]uint64{
			sdk.MsgTypeURL(&networktypes.MsgActivateNode{}):     10,
			sdk.MsgTypeURL(&networktypes.MsgDeactivateNode{}):   10,
			sdk.MsgTypeURL(&networktypes.MsgUpdateNodeStatus{}): 1,
			sdk.MsgTypeURL(&attestationtypes.MsgAttestRwa{}):    1,
			sdk.MsgTypeURL(&attestationtypes.MsgAttestRwu{}):    1,
			sdk.MsgTypeURL(&distrotypes.MsgVote{}):              1,
		}, perTx)

		// Authorizing and revoking a voting agent pay a fee on TSC: the
		// distro module's optional list is not registered.
		for _, msg := range []sdk.Msg{
			&distrotypes.MsgAuthorizeVotingAgent{},
			&distrotypes.MsgRevokeVotingAgent{},
			&networktypes.MsgAuthorizeActivationKey{},
			&networktypes.MsgCreateNodeType{},
			&attestationtypes.MsgUpdateParams{},
			&banktypes.MsgSend{},
		} {
			require.False(t, gate.IsFeeExempt(sdk.MsgTypeURL(msg)), "%s must pay a fee", sdk.MsgTypeURL(msg))
		}

		// What the node software sends in one attestation window, at its
		// largest: one msg of each kind, each with MaxAttestationsPerMsg
		// entries, fits both ceilings with room to spare.
		rwa := &attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
		rwu := &attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
		l := gate.LimitsFor([]sdk.Msg{rwa, rwu})
		require.Less(t, FeeExemptBaseGas+l.MsgGas, FeeExemptMaxGas)
		require.Less(t, FeeExemptBaseTxBytes+l.MsgBytes, FeeExemptMaxTxBytes)
	})

	// The Cosmos ante chain's order: the caps before SetUpContextDecorator
	// hands out a gas meter, the fee floor wrapped in the zero-fee skip, and
	// admission after signature verification and the sequence increment.
	t.Run("ante order", func(t *testing.T) {
		opts := env.app.anteHandlerOptions(env.app.TxConfig(), 0)
		decs := chainante.CosmosDecorators(env.ctx, opts)
		names := make([]string, len(decs))
		index := map[string]int{}
		for i, d := range decs {
			names[i] = fmt.Sprintf("%T", d)
			if _, dup := index[names[i]]; !dup {
				index[names[i]] = i
			}
		}
		at := func(name string) int {
			i, ok := index[name]
			require.True(t, ok, "%s not in the chain %v", name, names)
			return i
		}
		caps := at("ante.capsDecorator")
		require.Less(t, caps, at("ante.SetUpContextDecorator"), names)
		skip := at("ante.skipIfZeroFeeDecorator")
		require.Equal(t, "cosmos.MinGasPriceDecorator", reflect.ValueOf(decs[skip]).FieldByName("wrapped").Elem().Type().String())
		require.Less(t, caps, skip)
		require.Less(t, caps, at("ante.DeductFeeDecorator"))
		admission := at("ante.admissionDecorator")
		require.Greater(t, admission, at("ante.SigVerificationDecorator"), names)
		require.Greater(t, admission, at("ante.IncrementSequenceDecorator"), names)
		// The distro memo check right after the SDK's memo check.
		require.Equal(t, at("ante.ValidateMemoDecorator")+1, at("ante.MemoDecorator"), names)

		// The options are refused without the gate or the dynamic fee
		// checker the gate delegates paid txs to.
		noGate := opts
		noGate.FeeExempt = nil
		require.ErrorContains(t, noGate.Validate(), "fee-exemption gate is required")
		noDynamic := opts
		noDynamic.DynamicFeeChecker = false
		require.ErrorContains(t, noDynamic.Validate(), "dynamic fee checker is required")
	})

	// The start-up check: every listed msg has a handler. A gate listing a
	// type URL with none fails it, and NewChainApp panics with its error.
	t.Run("fee-exempt msgs have handlers", func(t *testing.T) {
		router := env.app.MsgServiceRouter()
		require.NoError(t, checkFeeExemptHandlers(env.app.FeeExemptGate, router))

		msgs := append(attestationtypes.FeeExemptMessages(), feeexempt.Message{TypeURL: "/attestation.v1.MsgNoSuchMsg", MaxGas: 1_000, MaxBytes: 64, MaxPerTx: 1})
		g, err := feeexemptante.NewGate(env.app.FeeExemptGate.Options(), feeexemptante.Registration{Messages: msgs, Admission: env.app.AttestationKeeper})
		require.NoError(t, err)
		require.EqualError(t, checkFeeExemptHandlers(g, router), "fee-exempt message /attestation.v1.MsgNoSuchMsg has no message handler")
	})

	// A zero-fee tx of fee-exempt msgs passes the full ante chain despite
	// non-zero fee floors, and the admission quota is burned by the ante
	// itself — no msg handler ran here, which is exactly the property that
	// makes failing txs still burn quota.
	t.Run("zero-fee allowlisted admitted, quota burned", func(t *testing.T) {
		status := env.statusMsg(env.node)
		require.NoError(t, env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(status), nil, status)))
		require.Equal(t, uint64(1), env.statusCounter(env.node))

		require.NoError(t, env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(status), nil, status)))
		require.Equal(t, uint64(2), env.statusCounter(env.node))

		// No fees were deducted from the coin-less node.
		require.True(t, env.balance(env.node).IsZero())
	})

	// Smuggling a non-allowlisted msg into a zero-fee tx makes the whole tx
	// a regular paid tx, which the fee floors reject.
	t.Run("mixed tx rejected", func(t *testing.T) {
		before := env.statusCounter(env.node)
		bankSend := &banktypes.MsgSend{
			FromAddress: env.node.String(),
			ToAddress:   env.operator.String(),
			Amount:      sdk.NewCoins(sdk.NewInt64Coin(BaseDenom, 1)),
		}
		err := env.runAnte(env.signTx(env.nodePriv, nil, 250_000, nil, env.statusMsg(env.node), bankSend))
		require.Error(t, err)
		require.Contains(t, err.Error(), "fee")

		// The rejected tx burned no quota: it never reached admission.
		require.Equal(t, before, env.statusCounter(env.node))
	})

	// The gate's limits reject a zero-fee tx before a gas meter is handed
	// out: declared gas over the tx's limit or the chain's ceiling, more msgs
	// of a type than it allows, a msg over its type's size, a tx over its
	// size limit, and a tx whose msgs cannot be read from its bytes.
	t.Run("limits enforced", func(t *testing.T) {
		statusBefore, rwaBefore := env.statusCounter(env.node), env.rwaCounter(env.node)
		status := env.statusMsg(env.node)

		// Declared gas above the tx's limit: base gas plus its msgs' max gas.
		err := env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(status)+1, nil, status))
		require.ErrorIs(t, err, sdkerrors.ErrInvalidGasLimit)

		// The chain's ceiling: ten activations' figures add up past it, so
		// their tx's limit is the ceiling.
		ten := make([]sdk.Msg, 10)
		for i := range ten {
			_, node := env.newSigner()
			ten[i] = &networktypes.MsgActivateNode{
				ActivationAddress: env.key.String(), Operator: env.operator.String(),
				NodeAddress: node.String(), NodeType: trustNodeType,
			}
		}
		require.Equal(t, FeeExemptMaxGas, env.gasLimit(ten...))
		err = env.runAnte(env.signTx(env.keyPriv, nil, FeeExemptMaxGas+1, nil, ten...))
		require.ErrorIs(t, err, sdkerrors.ErrInvalidGasLimit)
		require.ErrorContains(t, err, "ceiling")

		// More msgs of a type than its max per tx. The quantity limits stand
		// in for the old cap of 10 msgs in total.
		eleven := append(append([]sdk.Msg(nil), ten...), ten[0])
		for _, msgs := range [][]sdk.Msg{
			{env.statusMsg(env.node), env.statusMsg(env.node)},
			{
				&attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: attestations(1)},
				&attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: attestations(1)},
			},
			{
				&attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: attestations(1)},
				&attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: attestations(1)},
			},
		} {
			err = env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(msgs...), nil, msgs...))
			require.ErrorIs(t, err, sdkerrors.ErrTooManySignatures)
		}
		err = env.runAnte(env.signTx(env.keyPriv, nil, env.gasLimit(eleven...), nil, eleven...))
		require.ErrorIs(t, err, sdkerrors.ErrTooManySignatures)

		// A msg over its type's max bytes: an attestation whose contract
		// addresses are at the chain's 128-byte limit is valid, but larger
		// than any attestation the node software sends.
		long := largestNodeAttestations()
		for i := range long {
			long[i].ContractAddress = fmt.Sprintf("%0*d", attestationtypes.MaxContractAddressLen, i)
		}
		oversized := &attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: long}
		require.NoError(t, oversized.ValidateBasic())
		err = env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(oversized), nil, oversized))
		require.ErrorIs(t, err, sdkerrors.ErrTxTooLarge)
		require.ErrorContains(t, err, "max bytes of the type")

		// A tx over its size limit: a memo the gate's msg checks do not see
		// takes a small status update's tx past base tx bytes plus the status
		// update's max bytes. The gate runs before the SDK's memo check.
		memo := strings.Repeat("m", int(env.app.FeeExemptGate.LimitsFor([]sdk.Msg{status}).Bytes))
		err = env.runAnte(env.signTxMemo(env.nodePriv, memo, env.gasLimit(status), status))
		require.ErrorIs(t, err, sdkerrors.ErrTxTooLarge)
		require.ErrorContains(t, err, "zero-fee tx is")

		// Without its bytes the gate cannot measure the msgs as sent.
		_, err = env.ante(env.ctx, env.signTx(env.nodePriv, nil, env.gasLimit(status), nil, status), false)
		require.ErrorIs(t, err, sdkerrors.ErrTxDecode)

		// None of the rejected txs reached admission.
		require.Equal(t, statusBefore, env.statusCounter(env.node))
		require.Equal(t, rwaBefore, env.rwaCounter(env.node))

		// A paid tx sails past every zero-fee limit, even one made only of
		// fee-exempt msgs, and skips admission: no quota is burned.
		gas := 10 * FeeExemptMaxGas
		fee := sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(int64(gas)).TruncateInt()))
		require.NoError(t, env.app.BankKeeper.SendCoins(env.ctx, env.operator, env.node, fee))
		paidStatus := env.signTx(env.nodePriv, fee, gas, nil, env.statusMsg(env.node), env.statusMsg(env.node))
		require.NoError(t, env.runAnte(paidStatus))
		require.Equal(t, statusBefore, env.statusCounter(env.node), "a paid tx skips admission")
		require.True(t, env.balance(env.node).IsZero(), "the paid tx paid its fee")

		paid := env.signTx(env.operatorPriv, fee, gas, nil, &banktypes.MsgSend{
			FromAddress: env.operator.String(),
			ToAddress:   env.node.String(),
			Amount:      sdk.NewCoins(sdk.NewInt64Coin(BaseDenom, 1)),
		})
		require.NoError(t, env.runAnte(paid))
	})

	// Signer standing is enforced at the ante, exhausted quotas reject at
	// admission, and the attestation msgs route to the attestation keeper.
	t.Run("admission standing and quota", func(t *testing.T) {
		// A signer with an account but no node record has no standing.
		strangerPriv, stranger := env.newSigner()
		strangerStatus := &networktypes.MsgUpdateNodeStatus{NodeAddress: stranger.String()}
		err := env.runAnte(env.signTx(strangerPriv, nil, env.gasLimit(strangerStatus), nil, strangerStatus))
		require.ErrorContains(t, err, "not found")

		// Exhaust node2's daily status quota.
		params, err := env.app.NetworkKeeper.GetParams(env.ctx)
		require.NoError(t, err)
		status2 := env.statusMsg(env.node2)
		for i := env.statusCounter(env.node2); i < params.StatusDailyLimit; i++ {
			require.NoError(t, env.runAnte(env.signTx(env.node2Priv, nil, env.gasLimit(status2), nil, status2)))
		}
		err = env.runAnte(env.signTx(env.node2Priv, nil, env.gasLimit(status2), nil, status2))
		require.ErrorContains(t, err, "quota")

		// The attestation route dispatches to the attestation keeper and
		// burns its counter.
		attest := &attestationtypes.MsgAttestRwa{
			NodeAddress: env.node.String(),
			Attestations: []attestationtypes.ContractAttestation{
				{ContractAddress: "0xaa", CurrentSupply: math.NewInt(1), BlockHeight: 1},
			},
		}
		require.NoError(t, env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(attest), nil, attest)))
		require.Equal(t, uint64(1), env.rwaCounter(env.node))

		// What the node software sends in one attestation window: one RWA
		// and one RWU in a tx, each burning its own counter.
		rwa := &attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
		rwu := &attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
		require.NoError(t, env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(rwa, rwu), nil, rwa, rwu)))
		require.Equal(t, uint64(2), env.rwaCounter(env.node))
		require.Equal(t, uint64(1), env.rwuCounter(env.node))

		// Exhaust the node's daily RWA quota; the next is rejected.
		attParams, err := env.app.AttestationKeeper.Params.Get(env.ctx)
		require.NoError(t, err)
		for i := env.rwaCounter(env.node); i < attParams.RwaDailyLimit; i++ {
			require.NoError(t, env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(attest), nil, attest)))
		}
		err = env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(attest), nil, attest))
		require.ErrorIs(t, err, attestationtypes.ErrQuotaExceeded)
	})

	// Regular txs pay exactly the fee semantics they always had.
	t.Run("paid path untouched", func(t *testing.T) {
		const gas = 200_000
		declared := sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(gas).TruncateInt()))
		send := &banktypes.MsgSend{
			FromAddress: env.operator.String(),
			ToAddress:   env.node.String(),
			Amount:      sdk.NewCoins(sdk.NewInt64Coin(BaseDenom, 1)),
		}

		// Zero fee on a paid msg is rejected by the floors.
		err := env.runAnte(env.signTx(env.operatorPriv, nil, gas, nil, send))
		require.Error(t, err)
		require.Contains(t, err.Error(), "fee")

		// An adequate fee passes, and without a dynamic-fee extension the
		// full declared fee is deducted (tip cap defaults to MaxInt64, so
		// the effective price is the fee cap).
		before := env.balance(env.operator)
		require.NoError(t, env.runAnte(env.signTx(env.operatorPriv, declared, gas, nil, send)))
		deducted := before.Sub(env.balance(env.operator))
		require.Equal(t, declared.AmountOf(BaseDenom), deducted)
	})

	// The ExtensionOptionDynamicFeeTx{MaxPriorityPrice: 0} semantics that
	// motivated charging the deauthorize cost in the msg handler: a tx can
	// declare an arbitrarily large fee yet only baseFee x gas is deducted,
	// so an ante check against the declared fee would be bypassable.
	t.Run("dynamic fee extension", func(t *testing.T) {
		const gas = 200_000
		// Declared fee: 1 TSC. Effective fee: baseFee x gas, orders of
		// magnitude smaller.
		declared := sdk.NewCoins(sdk.NewCoin(BaseDenom, math.NewIntWithDecimal(1, 18)))
		effective := env.baseFee.MulInt64(gas).Ceil().TruncateInt()

		deauthorize := &networktypes.MsgDeauthorizeActivationKey{
			Operator:          env.operator.String(),
			ActivationAddress: env.key.String(),
		}

		before := env.balance(env.operator)
		require.NoError(t, env.runAnte(env.signTx(env.operatorPriv, declared, gas, dynamicFeeExt(t), deauthorize)))
		deducted := before.Sub(env.balance(env.operator))

		require.Equal(t, effective, deducted, "only baseFee x gas is deducted under MaxPriorityPrice=0")
		require.True(t, deducted.LT(declared.AmountOf(BaseDenom)))

		// The extension does not open a fee bypass for gasless msgs either:
		// a zero-fee allowlisted tx carrying it still clears as gasless,
		// with no deduction.
		counterBefore := env.statusCounter(env.node)
		nodeBalanceBefore := env.balance(env.node)
		status := env.statusMsg(env.node)
		require.NoError(t, env.runAnte(env.signTx(env.nodePriv, nil, env.gasLimit(status), dynamicFeeExt(t), status)))
		require.Equal(t, counterBefore+1, env.statusCounter(env.node))
		require.Equal(t, nodeBalanceBefore, env.balance(env.node))
	})
}
