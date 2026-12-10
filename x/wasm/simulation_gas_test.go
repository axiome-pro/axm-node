package wasm

import (
	"errors"
	"math"
	"testing"

	storetypes "cosmossdk.io/store/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

func TestLimitSimulationGas(t *testing.T) {
	// what the ante handler of the SDK does: its first decorator installs the
	// infinite gas meter in a simulation, the others use some gas
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		ctx.GasMeter().ConsumeGas(1000, "ante")
		return ctx, nil
	}
	handler := LimitSimulationGas(next)
	withMaxGas := func(maxGas int64) sdk.Context {
		return sdk.Context{}.WithConsensusParams(cmtproto.ConsensusParams{Block: &cmtproto.BlockParams{MaxGas: maxGas}})
	}

	for _, tc := range []struct {
		name     string
		ctx      sdk.Context
		simulate bool
		limit    uint64
	}{
		{"not a simulation", withMaxGas(-1), false, math.MaxUint64},
		{"no block gas limit", withMaxGas(-1), true, DefaultSimulationGasLimit},
		{"no consensus params", sdk.Context{}, true, DefaultSimulationGasLimit},
		{"block gas limit", withMaxGas(5_000_000), true, 5_000_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, err := handler(tc.ctx, nil, tc.simulate)
			require.NoError(t, err)
			require.Equal(t, tc.limit, ctx.GasMeter().Limit())
			require.Equal(t, uint64(1000), ctx.GasMeter().GasConsumed(), "the gas of the ante handler is kept")
		})
	}

	failure := errors.New("rejected")
	_, err := LimitSimulationGas(func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return ctx, failure })(withMaxGas(-1), nil, true)
	require.ErrorIs(t, err, failure)
	require.Nil(t, LimitSimulationGas(nil))
}
