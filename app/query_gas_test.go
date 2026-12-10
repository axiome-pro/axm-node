package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	appparams "github.com/axiome-pro/axm-node/app/params"
	sims "github.com/axiome-pro/axm-node/testutil/sims"
	axmwasm "github.com/axiome-pro/axm-node/x/wasm"
	"github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v2/types"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	grpctypes "github.com/cosmos/cosmos-sdk/types/grpc"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	gogogrpc "github.com/cosmos/gogoproto/grpc"
	gogoproto "github.com/cosmos/gogoproto/proto"
)

const (
	balancePath = "/cosmos.bank.v1beta1.Query/Balance"
	smartPath   = "/cosmwasm.wasm.v1.Query/SmartContractState"
)

// queryCase is a gRPC query and the height header it is sent with ("" for none).
type queryCase struct {
	name   string
	path   string
	req    gogoproto.Message
	res    func() gogoproto.Message
	height string
}

// The gRPC server and ABCI answer as with the registration of baseapp, and
// report the gas of each query, the gas of smart queries included.
func TestQueryGas(t *testing.T) {
	env := setupWasmTestEnv(t)
	// queries read the committed state
	env.ctx.MultiStore().(storetypes.CacheMultiStore).Write()
	_, err := env.app.Commit()
	require.NoError(t, err)

	smart := func(contract sdk.AccAddress, msg testdata.ReflectQueryMsg) *wasmtypes.QuerySmartContractStateRequest {
		bz, err := json.Marshal(msg)
		require.NoError(t, err)
		return &wasmtypes.QuerySmartContractStateRequest{Address: contract.String(), QueryData: bz}
	}
	owner := smart(env.contract, testdata.ReflectQueryMsg{Owner: &struct{}{}})
	// the contract queries the chain in turn
	chain := smart(env.contract, testdata.ReflectQueryMsg{Chain: &testdata.ChainQuery{Request: &wasmvmtypes.QueryRequest{
		Bank: &wasmvmtypes.BankQuery{Balance: &wasmvmtypes.BalanceQuery{Address: env.owner.String(), Denom: appparams.DefaultBondDenom}},
	}}})
	missing := smart(sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address()), testdata.ReflectQueryMsg{Owner: &struct{}{}})
	balance := &banktypes.QueryBalanceRequest{Address: env.owner.String(), Denom: appparams.DefaultBondDenom}
	newBalance := func() gogoproto.Message { return &banktypes.QueryBalanceResponse{} }
	newSmart := func() gogoproto.Message { return &wasmtypes.QuerySmartContractStateResponse{} }

	// the gas of a smart query, metered apart as wasmd meters it
	smartGas := func(req *wasmtypes.QuerySmartContractStateRequest) storetypes.Gas {
		ctx, err := env.app.CreateQueryContext(0, false)
		require.NoError(t, err)
		ctx = ctx.WithGasMeter(storetypes.NewGasMeter(env.app.WasmKeeper.QueryGasLimit()))
		_, err = env.app.WasmKeeper.QuerySmart(ctx, sdk.MustAccAddressFromBech32(req.Address), req.QueryData)
		require.NoError(t, err)
		return ctx.GasMeter().GasConsumed()
	}

	viaBaseapp := grpcConn(t, env.app.interfaceRegistry, func(s gogogrpc.Server) {
		env.app.BaseApp.RegisterGRPCServerWithSkipCheckHeader(s, false)
	})
	viaApp := grpcConn(t, env.app.interfaceRegistry, func(s gogogrpc.Server) {
		env.app.RegisterGRPCServerWithSkipCheckHeader(s, false)
	})

	grpcGas := map[string]storetypes.Gas{}
	for _, c := range []queryCase{
		{name: "balance", path: balancePath, req: balance, res: newBalance},
		{name: "balance at height 1", path: balancePath, req: balance, res: newBalance, height: "1"},
		{name: "smart", path: smartPath, req: owner, res: newSmart},
		{name: "smart querying the chain", path: smartPath, req: chain, res: newSmart},
		{name: "no contract", path: smartPath, req: missing, res: newSmart},
		{name: "invalid address", path: balancePath, req: &banktypes.QueryBalanceRequest{Address: "axm1x", Denom: "uaxm"}, res: newBalance},
		{name: "invalid height header", path: balancePath, req: balance, res: newBalance, height: "x"},
	} {
		t.Run("grpc "+c.name, func(t *testing.T) {
			want, wantHeader, wantErr := invokeQuery(viaBaseapp, c)
			got, header, err := invokeQuery(viaApp, c)
			if wantErr != nil {
				require.Error(t, err)
				require.Equal(t, status.Code(wantErr), status.Code(err))
				require.Equal(t, status.Convert(wantErr).Message(), status.Convert(err).Message())
			} else {
				require.NoError(t, err)
				require.Equal(t, want, got)
			}
			require.Equal(t, wantHeader.Get(grpctypes.GRPCBlockHeightHeader), header.Get(grpctypes.GRPCBlockHeightHeader))
			require.Empty(t, wantHeader.Get(QueryGasHeader))
			if c.height == "x" {
				return // rejected before the query
			}
			require.Len(t, header.Get(QueryGasHeader), 1)
			gas, err := strconv.ParseUint(header.Get(QueryGasHeader)[0], 10, 64)
			require.NoError(t, err)
			grpcGas[c.name] = gas
		})
	}
	// SmartContractState itself reads nothing: all its gas is the contract's
	require.Equal(t, smartGas(owner), grpcGas["smart"])
	require.Equal(t, smartGas(chain), grpcGas["smart querying the chain"])
	require.NotZero(t, grpcGas["balance"])
	require.Equal(t, grpcGas["balance"], grpcGas["balance at height 1"])
	// the contract reads its info before it fails
	require.NotZero(t, grpcGas["no contract"])
	// rejected before reading the state
	require.Zero(t, grpcGas["invalid address"])

	for _, c := range []struct {
		name string
		path string
		req  gogoproto.Message
	}{
		{"balance", balancePath, balance},
		{"smart", smartPath, owner},
		{"smart querying the chain", smartPath, chain},
		{"no contract", smartPath, missing},
		{"invalid address", balancePath, &banktypes.QueryBalanceRequest{Address: "axm1x", Denom: "uaxm"}},
	} {
		t.Run("abci "+c.name, func(t *testing.T) {
			data, err := env.app.appCodec.Marshal(c.req)
			require.NoError(t, err)
			want, err := env.app.BaseApp.Query(context.Background(), &abci.RequestQuery{Path: c.path, Data: data})
			require.NoError(t, err)
			got, err := env.app.Query(context.Background(), &abci.RequestQuery{Path: c.path, Data: data})
			require.NoError(t, err)

			require.Empty(t, want.Info)
			info := got.Info
			got.Info = ""
			require.Equal(t, want, got)
			require.Equal(t, queryGasInfo(grpcGas[c.name]), info)
		})
	}

	// other ABCI queries are BaseApp's
	want, err := env.app.BaseApp.Query(context.Background(), &abci.RequestQuery{Path: "/app/version"})
	require.NoError(t, err)
	got, err := env.app.Query(context.Background(), &abci.RequestQuery{Path: "/app/version"})
	require.NoError(t, err)
	require.Equal(t, want, got)

	// without the collector of a query, as in transactions and blocks, the
	// gas of a smart query stays on its own meter, as in wasmd
	ctx, err := env.app.CreateQueryContext(0, false)
	require.NoError(t, err)
	data, err := env.app.appCodec.Marshal(owner)
	require.NoError(t, err)
	_, err = env.app.GRPCQueryRouter().Route(smartPath)(ctx, &abci.RequestQuery{Data: data})
	require.NoError(t, err)
	require.Zero(t, ctx.GasMeter().GasConsumed())
}

