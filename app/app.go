package app

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	autocliv1 "cosmossdk.io/api/cosmos/autocli/v1"
	reflectionv1 "cosmossdk.io/api/cosmos/reflection/v1"
	"cosmossdk.io/client/v2/autocli"
	"cosmossdk.io/core/appmodule"
	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	"cosmossdk.io/x/evidence"
	evidencekeeper "cosmossdk.io/x/evidence/keeper"
	evidencetypes "cosmossdk.io/x/evidence/types"
	"cosmossdk.io/x/feegrant"
	feegrantkeeper "cosmossdk.io/x/feegrant/keeper"
	feegrantmodule "cosmossdk.io/x/feegrant/module"
	"cosmossdk.io/x/nft"
	nftkeeper "cosmossdk.io/x/nft/keeper"
	nftmodule "cosmossdk.io/x/nft/module"
	"cosmossdk.io/x/upgrade"
	upgradekeeper "cosmossdk.io/x/upgrade/keeper"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	chainante "github.com/TrustedSmartChain/tsc/v4/app/ante"
	"github.com/TrustedSmartChain/tsc/v4/app/hooks"
	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
	docs "github.com/TrustedSmartChain/tsc/v4/client/docs"
	lockupprecompile "github.com/TrustedSmartChain/tsc/v4/precompiles/lockup"
	lockup "github.com/TrustedSmartChain/tsc/v4/x/lockup"
	lockupkeeper "github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
	lockuptypes "github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
	abci "github.com/cometbft/cometbft/abci/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/client/grpc/cmtservice"
	nodeservice "github.com/cosmos/cosmos-sdk/client/grpc/node"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	runtimeservices "github.com/cosmos/cosmos-sdk/runtime/services"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/cosmos/cosmos-sdk/server/api"
	"github.com/cosmos/cosmos-sdk/server/config"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkmempool "github.com/cosmos/cosmos-sdk/types/mempool"
	"github.com/cosmos/cosmos-sdk/types/module"
	"github.com/cosmos/cosmos-sdk/types/msgservice"
	signingtype "github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/version"
	"github.com/cosmos/cosmos-sdk/x/auth"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	"github.com/cosmos/cosmos-sdk/x/auth/posthandler"
	authsims "github.com/cosmos/cosmos-sdk/x/auth/simulation"
	authtx "github.com/cosmos/cosmos-sdk/x/auth/tx"
	txmodule "github.com/cosmos/cosmos-sdk/x/auth/tx/config"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/auth/vesting"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	authzkeeper "github.com/cosmos/cosmos-sdk/x/authz/keeper"
	authzmodule "github.com/cosmos/cosmos-sdk/x/authz/module"
	"github.com/cosmos/cosmos-sdk/x/bank"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/cosmos-sdk/x/consensus"
	consensusparamkeeper "github.com/cosmos/cosmos-sdk/x/consensus/keeper"
	consensusparamtypes "github.com/cosmos/cosmos-sdk/x/consensus/types"
	distr "github.com/cosmos/cosmos-sdk/x/distribution"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/cosmos/cosmos-sdk/x/epochs"
	epochskeeper "github.com/cosmos/cosmos-sdk/x/epochs/keeper"
	epochstypes "github.com/cosmos/cosmos-sdk/x/epochs/types"
	"github.com/cosmos/cosmos-sdk/x/genutil"
	genutiltypes "github.com/cosmos/cosmos-sdk/x/genutil/types"
	"github.com/cosmos/cosmos-sdk/x/gov"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/cosmos/cosmos-sdk/x/params"
	paramskeeper "github.com/cosmos/cosmos-sdk/x/params/keeper"
	paramstypes "github.com/cosmos/cosmos-sdk/x/params/types"
	"github.com/cosmos/cosmos-sdk/x/slashing"
	slashingkeeper "github.com/cosmos/cosmos-sdk/x/slashing/keeper"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	"github.com/cosmos/cosmos-sdk/x/staking"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	evmante "github.com/cosmos/evm/ante"
	antetypes "github.com/cosmos/evm/ante/types"
	evmencoding "github.com/cosmos/evm/encoding"
	evmaddress "github.com/cosmos/evm/encoding/address"
	evmmempool "github.com/cosmos/evm/mempool"
	precompiletypes "github.com/cosmos/evm/precompiles/types"
	srvflags "github.com/cosmos/evm/server/flags"
	"github.com/cosmos/evm/utils"
	"github.com/cosmos/evm/x/erc20"
	erc20keeper "github.com/cosmos/evm/x/erc20/keeper"
	erc20types "github.com/cosmos/evm/x/erc20/types"
	"github.com/cosmos/evm/x/feemarket"
	feemarketkeeper "github.com/cosmos/evm/x/feemarket/keeper"
	feemarkettypes "github.com/cosmos/evm/x/feemarket/types"
	ibccallbackskeeper "github.com/cosmos/evm/x/ibc/callbacks/keeper"
	"github.com/cosmos/evm/x/vm"
	evmkeeper "github.com/cosmos/evm/x/vm/keeper"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/cosmos/gogoproto/proto"
	ica "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts"
	icacontroller "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/controller"
	icacontrollerkeeper "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/controller/keeper"
	icacontrollertypes "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/controller/types"
	icahost "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/host"
	icahostkeeper "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/host/keeper"
	icahosttypes "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/host/types"
	icatypes "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/types"
	ibccallbacks "github.com/cosmos/ibc-go/v10/modules/apps/callbacks"
	transfer "github.com/cosmos/ibc-go/v10/modules/apps/transfer"
	transferkeeper "github.com/cosmos/ibc-go/v10/modules/apps/transfer/keeper"
	ibctransfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	ibc "github.com/cosmos/ibc-go/v10/modules/core"
	ibcclienttypes "github.com/cosmos/ibc-go/v10/modules/core/02-client/types"
	ibcconnectiontypes "github.com/cosmos/ibc-go/v10/modules/core/03-connection/types"
	porttypes "github.com/cosmos/ibc-go/v10/modules/core/05-port/types"
	ibcexported "github.com/cosmos/ibc-go/v10/modules/core/exported"
	ibckeeper "github.com/cosmos/ibc-go/v10/modules/core/keeper"
	ibctm "github.com/cosmos/ibc-go/v10/modules/light-clients/07-tendermint"
	feeexemptante "github.com/nodelabs-sdk/nodelabs/feeexempt/ante"
	distro "github.com/nodelabs-sdk/nodelabs/x/distro"
	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	license "github.com/nodelabs-sdk/nodelabs/x/license"
	licensekeeper "github.com/nodelabs-sdk/nodelabs/x/license/keeper"
	licenseprecompile "github.com/nodelabs-sdk/nodelabs/x/license/precompile"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"
	network "github.com/nodelabs-sdk/nodelabs/x/network"
	networkkeeper "github.com/nodelabs-sdk/nodelabs/x/network/keeper"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"
	"google.golang.org/protobuf/reflect/protoregistry"

	attestationmodule "github.com/TrustedSmartChain/tsc/v4/x/attestation"
	attestationkeeper "github.com/TrustedSmartChain/tsc/v4/x/attestation/keeper"
	attestationtypes "github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
	tscdistromodule "github.com/TrustedSmartChain/tsc/v4/x/tscdistro"
	tscdistrokeeper "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/keeper"
	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"

	"github.com/ethereum/go-ethereum/common"
	_ "github.com/ethereum/go-ethereum/eth/tracers/js"
	_ "github.com/ethereum/go-ethereum/eth/tracers/native"
	"github.com/spf13/cast"
)

const (
	appName      = "tscd"
	NodeDir      = ".tsc"
	Bech32Prefix = "tsc"
)

func init() {
	// manually update the power reduction based on the base denom unit (10^18)
	sdk.DefaultPowerReduction = utils.AttoPowerReduction
}

// These constants are derived from the above variables.
var (
	// DefaultNodeHome default home directories for appd
	DefaultNodeHome = os.ExpandEnv("$HOME/") + NodeDir

	CoinType uint32 = 60

	BaseDenomUnit int64 = 18

	BaseDenom    = "aTSC"
	DisplayDenom = "TSC"

	// Bech32PrefixAccAddr defines the Bech32 prefix of an account's address
	Bech32PrefixAccAddr = Bech32Prefix
	// Bech32PrefixAccPub defines the Bech32 prefix of an account's public key
	Bech32PrefixAccPub = Bech32Prefix + sdk.PrefixPublic
	// Bech32PrefixValAddr defines the Bech32 prefix of a validator's operator address
	Bech32PrefixValAddr = Bech32Prefix + sdk.PrefixValidator + sdk.PrefixOperator
	// Bech32PrefixValPub defines the Bech32 prefix of a validator's operator public key
	Bech32PrefixValPub = Bech32Prefix + sdk.PrefixValidator + sdk.PrefixOperator + sdk.PrefixPublic
	// Bech32PrefixConsAddr defines the Bech32 prefix of a consensus node address
	Bech32PrefixConsAddr = Bech32Prefix + sdk.PrefixValidator + sdk.PrefixConsensus
	// Bech32PrefixConsPub defines the Bech32 prefix of a consensus node public key
	Bech32PrefixConsPub = Bech32Prefix + sdk.PrefixValidator + sdk.PrefixConsensus + sdk.PrefixPublic
)

