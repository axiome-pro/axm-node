package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
)

// The tests of this file pin fixes that come with the dependencies (wasmd, Cosmos
// SDK) in the places where this chain depends on them. Each one fails with the
// dependency before its fix.

// TestOneSignatureCoversOneContractMessage: SIGN_MODE_LEGACY_AMINO_JSON signs the
// message of a contract as inline JSON that is decoded and written again. A
// repeated key keeps its last value and half of a surrogate pair becomes U+FFFD,
// so messages that differ in bytes share sign bytes, and the signature a wallet
// made for the one it showed also covers the other. The chain takes only a
// message that survives the round trip.
//
// That holds for the messages of an authz filter too. Only this chain signs them
// as inline JSON (x/wasm/amino_json.go), so wasmd's own tests do not sign them.
func TestOneSignatureCoversOneContractMessage(t *testing.T) {
	env := setupWasmTestEnv(t)
	app := env.app

	sender := sdk.AccAddress("sender______________").String()
	contract := sdk.AccAddress("contract________________________").String()

	kinds := []struct {
		name   string
		build  func(msg string) sdk.Msg
		accept func(msg sdk.Msg) error // what the chain does with the message before it has any effect
	}{
		{"execute", func(msg string) sdk.Msg {
			return &wasmtypes.MsgExecuteContract{Sender: sender, Contract: contract, Msg: wasmtypes.RawContractMessage(msg)}
		}, func(msg sdk.Msg) error {
			return msg.(sdk.HasValidateBasic).ValidateBasic()
		}},
		// MsgGrant has no ValidateBasic: the msg server of authz validates the grant
		{"authz filter", func(msg string) sdk.Msg {
			limit, err := codectypes.NewAnyWithValue(&wasmtypes.MaxCallsLimit{Remaining: 1})
			require.NoError(t, err)
			filter, err := codectypes.NewAnyWithValue(&wasmtypes.AcceptedMessagesFilter{
				Messages: []wasmtypes.RawContractMessage{wasmtypes.RawContractMessage(msg)},
			})
			require.NoError(t, err)
			grant, err := authz.NewGrant(time.Time{}, &wasmtypes.ContractExecutionAuthorization{
				Grants: []wasmtypes.ContractGrant{{Contract: contract, Limit: limit, Filter: filter}},
			}, nil)
			require.NoError(t, err)
			return &authz.MsgGrant{Granter: sender, Grantee: contract, Grant: grant}
		}, func(msg sdk.Msg) error {
			ctx, _ := env.ctx.CacheContext()
			_, err := app.MsgServiceRouter().Handler(msg)(ctx, msg)
			return err
		}},
	}
	for _, tc := range []struct {
		name  string
		shown string // what the wallet signs
		sent  string // what the transaction carries instead
	}{
		{
			name:  "repeated key",
			shown: `{"transfer":{"amount":"1","recipient":"bob"}}`,
			sent:  `{"transfer":{"amount":"1000000","recipient":"eve","amount":"1","recipient":"bob"}}`,
		},
		{
			name:  "key repeated through an escape",
			shown: `{"transfer":{"amount":"1"}}`,
			sent:  `{"transfer":{"amount":"1000000","amount":"1"}}`,
		},
		{
			name:  "halves of a surrogate pair",
			shown: "{\"burn\":{\"token_id\":\"a�\\n�\"}}",
			sent:  `{"burn":{"token_id":"a\ud83d\n\ude80"}}`,
		},
	} {
		for _, kind := range kinds {
			t.Run(tc.name+", "+kind.name, func(t *testing.T) {
				shown, sent := kind.build(tc.shown), kind.build(tc.sent)
				shownBytes, err := aminoJSONSignBytes(app, sender, shown)
				require.NoError(t, err)
				sentBytes, err := aminoJSONSignBytes(app, sender, sent)
				require.NoError(t, err)
				require.Equal(t, string(shownBytes), string(sentBytes), "the two messages share sign bytes")

				require.NoError(t, kind.accept(shown))
				require.ErrorIs(t, kind.accept(sent), wasmtypes.ErrInvalid, "the message that does not survive the round trip is rejected")
			})
		}
	}
}

