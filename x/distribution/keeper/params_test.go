package keeper_test

import (
	"testing"
	"time"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	"github.com/axiome-pro/axm-node/app/params"
	"github.com/axiome-pro/axm-node/x/distribution"
	"github.com/axiome-pro/axm-node/x/distribution/keeper"
	distrtestutil "github.com/axiome-pro/axm-node/x/distribution/testutil"
	disttypes "github.com/axiome-pro/axm-node/x/distribution/types"
	"github.com/cosmos/cosmos-sdk/codec/address"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

func setupParamsTestKeeper(t *testing.T) (sdk.Context, keeper.Keeper) {
	t.Helper()

	ctrl := gomock.NewController(t)
	key := storetypes.NewKVStoreKey(disttypes.StoreKey)
	storeService := runtime.NewKVStoreService(key)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	encCfg := moduletestutil.MakeTestEncodingConfig(distribution.AppModuleBasic{})
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: time.Now()})

	bankKeeper := distrtestutil.NewMockBankKeeper(ctrl)
	stakingKeeper := distrtestutil.NewMockStakingKeeper(ctrl)
	accountKeeper := distrtestutil.NewMockAccountKeeper(ctrl)

	accountKeeper.EXPECT().GetModuleAddress("distribution").Return(distrAcc.GetAddress())
	stakingKeeper.EXPECT().ValidatorAddressCodec().Return(address.NewBech32Codec(params.Bech32PrefixValAddr)).AnyTimes()
	accountKeeper.EXPECT().AddressCodec().Return(address.NewBech32Codec(params.Bech32PrefixAccAddr)).AnyTimes()

	distrKeeper := keeper.NewKeeper(
		encCfg.Codec,
		storeService,
		accountKeeper,
		bankKeeper,
		stakingKeeper,
		"fee_collector",
		authtypes.NewModuleAddress("gov").String(),
	)

	return ctx, distrKeeper
}

// TestBurnRateFromParamsCommissionFromValidator guards against the rates being
// hard-coded again: the burn rate follows the stored params, and each validator
// keeps its own commission rate, whatever the deprecated
// validator_commission_rate param says.
func TestBurnRateFromParamsCommissionFromValidator(t *testing.T) {
	ctx, distrKeeper := setupParamsTestKeeper(t)

	distrParams := disttypes.DefaultParams()
	distrParams.BurnRate = math.LegacyNewDecWithPrec(1, 1)
	distrParams.ValidatorCommissionRate = math.LegacyNewDecWithPrec(5, 1)
	require.NoError(t, distrKeeper.Params.Set(ctx, distrParams))

	burnRate, err := distrKeeper.GetBurnRate(ctx)
	require.NoError(t, err)
	require.Equal(t, distrParams.BurnRate, burnRate)

	tokens := sdk.DecCoins{{Denom: sdk.DefaultBondDenom, Amount: math.LegacyNewDec(10)}}
	for _, tc := range []struct {
		pk         cryptotypes.PubKey
		consAddr   sdk.ConsAddress
		rate       math.LegacyDec
		commission math.LegacyDec
		rewards    math.LegacyDec
	}{
		{valConsPk0, valConsAddr0, math.LegacyNewDecWithPrec(1, 1), math.LegacyNewDec(1), math.LegacyNewDec(9)},
		{valConsPk1, valConsAddr1, math.LegacyNewDecWithPrec(3, 1), math.LegacyNewDec(3), math.LegacyNewDec(7)},
	} {
		val, err := distrtestutil.CreateValidator(tc.pk, math.NewInt(100), tc.rate)
		require.NoError(t, err)
		require.NoError(t, distrKeeper.AllocateTokensToValidator(ctx, val, tokens))

		valAddr := sdk.ValAddress(tc.consAddr)
		valCommission, err := distrKeeper.GetValidatorAccumulatedCommission(ctx, valAddr)
		require.NoError(t, err)
		require.Equal(t, sdk.DecCoins{{Denom: sdk.DefaultBondDenom, Amount: tc.commission}}, valCommission.Commission)

		currentRewards, err := distrKeeper.GetValidatorCurrentRewards(ctx, valAddr)
		require.NoError(t, err)
		require.Equal(t, sdk.DecCoins{{Denom: sdk.DefaultBondDenom, Amount: tc.rewards}}, currentRewards.Rewards)
	}
}

// TestUpdateParamsRejectsOutOfRangeRates replays the December 2025 mainnet vote,
// which stored 300000000000000000 instead of 0.3 for both rates.
func TestUpdateParamsRejectsOutOfRangeRates(t *testing.T) {
	ctx, distrKeeper := setupParamsTestKeeper(t)
	require.NoError(t, distrKeeper.Params.Set(ctx, disttypes.DefaultParams()))
	msgServer := keeper.NewMsgServerImpl(distrKeeper)

	bad := disttypes.DefaultParams()
	bad.BurnRate = math.LegacyMustNewDecFromStr("300000000000000000")
	bad.ValidatorCommissionRate = math.LegacyMustNewDecFromStr("300000000000000000")
	_, err := msgServer.UpdateParams(ctx, &disttypes.MsgUpdateParams{Authority: distrKeeper.GetAuthority(), Params: bad})
	require.ErrorContains(t, err, "burn rate too large")

	stored, err := distrKeeper.Params.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, disttypes.DefaultParams(), stored)

	good := disttypes.DefaultParams()
	good.ValidatorCommissionRate = math.LegacyNewDecWithPrec(25, 2)
	_, err = msgServer.UpdateParams(ctx, &disttypes.MsgUpdateParams{Authority: distrKeeper.GetAuthority(), Params: good})
	require.NoError(t, err)

	stored, err = distrKeeper.Params.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, good, stored)

	// the deprecated validator_commission_rate may be left out and keeps its value
	withoutDeprecated := disttypes.DefaultParams()
	withoutDeprecated.BurnRate = math.LegacyNewDecWithPrec(2, 1)
	withoutDeprecated.ValidatorCommissionRate = math.LegacyDec{}
	_, err = msgServer.UpdateParams(ctx, &disttypes.MsgUpdateParams{Authority: distrKeeper.GetAuthority(), Params: withoutDeprecated})
	require.NoError(t, err)

	stored, err = distrKeeper.Params.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, math.LegacyNewDecWithPrec(2, 1), stored.BurnRate)
	require.Equal(t, good.ValidatorCommissionRate, stored.ValidatorCommissionRate)
}

// TestInitGenesisRejectsOutOfRangeRates covers genesis files exported before
// v2.3.0, which still carry the rates stored by the December 2025 vote.
func TestInitGenesisRejectsOutOfRangeRates(t *testing.T) {
	ctx, distrKeeper := setupParamsTestKeeper(t)

	gs := disttypes.DefaultGenesisState()
	gs.Params.BurnRate = math.LegacyMustNewDecFromStr("300000000000000000")

	defer func() {
		r := recover()
		require.NotNil(t, r)
		err, ok := r.(error)
		require.True(t, ok)
		require.ErrorContains(t, err, "invalid distribution params in genesis: burn rate too large")
	}()
	distrKeeper.InitGenesis(ctx, *gs)
}
