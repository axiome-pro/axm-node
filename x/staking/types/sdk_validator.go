package types

import (
	sdkstakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// ToSDKValidator converts the validator into the cosmos-sdk representation that
// wasmd (contract staking queries) and ibc-go (historical info) are typed
// against. The two messages are structurally the same, so every field is copied
// as is. The commission is the one on fee rewards; the emission share is the
// chain-wide validator_emission_rate.
func (v Validator) ToSDKValidator() sdkstakingtypes.Validator {
	return sdkstakingtypes.Validator{
		OperatorAddress: v.OperatorAddress,
		ConsensusPubkey: v.ConsensusPubkey,
		Jailed:          v.Jailed,
		// the BondStatus enums have the same values in both packages
		Status:          sdkstakingtypes.BondStatus(v.Status),
		Tokens:          v.Tokens,
		DelegatorShares: v.DelegatorShares,
		Description: sdkstakingtypes.Description{
			Moniker:         v.Description.Moniker,
			Identity:        v.Description.Identity,
			Website:         v.Description.Website,
			SecurityContact: v.Description.SecurityContact,
			Details:         v.Description.Details,
		},
		UnbondingHeight: v.UnbondingHeight,
		UnbondingTime:   v.UnbondingTime,
		Commission: sdkstakingtypes.Commission{
			CommissionRates: sdkstakingtypes.NewCommissionRates(
				v.Commission.Rate, v.Commission.MaxRate, v.Commission.MaxChangeRate),
			UpdateTime: v.Commission.UpdateTime,
		},
		MinSelfDelegation:       v.MinSelfDelegation,
		UnbondingOnHoldRefCount: v.UnbondingOnHoldRefCount,
		UnbondingIds:            v.UnbondingIds,
	}
}
