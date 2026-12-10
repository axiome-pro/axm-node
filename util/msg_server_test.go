package util

import (
	"testing"

	"github.com/stretchr/testify/require"

	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// The attributes of an event must come in the same order on every node and in every call: they are part of
// the answer of the node for a transaction. The order used to be that of a Go map, random per call.
func TestEmitEventAttributeOrder(t *testing.T) {
	key := storetypes.NewKVStoreKey("util")
	base := testutil.DefaultContext(key, storetypes.NewTransientStoreKey("transient_util"))

	// Two attributes in a random order come out sorted by chance once in two calls: 200 calls leave no chance.
	for i := 0; i < 200; i++ {
		ctx := base.WithEventManager(sdk.NewEventManager())
		EmitEvent(ctx, &EventMessage{Module: "referral", Action: "axiome.referral.v1beta1.MsgRegisterReferral"})
		EmitEvents(ctx, &EventMessage{Module: "vote", Action: `quoted "value" \ kept`})
		TagTx(ctx, "staking", &EventMessage{})

		events := ctx.EventManager().Events()
		require.Len(t, events, 3)
		for _, event := range events {
			require.Equal(t, "message", event.Type)
			require.Len(t, event.Attributes, 2)
			require.Equal(t, "action", event.Attributes[0].Key)
			require.Equal(t, "module", event.Attributes[1].Key)
		}
		require.Equal(t, "axiome.referral.v1beta1.MsgRegisterReferral", events[0].Attributes[0].Value)
		require.Equal(t, "referral", events[0].Attributes[1].Value)
		require.Equal(t, `quoted "value" \ kept`, events[1].Attributes[0].Value)
		require.Equal(t, "vote", events[1].Attributes[1].Value)
		require.Equal(t, "staking", events[2].Attributes[1].Value)
	}
}
