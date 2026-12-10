package app

import (
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"

	"cosmossdk.io/math"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdkstakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	axmstakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
)

// TestBondStatusValuesMatch guards the assumption ToSDKValidator relies on when
// it converts the status with a plain numeric cast (the validators wasm sees). The two enums are declared in
// different proto packages, so nothing but this test keeps them aligned.
func TestBondStatusValuesMatch(t *testing.T) {
	cases := []struct {
		axm axmstakingtypes.BondStatus
		sdk sdkstakingtypes.BondStatus
	}{
		{axmstakingtypes.Unspecified, sdkstakingtypes.Unspecified},
		{axmstakingtypes.Unbonded, sdkstakingtypes.Unbonded},
		{axmstakingtypes.Unbonding, sdkstakingtypes.Unbonding},
		{axmstakingtypes.Bonded, sdkstakingtypes.Bonded},
	}

	for _, c := range cases {
		if int32(c.axm) != int32(c.sdk) {
			t.Fatalf("bond status drifted: axiome %d (%s) vs cosmos-sdk %d (%s)",
				c.axm, c.axm, c.sdk, c.sdk)
		}
	}
}

// TestToSDKValidatorCopiesFields: contracts query validators through the wasm
// staking keeper, which converts the fork's validators with ToSDKValidator.
func TestToSDKValidatorCopiesFields(t *testing.T) {
	pubkey, err := codectypes.NewAnyWithValue(&sdkstakingtypes.Description{})
	if err != nil {
		t.Fatalf("building a placeholder Any: %v", err)
	}
	unbondingAt := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)

	in := axmstakingtypes.Validator{
		OperatorAddress: "axmvaloper1test",
		ConsensusPubkey: pubkey,
		Jailed:          true,
		Status:          axmstakingtypes.Bonded,
		Tokens:          math.NewInt(1234567),
		DelegatorShares: math.LegacyNewDec(42),
		Description: axmstakingtypes.Description{
			Moniker:         "moniker",
			Identity:        "identity",
			Website:         "https://example.invalid",
			SecurityContact: "security@example.invalid",
			Details:         "details",
		},
		UnbondingHeight: 99,
		UnbondingTime:   unbondingAt,
		Commission: axmstakingtypes.NewCommissionWithTime(
			math.LegacyNewDecWithPrec(3, 1), math.LegacyNewDecWithPrec(7, 1), math.LegacyNewDecWithPrec(1, 2), unbondingAt),
		MinSelfDelegation:       math.NewInt(7),
		UnbondingOnHoldRefCount: 3,
		UnbondingIds:            []uint64{1, 2, 3},
	}

	got := in.ToSDKValidator()

	if got.OperatorAddress != in.OperatorAddress {
		t.Errorf("operator address: got %q, want %q", got.OperatorAddress, in.OperatorAddress)
	}
	if got.ConsensusPubkey != in.ConsensusPubkey {
		t.Error("consensus pubkey was not carried over")
	}
	if !got.Jailed {
		t.Error("jailed flag was lost")
	}
	if got.Status != sdkstakingtypes.Bonded {
		t.Errorf("status: got %s, want %s", got.Status, sdkstakingtypes.Bonded)
	}
	if !got.Tokens.Equal(in.Tokens) {
		t.Errorf("tokens: got %s, want %s", got.Tokens, in.Tokens)
	}
	if !got.DelegatorShares.Equal(in.DelegatorShares) {
		t.Errorf("delegator shares: got %s, want %s", got.DelegatorShares, in.DelegatorShares)
	}
	if got.Description.Moniker != in.Description.Moniker ||
		got.Description.Identity != in.Description.Identity ||
		got.Description.Website != in.Description.Website ||
		got.Description.SecurityContact != in.Description.SecurityContact ||
		got.Description.Details != in.Description.Details {
		t.Errorf("description was not copied faithfully: %+v", got.Description)
	}
	if got.UnbondingHeight != in.UnbondingHeight {
		t.Errorf("unbonding height: got %d, want %d", got.UnbondingHeight, in.UnbondingHeight)
	}
	if !got.UnbondingTime.Equal(in.UnbondingTime) {
		t.Errorf("unbonding time: got %s, want %s", got.UnbondingTime, in.UnbondingTime)
	}
	if !got.MinSelfDelegation.Equal(in.MinSelfDelegation) {
		t.Errorf("min self delegation: got %s, want %s", got.MinSelfDelegation, in.MinSelfDelegation)
	}
	if got.UnbondingOnHoldRefCount != in.UnbondingOnHoldRefCount {
		t.Errorf("unbonding on hold ref count: got %d, want %d",
			got.UnbondingOnHoldRefCount, in.UnbondingOnHoldRefCount)
	}
	if len(got.UnbondingIds) != len(in.UnbondingIds) {
		t.Errorf("unbonding ids: got %v, want %v", got.UnbondingIds, in.UnbondingIds)
	}

	if !got.Commission.Rate.Equal(in.Commission.Rate) ||
		!got.Commission.MaxRate.Equal(in.Commission.MaxRate) ||
		!got.Commission.MaxChangeRate.Equal(in.Commission.MaxChangeRate) ||
		!got.Commission.UpdateTime.Equal(in.Commission.UpdateTime) {
		t.Errorf("commission was not copied faithfully: %+v", got.Commission)
	}
}