// A query that exhausts query-gas-limit panics with ErrorOutOfGas on the meter
// of the query. As in baseapp, gRPC turns it into ErrOutOfGas and ABCI into
// ErrPanic; unlike baseapp, both report the gas consumed, above the limit.
func TestQueryGasOutOfGas(t *testing.T) {
	env := setupWasmTestEnv(t)
	env.ctx.MultiStore().(storetypes.CacheMultiStore).Write()
	_, err := env.app.Commit()
	require.NoError(t, err)
	const limit = 1000 // the balance query reads about 1100
	baseapp.SetQueryGasLimit(limit)(env.app.BaseApp)

	balance := &banktypes.QueryBalanceRequest{Address: env.owner.String(), Denom: appparams.DefaultBondDenom}
	c := queryCase{path: balancePath, req: balance, res: func() gogoproto.Message { return &banktypes.QueryBalanceResponse{} }}
	viaBaseapp := grpcConn(t, env.app.interfaceRegistry, func(s gogogrpc.Server) {
		env.app.BaseApp.RegisterGRPCServerWithSkipCheckHeader(s, false)
	})
	viaApp := grpcConn(t, env.app.interfaceRegistry, func(s gogogrpc.Server) {
		env.app.RegisterGRPCServerWithSkipCheckHeader(s, false)
	})
	_, wantHeader, wantErr := invokeQuery(viaBaseapp, c)
	_, header, err := invokeQuery(viaApp, c)
	require.ErrorContains(t, wantErr, "Query gas limit exceeded")
	require.Equal(t, status.Code(wantErr), status.Code(err))
	require.Equal(t, status.Convert(wantErr).Message(), status.Convert(err).Message())
	require.Equal(t, wantHeader.Get(grpctypes.GRPCBlockHeightHeader), header.Get(grpctypes.GRPCBlockHeightHeader))
	require.Empty(t, wantHeader.Get(QueryGasHeader))
	require.Len(t, header.Get(QueryGasHeader), 1)
	gas, err := strconv.ParseUint(header.Get(QueryGasHeader)[0], 10, 64)
	require.NoError(t, err)
	require.Greater(t, gas, uint64(limit))

	data, err := env.app.appCodec.Marshal(balance)
	require.NoError(t, err)
	want, err := env.app.BaseApp.Query(context.Background(), &abci.RequestQuery{Path: balancePath, Data: data})
	require.NoError(t, err)
	got, err := env.app.Query(context.Background(), &abci.RequestQuery{Path: balancePath, Data: data})
	require.NoError(t, err)
	require.Equal(t, sdkerrors.ErrPanic.ABCICode(), want.Code)
	require.Regexp(t, `^\{Read\w+\}: panic$`, want.Log) // the descriptor of the ErrorOutOfGas
	require.Empty(t, want.Info)
	info := got.Info
	got.Info = ""
	require.Equal(t, want, got)
	require.Equal(t, queryGasInfo(gas), info)
}

