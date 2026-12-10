package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	cmtjson "github.com/cometbft/cometbft/libs/json"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/stretchr/testify/require"

	genutiltypes "github.com/axiome-pro/axm-node/x/genutil/types"
)

// An export of v2.2.1 as far as scripts/migrate-genesis-axiome-3.py reads it, with a contract whose init
// message has the characters encoding/json escapes: "&", "<", ">", U+2028 and U+2029.
const exportWithEscapedCharacters = `{"app_name":"axmd","app_version":"v2.2.1","genesis_time":"2024-03-21T10:00:00Z",
"chain_id":"axiome-1","initial_height":100,"app_hash":null,
"app_state":{"bank":{"denom_metadata":[]},"distribution":{"params":{}},
"staking":{"params":{},"validators":[{"operator_address":"a","min_self_delegation":"1"}]},
"wasm":{"contracts":[{"contract_code_history":[{"msg":{"name":"Red\u0026Black \u003cPoker\u003e \u2028 \u2029"}}]}]}},
"consensus":{"validators":[],"params":{"block":{"max_bytes":"22020096","max_gas":"-1"}}}}`

// The genesis of axiome-2 stopped the network at its first block (09.12.2026). CometBFT reads the genesis from
// the file on the first start, stores it re-encoded by encoding/json, and reads it from its database on every
// later start. The script wrote "&" where encoding/json writes "\u0026", and x/wasm keeps the init message of a
// contract byte for byte: a node restarted before its first block initialised another state than a node started
// once, and the validators split over the app hash. The genesis the script writes must be what the database
// returns.
func TestMigratedGenesisIsWhatCometBFTStores(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	dir := t.TempDir()
	export, genesis := filepath.Join(dir, "export.json"), filepath.Join(dir, "genesis.json")
	require.NoError(t, os.WriteFile(export, []byte(exportWithEscapedCharacters), 0o600))
	out, err := exec.Command(python, "-I", "../scripts/migrate-genesis-axiome-3.py", export,
		"--genesis-time", "2026-12-09T14:00:00Z", "--output", genesis).CombinedOutput()
	require.NoError(t, err, string(out))

	// the first start: the file
	appGenesis, err := genutiltypes.AppGenesisFromFile(genesis)
	require.NoError(t, err)
	require.Equal(t, "axiome-3", appGenesis.ChainID)
	fromFile, err := appGenesis.ToGenesisDoc()
	require.NoError(t, err)

	// a later start: the database (saveGenesisDoc and loadGenesisDoc of the CometBFT node)
	stored, err := cmtjson.Marshal(fromFile)
	require.NoError(t, err)
	var fromDatabase cmttypes.GenesisDoc
	require.NoError(t, cmtjson.Unmarshal(stored, &fromDatabase))

	require.Equal(t, string(fromFile.AppState), string(fromDatabase.AppState))
	require.Contains(t, string(fromFile.AppState), `"msg":{"name":"Red\u0026Black \u003cPoker\u003e \u2028 \u2029"}`)
}
