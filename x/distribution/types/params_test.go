package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	sdkmath "cosmossdk.io/math"

	"github.com/axiome-pro/axm-node/x/distribution/types"
)

func TestParams_ValidateBasic(t *testing.T) {
	toDec := sdkmath.LegacyMustNewDecFromStr

	type fields struct {
		CommunityTax            sdkmath.LegacyDec
		BaseProposerReward      sdkmath.LegacyDec
		BonusProposerReward     sdkmath.LegacyDec
		WithdrawAddrEnabled     bool
		BurnRate                sdkmath.LegacyDec
		ValidatorCommissionRate sdkmath.LegacyDec
	}
	tests := []struct {
		name    string
		fields  fields
		wantErr bool
	}{
		{"success", fields{toDec("0.1"), toDec("0"), toDec("0"), false, toDec("0.3"), toDec("0.3")}, false},
		{"negative community tax", fields{toDec("-0.1"), toDec("0"), toDec("0"), false, toDec("0.3"), toDec("0.3")}, true},
		{"negative base proposer reward (must not matter)", fields{toDec("0.1"), toDec("0"), toDec("-0.1"), false, toDec("0.3"), toDec("0.3")}, false},
		{"negative bonus proposer reward (must not matter)", fields{toDec("0.1"), toDec("0"), toDec("-0.1"), false, toDec("0.3"), toDec("0.3")}, false},
		{"total sum greater than 1 (must not matter)", fields{toDec("0.2"), toDec("0.5"), toDec("0.4"), false, toDec("0.3"), toDec("0.3")}, false},
		{"community tax greater than 1", fields{toDec("1.1"), toDec("0"), toDec("0"), false, toDec("0.3"), toDec("0.3")}, true},
		{"community tax nil", fields{sdkmath.LegacyDec{}, toDec("0"), toDec("0"), false, toDec("0.3"), toDec("0.3")}, true},
		{"zero and full rates", fields{toDec("0"), toDec("0"), toDec("0"), false, toDec("0"), toDec("1")}, false},
		{"burn rate nil", fields{toDec("0"), toDec("0"), toDec("0"), false, sdkmath.LegacyDec{}, toDec("0.3")}, true},
		{"negative burn rate", fields{toDec("0"), toDec("0"), toDec("0"), false, toDec("-0.1"), toDec("0.3")}, true},
		{"burn rate greater than 1", fields{toDec("0"), toDec("0"), toDec("0"), false, toDec("1.1"), toDec("0.3")}, true},
		// deprecated since v2.3.0, so a proposal may leave it out
		{"validator commission rate nil", fields{toDec("0"), toDec("0"), toDec("0"), false, toDec("0.3"), sdkmath.LegacyDec{}}, false},
		{"negative validator commission rate", fields{toDec("0"), toDec("0"), toDec("0"), false, toDec("0.3"), toDec("-0.1")}, true},
		{"validator commission rate greater than 1", fields{toDec("0"), toDec("0"), toDec("0"), false, toDec("0.3"), toDec("1.1")}, true},
		// the value stored on mainnet by the December 2025 params vote
		{"raw 18-decimal value passed as a rate", fields{toDec("0"), toDec("0"), toDec("0"), false, toDec("300000000000000000"), toDec("300000000000000000")}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := types.Params{
				CommunityTax:            tt.fields.CommunityTax,
				WithdrawAddrEnabled:     tt.fields.WithdrawAddrEnabled,
				BurnRate:                tt.fields.BurnRate,
				ValidatorCommissionRate: tt.fields.ValidatorCommissionRate,
			}
			if err := p.ValidateBasic(); (err != nil) != tt.wantErr {
				t.Errorf("ValidateBasic() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestDefaultParams(t *testing.T) {
	require.NoError(t, types.DefaultParams().ValidateBasic())
}
