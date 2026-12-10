package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"
	"cosmossdk.io/store/snapshots"
	snapshottypes "cosmossdk.io/store/snapshots/types"

	sims "github.com/axiome-pro/axm-node/testutil/sims"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"
)

// Contract code is stored outside the IAVL stores, so state sync snapshots
// must carry it through the wasm extension; without it a restored node fails
// on the first contract call and halts with a LastResultsHash mismatch.
func TestSnapshotsCarryContractCode(t *testing.T) {
	snapshotStore, err := snapshots.NewStore(dbm.NewMemDB(), t.TempDir())
	require.NoError(t, err)

	app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true,
		sims.AppOptionsMap{flags.FlagHome: t.TempDir()},
		baseapp.SetSnapshot(snapshotStore, snapshottypes.NewSnapshotOptions(10, 2)))
	require.NoError(t, err)
	require.NotNil(t, app.SnapshotManager())

	err = app.SnapshotManager().RegisterExtensions(wasmkeeper.NewWasmSnapshotter(app.CommitMultiStore(), &app.WasmKeeper))
	require.ErrorContains(t, err, "duplicated snapshotter name: wasm")
}
