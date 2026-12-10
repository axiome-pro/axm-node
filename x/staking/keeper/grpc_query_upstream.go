package keeper

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdkstakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// UpstreamParamsQuerier serves cosmos.staking.v1beta1.Query/Params next to the
// forked axiome.staking.v1beta1 service. IBC relayers read the unbonding period
// and the number of historical entries only from the upstream endpoint: Hermes
// has no way to configure them and refuses to start without it, the Go relayer
// cannot create clients with `rly tx link`. Every other upstream query stays
// unimplemented.
type UpstreamParamsQuerier struct {
	sdkstakingtypes.UnimplementedQueryServer
	keeper *Keeper
}

var _ sdkstakingtypes.QueryServer = &UpstreamParamsQuerier{}

func NewUpstreamParamsQuerier(keeper *Keeper) *UpstreamParamsQuerier {
	return &UpstreamParamsQuerier{keeper: keeper}
}

// Params returns the staking params that exist upstream; Axiome-only params are
// served by axiome.staking.v1beta1.Query/Params.
func (q *UpstreamParamsQuerier) Params(ctx context.Context, req *sdkstakingtypes.QueryParamsRequest) (*sdkstakingtypes.QueryParamsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}

	params, err := q.keeper.GetParams(ctx)
	if err != nil {
		return nil, err
	}

	return &sdkstakingtypes.QueryParamsResponse{Params: sdkstakingtypes.Params{
		UnbondingTime:     params.UnbondingTime,
		MaxValidators:     params.MaxValidators,
		MaxEntries:        params.MaxEntries,
		HistoricalEntries: params.HistoricalEntries,
		BondDenom:         params.BondDenom,
		MinCommissionRate: params.MinCommissionRate,
	}}, nil
}
