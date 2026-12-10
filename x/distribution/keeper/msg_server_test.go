package keeper_test

import (
	"math/big"
	"testing"
	"time"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	"github.com/axiome-pro/axm-node/x/distribution"
	"github.com/axiome-pro/axm-node/x/distribution/keeper"
	distrtestutil "github.com/axiome-pro/axm-node/x/distribution/testutil"
	"github.com/axiome-pro/axm-node/x/distribution/types"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

// TestDepositValidatorRewardsPoolOverflow covers ISA-2025-005: a deposit that would
// overflow the validator's reward ratio must be rejected instead of halting the chain
// later, when the ratio is accumulated.
func TestDepositValidatorRewardsPoolOverflow(t *testing.T) {
	ctrl := gomock.NewController(t)
	key := storetypes.NewKVStoreKey(types.StoreKey)
	storeService := runtime.NewKVStoreService(key)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	encCfg := moduletestutil.MakeTestEncodingConfig(distribution.AppModuleBasic{})
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Time: time.Now()})

	bankKeeper := distrtestutil.NewMockBankKeeper(ctrl)
	stakingKeeper := distrtestutil.NewMockStakingKeeper(ctrl)
	accountKeeper := distrtestutil.NewMockAccountKeeper(ctrl)

	cfg := sdk.GetConfig()
	accountKeeper.EXPECT().GetModuleAddress("distribution").Return(distrAcc.GetAddress())
	accountKeeper.EXPECT().AddressCodec().Return(addresscodec.NewBech32Codec(cfg.GetBech32AccountAddrPrefix())).AnyTimes()
	stakingKeeper.EXPECT().ValidatorAddressCodec().Return(addresscodec.NewBech32Codec(cfg.GetBech32ValidatorAddrPrefix())).AnyTimes()
	bankKeeper.EXPECT().SendCoinsFromAccountToModule(gomock.Any(), gomock.Any(), types.ModuleName, gomock.Any()).Return(nil).AnyTimes()

	distrKeeper := keeper.NewKeeper(
		encCfg.Codec,
		storeService,
		accountKeeper,
		bankKeeper,
		stakingKeeper,
		"fee_collector",
		authtypes.NewModuleAddress("gov").String(),
	)
	require.NoError(t, distrKeeper.Params.Set(ctx, types.DefaultParams()))
	msgServer := keeper.NewMsgServerImpl(distrKeeper)

	val, err := distrtestutil.CreateValidator(valConsPk0, math.NewInt(100), commissionRate)
	require.NoError(t, err)
	valAddr := sdk.ValAddress(valConsAddr0)
	stakingKeeper.EXPECT().Validator(gomock.Any(), valAddr).Return(val, nil).AnyTimes()

	// LegacyDec accepts values up to 2^256 (about 1.16e77) since cosmossdk.io/math v1.4.0.
	// The validator's cumulative reward ratio is already 1e77.
	nearMax := math.LegacyNewDecFromBigIntWithPrec(pow10(95, 1), math.LegacyPrecision)
	require.NoError(t, distrKeeper.SetValidatorHistoricalRewards(ctx, valAddr, 0,
		types.NewValidatorHistoricalRewards(sdk.DecCoins{sdk.NewDecCoinFromDec(sdk.DefaultBondDenom, nearMax)}, 1)))
	require.NoError(t, distrKeeper.SetValidatorCurrentRewards(ctx, valAddr, types.NewValidatorCurrentRewards(sdk.DecCoins{}, 1)))

	depositor := sdk.AccAddress([]byte("depositor___________"))

	// A regular deposit is accepted.
	_, err = msgServer.DepositValidatorRewardsPool(ctx, &types.MsgDepositValidatorRewardsPool{
		Depositor:        depositor.String(),
		ValidatorAddress: val.GetOperator(),
		Amount:           sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, math.NewInt(1_000_000))),
	})
	require.NoError(t, err)

	// A 3e76 deposit is representable on its own, but together with the existing
	// ratio it would overflow, so it is rejected.
	huge := math.NewIntFromBigInt(pow10(76, 3))
	_, err = msgServer.DepositValidatorRewardsPool(ctx, &types.MsgDepositValidatorRewardsPool{
		Depositor:        depositor.String(),
		ValidatorAddress: val.GetOperator(),
		Amount:           sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, huge)),
	})
	require.ErrorContains(t, err, "deposit is too large")
}

// pow10 returns mul * 10^exp.
func pow10(exp, mul int64) *big.Int {
	v := new(big.Int).Exp(big.NewInt(10), big.NewInt(exp), nil)
	return v.Mul(v, big.NewInt(mul))
}