// TestTxExpiringWithTheLastBlockIsNotChecked: CheckTx runs on the last committed
// block, and the transaction runs in a later one. A transaction whose timeout was
// the last height (or the time of the last block) passed CheckTx and then failed
// in its block on the timeout, before the fee was taken: with a gas limit of the
// whole block it kept every other transaction out of the block, for free. The
// timeout decorator of the SDK is the fourth of the ante handler this chain uses
// as it is, before the fee and the signature.
func TestTxExpiringWithTheLastBlockIsNotChecked(t *testing.T) {
	env := setupWasmTestEnv(t)
	height := uint64(env.ctx.BlockHeight())

	newTx := func(timeoutHeight uint64, timeout time.Time) sdk.Tx {
		builder := env.app.txConfig.NewTxBuilder()
		require.NoError(t, builder.SetMsgs(banktypes.NewMsgSend(env.owner, env.referrer,
			sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(1))))))
		builder.SetGasLimit(200_000)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(20_000))))
		builder.SetTimeoutHeight(timeoutHeight)
		builder.SetTimeoutTimestamp(timeout)
		// the timeout is checked before the signature: anything that looks like one will do
		require.NoError(t, builder.SetSignatures(signingtypes.SignatureV2{
			PubKey: secp256k1.GenPrivKey().PubKey(),
			Data:   &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, Signature: []byte("signature")},
		}))
		return builder.GetTx()
	}
	ante := env.app.AnteHandler()
	checkTx := env.ctx.WithIsCheckTx(true)

	_, err := ante(checkTx, newTx(height, time.Time{}), false)
	require.ErrorIs(t, err, sdkerrors.ErrTxTimeoutHeight)

	// a transaction that can still run in the next block goes on to the signature check
	_, err = ante(checkTx, newTx(height+1, time.Time{}), false)
	require.Error(t, err)
	require.NotErrorIs(t, err, sdkerrors.ErrTxTimeoutHeight)

	// in the block of its timeout height the transaction is valid, as before
	_, err = ante(env.ctx, newTx(height, env.ctx.BlockTime()), false)
	require.Error(t, err)
	require.NotErrorIs(t, err, sdkerrors.ErrTxTimeoutHeight)
	require.NotErrorIs(t, err, sdkerrors.ErrTxTimeout)
}

// TestTimeoutTimestampIsNotChecked: for timeout_timestamp the SDK rejects in
// CheckTx only a timeout equal to the time of the last block. A timeout a
// nanosecond later passes, and in the next block, whose time is later, the
// transaction fails on the timeout before the fee is taken: the same free block
// space as with timeout_height. This chain does not take a timeout_timestamp
// into the mempool at all (rejectTimeoutTimestamp).
func TestTimeoutTimestampIsNotChecked(t *testing.T) {
	env := setupWasmTestEnv(t)

	newTx := func(timeout time.Time) sdk.Tx {
		builder := env.app.txConfig.NewTxBuilder()
		require.NoError(t, builder.SetMsgs(banktypes.NewMsgSend(env.owner, env.referrer,
			sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(1))))))
		builder.SetGasLimit(200_000)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(20_000))))
		builder.SetTimeoutTimestamp(timeout)
		require.NoError(t, builder.SetSignatures(signingtypes.SignatureV2{
			PubKey: secp256k1.GenPrivKey().PubKey(),
			Data:   &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT, Signature: []byte("signature")},
		}))
		return builder.GetTx()
	}
	ante := env.app.AnteHandler()
	checkTx := env.ctx.WithIsCheckTx(true)
	lastBlock := env.ctx.BlockTime()

	for name, timeout := range map[string]time.Time{
		"the time of the last block": lastBlock,
		"a nanosecond later":         lastBlock.Add(time.Nanosecond),
		"an hour later":              lastBlock.Add(time.Hour),
	} {
		_, err := ante(checkTx, newTx(timeout), false)
		require.ErrorIs(t, err, sdkerrors.ErrNotSupported, "CheckTx, %s", name)
		_, err = ante(checkTx.WithIsReCheckTx(true), newTx(timeout), false)
		require.ErrorIs(t, err, sdkerrors.ErrNotSupported, "ReCheckTx, %s", name)
		_, err = ante(env.ctx, newTx(timeout), true)
		require.ErrorIs(t, err, sdkerrors.ErrNotSupported, "simulation, %s", name)
	}

	// what the transaction with the timeout a nanosecond later would do in the next block
	nextBlock := env.ctx.WithBlockTime(lastBlock.Add(time.Second))
	_, err := ante(nextBlock, newTx(lastBlock.Add(time.Nanosecond)), false)
	require.ErrorIs(t, err, sdkerrors.ErrTxTimeout)

	// in a block the rule of the SDK stays: a timeout that has not passed is valid
	_, err = ante(nextBlock, newTx(lastBlock.Add(time.Hour)), false)
	require.Error(t, err) // the signature
	require.NotErrorIs(t, err, sdkerrors.ErrTxTimeout)
	require.NotErrorIs(t, err, sdkerrors.ErrNotSupported)

	// without a timeout_timestamp nothing changes
	_, err = ante(checkTx, newTx(time.Time{}), false)
	require.Error(t, err) // the signature
	require.NotErrorIs(t, err, sdkerrors.ErrNotSupported)
}
