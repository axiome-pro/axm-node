package wasm

import (
	"strings"
	"testing"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	"github.com/stretchr/testify/require"
)

// The chain announces every capability the wasmd of go.mod implements, so a
// contract built for it is not refused for a feature the node has; and every
// capability v2.2.1 announced, which the codes stored on axiome-1 may require.
// app/wasm_probe_test.go uses a feature of each from inside a contract.
func TestAvailableCapabilities(t *testing.T) {
	for _, capability := range wasmkeeper.BuiltInCapabilities() {
		require.Contains(t, availableCapabilities, capability, "wasmd implements it")
	}
	const v221 = "iterator,staking,distribution,cosmwasm_1_1,cosmwasm_1_2,cosmwasm_1_3,cosmwasm_1_4"
	for _, capability := range strings.Split(v221, ",") {
		require.Contains(t, availableCapabilities, capability, "v2.2.1 announced it")
	}
}
