package wasm

import (
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvm "github.com/CosmWasm/wasmvm/v2"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// The wasm keeper is built without IBC keepers (capability, channel, port), so
// contracts cannot use IBC. The stargate capability would otherwise admit such
// contracts: instantiating one panics when binding its IBC port, IbcMsg panics
// on the missing port source, and IbcQuery on the nil channel keeper. All three
// paths are rejected explicitly.

// rejectIBCContracts wraps the wasm engine so that code with IBC entry points
// is refused when it is stored.
func rejectIBCContracts(engine wasmtypes.WasmEngine) wasmtypes.WasmEngine {
	return noIBCContractsEngine{WasmEngine: engine}
}

type noIBCContractsEngine struct {
	wasmtypes.WasmEngine
}

func (e noIBCContractsEngine) AnalyzeCode(checksum wasmvm.Checksum) (*wasmvmtypes.AnalysisReport, error) {
	report, err := e.WasmEngine.AnalyzeCode(checksum)
	if err != nil {
		return nil, err
	}
	if report.HasIBCEntryPoints {
		return nil, unsupportedForContract("contracts with IBC entry points are not supported")
	}
	return report, nil
}

func rejectIBCMsg(_ sdk.Context, _ sdk.AccAddress, _ string, _ *wasmvmtypes.IBCMsg) ([]sdk.Msg, error) {
	return nil, unsupportedForContract("IBC messages from contracts are not supported")
}

func rejectIBCQuery(_ sdk.Context, _ sdk.AccAddress, _ *wasmvmtypes.IBCQuery) ([]byte, error) {
	return nil, unsupportedForContract("IBC queries from contracts are not supported")
}
