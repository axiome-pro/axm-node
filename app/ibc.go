package app

import (
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/types/module"
	paramstypes "github.com/cosmos/cosmos-sdk/x/params/types"
	"github.com/spf13/cobra"

	ratelimit "github.com/cosmos/ibc-apps/modules/rate-limiting/v10"
	ratelimitkeeper "github.com/cosmos/ibc-apps/modules/rate-limiting/v10/keeper"
	ratelimittypes "github.com/cosmos/ibc-apps/modules/rate-limiting/v10/types"
	ibctransfer "github.com/cosmos/ibc-go/v10/modules/apps/transfer"
	ibctransferkeeper "github.com/cosmos/ibc-go/v10/modules/apps/transfer/keeper"
	ibctransfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	ibc "github.com/cosmos/ibc-go/v10/modules/core"
	porttypes "github.com/cosmos/ibc-go/v10/modules/core/05-port/types"
	ibcapi "github.com/cosmos/ibc-go/v10/modules/core/api"
	ibcexported "github.com/cosmos/ibc-go/v10/modules/core/exported"
	ibckeeper "github.com/cosmos/ibc-go/v10/modules/core/keeper"
	solomachine "github.com/cosmos/ibc-go/v10/modules/light-clients/06-solomachine"
	ibctm "github.com/cosmos/ibc-go/v10/modules/light-clients/07-tendermint"
)

// ibcStoreKeys are the store keys added by IBC. They are listed here so that the
// upgrade handler and the wiring below cannot drift apart. ibc-go v10 has no
// capability module, so there is no capability store.
var ibcStoreKeys = []string{
	ibcexported.StoreKey,
	ibctransfertypes.StoreKey,
	ratelimittypes.StoreKey,
}

// setupIBC wires the IBC core module, ICS-20 transfer and the rate limits of
// transfers into the application.
//
// These modules cannot be declared in app.yaml: ibc-go ships no depinject module
// configs in any released version, so they are constructed by hand and attached
// with the runtime hooks the SDK provides for exactly this case,
// runtime.App.RegisterStores and runtime.App.RegisterModules.
//
// It must be called after appBuilder.Build and before app.Load, because
// RegisterStores mounts the new stores and Load is what reads them.
func (app *AxmApp) setupIBC(appCodec codec.Codec, authority string) error {
	ibcKey := storetypes.NewKVStoreKey(ibcexported.StoreKey)
	transferKey := storetypes.NewKVStoreKey(ibctransfertypes.StoreKey)
	ratelimitKey := storetypes.NewKVStoreKey(ratelimittypes.StoreKey)

	if err := app.RegisterStores(ibcKey, transferKey, ratelimitKey); err != nil {
		return err
	}

	// The legacy param subspace is nil on purpose. It exists only so that chains
	// migrating from ibc-go v7 can read their old params; Axiome starts directly
	// on self-managed params, and the chain has no x/params module to hand over.
	app.IBCKeeper = ibckeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(ibcKey),
		nil,
		app.UpgradeKeeper,
		authority,
	)

	// The rate limits of transfers (x/ratelimit of ibc-apps, wired as in the
	// Cosmos Hub): a limit is a pair of a denom and a channel with the share of
	// the supply of the denom that may leave and enter through the channel in a
	// window of hours. Limits are added by the authority; a channel without a
	// limit is not limited. The params of the module are empty, so the legacy
	// subspace is a zero value that is never read.
	app.RatelimitKeeper = *ratelimitkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(ratelimitKey),
		paramstypes.Subspace{},
		authority,
		app.BankKeeper,
		app.IBCKeeper.ChannelKeeper,
		app.IBCKeeper.ClientKeeper,
		app.IBCKeeper.ChannelKeeper,
	)

	// The packets transfer sends go through the rate limits before the channel:
	// SendPacket: transfer -> ratelimit -> IBC core.
	app.TransferKeeper = ibctransferkeeper.NewKeeper(
		appCodec,
		runtime.NewKVStoreService(transferKey),
		nil,
		app.RatelimitKeeper,
		app.IBCKeeper.ChannelKeeper,
		app.MsgServiceRouter(),
		app.AccountKeeper,
		app.BankKeeper,
		authority,
	)

	// Light client implementations are separate modules. The IBC core module
	// does not pull them in, so without this the chain accepts no client at all:
	// MsgCreateClient fails to decode with "unable to resolve type URL
	// /ibc.lightclients.tendermint.v1.ClientState", and the client keeper has no
	// route to verify headers with.
	for _, lc := range ibcLightClientBasics() {
		lc.RegisterInterfaces(app.interfaceRegistry)
		lc.RegisterLegacyAminoCodec(app.legacyAmino)
	}
	clientKeeper := app.IBCKeeper.ClientKeeper
	storeProvider := clientKeeper.GetStoreProvider()
	tmLightClient := ibctm.NewLightClientModule(appCodec, storeProvider)
	clientKeeper.AddRoute(ibctm.ModuleName, &tmLightClient)
	smLightClient := solomachine.NewLightClientModule(appCodec, storeProvider)
	clientKeeper.AddRoute(solomachine.ModuleName, &smLightClient)

	ibcRouter := porttypes.NewRouter()
	// RecvPacket, acknowledgements and timeouts: IBC core -> ratelimit -> transfer.
	ibcRouter.AddRoute(ibctransfertypes.ModuleName,
		ratelimit.NewIBCMiddleware(app.RatelimitKeeper, ibctransfer.NewIBCModule(app.TransferKeeper)))
	app.IBCKeeper.SetRouter(ibcRouter)

	// IBC v2 (Eureka) is not enabled: the v2 router has no routes, so every v2
	// packet fails its transaction, instead of dereferencing a nil router.
	app.IBCKeeper.SetRouterV2(ibcapi.NewRouter())

	if err := app.RegisterModules(
		ibc.NewAppModule(app.IBCKeeper),
		ibctransfer.NewAppModule(app.TransferKeeper),
		newRatelimitModule(appCodec, app.RatelimitKeeper),
	); err != nil {
		return err
	}

	// x/upgrade captures the initial module version map through a depinject
	// invoker, which only sees modules declared in app.yaml. Without this the
	// modules above are absent from the stored version map, and the next upgrade
	// would treat them as newly added and run their InitGenesis again, wiping
	// live IBC state. Re-publishing the full map from the module manager fixes
	// that; the SDK explicitly allows for it in x/upgrade's InitGenesis.
	app.UpgradeKeeper.SetInitVersionMap(app.ModuleManager.GetVersionMap())

	return nil
}

