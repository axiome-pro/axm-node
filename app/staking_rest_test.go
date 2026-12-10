package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtbytes "github.com/cometbft/cometbft/libs/bytes"
	rpcclient "github.com/cometbft/cometbft/rpc/client"
	coretypes "github.com/cometbft/cometbft/rpc/core/types"
	gwruntime "github.com/grpc-ecosystem/grpc-gateway/runtime"
	"github.com/stretchr/testify/require"

	"github.com/axiome-pro/axm-node/x/staking"
	"github.com/cosmos/cosmos-sdk/client"
	gateway "github.com/cosmos/gogogateway"
)

// abciQueryClient is the part of a CometBFT RPC client that a REST gateway
// uses: its queries go to the application, as abci_query of a node does.
type abciQueryClient struct {
	rpcclient.Client
	app *AxmApp
}

func (c abciQueryClient) ABCIQueryWithOptions(ctx context.Context, path string, data cmtbytes.HexBytes, opts rpcclient.ABCIQueryOptions) (*coretypes.ResultABCIQuery, error) {
	res, err := c.app.Query(ctx, &abci.RequestQuery{Path: path, Data: data, Height: opts.Height, Prove: opts.Prove})
	if err != nil {
		return nil, err
	}
	return &coretypes.ResultABCIQuery{Response: *res}, nil
}

// TestUpstreamStakingParamsOverREST: wallets, explorers and chain registries
// read /cosmos/staking/v1beta1/params over REST, where relayers use gRPC. The
// staking module of this chain has its own proto package and its own routes; the
// upstream route has to answer with the same params.
func TestUpstreamStakingParamsOverREST(t *testing.T) {
	c := startRatelimitChain(t)
	clientCtx := client.Context{}.WithClient(abciQueryClient{app: c.app}).
		WithCodec(c.app.appCodec).WithInterfaceRegistry(c.app.interfaceRegistry)
	// the marshaler of the API server of the SDK
	mux := gwruntime.NewServeMux(
		gwruntime.WithMarshalerOption(gwruntime.MIMEWildcard, &gateway.JSONPb{
			EmitDefaults: true, OrigName: true, AnyResolver: c.app.interfaceRegistry,
		}),
		gwruntime.WithProtoErrorHandler(gwruntime.DefaultHTTPProtoErrorHandler),
	)
	staking.AppModuleBasic{}.RegisterGRPCGatewayRoutes(clientCtx, mux)

	get := func(path string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	want, err := c.app.StakingKeeper.GetParams(c.at())
	require.NoError(t, err)

	code, body := get("/cosmos/staking/v1beta1/params")
	require.Equal(t, http.StatusOK, code, "%v", body)
	params, ok := body["params"].(map[string]any)
	require.True(t, ok, "%v", body)
	require.Equal(t, want.BondDenom, params["bond_denom"])
	require.EqualValues(t, want.HistoricalEntries, params["historical_entries"])
	require.EqualValues(t, want.MaxValidators, params["max_validators"])
	require.NotEmpty(t, params["unbonding_time"])

	// the route of the module itself answers the same, with the params upstream does not have
	code, own := get("/axiome/staking/v1beta1/params")
	require.Equal(t, http.StatusOK, code, "%v", own)
	ownParams := own["params"].(map[string]any)
	require.Equal(t, ownParams["unbonding_time"], params["unbonding_time"])
	require.Equal(t, ownParams["bond_denom"], params["bond_denom"])
	require.Contains(t, ownParams, "min_self_delegation")
	require.NotContains(t, params, "min_self_delegation")

	// the rest of the upstream service has no routes, as before: the answer is
	// that of a path nobody registered
	for _, path := range []string{"/cosmos/staking/v1beta1/validators", "/cosmos/staking/v1beta1/pool",
		"/cosmos/staking/v1beta1/delegations/" + c.addr(0).String(), "/no/such/route"} {
		code, body = get(path)
		require.Equal(t, http.StatusNotImplemented, code, "%s: %v", path, body)
		require.Equal(t, "Not Implemented", body["message"], path)
	}
}
