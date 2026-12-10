package app

import (
	"github.com/CosmWasm/wasmd/x/wasm"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
)

// GetWasmOpts returns the wasm module options
func GetWasmOpts(appOpts servertypes.AppOptions) []wasm.Option {
	var wasmOpts []wasm.Option

	// Basic configuration - we'll add more options as needed

	return wasmOpts
}
