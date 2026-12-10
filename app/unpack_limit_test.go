package app

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	appparams "github.com/axiome-pro/axm-node/app/params"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"
)

// TestGrantForManyContracts: mainnet has authz grants that let a grantee call 60
// contracts, each with a limit and a filter of its own. The SDK unpacks at most
// 100 Any values inside one message by default, and such a grant holds 121: it
// could not be made, used or exported, and the chain did not start from an
// export with it (app/unpack_limit.go).
func TestGrantForManyContracts(t *testing.T) {
	const contracts = 60
	env := setupWasmTestEnv(t)
	app, ctx := env.app, env.ctx
	granter, grantee := env.owner, sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())

	grantFor := func(contracts int) *authz.MsgGrant {
		var grants []wasmtypes.ContractGrant
		for i := 0; i < contracts; i++ {
			contract := env.contract
			if i > 0 { // the contracts do not have to exist to be named
				contract = sdk.AccAddress(fmt.Sprintf("contract%024d", i))
			}
			grant, err := wasmtypes.NewContractGrant(contract,
				wasmtypes.NewMaxFundsLimit(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(20_000_000*axm))),
				wasmtypes.NewAcceptedMessageKeysFilter("reflect_msg"))
			require.NoError(t, err)
			grants = append(grants, *grant)
		}
		msg, err := authz.NewMsgGrant(granter, grantee, wasmtypes.NewContractExecutionAuthorization(grants...), nil)
		require.NoError(t, err)
		return msg
	}
	builder := app.txConfig.NewTxBuilder()
	decode := func(msg sdk.Msg) error {
		require.NoError(t, builder.SetMsgs(msg))
		bz, err := app.txConfig.TxEncoder()(builder.GetTx())
		require.NoError(t, err)
		_, err = app.txConfig.TxDecoder()(bz)
		return err
	}

	// the transaction that makes the grant decodes; the limit of this chain ends at 99 contracts
	msg := grantFor(contracts)
	require.NoError(t, decode(msg))
	require.NoError(t, decode(grantFor(99)))
	require.ErrorContains(t, decode(grantFor(100)), "call limit exceeded")

	// the grant is stored and read back when the grantee uses it
	_, err := app.MsgServiceRouter().Handler(msg)(ctx, msg)
	require.NoError(t, err)
	call := &wasmtypes.MsgExecuteContract{Sender: granter.String(), Contract: env.contract.String(),
		Msg: []byte(`{"reflect_msg":{"msgs":[{"bank":{"send":{"to_address":"` + grantee.String() + `","amount":[{"denom":"uaxm","amount":"1"}]}}}]}}`)}
	_, err = app.AuthzKeeper.DispatchActions(ctx, grantee, []sdk.Msg{call})
	require.NoError(t, err)
	call.Msg = []byte(`{"change_owner":{"owner":"` + grantee.String() + `"}}`)
	_, err = app.AuthzKeeper.DispatchActions(ctx, grantee, []sdk.Msg{call})
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized, "the filter still holds")

	// the genesis with the grant is exported and read by a new chain
	exported := app.appCodec.MustMarshalJSON(app.AuthzKeeper.ExportGenesis(ctx))
	var state authz.GenesisState
	require.NoError(t, app.appCodec.UnmarshalJSON(exported, &state))
	require.Len(t, state.Authorization, 1)
	stored, ok := state.Authorization[0].Authorization.GetCachedValue().(*wasmtypes.ContractExecutionAuthorization)
	require.True(t, ok)
	require.Len(t, stored.Grants, contracts)

	// the depth of nesting is limited as before
	var nested sdk.Msg = msg
	for i := 0; i < 12; i++ {
		exec := authz.NewMsgExec(grantee, []sdk.Msg{nested})
		nested = &exec
	}
	require.ErrorContains(t, decode(nested), "max depth exceeded")
}