// module account permissions. The distro module's two accounts are added
// from its own list in init: distro with Minter (rewards are minted on
// claim) and distro_bonds, which holds the challenge bonds, with Burner, so
// a parameter change can switch slashed bonds to burning without an upgrade
// (the TSC design's Technical reference, section 6). Both are blocked from
// ordinary transfers, as every account here is (BlockedAddresses).
var maccPerms = map[string][]string{
	authtypes.FeeCollectorName:     nil,
	distrtypes.ModuleName:          nil,
	stakingtypes.BondedPoolName:    {authtypes.Burner, authtypes.Staking},
	stakingtypes.NotBondedPoolName: {authtypes.Burner, authtypes.Staking},
	govtypes.ModuleName:            {authtypes.Burner},
	nft.ModuleName:                 nil,
	ibctransfertypes.ModuleName:    {authtypes.Minter, authtypes.Burner},
	icatypes.ModuleName:            nil,
	evmtypes.ModuleName:            {authtypes.Minter, authtypes.Burner},
	feemarkettypes.ModuleName:      nil,
	erc20types.ModuleName:          {authtypes.Minter, authtypes.Burner},
}

func init() {
	maps.Copy(maccPerms, distrotypes.ModuleAccountPermissions(true))
}

// wasmStoreKey is x/wasm's store key, spelled out because the module is no
// longer a dependency. The v4.1 upgrade (CosmWasm removal) emptied the store
// but left it mounted, and it stays mounted: the app hash commits to every
// mounted store, so unmounting it is a store change that every node would
// have to make at the same upgrade height.
const wasmStoreKey = "wasm"

// retiredModuleAccounts are module accounts left in state by modules this
// binary no longer runs. They are kept blocked (see BlockedAddresses).
var retiredModuleAccounts = []string{
	"wasm", // x/wasm, removed in v4.1
	"mint", // x/mint, removed in v4.2: the supply is fixed (the distro module is the only issuer)
}

var (
	_ runtime.AppI            = (*ChainApp)(nil)
	_ servertypes.Application = (*ChainApp)(nil)
)

// ChainApp extended ABCI application
type ChainApp struct {
	*baseapp.BaseApp
	legacyAmino       *codec.LegacyAmino
	appCodec          codec.Codec
	txConfig          client.TxConfig
	interfaceRegistry types.InterfaceRegistry

	// keys to access the substores
	keys  map[string]*storetypes.KVStoreKey
	tkeys map[string]*storetypes.TransientStoreKey

	// keepers
	AccountKeeper         authkeeper.AccountKeeper
	BankKeeper            bankkeeper.Keeper
	StakingKeeper         *stakingkeeper.Keeper
	SlashingKeeper        slashingkeeper.Keeper
	DistrKeeper           distrkeeper.Keeper
	GovKeeper             govkeeper.Keeper
	UpgradeKeeper         *upgradekeeper.Keeper
	ParamsKeeper          paramskeeper.Keeper
	AuthzKeeper           authzkeeper.Keeper
	EvidenceKeeper        evidencekeeper.Keeper
	FeeGrantKeeper        feegrantkeeper.Keeper
	NFTKeeper             nftkeeper.Keeper
	ConsensusParamsKeeper consensusparamkeeper.Keeper
	EpochsKeeper          epochskeeper.Keeper

	// IBC keepers
	IBCKeeper           *ibckeeper.Keeper
	TransferKeeper      transferkeeper.Keeper
	CallbackKeeper      ibccallbackskeeper.ContractKeeper
	ICAControllerKeeper icacontrollerkeeper.Keeper
	ICAHostKeeper       icahostkeeper.Keeper

	// Cosmos EVM keepers
	FeeMarketKeeper feemarketkeeper.Keeper
	EVMKeeper       *evmkeeper.Keeper
	Erc20Keeper     erc20keeper.Keeper
	EVMMempool      *evmmempool.ExperimentalEVMMempool

	// Custom keepers
	DistroKeeper      distrokeeper.Keeper
	LockupKeeper      lockupkeeper.Keeper
	LicenseKeeper     licensekeeper.Keeper
	NetworkKeeper     networkkeeper.Keeper
	AttestationKeeper attestationkeeper.Keeper
	// TSCDistroKeeper is TSC's own additions to the distro module
	// (x/tscdistro), in its own store, tscdistro: the Nano reward releases
	// at prefix 104, the distro keeper's claim check, and the release
	// message gated on TSC's own distro action.
	TSCDistroKeeper tscdistrokeeper.Keeper

	// distroFirstDay is the first date the distro module's types were built
	// with (distro_first_dates.go); the v4.3 upgrade checks it.
	distroFirstDay uint32
	// distroChainKnown is whether the app was built for a chain ID (from its
	// genesis file or --chain-id). It is not for the throwaway app the CLI
	// builds, whose first date is only today's fallback, so its basic
	// manager does not check a genesis against its types (distroModuleBasic).
	distroChainKnown bool

	// FeeExemptGate decides which transactions are zero-fee. It is built
	// once from the network, attestation and distro modules' lists
	// (feeExemptRegistrations, feeexempt.go) and the ante handler takes all of its fee-exemption pieces from it.
	FeeExemptGate *feeexemptante.Gate

	// the module manager
	ModuleManager      *module.Manager
	BasicModuleManager module.BasicManager

	// simulation manager
	sm *module.SimulationManager

	// module configurator
	configurator module.Configurator
	once         sync.Once

	// pending tx listeners for json-rpc
	pendingTxListeners []evmante.PendingTxListener
}

