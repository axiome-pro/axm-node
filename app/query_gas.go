package app

import (
	"bytes"
	"context"
	"fmt"
	"strconv"

	errorsmod "cosmossdk.io/errors"
	storetypes "cosmossdk.io/store/types"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	grpctypes "github.com/cosmos/cosmos-sdk/types/grpc"
	gogogrpc "github.com/cosmos/gogoproto/grpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	axmwasm "github.com/axiome-pro/axm-node/x/wasm"
)

// The gas a query consumed: the reads of its state, at the prices of a
// transaction, and the smart queries of contracts in it. Nobody pays it; it
// tells what the same query costs in a transaction and how far a query is from
// query-gas-limit and the smart query gas limit.
//
//   - gRPC: the response header QueryGasHeader;
//   - REST: the header Grpc-Metadata-X-Cosmos-Gas-Used (the gateway forwards
//     gRPC headers so); it reaches REST only through the gRPC server, which is
//     enabled by default;
//   - CometBFT abci_query: Info of the response, gas_used=<gas>.
//
// Only queries of gRPC services are reported. For Simulate the header shows the
// gas of the query, not of the transaction: that is in the response.
const QueryGasHeader = "x-cosmos-gas-used"

// queryGasInfo is the Info of an ABCI query response.
func queryGasInfo(gas storetypes.Gas) string {
	return fmt.Sprintf("gas_used=%d", gas)
}

// query is the context of a query, with the collector of its smart queries.
type query struct {
	ctx   sdk.Context
	smart *axmwasm.SmartQueryGas
}

// newQuery creates the context of a query as baseapp does. A parent context, if
// given, carries the deadline and the metadata of the gRPC call, as the context
// baseapp hands to gRPC services does.
func (app *AxmApp) newQuery(parent context.Context, height int64, prove, checkHeader bool) (query, error) {
	ctx, err := app.CreateQueryContextWithCheckHeader(height, prove, checkHeader)
	if err != nil {
		return query{}, err
	}
	if parent != nil {
		ctx = ctx.WithContext(parent)
	}
	ctx, smart := axmwasm.WithSmartQueryGas(ctx)
	return query{ctx: ctx, smart: smart}, nil
}

// gas returns the gas the query has consumed so far.
func (q query) gas() storetypes.Gas {
	return q.ctx.GasMeter().GasConsumed() + q.smart.Consumed()
}

// Query answers ABCI queries as BaseApp.Query does. For the queries of gRPC
// services it repeats BaseApp.Query and handleQueryGRPC on a context of its own,
// so that it knows the gas of the query, and puts the gas into Info.
func (app *AxmApp) Query(ctx context.Context, req *abci.RequestQuery) (resp *abci.ResponseQuery, err error) {
	route := app.GRPCQueryRouter().Route(req.Path)
	if route == nil || req.Path == baseapp.QueryPathBroadcastTx {
		return app.BaseApp.Query(ctx, req)
	}

	var q query
	defer func() {
		if r := recover(); r != nil {
			resp = sdkerrors.QueryResult(errorsmod.Wrapf(sdkerrors.ErrPanic, "%v", r), app.Trace())
		}
		if q.smart != nil {
			resp.Info = queryGasInfo(q.gas())
		}
	}()

	if req.Height == 0 {
		req.Height = app.LastBlockHeight()
	}

	telemetry.IncrCounter(1, "query", "count")
	telemetry.IncrCounter(1, "query", req.Path)
	defer telemetry.MeasureSince(telemetry.Now(), req.Path)

	q, err = app.newQuery(nil, req.Height, req.Prove, true)
	if err != nil {
		return sdkerrors.QueryResult(err, app.Trace()), nil
	}
	resp, err = route(q.ctx, req)
	if err != nil {
		resp = sdkerrors.QueryResult(gRPCErrorToSDKError(err), app.Trace())
		resp.Height = req.Height
	}
	return resp, nil
}

// RegisterGRPCServer registers the gRPC query services, see
// RegisterGRPCServerWithSkipCheckHeader.
func (app *AxmApp) RegisterGRPCServer(server gogogrpc.Server) {
	app.RegisterGRPCServerWithSkipCheckHeader(server, false)
}

