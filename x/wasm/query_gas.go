package wasm

import (
	"context"

	storetypes "cosmossdk.io/store/types"
	"github.com/CosmWasm/wasmd/x/wasm"
	"github.com/CosmWasm/wasmd/x/wasm/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	gogogrpc "github.com/cosmos/gogoproto/grpc"
	"google.golang.org/grpc"
)

// SmartQueryGas collects the gas of the smart queries made in a query from
// outside the chain. wasmd runs a smart query on a gas meter of its own, limited
// by the smart query gas limit, so its gas never reaches the meter of the query;
// the app adds it to the gas it reports for the query (app/query_gas.go).
type SmartQueryGas struct {
	consumed storetypes.Gas
}

type smartQueryGasKey struct{}

// WithSmartQueryGas returns ctx with a collector for the gas of the smart
// queries made in it. Only the queries of the app carry one: in transactions
// and blocks the wasm query service behaves exactly as wasmd's.
func WithSmartQueryGas(ctx sdk.Context) (sdk.Context, *SmartQueryGas) {
	g := &SmartQueryGas{}
	return ctx.WithValue(smartQueryGasKey{}, g), g
}

// Consumed returns the gas of the smart queries made so far.
func (g *SmartQueryGas) Consumed() storetypes.Gas {
	return g.consumed
}

// smartQueryGasKeeper is the keeper of the wasm query service: it hands the gas
// of every smart query to the collector of the query, if there is one.
type smartQueryGasKeeper struct {
	types.ViewKeeper
}

func (k smartQueryGasKeeper) QuerySmart(ctx context.Context, contractAddr sdk.AccAddress, req []byte) ([]byte, error) {
	if g, ok := ctx.Value(smartQueryGasKey{}).(*SmartQueryGas); ok {
		// the meter SmartContractState created for this query; read after the
		// query, also when it runs out of gas
		meter := sdk.UnwrapSDKContext(ctx).GasMeter()
		defer func() { g.consumed += meter.GasConsumed() }()
	}
	return k.ViewKeeper.QuerySmart(ctx, contractAddr, req)
}

// appModule is the wasmd module with its query service on smartQueryGasKeeper.
type appModule struct {
	wasm.AppModule
	querier types.QueryServer
}

func (am appModule) RegisterServices(cfg module.Configurator) {
	am.AppModule.RegisterServices(querierConfigurator{Configurator: cfg, querier: am.querier})
}

// querierConfigurator registers the wasm query service with the querier of
// appModule in place of wasmd's; the rest goes to the configurator as is.
type querierConfigurator struct {
	module.Configurator
	querier types.QueryServer
}

func (c querierConfigurator) QueryServer() gogogrpc.Server {
	return querierServer{Server: c.Configurator.QueryServer(), querier: c.querier}
}

type querierServer struct {
	gogogrpc.Server
	querier types.QueryServer
}

func (s querierServer) RegisterService(sd *grpc.ServiceDesc, impl any) {
	if sd.HandlerType == (*types.QueryServer)(nil) {
		impl = s.querier
	}
	s.Server.RegisterService(sd, impl)
}