// NewChainApp returns a reference to an initialized ChainApp.
func NewChainApp(
	logger log.Logger,
	db dbm.DB,
	traceStore io.Writer,
	loadLatest bool,
	appOpts servertypes.AppOptions,
	baseAppOptions ...func(*baseapp.BaseApp),
) *ChainApp {

	// In test builds this clears cosmos/evm's set-once global chain config so
	// multi-app test binaries work; in production it is a no-op.
	resetEVMChainConfig()

	// The EVM (EIP-155) chain id comes from the suffix of the chain id in the
	// genesis file ("tsc_8878788-1" -> 8878788), so every node signs with the
	// value genesis dictates; a --chain-id flag is only checked against it.
	// See ResolveEVMChainID for the fallbacks. The throwaway app built in
	// cmd/tscd/root.go for the encoding config has no genesis and lands on the
	// cosmos/evm default, which is the one value SetChainConfig lets the real
	// app overwrite later in the same process.
	evmChainID := mustResolveEVMChainID(appOpts)
	encodingConfig := evmencoding.MakeConfig(evmChainID)

	appCodec := encodingConfig.Codec
	legacyAmino := encodingConfig.Amino
	interfaceRegistry := encodingConfig.InterfaceRegistry
	txConfig := encodingConfig.TxConfig

	bApp := baseapp.NewBaseApp(
		appName,
		logger,
		db,
		LegacyAwareTxDecoder(encodingConfig.TxConfig.TxDecoder(), encodingConfig.TxConfig),
		baseAppOptions...,
	)
	bApp.SetCommitMultiStoreTracer(traceStore)
	bApp.SetVersion(version.Version)
	bApp.SetInterfaceRegistry(interfaceRegistry)
	bApp.SetTxEncoder(txConfig.TxEncoder())

	keys := storetypes.NewKVStoreKeys(
		authtypes.StoreKey,
		banktypes.StoreKey,
		stakingtypes.StoreKey,
		distrtypes.StoreKey,
		slashingtypes.StoreKey,
		govtypes.StoreKey,
		paramstypes.StoreKey,
		consensusparamtypes.StoreKey,
		upgradetypes.StoreKey,
		feegrant.StoreKey,
		evidencetypes.StoreKey,
		authzkeeper.StoreKey,
		nftkeeper.StoreKey,
		epochstypes.StoreKey,
		// IBC keys
		ibcexported.StoreKey,
		ibctransfertypes.StoreKey,
		icahosttypes.StoreKey,
		icacontrollertypes.StoreKey,
		// Cosmos EVM store keys
		evmtypes.StoreKey,
		feemarkettypes.StoreKey,
		erc20types.StoreKey,
		// Custom keys
		distrotypes.StoreKey,
		lockuptypes.StoreKey,
		licensetypes.StoreKey,
		networktypes.StoreKey,
		attestationtypes.StoreKey,
		// TSC's own additions to the distro module, added by v4.3
		// (v4_3StoreUpgrades).
		tscdistrotypes.StoreKey,
		// x/wasm's store, kept mounted with no module behind it (see
		// wasmStoreKey).
		wasmStoreKey,
	)
	// The distro module's transient store (transient_distro) holds, for one
	// block, the rewards admitted zero-fee claims will pay. TSC turns
	// zero-fee claims off (DistroConfig), but the keeper needs the store
	// either way. A transient store is not committed, so the v4.3 upgrade
	// adds no store for it.
	tkeys := storetypes.NewTransientStoreKeys(paramstypes.TStoreKey, evmtypes.TransientKey, feemarkettypes.TransientKey, distrotypes.TransientStoreKey)

	// load state streaming if enabled
	if err := bApp.RegisterStreamingServices(appOpts, keys); err != nil {
		fmt.Printf("failed to load state streaming: %s", err)
		os.Exit(1)
	}

	app := &ChainApp{
		BaseApp:           bApp,
		legacyAmino:       legacyAmino,
		appCodec:          appCodec,
		txConfig:          txConfig,
		interfaceRegistry: interfaceRegistry,
		keys:              keys,
		tkeys:             tkeys,
	}

	// get authority address
	authAddr := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	app.ParamsKeeper = initParamsKeeper(appCodec, legacyAmino, keys[paramstypes.StoreKey], tkeys[paramstypes.TStoreKey])

	// set the BaseApp's parameter store
	app.ConsensusParamsKeeper = consensusparamkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[consensusparamtypes.StoreKey]),
		authAddr,
		runtime.EventService{},
	)
	bApp.SetParamStore(app.ConsensusParamsKeeper.ParamsStore)

	// add keepers
	app.AccountKeeper = authkeeper.NewAccountKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[authtypes.StoreKey]),
		authtypes.ProtoBaseAccount,
		maccPerms,
		evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32AccountAddrPrefix()),
		sdk.GetConfig().GetBech32AccountAddrPrefix(),
		authAddr,
		// Unordered transactions (v4.2): a Cosmos tx may set unordered=true and
		// a timeout_timestamp instead of a sequence. The SDK's sigverify ante
		// enforces the TTL (10 minute max) and nonce uniqueness, and x/auth's
		// PreBlocker prunes expired nonces. EVM txs keep their Ethereum nonces.
		authkeeper.WithUnorderedTransactions(true),
	)

	app.BankKeeper = bankkeeper.NewBaseKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[banktypes.StoreKey]),
		app.AccountKeeper,
		BlockedAddresses(),
		authAddr,
		logger,
	)

	// enable sign mode textual by overwriting the default tx config
	enabledSignModes := append(authtx.DefaultSignModes, signingtype.SignMode_SIGN_MODE_TEXTUAL)
	txConfigOpts := authtx.ConfigOptions{
		EnabledSignModes:           enabledSignModes,
		TextualCoinMetadataQueryFn: txmodule.NewBankKeeperCoinMetadataQueryFn(app.BankKeeper),
	}
	txConfig, err := authtx.NewTxConfigWithOptions(
		appCodec,
		txConfigOpts,
	)
	if err != nil {
		panic(err)
	}
	app.txConfig = NewLegacyAwareTxConfig(txConfig)

	app.StakingKeeper = stakingkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[stakingtypes.StoreKey]),
		app.AccountKeeper,
		app.BankKeeper,
		authAddr,
		evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32ValidatorAddrPrefix()),
		evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32ConsensusAddrPrefix()),
	)

	app.DistrKeeper = distrkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[distrtypes.StoreKey]),
		app.AccountKeeper,
		app.BankKeeper,
		app.StakingKeeper,
		authtypes.FeeCollectorName,
		authAddr,
	)

	app.SlashingKeeper = slashingkeeper.NewKeeper(
		appCodec,
		legacyAmino,
		runtime.NewKVStoreService(keys[slashingtypes.StoreKey]),
		app.StakingKeeper,
		authAddr,
	)

	app.FeeGrantKeeper = feegrantkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[feegrant.StoreKey]),
		app.AccountKeeper,
	)

	app.AuthzKeeper = authzkeeper.NewKeeper(
		runtime.NewKVStoreService(keys[authzkeeper.StoreKey]),
		appCodec,
		app.MsgServiceRouter(),
		app.AccountKeeper,
	)

	// get skipUpgradeHeights from the app options
	skipUpgradeHeights := map[int64]bool{}
	for _, h := range cast.ToIntSlice(appOpts.Get(server.FlagUnsafeSkipUpgrades)) {
		skipUpgradeHeights[int64(h)] = true
	}
	homePath := cast.ToString(appOpts.Get(flags.FlagHome))

	// set the governance module account as the authority for conducting upgrades
	app.UpgradeKeeper = upgradekeeper.NewKeeper(
		skipUpgradeHeights,
		runtime.NewKVStoreService(keys[upgradetypes.StoreKey]),
		appCodec,
		homePath,
		app.BaseApp,
		authAddr,
	)

	// Create IBC Keeper
	app.IBCKeeper = ibckeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[ibcexported.StoreKey]),
		app.GetSubspace(ibcexported.ModuleName),
		app.UpgradeKeeper,
		authAddr,
	)

	govConfig := govtypes.DefaultConfig()
	govKeeper := govkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[govtypes.StoreKey]),
		app.AccountKeeper,
		app.BankKeeper,
		app.StakingKeeper,
		app.DistrKeeper,
		// Proposal messages run with a marked context, so the lockup hooks'
		// lock check applies to them (see lockupkeeper.GovernanceRouter).
		lockupkeeper.NewGovernanceRouter(app.MsgServiceRouter()),
		govConfig,
		authAddr,
	)

	app.GovKeeper = *govKeeper.SetHooks(
		govtypes.NewMultiGovHooks(
		// register the governance hooks
		),
	)

	// Create NFT Keeper
	app.NFTKeeper = nftkeeper.NewKeeper(
		runtime.NewKVStoreService(keys[nftkeeper.StoreKey]),
		appCodec,
		app.AccountKeeper,
		app.BankKeeper,
	)

	// create evidence keeper with router
	evidenceKeeper := evidencekeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[evidencetypes.StoreKey]),
		app.StakingKeeper,
		app.SlashingKeeper,
		app.AccountKeeper.AddressCodec(),
		runtime.ProvideCometInfoService(),
	)
	// If evidence needs to be handled for the app, set routes in router here and seal
	app.EvidenceKeeper = *evidenceKeeper

	// Create the lockup Keeper
	app.LockupKeeper = lockupkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[lockuptypes.StoreKey]),
		logger,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		app.AccountKeeper,
		app.BankKeeper,
		app.StakingKeeper,
	)

	// Register the lockup send restriction on the bank keeper so that locked
	// tokens cannot be transferred via *any* path (Cosmos SDK msgs, EVM
	// native transfers, IBC, etc.).
	app.BankKeeper.AppendSendRestriction(app.LockupKeeper.SendRestrictionFn)

	// Register the staking hooks.
	// NOTE: stakingKeeper above is passed by reference, so that it will contain these hooks.
	// The lockup hooks refuse a reduction of a delegation below the locked
	// amount via any path (Cosmos SDK msgs, EVM staking precompile, authz,
	// governance proposals, queries such as eth_estimateGas), never in a
	// block-level context (slashing in BeginBlock).
	app.StakingKeeper.SetHooks(
		stakingtypes.NewMultiStakingHooks(
			app.DistrKeeper.Hooks(),
			app.SlashingKeeper.Hooks(),
			app.LockupKeeper.Hooks(),
			hooks.NewMinSelfDelegationHook(app.StakingKeeper),
		),
	)

	// Create Epochs keeper
	app.EpochsKeeper = epochskeeper.NewKeeper(
		runtime.NewKVStoreService(keys[epochstypes.StoreKey]),
		appCodec,
	)

	// Create the license Keeper. Ownership and grants are the module's own
	// state: the owner is a module parameter and grants live in the module's
	// store. Issuance creates holder accounts, so license holders can sign
	// their first (gasless) tx.
	app.LicenseKeeper = licensekeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[licensetypes.StoreKey]),
		logger,
		authAddr,
		app.AccountKeeper,
	)

	// Create the network Keeper. It consumes the license keeper (activation
	// limits count active node licenses) and, like license, owns its access
	// grants directly.
	// The keeper carries the values today's Node Software reads from the
	// Params query (FeeExemptLegacyGas, FeeExemptLegacyMsgs; feeexempt.go):
	// never stored, only returned by the query. Every copy of the keeper the
	// app hands on (its module, querier, msg server and migrations, and the
	// attestation and distro keepers) is taken after this, so all carry them.
	app.NetworkKeeper = networkkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[networktypes.StoreKey]),
		logger,
		authAddr,
		app.LicenseKeeper,
		app.AccountKeeper,
		app.BankKeeper,
		networkkeeper.WithLegacyGaslessParams(FeeExemptLegacyGas, FeeExemptLegacyMsgs),
	)

	// Create the attestation Keeper. It consumes the network keeper through a
	// narrow interface: node standing, activity touch, and the per-node-type
	// license gate. Which node types may attest is compiled into the messages
	// themselves, so nothing here reads the node type registry.
	app.AttestationKeeper = attestationkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[attestationtypes.StoreKey]),
		logger,
		authAddr,
		app.NetworkKeeper,
	)

	// Create the distro Keeper: TSC's coded config, its algorithms with their
	// distribution and reward types, limit rules, summary check and tree
	// format versions (distro_types.go, distro_limits.go), its algorithm in
	// effect from this chain's first date (distro_first_dates.go). It reads
	// x/network for voting agents, x/license for the license group's active
	// counts and x/staking for validator power and stake; slashed challenge
	// bonds may go to the community pool. NewKeeper refuses invalid config,
	// algorithms, summary or claim check reasons or tree formats; the
	// schedule and maximum supply are checked here against the values fixed
	// in code (checkDistroSchedule, D-19).
	// The error is not lost: a contradicting --chain-id is refused by
	// mustResolveEVMChainID above, and with no genesis file and no flag (the
	// throwaway app the CLI builds) there is no chain ID to have.
	distroChainID, chainIDErr := ChainIDFromOpts(appOpts)
	app.distroChainKnown = chainIDErr == nil && distroChainID != ""
	app.distroFirstDay, err = distroFirstDay(distroChainID, func() (time.Time, bool) { return genesisTimeFromOpts(appOpts) }, time.Now())
	if err != nil {
		panic(err)
	}
	if n := distroNetworkOf(distroChainID); n != nil && n.firstDate == "" {
		logger.Warn("the distro first date of this network is not set in this build; the v4.3 upgrade will refuse to run",
			"network", n.name, "chain_id", distroChainID)
	}
	// A chain outside the network table refuses to start with timing
	// overrides its v4.3 upgrade could not use (DistroLocalParams).
	if err := checkDistroLocalParamsAtStart(distroChainID); err != nil {
		panic(err)
	}
	distroLimitRules := distroLimits()
	// The config is the same on every chain (DistroConfig): there is no
	// supply setting besides the maximum supply, as the module checks every
	// paying claim against the schedule. NewKeeper validates it.
	distroCfg := distroConfig()
	// The node refuses to start unless the schedule gives the fixed amounts
	// on seven dates and the maximum supply is exactly 21,000,000 TSC (TSC
	// design decision D-19). It depends only on code, so every node and
	// every chain gets the same answer, before any block runs.
	if err := checkDistroSchedule(distroLimitRules, distroCfg); err != nil {
		panic(err)
	}
	// TSC's own additions to the distro module (x/tscdistro), today the
	// Nano reward releases, live in the module's own store, tscdistro,
	// never in the distro store. The keeper is built first, as it is the
	// claim check the distro keeper needs; its release message needs the
	// distro keeper's action check, which it is given once that keeper is
	// built (SetActionKeeper). The claim check reads only its own store, so
	// it does not depend on that.
	app.TSCDistroKeeper = tscdistrokeeper.NewKeeper(appCodec, runtime.NewKVStoreService(keys[tscdistrotypes.StoreKey]), app.AccountKeeper.AddressCodec(), app.LicenseKeeper)
	// The network's own parts come last, in the order the module names them
	// (the TSC design's Technical reference, section 6).
	app.DistroKeeper = distrokeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[distrotypes.StoreKey]),
		runtime.NewTransientStoreService(tkeys[distrotypes.TransientStoreKey]),
		logger,
		authAddr,
		app.NetworkKeeper,
		app.LicenseKeeper,
		app.StakingKeeper,
		distrotypes.BondKeepers{Bank: app.BankKeeper, Account: app.AccountKeeper, CommunityPool: app.DistrKeeper},
		distroCfg,
		// Algorithm 2, effective from the chain's first date (D-9).
		distroAlgorithms(app.distroFirstDay),
		// TSC's schedule and the two types' allocations (emission).
		distroLimitRules,
		// TSC's limits within Staking (D-20, D-21), with the reasons
		// tsc.staking.standard_over_limit, tsc.staking.extended_over_limit
		// and tsc.staking.validator_over_limit.
		distroSummary(),
		// TSC's claim check: a held Nano reward is refused until its start
		// date is 90 days past and released (D-17, the TSC design's
		// Technical reference, section 8.4), with the reasons
		// tsc.claim.too_early and tsc.claim.not_released, and every reward
		// of a wallet on hold is refused (D-26, section 10), with the reason
		// tsc.claim.wallet_hold. It lists all three so a claim can skip
		// them.
		app.TSCDistroKeeper,
		// TSC's own actions, which take no scope (the module refuses one):
		// tsc.rewards.nano.release (D-18),
		// tsc.rewards.wallet.hold and tsc.rewards.wallet.release (D-26).
		DistroNetworkActions(),
		// The SDK Tree Format versions (the module's D-173): version 1 from
		// the chain's first date. NewKeeper validates the list.
		DistroTreeFormats(app.distroFirstDay),
	)
	app.TSCDistroKeeper.SetActionKeeper(app.DistroKeeper)
	// The node's own distro query options, the distro.queries section of
	// its app.toml: the largest page of a paged query, and whether it
	// answers ModuleAudit, DistributionAudit, TallyPreview and
	// ChallengeSupport. Only the query service reads them, so nodes can
	// differ. A value the module refuses, such as a max-page-size below 100,
	// or the retired distro.queries.audit set to true, stops the node here,
	// with the reason.
	distroQueries, err := distrotypes.ReadQueryOptions(appOpts)
	if err == nil {
		err = app.DistroKeeper.SetQueryOptions(distroQueries)
	}
	if err != nil {
		panic(fmt.Sprintf("distro: the node cannot start: %s", err))
	}

	// Fee exemption. Every module with fee-exempt msgs registers them with
	// the keeper that admits them (feeexempt.go). The limits are code: the
	// base figures, the ceilings and each module's list. Nothing is stored.
	app.FeeExemptGate, err = app.newFeeExemptGate()
	if err != nil {
		panic(fmt.Sprintf("failed to build the fee-exemption gate: %s", err))
	}
	// The distro module refuses to start unless the gate exempts its vote,
	// and exempts its optional messages exactly as the config's
	// fee_exemptions say (both off on TSC).
	app.DistroKeeper.SetFeeExemptChecker(app.FeeExemptGate)

	// Cosmos EVM keepers
	app.FeeMarketKeeper = feemarketkeeper.NewKeeper(
		appCodec,
		authtypes.NewModuleAddress(govtypes.ModuleName),
		keys[feemarkettypes.StoreKey],
		tkeys[feemarkettypes.TransientKey],
	)

	// Set up EVM keeper
	tracer := cast.ToString(appOpts.Get(srvflags.EVMTracer))

	// NOTE: it's required to set up the EVM keeper before the ERC-20 keeper, because it is used in its instantiation.
	app.EVMKeeper = evmkeeper.NewKeeper(
		appCodec,
		keys[evmtypes.StoreKey],
		tkeys[evmtypes.TransientKey],
		keys,
		authtypes.NewModuleAddress(govtypes.ModuleName),
		app.AccountKeeper,
		app.BankKeeper,
		app.StakingKeeper,
		app.FeeMarketKeeper,
		&app.ConsensusParamsKeeper,
		&app.Erc20Keeper,
		evmChainID,
		tracer,
	).WithStaticPrecompiles(
		precompiletypes.DefaultStaticPrecompiles(
			*app.StakingKeeper,
			app.DistrKeeper,
			app.BankKeeper,
			&app.Erc20Keeper,
			&app.TransferKeeper,
			app.IBCKeeper.ChannelKeeper,
			app.GovKeeper,
			app.SlashingKeeper,
			appCodec,
		),
	)

	// Register the lockup precompile
	lockupPrecompile := lockupprecompile.NewPrecompile(
		app.LockupKeeper,
		lockupkeeper.NewMsgServerImpl(app.LockupKeeper),
		lockupkeeper.NewQuerier(app.LockupKeeper),
		app.StakingKeeper,
		app.BankKeeper,
	)
	app.EVMKeeper.RegisterStaticPrecompile(lockupPrecompile.Address(), lockupPrecompile)

	// Register the license precompile. It claims an application-reserved
	// address; RegisterStaticPrecompile would silently overwrite, so guard
	// against a future cosmos/evm release shipping a stock precompile there.
	if slices.Contains(evmtypes.AvailableStaticPrecompiles, licensetypes.PrecompileAddress) {
		panic(fmt.Sprintf("precompile address %s is already registered upstream", licensetypes.PrecompileAddress))
	}
	licensePrecompile := licenseprecompile.NewPrecompile(
		app.LicenseKeeper,
		evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32AccountAddrPrefix()),
		common.HexToAddress(licensetypes.PrecompileAddress),
	)
	app.EVMKeeper.RegisterStaticPrecompile(licensePrecompile.Address(), licensePrecompile)

	app.Erc20Keeper = erc20keeper.NewKeeper(
		keys[erc20types.StoreKey],
		appCodec,
		authtypes.NewModuleAddress(govtypes.ModuleName),
		app.AccountKeeper,
		app.BankKeeper,
		app.EVMKeeper,
		app.StakingKeeper,
		&app.TransferKeeper,
	)

	app.ICAHostKeeper = icahostkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[icahosttypes.StoreKey]),
		app.GetSubspace(icahosttypes.SubModuleName),
		app.IBCKeeper.ChannelKeeper,
		app.IBCKeeper.ChannelKeeper,
		app.AccountKeeper,
		app.MsgServiceRouter(),
		app.GRPCQueryRouter(),
		authAddr,
	)

	app.ICAControllerKeeper = icacontrollerkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[icacontrollertypes.StoreKey]),
		app.GetSubspace(icacontrollertypes.SubModuleName),
		app.IBCKeeper.ChannelKeeper,
		app.IBCKeeper.ChannelKeeper,
		app.MsgServiceRouter(),
		authAddr,
	)

	// instantiate IBC transfer keeper AFTER the ERC-20 keeper. cosmos/evm
	// v0.6 removed its transfer-keeper wrapper: this is ibc-go's keeper
	// directly, and ERC20 conversions now happen only in the ICS20 precompile.
	app.TransferKeeper = transferkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(keys[ibctransfertypes.StoreKey]),
		nil, // ICS4Wrapper: defaults to the channel keeper
		app.IBCKeeper.ChannelKeeper,
		app.IBCKeeper.ChannelKeeper,
		app.MsgServiceRouter(),
		app.AccountKeeper,
		app.BankKeeper,
		authAddr,
	)
	app.TransferKeeper.SetAddressCodec(evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32AccountAddrPrefix()))

	/*
		Create Transfer Stack

		transfer stack contains (from bottom to top):
			- IBC Callbacks Middleware (with EVM ContractKeeper)
			- ERC-20 Middleware
			- IBC Transfer

		SendPacket, since it is originating from the application to core IBC:
		 	transferKeeper.SendPacket ->  erc20.SendPacket -> callbacks.SendPacket -> channel.SendPacket

		RecvPacket, message that originates from core IBC and goes down to app, the flow is the other way
			channel.RecvPacket -> callbacks.OnRecvPacket -> erc20.OnRecvPacket -> transfer.OnRecvPacket
	*/

	// create IBC module from top to bottom of stack
	var transferStack porttypes.IBCModule

	transferStack = transfer.NewIBCModule(app.TransferKeeper)
	maxCallbackGas := uint64(1_000_000)
	transferStack = erc20.NewIBCMiddleware(app.Erc20Keeper, transferStack)
	app.CallbackKeeper = ibccallbackskeeper.NewKeeper(
		app.AccountKeeper,
		app.EVMKeeper,
		app.Erc20Keeper,
	)
	// ibc-go v10 callbacks middleware requires all args in constructor
	transferStack = ibccallbacks.NewIBCMiddleware(
		transferStack,
		app.IBCKeeper.ChannelKeeper,
		app.CallbackKeeper,
		maxCallbackGas,
	)

	// Create ICA module stacks
	icaControllerStack := icacontroller.NewIBCMiddleware(app.ICAControllerKeeper)
	icaHostStack := icahost.NewIBCModule(app.ICAHostKeeper)

	// Create static IBC router, add transfer route, then set and seal it
	ibcRouter := porttypes.NewRouter()
	ibcRouter.AddRoute(ibctransfertypes.ModuleName, transferStack)
	ibcRouter.AddRoute(icacontrollertypes.SubModuleName, icaControllerStack)
	ibcRouter.AddRoute(icahosttypes.SubModuleName, icaHostStack)
	app.IBCKeeper.SetRouter(ibcRouter)

	clientKeeper := app.IBCKeeper.ClientKeeper
	storeProvider := app.IBCKeeper.ClientKeeper.GetStoreProvider()
	tmLightClientModule := ibctm.NewLightClientModule(appCodec, storeProvider)
	clientKeeper.AddRoute(ibctm.ModuleName, &tmLightClientModule)

	// Override the ICS20 app module
	transferModule := transfer.NewAppModule(app.TransferKeeper)

	/****  Module Options ****/

	// The distro module reports version 3 (distroConsensusVersionOffset), in
	// the module manager and the basic manager alike.
	distroModule := distro.NewAppModule(appCodec, app.DistroKeeper).WithConsensusVersionOffset(distroConsensusVersionOffset)

	// NOTE: Any module instantiated in the module manager that is later modified
	// must be passed by reference here.
	app.ModuleManager = module.NewManager(
		genutil.NewAppModule(
			app.AccountKeeper,
			app.StakingKeeper,
			app, app.txConfig,
		),
		auth.NewAppModule(appCodec, app.AccountKeeper, authsims.RandomGenesisAccounts, nil),
		bank.NewAppModule(appCodec, app.BankKeeper, app.AccountKeeper, nil),
		feegrantmodule.NewAppModule(appCodec, app.AccountKeeper, app.BankKeeper, app.FeeGrantKeeper, app.interfaceRegistry),
		gov.NewAppModule(appCodec, &app.GovKeeper, app.AccountKeeper, app.BankKeeper, nil),
		nftmodule.NewAppModule(appCodec, app.NFTKeeper, app.AccountKeeper, app.BankKeeper, app.interfaceRegistry),
		slashing.NewAppModule(appCodec, app.SlashingKeeper, app.AccountKeeper, app.BankKeeper, app.StakingKeeper, nil, app.interfaceRegistry),
		distr.NewAppModule(appCodec, app.DistrKeeper, app.AccountKeeper, app.BankKeeper, app.StakingKeeper, nil),
		staking.NewAppModule(appCodec, app.StakingKeeper, app.AccountKeeper, app.BankKeeper, nil),
		upgrade.NewAppModule(app.UpgradeKeeper, app.AccountKeeper.AddressCodec()),
		evidence.NewAppModule(app.EvidenceKeeper),
		params.NewAppModule(app.ParamsKeeper),
		authzmodule.NewAppModule(appCodec, app.AuthzKeeper, app.AccountKeeper, app.BankKeeper, app.interfaceRegistry),
		consensus.NewAppModule(appCodec, app.ConsensusParamsKeeper),
		epochs.NewAppModule(app.EpochsKeeper),
		vesting.NewAppModule(app.AccountKeeper, app.BankKeeper),
		// IBC modules
		ibc.NewAppModule(app.IBCKeeper),
		ibctm.NewAppModule(tmLightClientModule),
		transferModule,
		ica.NewAppModule(&app.ICAControllerKeeper, &app.ICAHostKeeper),
		// Cosmos EVM modules
		vm.NewAppModule(app.EVMKeeper, app.AccountKeeper, app.BankKeeper, app.AccountKeeper.AddressCodec()),
		feemarket.NewAppModule(app.FeeMarketKeeper),
		erc20.NewAppModule(app.Erc20Keeper, app.AccountKeeper),
		// Custom modules
		distroModule,
		lockup.NewAppModule(appCodec, app.LockupKeeper),
		license.NewAppModule(appCodec, app.LicenseKeeper),
		network.NewAppModule(appCodec, app.NetworkKeeper),
		attestationmodule.NewAppModule(appCodec, app.AttestationKeeper),
		tscdistromodule.NewAppModule(appCodec, app.TSCDistroKeeper),
	)

	// BasicModuleManager defines the module BasicManager which is in charge of setting up basic,
	// non-dependant module elements, such as codec registration and genesis verification.
	// By overriding certain modules' AppModuleBasic, we can customize the default genesis
	// that is generated during `tscd init`.
	app.BasicModuleManager = module.NewBasicManagerFromManager(
		app.ModuleManager,
		map[string]module.AppModuleBasic{
			genutiltypes.ModuleName:     genutil.NewAppModuleBasic(genutiltypes.DefaultMessageValidator),
			stakingtypes.ModuleName:     stakingAppModuleBasic{},
			govtypes.ModuleName:         gov.NewAppModuleBasic(nil),
			ibctransfertypes.ModuleName: transfer.AppModuleBasic{},
			evmtypes.ModuleName:         evmAppModuleBasic{},
			banktypes.ModuleName:        bankAppModuleBasic{},
			// TSC's distro genesis, so `tscd init` writes one this app
			// accepts, and genesis validation without the types for an app
			// that does not know its chain.
			distrotypes.ModuleName: distroModuleBasic{AppModule: distroModule, checkTypes: app.distroChainKnown},
		},
	)
	app.BasicModuleManager.RegisterLegacyAminoCodec(legacyAmino)
	app.BasicModuleManager.RegisterInterfaces(interfaceRegistry)
	// The removed distro module's messages (distro.v1) stay decodable for
	// historical transactions; nothing handles them (app/legacydistro).
	legacydistro.RegisterLegacyAminoCodec(legacyAmino)
	legacydistro.RegisterInterfaces(interfaceRegistry)

	// NOTE: upgrade module is required to be prioritized
	app.ModuleManager.SetOrderPreBlockers(
		upgradetypes.ModuleName,
		authtypes.ModuleName,
		evmtypes.ModuleName,
	)

	// During begin block slashing happens after distr.BeginBlocker so that
	// there is nothing left over in the validator fee pool.
	app.ModuleManager.SetOrderBeginBlockers(
		epochstypes.ModuleName,
		// IBC modules
		ibcexported.ModuleName, ibctransfertypes.ModuleName,
		icatypes.ModuleName,
		// Cosmos EVM BeginBlockers
		erc20types.ModuleName, feemarkettypes.ModuleName,
		evmtypes.ModuleName, // NOTE: EVM BeginBlocker must come after FeeMarket BeginBlocker
		// SDK modules
		distrtypes.ModuleName, slashingtypes.ModuleName,
		evidencetypes.ModuleName, stakingtypes.ModuleName,
		authtypes.ModuleName, banktypes.ModuleName, govtypes.ModuleName,
		nft.ModuleName,
		genutiltypes.ModuleName, authz.ModuleName, feegrant.ModuleName,
		consensusparamtypes.ModuleName,
		vestingtypes.ModuleName,
		// Custom
		distrotypes.ModuleName,
		lockuptypes.ModuleName,
		licensetypes.ModuleName,
		networktypes.ModuleName,
		attestationtypes.ModuleName,
	)

	// NOTE: the feemarket module should go last in order of end blockers that are actually doing something,
	// to get the full block gas used.
	//
	// The distro module closes, at the end of each block, the distributions
	// whose last reward was claimed in it, so it comes after the Governance
	// Module, whose passed proposals can include a claim; no module after it
	// runs messages at the end of a block. The app does not start if the
	// order breaks that rule (ValidateEndBlockerOrder).
	endBlockerOrder := []string{
		banktypes.ModuleName,
		govtypes.ModuleName,
		stakingtypes.ModuleName,
		authtypes.ModuleName,
		// Cosmos EVM EndBlockers
		evmtypes.ModuleName, erc20types.ModuleName, feemarkettypes.ModuleName,
		// no-ops
		ibcexported.ModuleName, ibctransfertypes.ModuleName, icatypes.ModuleName,
		distrtypes.ModuleName, slashingtypes.ModuleName,
		genutiltypes.ModuleName, evidencetypes.ModuleName, authz.ModuleName,
		nft.ModuleName,
		feegrant.ModuleName, upgradetypes.ModuleName, consensusparamtypes.ModuleName,
		epochstypes.ModuleName,
		vestingtypes.ModuleName,
		// Custom
		distrotypes.ModuleName,
		lockuptypes.ModuleName,
		licensetypes.ModuleName,
		networktypes.ModuleName,
		attestationtypes.ModuleName,
	}
	if err := distrotypes.ValidateEndBlockerOrder(endBlockerOrder); err != nil {
		panic(err)
	}
	app.ModuleManager.SetOrderEndBlockers(endBlockerOrder...)

	// NOTE: The genutils module must occur after staking so that pools are
	// properly initialized with tokens from genesis accounts.
	genesisModuleOrder := []string{
		authtypes.ModuleName,
		banktypes.ModuleName,
		distrtypes.ModuleName,
		stakingtypes.ModuleName,
		slashingtypes.ModuleName,
		govtypes.ModuleName,
		ibcexported.ModuleName,
		icatypes.ModuleName,
		// Cosmos EVM modules
		// NOTE: feemarket module needs to be initialized before genutil module:
		// gentx transactions use MinGasPriceDecorator.AnteHandle
		evmtypes.ModuleName,
		feemarkettypes.ModuleName,
		erc20types.ModuleName,
		ibctransfertypes.ModuleName,
		genutiltypes.ModuleName,
		evidencetypes.ModuleName,
		authz.ModuleName,
		feegrant.ModuleName,
		nft.ModuleName,
		paramstypes.ModuleName,
		ibctransfertypes.ModuleName,
		ibcexported.ModuleName,
		icatypes.ModuleName,
		upgradetypes.ModuleName,
		vestingtypes.ModuleName,
		consensusparamtypes.ModuleName,
		epochstypes.ModuleName,
		// Custom
		lockuptypes.ModuleName,
		// The network module initializes after license because it consumes the
		// license keeper, and attestation after network. Each module imports
		// its own grants, so ordering no longer has to account for a separate
		// grant store validating scopes against license state.
		licensetypes.ModuleName,
		networktypes.ModuleName,
		attestationtypes.ModuleName,
		// The distro module after x/bank, whose balances it checks for the
		// bonds of open challenges, and after the modules it reads.
		distrotypes.ModuleName,
		// TSC's own additions to the distro module, in their own store.
		// After distro by convention only: neither reads the other's
		// store at genesis, so the code does not depend on the order.
		tscdistrotypes.ModuleName,
	}
	app.ModuleManager.SetOrderInitGenesis(genesisModuleOrder...)
	app.ModuleManager.SetOrderExportGenesis(genesisModuleOrder...)

	app.configurator = module.NewConfigurator(app.appCodec, app.MsgServiceRouter(), app.GRPCQueryRouter())
	if err := app.ModuleManager.RegisterServices(app.configurator); err != nil {
		panic(fmt.Sprintf("failed to register services in module manager: %s", err.Error()))
	}
	if err := checkFeeExemptHandlers(app.FeeExemptGate, app.MsgServiceRouter()); err != nil {
		panic(err)
	}

	// RegisterUpgradeHandlers is used for registering any on-chain upgrades.
	app.RegisterUpgradeHandlers()

	autocliv1.RegisterQueryServer(app.GRPCQueryRouter(), runtimeservices.NewAutoCLIQueryService(app.ModuleManager.Modules))

	reflectionSvc, err := runtimeservices.NewReflectionService()
	if err != nil {
		panic(err)
	}
	reflectionv1.RegisterReflectionServiceServer(app.GRPCQueryRouter(), reflectionSvc)

	// create the simulation manager and define the order of the modules for deterministic simulations
	overrideModules := map[string]module.AppModuleSimulation{
		authtypes.ModuleName: auth.NewAppModule(app.appCodec, app.AccountKeeper, authsims.RandomGenesisAccounts, nil),
	}
	app.sm = module.NewSimulationManagerFromAppModules(app.ModuleManager.Modules, overrideModules)
	app.sm.RegisterStoreDecoders()

	// initialize stores
	app.MountKVStores(keys)
	app.MountTransientStores(tkeys)

	maxGasWanted := cast.ToUint64(appOpts.Get(srvflags.EVMMaxTxGasWanted))

	// initialize BaseApp
	app.SetInitChainer(app.InitChainer)
	app.SetPreBlocker(app.PreBlocker)
	app.SetBeginBlocker(app.BeginBlocker)
	app.SetEndBlocker(app.EndBlocker)

	app.setAnteHandler(app.txConfig, maxGasWanted)

	// set the EVM priority nonce mempool
	if err := app.configureEVMMempool(appOpts, logger); err != nil {
		panic(fmt.Sprintf("failed to configure EVM mempool: %s", err.Error()))
	}

	app.setPostHandler()

	// At startup, after all modules have been registered, check that all proto
	// annotations are correct.
	var protoFiles *protoregistry.Files
	func() {
		defer func() {
			if r := recover(); r != nil {
				errMsg := fmt.Sprintf("%v", r)
				// Handle the specific case where old ORM proto descriptors are registered
				// but the orm.proto file doesn't exist (since ORM was removed from cosmos-sdk)
				if strings.Contains(errMsg, "cosmos/orm/v1/orm.proto") {
					fmt.Fprintln(os.Stderr, "Warning: Skipping proto validation due to legacy ORM descriptors. This is expected after upgrading from older cosmos-sdk versions.")
					protoFiles = nil // Skip validation
				} else {
					panic(r)
				}
			}
		}()
		protoFiles, _ = proto.MergedRegistry()
	}()
	if protoFiles != nil {
		err = msgservice.ValidateProtoAnnotations(protoFiles)
		if err != nil {
			// TODO: Once we switch to using protoreflect-based antehandlers, we might
			// want to panic here instead of logging a warning.
			fmt.Fprintln(os.Stderr, err.Error())
		}
	}

	if loadLatest {
		if err := app.LoadLatestVersion(); err != nil {
			logger.Error("error on loading last version", "err", err)
			os.Exit(1)
		}
	}

	return app
}

