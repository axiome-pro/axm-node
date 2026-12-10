package app

import (
	"context"
	"fmt"
	"os"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/hashicorp/go-plugin"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"
	"cosmossdk.io/store/streaming"
	streamingabci "cosmossdk.io/store/streaming/abci"
	storetypes "cosmossdk.io/store/types"

	sims "github.com/axiome-pro/axm-node/testutil/sims"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/client/flags"
)

// TestMain lets the test binary serve as a streaming plugin. The node starts
// the plugin with the command in COSMOS_SDK_ABCI and passes it the handshake
// cookie of go-plugin; a test binary started with the cookie serves a listener
// that discards everything instead of running the tests.
func TestMain(m *testing.M) {
	if os.Getenv(streamingabci.Handshake.MagicCookieKey) == streamingabci.Handshake.MagicCookieValue {
		plugin.Serve(&plugin.ServeConfig{
			HandshakeConfig: streamingabci.Handshake,
			Plugins:         map[string]plugin.Plugin{"abci": &streamingabci.ListenerGRPCPlugin{Impl: discardListener{}}},
			GRPCServer:      plugin.DefaultGRPCServer,
		})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type discardListener struct{}

func (discardListener) ListenFinalizeBlock(context.Context, abci.RequestFinalizeBlock, abci.ResponseFinalizeBlock) error {
	return nil
}

func (discardListener) ListenCommit(context.Context, abci.ResponseCommit, []*storetypes.StoreKVPair) error {
	return nil
}

// With `keys = ["*"]` in the [streaming.abci] section of app.toml a node
// streams the changes of every store. The stores are those mounted when the
// streaming service is registered: the IBC stores are mounted after the app is
// built, and registered before them, their changes were never streamed.
func TestStreamingCoversEveryStore(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv(streaming.GetPluginEnvKey("abci"), fmt.Sprintf("exec %q", exe))
	t.Cleanup(plugin.CleanupClients)

	app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true, sims.AppOptionsMap{
		flags.FlagHome: t.TempDir(),
		// the SDK reads both the section and its keys
		"streaming":             map[string]interface{}{"abci": map[string]interface{}{"plugin": "abci", "keys": []string{"*"}}},
		"streaming.abci.plugin": "abci",
		"streaming.abci.keys":   []string{"*"},
	})
	require.NoError(t, err)

	keys := app.kvStoreKeys()
	for _, name := range ibcStoreKeys {
		require.Contains(t, keys, name)
	}
	for name, key := range keys {
		require.True(t, app.CommitMultiStore().ListeningEnabled(key), "the changes of store %s are not streamed", name)
	}
}
