package staking

import (
	"context"
	"net/http"

	gwruntime "github.com/grpc-ecosystem/grpc-gateway/runtime"
	"google.golang.org/grpc"

	"github.com/cosmos/cosmos-sdk/client"
	sdkstakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// upstreamParamsPattern is /cosmos/staking/v1beta1/params, the route of
// cosmos.staking.v1beta1.Query/Params in the Cosmos SDK.
var upstreamParamsPattern = gwruntime.MustPattern(gwruntime.NewPattern(1, []int{2, 0, 2, 1, 2, 2, 2, 3},
	[]string{"cosmos", "staking", "v1beta1", "params"}, "", gwruntime.AssumeColonVerbOpt(false)))

// registerUpstreamParamsRoute serves cosmos.staking.v1beta1.Query/Params over
// REST. The module answers that one upstream query (keeper.UpstreamParamsQuerier,
// which IBC relayers read over gRPC); wallets, explorers and chain registries
// read the same params at /cosmos/staking/v1beta1/params.
//
// Only this route is added. Registering the whole upstream gateway would make
// the routes of the queries the module does not serve (validators, delegations,
// …) answer with an error of the service where they now answer as routes that
// do not exist.
func registerUpstreamParamsRoute(clientCtx client.Context, mux *gwruntime.ServeMux) {
	queryClient := sdkstakingtypes.NewQueryClient(clientCtx)
	mux.Handle(http.MethodGet, upstreamParamsPattern, func(w http.ResponseWriter, req *http.Request, _ map[string]string) {
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		_, outboundMarshaler := gwruntime.MarshalerForRequest(mux, req)
		rctx, err := gwruntime.AnnotateContext(ctx, mux, req)
		if err != nil {
			gwruntime.HTTPError(ctx, mux, outboundMarshaler, w, req, err)
			return
		}
		var md gwruntime.ServerMetadata
		resp, err := queryClient.Params(rctx, &sdkstakingtypes.QueryParamsRequest{}, grpc.Header(&md.HeaderMD), grpc.Trailer(&md.TrailerMD))
		ctx = gwruntime.NewServerMetadataContext(ctx, md)
		if err != nil {
			gwruntime.HTTPError(ctx, mux, outboundMarshaler, w, req, err)
			return
		}
		gwruntime.ForwardResponseMessage(ctx, mux, outboundMarshaler, w, req, resp, mux.GetForwardResponseOptions()...)
	})
}