// IBCModuleBasics returns the module basics for the manually wired IBC modules.
//
// The root command builds its BasicManager straight from the app config, which
// only knows about modules declared in app.yaml. Without this, `axmd init`
// produces a genesis with no IBC or transfer state, and the client cannot decode
// IBC messages.
func IBCModuleBasics() []module.AppModuleBasic {
	return append([]module.AppModuleBasic{
		ibc.AppModuleBasic{},
		ibctransfer.AppModuleBasic{},
		ratelimit.AppModuleBasic{},
	}, ibcLightClientBasics()...)
}

// IBCTxCommands and IBCQueryCommands return the CLI commands of the manually
// wired IBC modules. Module commands normally come from autocli, which is fed by
// the app config and therefore does not see these modules; without this the node
// ships IBC but offers no way to use it from the command line. x/ratelimit has
// queries only: its messages are signed by the authority, in an x/vote proposal.
func IBCTxCommands() []*cobra.Command {
	return []*cobra.Command{
		ibc.AppModuleBasic{}.GetTxCmd(),
		ibctransfer.AppModuleBasic{}.GetTxCmd(),
	}
}

func IBCQueryCommands() []*cobra.Command {
	return []*cobra.Command{
		ibc.AppModuleBasic{}.GetQueryCmd(),
		ibctransfer.AppModuleBasic{}.GetQueryCmd(),
		ratelimit.AppModuleBasic{}.GetQueryCmd(),
	}
}

// ibcLightClientBasics returns the light client implementations the chain
// accepts. Tendermint is what every Cosmos counterparty uses; solomachine is
// included because it costs nothing and the client keeper allows it by default.
func ibcLightClientBasics() []module.AppModuleBasic {
	return []module.AppModuleBasic{
		ibctm.AppModuleBasic{},
		solomachine.AppModuleBasic{},
	}
}