// [wasm] query_gas_limit of app.toml limits the smart queries of clients.
func TestSmartQueryGasLimitFromAppToml(t *testing.T) {
	const limit = 50_000 // loading the module alone costs 60 000
	env := setupWasmTestEnv(t, sims.AppOptionsMap{axmwasm.QueryGasLimitKey: int64(limit)})
	env.ctx.MultiStore().(storetypes.CacheMultiStore).Write()
	_, err := env.app.Commit()
	require.NoError(t, err)
	require.Equal(t, uint64(limit), env.app.WasmKeeper.QueryGasLimit())

	bz, err := json.Marshal(testdata.ReflectQueryMsg{Owner: &struct{}{}})
	require.NoError(t, err)
	data, err := env.app.appCodec.Marshal(&wasmtypes.QuerySmartContractStateRequest{Address: env.contract.String(), QueryData: bz})
	require.NoError(t, err)
	res, err := env.app.Query(context.Background(), &abci.RequestQuery{Path: smartPath, Data: data})
	require.NoError(t, err)
	require.NotZero(t, res.Code)
	require.Contains(t, res.Log, fmt.Sprintf("gasWanted: %d", limit))
}

// grpcConn serves the services register registers on an in-memory gRPC server
// with the codec of the node, and connects to it.
func grpcConn(t *testing.T, registry codectypes.InterfaceRegistry, register func(gogogrpc.Server)) *grpc.ClientConn {
	t.Helper()
	cdc := codec.NewProtoCodec(registry).GRPCCodec()
	srv := grpc.NewServer(grpc.ForceServerCodec(cdc))
	register(srv)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(cdc)),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func invokeQuery(conn *grpc.ClientConn, c queryCase) (gogoproto.Message, metadata.MD, error) {
	ctx := context.Background()
	if c.height != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, grpctypes.GRPCBlockHeightHeader, c.height)
	}
	var header metadata.MD
	res := c.res()
	err := conn.Invoke(ctx, c.path, c.req, res, grpc.Header(&header))
	return res, header, err
}