// TestIBCStoreKeysAreDistinct is a cheap guard on the list the upgrade handler
// and the wiring share: a duplicate or an empty entry there would surface as a
// confusing mount error at the upgrade height.
func TestIBCStoreKeysAreDistinct(t *testing.T) {
	seen := make(map[string]struct{}, len(ibcStoreKeys))
	for _, k := range ibcStoreKeys {
		if k == "" {
			t.Fatal("empty store key in ibcStoreKeys")
		}
		if _, dup := seen[k]; dup {
			t.Fatalf("duplicate store key %q", k)
		}
		seen[k] = struct{}{}
	}
	if len(ibcStoreKeys) != 3 {
		t.Fatalf("expected the ibc, transfer and ratelimit store keys, got %v", ibcStoreKeys)
	}
}

// TestUpstreamStakingParamsQuery checks the endpoint IBC relayers read the
// unbonding period from: Hermes queries only cosmos.staking.v1beta1.Query/Params.
func TestUpstreamStakingParamsQuery(t *testing.T) {
	env := setupWasmTestEnv(t)

	const path = "/cosmos.staking.v1beta1.Query/Params"
	handler := env.app.GRPCQueryRouter().Route(path)
	if handler == nil {
		t.Fatalf("%s is not served", path)
	}
	req, err := (&sdkstakingtypes.QueryParamsRequest{}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	res, err := handler(env.ctx, &abci.RequestQuery{Path: path, Data: req})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	var got sdkstakingtypes.QueryParamsResponse
	if err := got.Unmarshal(res.Value); err != nil {
		t.Fatal(err)
	}

	want, err := env.app.StakingKeeper.GetParams(env.ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := got.Params
	if p.UnbondingTime != want.UnbondingTime || p.MaxValidators != want.MaxValidators ||
		p.MaxEntries != want.MaxEntries || p.HistoricalEntries != want.HistoricalEntries ||
		p.BondDenom != want.BondDenom || !p.MinCommissionRate.Equal(want.MinCommissionRate) {
		t.Fatalf("upstream params %+v do not match the module params %+v", p, want)
	}
	// Hermes refuses to relay for a chain without historical entries
	if p.UnbondingTime == 0 || p.HistoricalEntries == 0 {
		t.Fatalf("relayers need a non-zero unbonding time and historical entries, got %+v", p)
	}

	// the rest of the upstream service is not served
	if _, err := env.app.GRPCQueryRouter().Route("/cosmos.staking.v1beta1.Query/Validators")(env.ctx,
		&abci.RequestQuery{Path: "/cosmos.staking.v1beta1.Query/Validators"}); err == nil {
		t.Fatal("upstream Validators query should stay unimplemented")
	}
}