func (app *ChainApp) setAnteHandler(txConfig client.TxConfig, maxGasWanted uint64) {
	options := app.anteHandlerOptions(txConfig, maxGasWanted)
	if err := options.Validate(); err != nil {
		panic(err)
	}

	app.SetAnteHandler(chainante.NewAnteHandler(options))
}

// anteHandlerOptions returns the ante handler's options. Fee-exempt msgs
// (the network, attestation and distro modules' lists) ride the cosmos ante
// path with a zero fee, subject to the fee-exemption gate's limits and their
// modules' admission checks.
func (app *ChainApp) anteHandlerOptions(txConfig client.TxConfig, maxGasWanted uint64) chainante.HandlerOptions {
	return chainante.HandlerOptions{
		Cdc:                    app.appCodec,
		AccountKeeper:          app.AccountKeeper,
		BankKeeper:             app.BankKeeper,
		ExtensionOptionChecker: antetypes.HasDynamicFeeExtensionOption,
		EvmKeeper:              app.EVMKeeper,
		FeegrantKeeper:         app.FeeGrantKeeper,
		IBCKeeper:              app.IBCKeeper,
		FeeMarketKeeper:        app.FeeMarketKeeper,
		SignModeHandler:        txConfig.SignModeHandler(),
		SigGasConsumer:         evmante.SigVerificationGasConsumer,
		MaxTxGasWanted:         maxGasWanted,
		DynamicFeeChecker:      true,
		PendingTxListener:      app.onPendingTx,

		FeeExempt: app.FeeExemptGate,
	}
}