// RegisterGRPCServerWithSkipCheckHeader registers the services baseapp
// registers, but runs every query through its ABCI route, on a context it
// creates itself: baseapp creates the context inside its interceptor, and the
// gas of the query is lost with it. The request and the response pass the gRPC
// codec as bytes; the route decodes and encodes them with the same codec.
// Everything else, the height header, the errors, the recovery from panics,
// follows the interceptor of baseapp.
func (app *AxmApp) RegisterGRPCServerWithSkipCheckHeader(server gogogrpc.Server, skipCheckHeader bool) {
	var services serviceRecorder
	app.BaseApp.RegisterGRPCServerWithSkipCheckHeader(&services, skipCheckHeader)
	for _, s := range services {
		desc := *s.desc
		desc.Methods = make([]grpc.MethodDesc, len(s.desc.Methods))
		for i, m := range s.desc.Methods {
			path := fmt.Sprintf("/%s/%s", desc.ServiceName, m.MethodName)
			// every method baseapp registers has a route
			route := app.GRPCQueryRouter().Route(path)
			if route == nil {
				panic(fmt.Sprintf("no ABCI route for the gRPC method %s", path))
			}
			desc.Methods[i] = grpc.MethodDesc{MethodName: m.MethodName, Handler: app.grpcQueryHandler(route, path, !skipCheckHeader)}
		}
		server.RegisterService(&desc, s.impl)
	}
}

func (app *AxmApp) grpcQueryHandler(route baseapp.GRPCQueryHandler, path string, checkHeader bool) grpc.MethodHandler {
	return func(_ any, grpcCtx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (_ any, err error) {
		var req rawProto
		if err := dec(&req); err != nil {
			return nil, err
		}

		// as grpcrecovery.UnaryServerInterceptor, the outer interceptor of baseapp
		defer func() {
			if r := recover(); r != nil {
				err = status.Errorf(codes.Internal, "%v", r)
			}
		}()

		md, ok := metadata.FromIncomingContext(grpcCtx)
		if !ok {
			return nil, status.Error(codes.Internal, "unable to retrieve metadata")
		}
		var height int64
		if heightHeaders := md.Get(grpctypes.GRPCBlockHeightHeader); len(heightHeaders) == 1 {
			height, err = strconv.ParseInt(heightHeaders[0], 10, 64)
			if err != nil {
				return nil, errorsmod.Wrapf(
					sdkerrors.ErrInvalidRequest,
					"Baseapp.RegisterGRPCServer: invalid height header %q: %v", grpctypes.GRPCBlockHeightHeader, err)
			}
		}

		q, err := app.newQuery(grpcCtx, height, false, checkHeader)
		if err != nil {
			return nil, err
		}
		if height == 0 {
			height = q.ctx.BlockHeight()
		}

		defer func() {
			if r := recover(); r != nil {
				oog, ok := r.(storetypes.ErrorOutOfGas)
				if !ok {
					panic(r)
				}
				err = errorsmod.Wrapf(sdkerrors.ErrOutOfGas, "Query gas limit exceeded: %v, out of gas in location: %v",
					q.ctx.GasMeter().Limit(), oog.Descriptor)
			}
			header := metadata.Pairs(
				grpctypes.GRPCBlockHeightHeader, strconv.FormatInt(height, 10),
				QueryGasHeader, strconv.FormatUint(q.gas(), 10),
			)
			if err := grpc.SetHeader(grpcCtx, header); err != nil {
				app.Logger().Error("failed to set gRPC header", "err", err)
			}
		}()

		res, err := route(q.ctx, &abci.RequestQuery{Path: path, Data: req, Height: height})
		if err != nil {
			return nil, err
		}
		resp := rawProto(res.Value)
		return &resp, nil
	}
}

// serviceRecorder takes the services baseapp registers on a gRPC server.
type serviceRecorder []struct {
	desc *grpc.ServiceDesc
	impl any
}

func (r *serviceRecorder) RegisterService(desc *grpc.ServiceDesc, impl any) {
	*r = append(*r, struct {
		desc *grpc.ServiceDesc
		impl any
	}{desc, impl})
}

// rawProto is a protobuf message kept as its encoding; the gRPC codec passes it
// through untouched.
type rawProto []byte

func (m *rawProto) Reset()                   { *m = nil }
func (m *rawProto) String() string           { return fmt.Sprintf("%X", []byte(*m)) }
func (*rawProto) ProtoMessage()              {}
func (m *rawProto) Marshal() ([]byte, error) { return *m, nil }
func (m *rawProto) Size() int                { return len(*m) }

// Unmarshal copies data: gRPC may reuse the buffer after decoding.
func (m *rawProto) Unmarshal(data []byte) error {
	*m = bytes.Clone(data)
	return nil
}

// gRPCErrorToSDKError is the conversion of handleQueryGRPC in baseapp.
func gRPCErrorToSDKError(err error) error {
	status, ok := status.FromError(err)
	if !ok {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())
	}

	switch status.Code() {
	case codes.NotFound:
		return errorsmod.Wrap(sdkerrors.ErrKeyNotFound, err.Error())

	case codes.InvalidArgument:
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())

	case codes.FailedPrecondition:
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())

	case codes.Unauthenticated:
		return errorsmod.Wrap(sdkerrors.ErrUnauthorized, err.Error())

	default:
		return errorsmod.Wrap(sdkerrors.ErrUnknownRequest, err.Error())
	}
}
