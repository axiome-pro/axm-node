package wasm

import (
	"runtime/debug"

	modulev1 "github.com/axiome-pro/axm-node/api/axiome/wasm/module/v1"
	distributionkeeper "github.com/axiome-pro/axm-node/x/distribution/keeper"
	stakingKeeper "github.com/axiome-pro/axm-node/x/staking/keeper"
	exportedtypes "github.com/axiome-pro/axm-node/x/wasm/types"
	"cosmossdk.io/core/appmodule"
	"cosmossdk.io/core/store"
	"cosmossdk.io/depinject"
	"github.com/CosmWasm/wasmd/x/wasm"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	"github.com/CosmWasm/wasmd/x/wasm/simulation"
	"github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvm "github.com/CosmWasm/wasmvm/v2"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/codec"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
)

func init() {
	appmodule.Register(&modulev1.Module{}, appmodule.Provide(
		ProvideWasmKeeper,
		ProvideWasmModule,
		ProvideAminoJSONSignMode,
	))
}

var (
	_ module.AppModuleBasic       = wasm.AppModuleBasic{}
	_ exportedtypes.StakingKeeper = stakingKeeper.Keeper{}
	_ types.StakingKeeper         = exportedtypes.WrappedStakingKeeper{}
)

// availableCapabilities are those of v2.3.0 plus cosmwasm_2_0 to cosmwasm_2_2,
// which wasmvm v2.3 supports. The IBC features they bring are rejected by
// ibc_guard.go; QueryRequest::Grpc gets the same allowlist as Stargate.
var availableCapabilities = []string{
	"iterator", "staking", "distribution", "stargate",
	"cosmwasm_1_1", "cosmwasm_1_2", "cosmwasm_1_3", "cosmwasm_1_4",
	"cosmwasm_2_0", "cosmwasm_2_1", "cosmwasm_2_2",
}

type ModuleInputs struct {
	depinject.In

	Config        *modulev1.Module
	StoreService  store.KVStoreService
	Cdc           codec.Codec
	MessageRouter baseapp.MessageRouter
	QueryRouter   *baseapp.GRPCQueryRouter

	AccountKeeper types.AccountKeeper
	BankKeeper    types.BankKeeper

	Options servertypes.AppOptions `optional:"true"`

	DistrKeeper   distributionkeeper.Keeper
	StakingKeeper exportedtypes.StakingKeeper

	ValidatorSetSource wasmkeeper.ValidatorSetSource
	SimBankKeeper      simulation.BankKeeper
}

type ModuleOutputs struct {
	depinject.Out

	WasmKeper wasmkeeper.Keeper
}

// ProvideWasmKeeper builds the wasm keeper of the app. The keeper has no IBC
// keepers: contracts cannot use IBC (ibc_guard.go).
func ProvideWasmKeeper(in ModuleInputs) (ModuleOutputs, error) {
	var homeDir = "."

	// an address, as in the other modules: with the module name the keeper
	// rejected every message of x/vote ("invalid authority; expected vote")
	authority := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	if in.Config.Authority != "" {
		authority = authtypes.NewModuleAddressOrBech32Address(in.Config.Authority).String()
	}

	if in.Options == nil {
		return ModuleOutputs{}, nil
	}

	// only the app of a node loads the library: the CLI builds no keeper and
	// still shows the version of the loaded one (axmd q wasm libwasmvm-version)
	info, _ := debug.ReadBuildInfo()
	if err := checkLibwasmvm(info, wasmvm.LibwasmvmVersion); err != nil {
		return ModuleOutputs{}, err
	}
	if v := in.Options.Get(flags.FlagHome); v != nil {
		homeDir, _ = v.(string)
	}
	nodeCfg, err := nodeConfig(in.Options)
	if err != nil {
		return ModuleOutputs{}, err
	}

	// wasmd limits the call depth of contracts (CWA-2024-005, also through
	// replies since CWA-2025-007) and simulates storing code without writing it
	// (CWA-2024-009): the fixes the fork carried for wasmd v0.50 are built in.
	k := wasmkeeper.NewKeeper(
		in.Cdc,
		in.StoreService,
		in.AccountKeeper,
		in.BankKeeper,
		exportedtypes.WrappedStakingKeeper{Keeper: in.StakingKeeper},
		exportedtypes.WrappedDistributionKeeper{Keeper: distributionkeeper.NewQuerier(in.DistrKeeper)},
		nil, // ICS4 wrapper
		nil, // channel keeper
		nil, // ICS-20 transfer port source
		in.MessageRouter,
		in.QueryRouter,
		homeDir,
		nodeCfg,
		types.VMConfig{},
		availableCapabilities,
		authority,
		wasmkeeper.WithMessageEncoders(axmMessageEncoders(in.Cdc)),
		wasmkeeper.WithQueryPlugins(&wasmkeeper.QueryPlugins{
			Stargate: wasmkeeper.AcceptListStargateQuerier(stargateQueryAllowlist(), in.QueryRouter, in.Cdc),
			Grpc:     wasmkeeper.AcceptListGrpcQuerier(stargateQueryAllowlist(), in.QueryRouter, in.Cdc),
			IBC:      rejectIBCQuery,
		}),
		wasmkeeper.WithWasmEngineDecorator(rejectIBCContracts),
	)

	return ModuleOutputs{WasmKeper: k}, nil
}

func ProvideWasmModule(
	keeper wasmkeeper.Keeper,
	cdc codec.Codec,
	storeService store.KVStoreService,
	validatorSetSource wasmkeeper.ValidatorSetSource,
	accountKeeper types.AccountKeeper,
	simBankKeeper simulation.BankKeeper,
) appmodule.AppModule {
	return appModule{
		AppModule: wasm.NewAppModule(
			cdc,
			&keeper,
			validatorSetSource,
			accountKeeper,
			simBankKeeper,
			nil,
			nil,
		),
		// wasmkeeper.Querier(&keeper), with the smart queries reporting their gas
		querier: wasmkeeper.NewGrpcQuerier(cdc, storeService, smartQueryGasKeeper{ViewKeeper: &keeper}, keeper.QueryGasLimit()),
	}
}