func (app *ChainApp) onPendingTx(hash common.Hash) {
	for _, listener := range app.pendingTxListeners {
		listener(hash)
	}
}

// RegisterPendingTxListener is used by json-rpc server to listen to pending transactions callback.
func (app *ChainApp) RegisterPendingTxListener(listener func(common.Hash)) {
	app.pendingTxListeners = append(app.pendingTxListeners, listener)
}

func (app *ChainApp) setPostHandler() {
	postHandler, err := posthandler.NewPostHandler(
		posthandler.HandlerOptions{},
	)
	if err != nil {
		panic(err)
	}

	app.SetPostHandler(postHandler)
}

func (app *ChainApp) configureEVMMempool(appOpts servertypes.AppOptions, logger log.Logger) error {
	// The experimental EVM mempool in cosmos-evm v0.5.1 requires complex configuration
	// with a context callback, tx config, client context, and additional keepers.
	// For now, we skip the custom mempool configuration and use the default SDK mempool.
	// To enable EVM mempool in the future, you would need to configure it in the root command
	// with proper client context and tx config setup.
	return nil
}

// Name returns the name of the App
func (app *ChainApp) Name() string { return app.BaseApp.Name() }

// PreBlocker application updates every pre block
func (app *ChainApp) PreBlocker(ctx sdk.Context, req *abci.RequestFinalizeBlock) (*sdk.ResponsePreBlock, error) {
	// Fork-style upgrades (no plan in state) are applied here, before the
	// upgrade module's own PreBlock runs. See upgrades.go.
	app.applyForkUpgrades(ctx)
	return app.ModuleManager.PreBlock(ctx)
}

