package types_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	"github.com/axiome-pro/axm-node/x/staking/types"
)

func TestValidateGenesisCommission(t *testing.T) {
	dec := math.LegacyMustNewDecFromStr

	// genesis files exported before v2.3.0 carry validators without a commission
	require.ErrorContains(t, types.Commission{}.ValidateGenesisCommission(), "commission rates must be set")

	require.NoError(t, types.NewCommission(math.LegacyZeroDec(), math.LegacyZeroDec(), math.LegacyZeroDec()).ValidateGenesisCommission())
	require.NoError(t, types.NewCommission(dec("0.3"), dec("0.7"), dec("0.01")).ValidateGenesisCommission())
	require.ErrorIs(t, types.NewCommission(dec("0.8"), dec("0.7"), dec("0.01")).ValidateGenesisCommission(), types.ErrCommissionGTMaxRate)
}

// A rate missing from a message decodes as a nil decimal; validation must reject
// it instead of panicking on the nil value.
func TestCommissionWithMissingRates(t *testing.T) {
	dec := math.LegacyMustNewDecFromStr

	for name, rates := range map[string]types.CommissionRates{
		"rate":            {MaxRate: dec("0.2"), MaxChangeRate: dec("0.01")},
		"max rate":        {Rate: dec("0.1"), MaxChangeRate: dec("0.01")},
		"max change rate": {Rate: dec("0.1"), MaxRate: dec("0.2")},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorContains(t, rates.Validate(), "commission rates must be set")
		})
	}

	commission := types.NewCommission(dec("0.1"), dec("0.2"), dec("0.01"))
	require.ErrorContains(t, commission.ValidateNewRate(math.LegacyDec{}, time.Now()), "commission rate must be set")
}
