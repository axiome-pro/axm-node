package app

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

// TestReferralAminoJSONSignBytes pins SIGN_MODE_LEGACY_AMINO_JSON sign bytes of
// MsgBurnPartnerFee (Ledger, Keplr, CosmJS). Without an amino.name x/tx used the
// type URL as the amino type, and the legacy amino codec did not know the
// message at all. The expected documents were produced by @cosmjs/amino 0.32
// (makeSignDoc + serializeSignDoc).
func TestReferralAminoJSONSignBytes(t *testing.T) {
	app := setupWasmTestEnv(t).app
	sender := sdk.AccAddress("sender______________").String()

	cases := []struct {
		name string
		msg  sdk.Msg
		want string
	}{
		{
			name: "burn partner fee",
			msg: &referraltypes.MsgBurnPartnerFee{FromAddress: sender,
				Amount: sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(5)))},
			want: `{"account_number":"7","chain_id":"axiome-1","fee":{"amount":[{"amount":"20000","denom":"uaxm"}],"gas":"300000"},"memo":"","msgs":[{"type":"axiome/MsgBurnPartnerFee","value":{"amount":[{"amount":"5","denom":"uaxm"}],"from_address":"axm1wdjkuer9wf047h6lta047h6lta047h6l2swwz9"}}],"sequence":"3"}`,
		},
		{
			name: "burn partner fee without coins",
			msg:  &referraltypes.MsgBurnPartnerFee{FromAddress: sender},
			want: `{"account_number":"7","chain_id":"axiome-1","fee":{"amount":[{"amount":"20000","denom":"uaxm"}],"gas":"300000"},"memo":"","msgs":[{"type":"axiome/MsgBurnPartnerFee","value":{"amount":[],"from_address":"axm1wdjkuer9wf047h6lta047h6lta047h6l2swwz9"}}],"sequence":"3"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := aminoJSONSignBytes(app, sender, tc.msg)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}

	// The legacy amino codec (used by /cosmos/tx/v1beta1/encode/amino) must encode
	// every referral message the same way as the sign bytes; the default params
	// have uret_mode off, which x/tx used to omit.
	authority := authtypes.NewModuleAddress("vote").String()
	for _, msg := range []sdk.Msg{
		&referraltypes.MsgRegisterReferral{ReferralAddress: sender, ReferrerAddress: authority},
		&referraltypes.MsgUpdateParams{Authority: authority, Params: referraltypes.DefaultParams()},
		&referraltypes.MsgBurnPartnerFee{FromAddress: sender, Amount: sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(5)))},
	} {
		t.Run(sdk.MsgTypeURL(msg), func(t *testing.T) {
			signers, _, err := app.appCodec.GetMsgV1Signers(msg)
			require.NoError(t, err)
			signBytes, err := aminoJSONSignBytes(app, sdk.AccAddress(signers[0]).String(), msg)
			require.NoError(t, err)

			var doc struct {
				Msgs []json.RawMessage `json:"msgs"`
			}
			require.NoError(t, json.Unmarshal(signBytes, &doc))
			require.Len(t, doc.Msgs, 1)
			legacy, err := sdk.SortJSON(app.LegacyAmino().MustMarshalJSON(msg))
			require.NoError(t, err)
			require.Equal(t, string(legacy), string(doc.Msgs[0]))
		})
	}
}