// BeginBlocker application updates every begin block
func (app *ChainApp) BeginBlocker(ctx sdk.Context) (sdk.BeginBlock, error) {
	return app.ModuleManager.BeginBlock(ctx)
}

// EndBlocker application updates every end block
func (app *ChainApp) EndBlocker(ctx sdk.Context) (sdk.EndBlock, error) {
	return app.ModuleManager.EndBlock(ctx)
}

func (app *ChainApp) FinalizeBlock(req *abci.RequestFinalizeBlock) (*abci.ResponseFinalizeBlock, error) {
	return app.BaseApp.FinalizeBlock(req)
}

func (app *ChainApp) Configurator() module.Configurator {
	return app.configurator
}

// InitChainer application update at chain initialization
func (app *ChainApp) InitChainer(ctx sdk.Context, req *abci.RequestInitChain) (*abci.ResponseInitChain, error) {
	var genesisState GenesisState
	if err := json.Unmarshal(req.AppStateBytes, &genesisState); err != nil {
		panic(err)
	}

	// Reject any genesis that seeds validators below the chain-wide
	// min_self_delegation floor. The runtime hook does not fire on genesis
	// import, so this is the only enforcement point for that path.
	if rawStaking, ok := genesisState[stakingtypes.ModuleName]; ok {
		var stakingGen stakingtypes.GenesisState
		app.appCodec.MustUnmarshalJSON(rawStaking, &stakingGen)
		if err := hooks.ValidateStakingGenesis(&stakingGen); err != nil {
			panic(err)
		}
	}

	if err := app.UpgradeKeeper.SetModuleVersionMap(ctx, app.ModuleManager.GetVersionMap()); err != nil {
		panic(err)
	}

	return app.ModuleManager.InitGenesis(ctx, app.appCodec, genesisState)
}

