package wasm

import (
	"testing"

	"github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	sims "github.com/axiome-pro/axm-node/testutil/sims"
)

func TestNodeConfig(t *testing.T) {
	for _, c := range []struct {
		name  string
		value any // nil: no key
		limit uint64
		err   bool
	}{
		{name: "no key", limit: 3_000_000},
		{name: "integer of app.toml", value: int64(5_000_000), limit: 5_000_000},
		{name: "string of a flag", value: "7000000", limit: 7_000_000},
		{name: "zero", value: int64(0), err: true},
		{name: "negative", value: int64(-1), err: true},
		{name: "not a number", value: "lots", err: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			opts := sims.AppOptionsMap{}
			if c.value != nil {
				opts[QueryGasLimitKey] = c.value
			}
			cfg, err := nodeConfig(opts)
			if c.err {
				require.ErrorContains(t, err, QueryGasLimitKey)
				return
			}
			require.NoError(t, err)
			want := types.DefaultNodeConfig()
			want.SmartQueryGasLimit = c.limit
			require.Equal(t, want, cfg)
		})
	}
	require.Equal(t, types.DefaultNodeConfig().SmartQueryGasLimit, DefaultConfig().QueryGasLimit)
}
