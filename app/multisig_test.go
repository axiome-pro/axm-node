package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	appparams "github.com/axiome-pro/axm-node/app/params"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	kmultisig "github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
)

// TestMultisigSignsAminoJSON: mainnet has a 2-of-2 multisig account (a
// LegacyAminoPubKey), and multisig transactions are signed with
// SIGN_MODE_LEGACY_AMINO_JSON, whose handler this chain replaces
// (x/wasm/amino_json.go). The ante handler accepts a transfer and a contract
// call signed by both keys, and refuses one signed by a single key.
func TestMultisigSignsAminoJSON(t *testing.T) {
	env := setupWasmTestEnv(t)
	app, ctx := env.app, env.ctx.WithChainID("axiome-3")

	keys := []*secp256k1.PrivKey{secp256k1.GenPrivKey(), secp256k1.GenPrivKey()}
	pubKeys := []cryptotypes.PubKey{keys[0].PubKey(), keys[1].PubKey()}
	multisigKey := kmultisig.NewLegacyAminoPubKey(2, pubKeys)
	account := sdk.AccAddress(multisigKey.Address())
	require.NoError(t, app.BankKeeper.SendCoins(ctx, env.owner, account, sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(10*axm)))))
	number := app.AccountKeeper.GetAccount(ctx, account).GetAccountNumber()

	signed := func(signers ...int) sdk.Tx {
		builder := app.txConfig.NewTxBuilder()
		require.NoError(t, builder.SetMsgs(
			banktypes.NewMsgSend(account, env.owner, sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(1)))),
			&wasmtypes.MsgExecuteContract{Sender: account.String(), Contract: env.contract.String(), Msg: []byte(`{"reflect_msg":{"msgs":[]}}`)},
		))
		builder.SetGasLimit(400_000)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(40_000))))
		data := multisig.NewMultisig(len(pubKeys))
		signature := signingtypes.SignatureV2{PubKey: multisigKey, Data: data, Sequence: 0}
		require.NoError(t, builder.SetSignatures(signature))
		signerData := authsigning.SignerData{Address: account.String(), ChainID: ctx.ChainID(), AccountNumber: number, Sequence: 0, PubKey: multisigKey}
		bz, err := authsigning.GetSignBytesAdapter(ctx, app.txConfig.SignModeHandler(),
			signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON, signerData, builder.GetTx())
		require.NoError(t, err)
		// the contract message is signed as the wallets show it
		require.Contains(t, string(bz), `"msg":{"reflect_msg":{"msgs":[]}}`)
		for _, i := range signers {
			sig, err := keys[i].Sign(bz)
			require.NoError(t, err)
			require.NoError(t, multisig.AddSignatureV2(data, signingtypes.SignatureV2{
				PubKey: pubKeys[i],
				Data:   &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON, Signature: sig},
			}, pubKeys))
		}
		require.NoError(t, builder.SetSignatures(signature))
		return builder.GetTx()
	}

	ante := app.AnteHandler()
	cache, _ := ctx.CacheContext()
	_, err := ante(cache, signed(0), false)
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized, "one signature of two")

	_, err = ante(ctx, signed(0, 1), false)
	require.NoError(t, err)
	require.EqualValues(t, 1, app.AccountKeeper.GetAccount(ctx, account).GetSequence())
}
