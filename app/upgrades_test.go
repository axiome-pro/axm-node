package app

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	"github.com/axiome-pro/axm-node/x/distribution"
	distrkeeper "github.com/axiome-pro/axm-node/x/distribution/keeper"
	distrtestutil "github.com/axiome-pro/axm-node/x/distribution/testutil"
	distrtypes "github.com/axiome-pro/axm-node/x/distribution/types"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

func TestFixDistributionRatesV230(t *testing.T) {
	toDec := math.LegacyMustNewDecFromStr

	tests := []struct {
		name           string
		burnRate       math.LegacyDec
		commissionRate math.LegacyDec
	}{
		// mainnet: the December 2025 vote stored the raw 18-decimal value
		{"mainnet", toDec("300000000000000000"), toDec("300000000000000000")},
		// demo network: the original genesis values, which the hard-coded getters overrode
		{"demo network", toDec("0.3"), toDec("0.003")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			key := storetypes.NewKVStoreKey(distrtypes.StoreKey)
			testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
			ctx := testCtx.Ctx
			encCfg := moduletestutil.MakeTestEncodingConfig(distribution.AppModuleBasic{})

			accountKeeper := distrtestutil.NewMockAccountKeeper(ctrl)
			accountKeeper.EXPECT().GetModuleAddress(distrtypes.ModuleName).Return(authtypes.NewModuleAddress(distrtypes.ModuleName))

			k := distrkeeper.NewKeeper(
				encCfg.Codec,
				runtime.NewKVStoreService(key),
				accountKeeper,
				distrtestutil.NewMockBankKeeper(ctrl),
				distrtestutil.NewMockStakingKeeper(ctrl),
				authtypes.FeeCollectorName,
				authtypes.NewModuleAddress("vote").String(),
			)

			before := distrtypes.Params{
				CommunityTax:            toDec("0.02"),
				BaseProposerReward:      math.LegacyZeroDec(),
				BonusProposerReward:     math.LegacyZeroDec(),
				WithdrawAddrEnabled:     false,
				BurnRate:                tt.burnRate,
				ValidatorCommissionRate: tt.commissionRate,
			}
			// the store does not validate, which is how the bad values got persisted
			require.NoError(t, k.Params.Set(ctx, before))

			require.NoError(t, fixDistributionRatesV230(ctx, k))

			after, err := k.Params.Get(ctx)
			require.NoError(t, err)
			require.NoError(t, after.ValidateBasic())

			want := before
			want.BurnRate = toDec("0.3")
			want.ValidatorCommissionRate = toDec("0.3")
			require.Equal(t, want, after)
		})
	}
}

func TestSetValidatorCommissionsV230(t *testing.T) {
	env := setupWasmTestEnv(t)
	ctx, k := env.ctx, env.app.StakingKeeper

	// a validator outside the active set gets its commission as well
	extra, err := stakingtypes.NewValidator(sdk.ValAddress(ed25519.GenPrivKey().PubKey().Address()).String(),
		ed25519.GenPrivKey().PubKey(), stakingtypes.Description{Moniker: "unbonded"})
	require.NoError(t, err)
	require.NoError(t, k.SetValidator(ctx, extra))

	before, err := k.GetAllValidators(ctx)
	require.NoError(t, err)
	require.Len(t, before, 3)

	require.NoError(t, setValidatorCommissionsV230(ctx, k))

	params, err := k.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, math.LegacyNewDecWithPrec(5, 2), params.MinCommissionRate)

	after, err := k.GetAllValidators(ctx)
	require.NoError(t, err)
	require.Len(t, after, len(before))
	want := stakingtypes.NewCommissionWithTime(math.LegacyNewDecWithPrec(3, 1), math.LegacyNewDecWithPrec(7, 1),
		math.LegacyNewDecWithPrec(1, 2), ctx.BlockTime())
	for i := range after {
		require.True(t, want.Equal(after[i].Commission), "validator %s commission %s", after[i].OperatorAddress, after[i].Commission)
		// nothing else changes
		expected := before[i]
		expected.Commission = after[i].Commission
		require.True(t, expected.Equal(&after[i]), "validator %s changed beyond its commission", after[i].OperatorAddress)
	}
}

func TestSetBlockGasLimitV230(t *testing.T) {
	env := setupWasmTestEnv(t)
	ctx, k := env.ctx, env.app.ConsensusParamsKeeper
	setMaxGas := func(gas int64) {
		params, err := k.ParamsStore.Get(ctx)
		require.NoError(t, err)
		params.Block.MaxGas = gas
		require.NoError(t, k.ParamsStore.Set(ctx, params))
	}
	maxGas := func() int64 {
		params, err := k.ParamsStore.Get(ctx)
		require.NoError(t, err)
		return params.Block.MaxGas
	}

	// mainnet has no limit
	setMaxGas(-1)
	before, err := k.ParamsStore.Get(ctx)
	require.NoError(t, err)
	require.NoError(t, setBlockGasLimitV230(ctx, k))
	require.Equal(t, int64(V230BlockMaxGas), maxGas())
	// nothing else changes
	after, err := k.ParamsStore.Get(ctx)
	require.NoError(t, err)
	after.Block.MaxGas = before.Block.MaxGas
	require.Equal(t, before, after)

	// a limit voted before the upgrade stays
	setMaxGas(50_000_000)
	require.NoError(t, setBlockGasLimitV230(ctx, k))
	require.Equal(t, int64(50_000_000), maxGas())
}
