package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/authz"
)

// TestWasmAminoJSONSignBytes pins SIGN_MODE_LEGACY_AMINO_JSON sign bytes of
// contract messages to the documents Keplr, Ledger and CosmJS sign. The
// expected values were produced by @cosmjs/amino 0.32 (makeSignDoc +
// serializeSignDoc) with the @cosmjs/cosmwasm-stargate converters. Without the
// annotations in x/wasm/amino_json.go the chain signs msg as base64 and empty
// funds as null, and every amino-signed contract transaction is rejected.
func TestWasmAminoJSONSignBytes(t *testing.T) {
	app := setupWasmTestEnv(t).app

	sender := sdk.AccAddress("sender______________").String()
	contract := sdk.AccAddress("contract________________________").String()
	transfer := wasmtypes.RawContractMessage(`{"transfer":{"recipient":"` +
		sdk.AccAddress("recipient___________").String() + `","amount":"1"}}`)

	cases := []struct {
		name string
		msg  sdk.Msg
		want string
	}{
		{
			name: "execute without funds (a CW20 transfer from Keplr)",
			msg:  &wasmtypes.MsgExecuteContract{Sender: sender, Contract: contract, Msg: transfer},
			want: `{"account_number":"7","chain_id":"axiome-1","fee":{"amount":[{"amount":"20000","denom":"uaxm"}],"gas":"300000"},"memo":"","msgs":[{"type":"wasm/MsgExecuteContract","value":{"contract":"axm1vdhkuarjv93hgh6lta047h6lta047h6lta047h6lta047h6lta0sg4rh5z","funds":[],"msg":{"transfer":{"amount":"1","recipient":"axm1wfjkx6tsd9jkuazlta047h6lta047h6lmm26y7"}},"sender":"axm1wdjkuer9wf047h6lta047h6lta047h6l2swwz9"}}],"sequence":"3"}`,
		},
		{
			name: "execute with funds",
			msg: &wasmtypes.MsgExecuteContract{Sender: sender, Contract: contract, Msg: transfer,
				Funds: sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(5)))},
			want: `{"account_number":"7","chain_id":"axiome-1","fee":{"amount":[{"amount":"20000","denom":"uaxm"}],"gas":"300000"},"memo":"","msgs":[{"type":"wasm/MsgExecuteContract","value":{"contract":"axm1vdhkuarjv93hgh6lta047h6lta047h6lta047h6lta047h6lta0sg4rh5z","funds":[{"amount":"5","denom":"uaxm"}],"msg":{"transfer":{"amount":"1","recipient":"axm1wfjkx6tsd9jkuazlta047h6lta047h6lmm26y7"}},"sender":"axm1wdjkuer9wf047h6lta047h6lta047h6l2swwz9"}}],"sequence":"3"}`,
		},
		{
			name: "instantiate",
			msg: &wasmtypes.MsgInstantiateContract{Sender: sender, CodeID: 1, Label: "token",
				Msg: wasmtypes.RawContractMessage(`{"name":"T"}`)},
			want: `{"account_number":"7","chain_id":"axiome-1","fee":{"amount":[{"amount":"20000","denom":"uaxm"}],"gas":"300000"},"memo":"","msgs":[{"type":"wasm/MsgInstantiateContract","value":{"code_id":"1","funds":[],"label":"token","msg":{"name":"T"},"sender":"axm1wdjkuer9wf047h6lta047h6lta047h6l2swwz9"}}],"sequence":"3"}`,
		},
		{
			name: "migrate",
			msg: &wasmtypes.MsgMigrateContract{Sender: sender, Contract: contract, CodeID: 2,
				Msg: wasmtypes.RawContractMessage(`{}`)},
			want: `{"account_number":"7","chain_id":"axiome-1","fee":{"amount":[{"amount":"20000","denom":"uaxm"}],"gas":"300000"},"memo":"","msgs":[{"type":"wasm/MsgMigrateContract","value":{"code_id":"2","contract":"axm1vdhkuarjv93hgh6lta047h6lta047h6lta047h6lta047h6lta0sg4rh5z","msg":{},"sender":"axm1wdjkuer9wf047h6lta047h6lta047h6l2swwz9"}}],"sequence":"3"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := aminoJSONSignBytes(app, sender, tc.msg)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

// aminoJSONSignBytes returns the SIGN_MODE_LEGACY_AMINO_JSON sign bytes the chain
// verifies for a transaction with a single message, chain-id axiome-1, account
// number 7, sequence 3, a 20000uaxm fee and 300000 gas.
func aminoJSONSignBytes(app *AxmApp, signer string, msg sdk.Msg) ([]byte, error) {
	builder := app.txConfig.NewTxBuilder()
	if err := builder.SetMsgs(msg); err != nil {
		return nil, err
	}
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(20000))))
	builder.SetGasLimit(300000)

	signerData := authsigning.SignerData{
		Address:       signer,
		ChainID:       "axiome-1",
		AccountNumber: 7,
		Sequence:      3,
		PubKey:        secp256k1.GenPrivKey().PubKey(),
	}
	return authsigning.GetSignBytesAdapter(context.Background(), app.txConfig.SignModeHandler(),
		signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON, signerData, builder.GetTx())
}

// TestWasmAminoJSONMatchesLegacyAmino checks every annotated contract message
// against wasmd's legacy amino codec, which has always encoded msg as inline
// JSON and empty funds as []: the sign bytes must contain the same document.
func TestWasmAminoJSONMatchesLegacyAmino(t *testing.T) {
	app := setupWasmTestEnv(t).app

	sender := sdk.AccAddress("sender______________").String()
	contract := sdk.AccAddress("contract________________________").String()
	msg := wasmtypes.RawContractMessage(`{"transfer":{"amount":"1"}}`)
	funds := sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(5)))

	grantOf := func(filter proto.Message) authz.Grant {
		limitAny, err := codectypes.NewAnyWithValue(&wasmtypes.MaxFundsLimit{Amounts: funds})
		require.NoError(t, err)
		filterAny, err := codectypes.NewAnyWithValue(filter)
		require.NoError(t, err)
		grant, err := authz.NewGrant(time.Time{}, &wasmtypes.ContractExecutionAuthorization{
			Grants: []wasmtypes.ContractGrant{{Contract: contract, Limit: limitAny, Filter: filterAny}},
		}, nil)
		require.NoError(t, err)
		return grant
	}

	for _, tc := range []struct {
		name string
		msg  sdk.Msg
	}{
		{"instantiate", &wasmtypes.MsgInstantiateContract{Sender: sender, CodeID: 1, Label: "l", Msg: msg}},
		{"instantiate with funds", &wasmtypes.MsgInstantiateContract{Sender: sender, Admin: sender, CodeID: 1, Label: "l", Msg: msg, Funds: funds}},
		{"instantiate2", &wasmtypes.MsgInstantiateContract2{Sender: sender, CodeID: 1, Label: "l", Msg: msg, Salt: []byte("salt"), FixMsg: true}},
		{"execute", &wasmtypes.MsgExecuteContract{Sender: sender, Contract: contract, Msg: msg}},
		{"execute with funds", &wasmtypes.MsgExecuteContract{Sender: sender, Contract: contract, Msg: msg, Funds: funds}},
		{"migrate", &wasmtypes.MsgMigrateContract{Sender: sender, Contract: contract, CodeID: 2, Msg: msg}},
		{"sudo", &wasmtypes.MsgSudoContract{Authority: sender, Contract: contract, Msg: msg}},
		{"store and instantiate", &wasmtypes.MsgStoreAndInstantiateContract{Authority: sender, WASMByteCode: []byte("wasm"), Label: "l", Msg: msg}},
		{"store and migrate", &wasmtypes.MsgStoreAndMigrateContract{Authority: sender, WASMByteCode: []byte("wasm"), Contract: contract, Msg: msg}},
		{"authz grant with a funds limit", &authz.MsgGrant{Granter: sender, Grantee: contract,
			Grant: grantOf(&wasmtypes.AllowAllMessagesFilter{})}},
		// a repeated inline_json field, see x/wasm/amino_json.go
		{"authz grant with accepted messages", &authz.MsgGrant{Granter: sender, Grantee: contract,
			Grant: grantOf(&wasmtypes.AcceptedMessagesFilter{Messages: []wasmtypes.RawContractMessage{msg, wasmtypes.RawContractMessage(`{"burn":{"amount":"2"}}`)}})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signBytes, err := aminoJSONSignBytes(app, sender, tc.msg)
			require.NoError(t, err)

			var doc struct {
				Msgs []json.RawMessage `json:"msgs"`
			}
			require.NoError(t, json.Unmarshal(signBytes, &doc))
			require.Len(t, doc.Msgs, 1)
			legacy, err := sdk.SortJSON(app.LegacyAmino().MustMarshalJSON(tc.msg))
			require.NoError(t, err)
			require.Equal(t, string(legacy), string(doc.Msgs[0]))
		})
	}
}
