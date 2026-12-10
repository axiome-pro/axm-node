package types

import (
	"fmt"

	"cosmossdk.io/math"
)

// DefaultParams returns default distribution parameters
func DefaultParams() Params {
	return Params{
		CommunityTax:        math.LegacyNewDecWithPrec(0, 2), // 0%
		BaseProposerReward:  math.LegacyZeroDec(),            // deprecated
		BonusProposerReward: math.LegacyZeroDec(),            // deprecated
		WithdrawAddrEnabled: true,
		BurnRate:            math.LegacyNewDecWithPrec(3, 1), // 30%
		// Deprecated: validators set their own commission since v2.3.0; kept
		// for compatibility and still validated
		ValidatorCommissionRate: math.LegacyNewDecWithPrec(3, 1), // 30%
	}
}

// ValidateBasic performs basic validation on distribution parameters.
func (p Params) ValidateBasic() error {
	if err := validateCommunityTax(p.CommunityTax); err != nil {
		return err
	}
	if err := validateRate("burn rate", p.BurnRate); err != nil {
		return err
	}
	// deprecated and unused since v2.3.0: may be left out, but not out of range
	if p.ValidatorCommissionRate.IsNil() {
		return nil
	}
	return validateRate("validator commission rate", p.ValidatorCommissionRate)
}

// validateRate checks that a share parameter lies within [0, 1].
func validateRate(name string, v math.LegacyDec) error {
	if v.IsNil() {
		return fmt.Errorf("%s must be not nil", name)
	}
	if v.IsNegative() {
		return fmt.Errorf("%s must be positive: %s", name, v)
	}
	if v.GT(math.LegacyOneDec()) {
		return fmt.Errorf("%s too large: %s", name, v)
	}

	return nil
}

func validateCommunityTax(i any) error {
	v, ok := i.(math.LegacyDec)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	if v.IsNil() {
		return fmt.Errorf("community tax must be not nil")
	}
	if v.IsNegative() {
		return fmt.Errorf("community tax must be positive: %s", v)
	}
	if v.GT(math.LegacyOneDec()) {
		return fmt.Errorf("community tax too large: %s", v)
	}

	return nil
}

func validateWithdrawAddrEnabled(i any) error {
	_, ok := i.(bool)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	return nil
}
