package wasm

import (
	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// DefaultSimulationGasLimit is the gas a simulation may use while the block gas
// limit of the chain is not set (-1).
const DefaultSimulationGasLimit uint64 = 100_000_000

// LimitSimulationGas limits the gas of simulations, like LimitSimulationGasDecorator
// of wasmd, which the ante handler of this chain does not have: to the block gas
// limit, or to DefaultSimulationGasLimit if it is not set.
//
// The SDK runs simulations with an infinite gas meter, and wasmd then gives the
// contract the maximum gas of the VM: one simulation of a contract that loops
// keeps a CPU core of the node busy for hours, and costs nothing. Only
// simulations change, so the limit does not affect consensus.
//
// The ante handler of the SDK installs the infinite meter in its first decorator,
// so the limit replaces the meter after the whole handler, carrying over the gas
// the handler used.
func LimitSimulationGas(next sdk.AnteHandler) sdk.AnteHandler {
	if next == nil {
		return nil
	}
	return func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		newCtx, err := next(ctx, tx, simulate)
		if err != nil || !simulate {
			return newCtx, err
		}
		limit := DefaultSimulationGasLimit
		if block := newCtx.ConsensusParams().Block; block != nil && block.MaxGas > 0 {
			limit = uint64(block.MaxGas)
		}
		meter := storetypes.NewGasMeter(limit)
		meter.ConsumeGas(newCtx.GasMeter().GasConsumed(), "ante handler")
		return newCtx.WithGasMeter(meter), nil
	}
}
