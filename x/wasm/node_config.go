package wasm

import (
	"fmt"

	"github.com/CosmWasm/wasmd/x/wasm/types"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	"github.com/spf13/cast"
)

// QueryGasLimitKey is the gas limit of a smart query in app.toml, as in wasmd:
// [wasm] query_gas_limit. It limits only the smart queries a client makes
// (gRPC, REST, abci_query), not the queries of contracts in transactions, so
// every node may set its own.
const QueryGasLimitKey = "wasm.query_gas_limit"

// ConfigTemplate is the [wasm] section of app.toml that axmd init writes.
const ConfigTemplate = `
###############################################################################
###                                  Wasm                                   ###
###############################################################################

[wasm]

# The gas limit of a contract smart query made through gRPC, REST or abci_query.
# Each node sets its own: the queries of contracts in transactions do not use it.
query_gas_limit = {{ .Wasm.QueryGasLimit }}
`

// Config is the [wasm] section of app.toml.
type Config struct {
	QueryGasLimit uint64 `mapstructure:"query_gas_limit"`
}

// DefaultConfig is the [wasm] section with the defaults of wasmd.
func DefaultConfig() Config {
	return Config{QueryGasLimit: types.DefaultNodeConfig().SmartQueryGasLimit}
}

// nodeConfig is the node config of wasmd with the smart query gas limit of
// app.toml; the rest are wasmd's defaults. Without the key the limit is wasmd's
// default, 3 000 000.
func nodeConfig(opts servertypes.AppOptions) (types.NodeConfig, error) {
	cfg := types.DefaultNodeConfig()
	v := opts.Get(QueryGasLimitKey)
	if v == nil {
		return cfg, nil
	}
	limit, err := cast.ToUint64E(v)
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", QueryGasLimitKey, err)
	}
	// 0 is not "no limit" here, as it is for query-gas-limit: every smart query
	// would run out of gas
	if limit == 0 {
		return cfg, fmt.Errorf("%s must be above 0", QueryGasLimitKey)
	}
	cfg.SmartQueryGasLimit = limit
	return cfg, nil
}