// LoadHeight loads a particular height
func (app *ChainApp) LoadHeight(height int64) error {
	return app.LoadVersion(height)
}

// LegacyAmino returns legacy amino codec.
func (app *ChainApp) LegacyAmino() *codec.LegacyAmino {
	return app.legacyAmino
}

// AppCodec returns app codec.
func (app *ChainApp) AppCodec() codec.Codec {
	return app.appCodec
}

// InterfaceRegistry returns ChainApp's InterfaceRegistry
func (app *ChainApp) InterfaceRegistry() types.InterfaceRegistry {
	return app.interfaceRegistry
}

// TxConfig returns ChainApp's TxConfig
func (app *ChainApp) TxConfig() client.TxConfig {
	return app.txConfig
}

// AutoCliOpts returns the autocli options for the app.
func (app *ChainApp) AutoCliOpts() autocli.AppOptions {
	modules := make(map[string]appmodule.AppModule, 0)
	for _, m := range app.ModuleManager.Modules {
		if moduleWithName, ok := m.(module.HasName); ok {
			moduleName := moduleWithName.Name()
			if appModule, ok := moduleWithName.(appmodule.AppModule); ok {
				modules[moduleName] = appModule
			}
		}
	}

	return autocli.AppOptions{
		Modules:               modules,
		ModuleOptions:         runtimeservices.ExtractAutoCLIOptions(app.ModuleManager.Modules),
		AddressCodec:          evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32AccountAddrPrefix()),
		ValidatorAddressCodec: evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32ValidatorAddrPrefix()),
		ConsensusAddressCodec: evmaddress.NewEvmCodec(sdk.GetConfig().GetBech32ConsensusAddrPrefix()),
	}
}

// DefaultGenesis returns a default genesis from the registered AppModuleBasic's.
func (app *ChainApp) DefaultGenesis() map[string]json.RawMessage {
	genesis := app.BasicModuleManager.DefaultGenesis(app.appCodec)

	evmGenState := NewEVMGenesisState()
	genesis[evmtypes.ModuleName] = app.appCodec.MustMarshalJSON(evmGenState)

	erc20GenState := NewErc20GenesisState()
	genesis[erc20types.ModuleName] = app.appCodec.MustMarshalJSON(erc20GenState)

	stakingGenState := NewStakingGenesisState()
	genesis[stakingtypes.ModuleName] = app.appCodec.MustMarshalJSON(stakingGenState)

	bankGenState := NewBankGenesisState()
	genesis[banktypes.ModuleName] = app.appCodec.MustMarshalJSON(bankGenState)

	return genesis
}

// GetKey returns the KVStoreKey for the provided store key.
func (app *ChainApp) GetKey(storeKey string) *storetypes.KVStoreKey {
	return app.keys[storeKey]
}

// GetStoreKeys returns all the stored store keys.
func (app *ChainApp) GetStoreKeys() []storetypes.StoreKey {
	keys := make([]storetypes.StoreKey, 0, len(app.keys))
	for _, key := range app.keys {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].Name() < keys[j].Name()
	})
	return keys
}

// GetSubspace returns a param subspace for a given module name.
//
// NOTE: This is solely to be used for testing purposes.
func (app *ChainApp) GetSubspace(moduleName string) paramstypes.Subspace {
	subspace, _ := app.ParamsKeeper.GetSubspace(moduleName)
	return subspace
}

// SimulationManager implements the SimulationApp interface
func (app *ChainApp) SimulationManager() *module.SimulationManager {
	return app.sm
}

// RegisterAPIRoutes registers all application module routes with the provided API server.
func (app *ChainApp) RegisterAPIRoutes(apiSvr *api.Server, apiConfig config.APIConfig) {
	clientCtx := apiSvr.ClientCtx
	// Register new tx routes from grpc-gateway.
	authtx.RegisterGRPCGatewayRoutes(clientCtx, apiSvr.GRPCGatewayRouter)

	// Register new CometBFT queries routes from grpc-gateway.
	cmtservice.RegisterGRPCGatewayRoutes(clientCtx, apiSvr.GRPCGatewayRouter)

	// Register node gRPC service for grpc-gateway.
	nodeservice.RegisterGRPCGatewayRoutes(clientCtx, apiSvr.GRPCGatewayRouter)

	// Register grpc-gateway routes for all modules.
	app.BasicModuleManager.RegisterGRPCGatewayRoutes(clientCtx, apiSvr.GRPCGatewayRouter)

	// register cosmos SDK swagger at /swagger/
	if err := server.RegisterSwaggerAPI(apiSvr.ClientCtx, apiSvr.Router, apiConfig.Swagger); err != nil {
		panic(err)
	}

	// register custom modules swagger at /docs/
	if apiConfig.Swagger {
		root, err := fs.Sub(docs.SwaggerUI, "swagger-ui")
		if err != nil {
			panic(err)
		}
		staticServer := http.StripPrefix("/docs/", http.FileServer(http.FS(root)))
		apiSvr.Router.PathPrefix("/docs/").Handler(staticServer)
	}
}

// RegisterTxService implements the Application.RegisterTxService method.
func (app *ChainApp) RegisterTxService(clientCtx client.Context) {
	authtx.RegisterTxService(app.BaseApp.GRPCQueryRouter(), clientCtx, app.BaseApp.Simulate, app.interfaceRegistry)
}

// RegisterTendermintService implements the Application.RegisterTendermintService method.
func (app *ChainApp) RegisterTendermintService(clientCtx client.Context) {
	cmtApp := server.NewCometABCIWrapper(app)
	cmtservice.RegisterTendermintService(
		clientCtx,
		app.BaseApp.GRPCQueryRouter(),
		app.interfaceRegistry,
		cmtApp.Query,
	)
}

func (app *ChainApp) RegisterNodeService(clientCtx client.Context, cfg config.Config) {
	nodeservice.RegisterNodeService(clientCtx, app.GRPCQueryRouter(), cfg)
}

// GetMaccPerms returns a copy of the module account permissions
func GetMaccPerms() map[string][]string {
	dupMaccPerms := make(map[string][]string)
	for k, v := range maccPerms {
		dupMaccPerms[k] = v
	}
	return dupMaccPerms
}

// BlockedAddresses returns all the app's blocked account addresses.
func BlockedAddresses() map[string]bool {
	blockedAddrs := make(map[string]bool)

	for acc := range GetMaccPerms() {
		blockedAddrs[authtypes.NewModuleAddress(acc).String()] = true
	}

	// allow the following addresses to receive funds
	delete(blockedAddrs, authtypes.NewModuleAddress(govtypes.ModuleName).String())

	// Module accounts of removed modules stay blocked: they still exist in
	// state, and nothing could ever move funds back out of them.
	for _, acc := range retiredModuleAccounts {
		blockedAddrs[authtypes.NewModuleAddress(acc).String()] = true
	}

	blockedPrecompilesHex := append(evmtypes.AvailableStaticPrecompiles, //nolint:gocritic
		lockupprecompile.LockupPrecompileAddress,
		licensetypes.PrecompileAddress,
	)
	for _, precompile := range blockedPrecompilesHex {
		blockedAddrs[utils.EthHexToCosmosAddr(precompile).String()] = true
	}

	return blockedAddrs
}

// initParamsKeeper init params keeper and its subspaces
func initParamsKeeper(appCodec codec.BinaryCodec, legacyAmino *codec.LegacyAmino, key, tkey storetypes.StoreKey) paramskeeper.Keeper {
	paramsKeeper := paramskeeper.NewKeeper(appCodec, legacyAmino, key, tkey)

	// register the key tables for legacy param subspaces
	keyTable := ibcclienttypes.ParamKeyTable()
	keyTable.RegisterParamSet(&ibcconnectiontypes.Params{})
	paramsKeeper.Subspace(ibcexported.ModuleName).WithKeyTable(keyTable)
	paramsKeeper.Subspace(ibctransfertypes.ModuleName).WithKeyTable(ibctransfertypes.ParamKeyTable())
	paramsKeeper.Subspace(icacontrollertypes.SubModuleName).WithKeyTable(icacontrollertypes.ParamKeyTable())
	paramsKeeper.Subspace(icahosttypes.SubModuleName).WithKeyTable(icahosttypes.ParamKeyTable())
	paramsKeeper.Subspace(lockuptypes.ModuleName)

	return paramsKeeper
}

// GetIBCKeeper implements the TestingApp interface.
func (app *ChainApp) GetIBCKeeper() *ibckeeper.Keeper {
	return app.IBCKeeper
}

func (app *ChainApp) GetEVMKeeper() *evmkeeper.Keeper {
	return app.EVMKeeper
}

func (app *ChainApp) GetErc20Keeper() *erc20keeper.Keeper {
	return &app.Erc20Keeper
}

func (app *ChainApp) GetBankKeeper() bankkeeper.Keeper {
	return app.BankKeeper
}

func (app *ChainApp) GetFeeMarketKeeper() *feemarketkeeper.Keeper {
	return &app.FeeMarketKeeper
}

func (app *ChainApp) GetFeeGrantKeeper() feegrantkeeper.Keeper {
	return app.FeeGrantKeeper
}

func (app *ChainApp) GetConsensusParamsKeeper() consensusparamkeeper.Keeper {
	return app.ConsensusParamsKeeper
}

func (app *ChainApp) GetAccountKeeper() authkeeper.AccountKeeper {
	return app.AccountKeeper
}

func (app *ChainApp) GetDistrKeeper() distrkeeper.Keeper {
	return app.DistrKeeper
}

func (app *ChainApp) GetStakingKeeper() *stakingkeeper.Keeper {
	return app.StakingKeeper
}

func (app *ChainApp) GetCallbackKeeper() ibccallbackskeeper.ContractKeeper {
	return app.CallbackKeeper
}

func (app *ChainApp) GetTransferKeeper() transferkeeper.Keeper {
	return app.TransferKeeper
}

func (app *ChainApp) GetMempool() sdkmempool.ExtMempool {
	return app.EVMMempool
}

// SetClientCtx sets the client context on the app.
// This is used by the EVM server to provide client context for EVM mempool.
func (app *ChainApp) SetClientCtx(clientCtx client.Context) {
	// Store the client context for use by the EVM mempool
	// Currently this is a no-op since we're not using the experimental EVM mempool
}

func (app *ChainApp) GetAnteHandler() sdk.AnteHandler {
	return app.BaseApp.AnteHandler()
}

// GetTxConfig implements the TestingApp interface.
func (app *ChainApp) GetTxConfig() client.TxConfig {
	return app.txConfig
}

// Close unsubscribes from the CometBFT event bus and closes the mempool.
func (app *ChainApp) Close() error {
	var err error
	if m := app.EVMMempool; m != nil {
		app.Logger().Info("Shutting down mempool")
		err = m.Close()
	}

	msg := "Application gracefully shutdown"
	closeErr := app.BaseApp.Close()
	if closeErr != nil {
		err = closeErr
	}

	if err == nil {
		app.Logger().Info(msg)
	} else {
		app.Logger().Error(msg, "error", err)
	}

	return err
}
