package keeper_test

import (
	"testing"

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
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	"github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

// The emission minted at withdrawal goes where the rewards go. When a hook
// withdraws for a delegator whose withdraw address is blocked, the rewards fall
// back to the delegator or, if it is blocked too, to the community pool, and
// the emission follows them.
func TestBeforeDelegationSharesModifiedEmissionFollowsRewards(t *testing.T) {
	valAddr := sdk.ValAddress(valConsAddr0)
	withdrawAddr := sdk.AccAddress(valConsAddr1)
	owner := sdk.AccAddress(valAddr)

	for _, tc := range []struct {
		name         string
		ownerBlocked bool
	}{
		{"redirected to the delegator", false},
		{"redirected to the community pool", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			key := storetypes.NewKVStoreKey(disttypes.StoreKey)
			testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
			encCfg := moduletestutil.MakeTestEncodingConfig(distribution.AppModuleBasic{})
			ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Height: 1})

			bankKeeper := distrtestutil.NewMockBankKeeper(ctrl)
			stakingKeeper := distrtestutil.NewMockStakingKeeper(ctrl)
			accountKeeper := distrtestutil.NewMockAccountKeeper(ctrl)
			accountKeeper.EXPECT().GetModuleAddress("distribution").Return(distrAcc.GetAddress())
			stakingKeeper.EXPECT().ValidatorAddressCodec().Return(address.NewBech32Codec(params.Bech32PrefixValAddr)).AnyTimes()
			accountKeeper.EXPECT().AddressCodec().Return(address.NewBech32Codec(params.Bech32PrefixAccAddr)).AnyTimes()
			stakingKeeper.EXPECT().MaximumMonthlyPoints(gomock.Any()).Return(stakingtypes.DefaultMaximumMonthlyPoints, nil).AnyTimes()
			stakingKeeper.EXPECT().ValidatorEmissionRate(gomock.Any()).Return(math.LegacyZeroDec(), nil).AnyTimes()
			stakingKeeper.EXPECT().BondDenom(gomock.Any()).Return(params.DefaultBondDenom, nil).AnyTimes()

			distrKeeper := keeper.NewKeeper(encCfg.Codec, runtime.NewKVStoreService(key), accountKeeper, bankKeeper,
				stakingKeeper, "fee_collector", authtypes.NewModuleAddress("gov").String())
			require.NoError(t, distrKeeper.FeePool.Set(ctx, disttypes.InitialFeePool()))
			require.NoError(t, distrKeeper.Params.Set(ctx, disttypes.DefaultParams()))

			// the validator collected a full month of points, the delegation none:
			// the emission is the whole stake of the delegation, 100
			val, err := distrtestutil.CreateValidator(valConsPk0, math.NewInt(100), commissionRate)
			require.NoError(t, err)
			val.Commission = stakingtypes.NewCommission(math.LegacyZeroDec(), math.LegacyNewDecWithPrec(5, 1), math.LegacyNewDec(0))
			val.Points = stakingtypes.DefaultMaximumMonthlyPoints
			del := stakingtypes.NewDelegation(owner.String(), valAddr.String(), val.DelegatorShares)
			stakingKeeper.EXPECT().Validator(gomock.Any(), valAddr).Return(val, nil).AnyTimes()
			stakingKeeper.EXPECT().Delegation(gomock.Any(), owner, valAddr).Return(del, nil).AnyTimes()

			require.NoError(t, distrtestutil.CallCreateValidatorHooks(ctx, distrKeeper, owner, valAddr))
			ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
			require.NoError(t, distrKeeper.SetDelegatorWithdrawAddr(ctx, owner, withdrawAddr))

			initial := sdk.TokensFromConsensusPower(10, sdk.DefaultPowerReduction)
			require.NoError(t, distrKeeper.AllocateTokensToValidator(ctx, val, sdk.DecCoins{sdk.NewDecCoin(sdk.DefaultBondDenom, initial)}))

			emissionDenom, _ := sdk.GetBaseDenom()
			if emissionDenom == "" {
				emissionDenom = sdk.DefaultBondDenom
			}
			emission := sdk.NewCoins(sdk.NewCoin(emissionDenom, math.NewInt(100)))
			paid := sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, initial)).Add(emission...)

			bankKeeper.EXPECT().MintCoins(gomock.Any(), disttypes.ModuleName, emission).Return(nil).Times(1)
			stakingKeeper.EXPECT().UpdateEmissionPoints(gomock.Any(), del, val.Points).Return(nil).Times(1)
			bankKeeper.EXPECT().BlockedAddr(withdrawAddr).Return(true).Times(1)
			bankKeeper.EXPECT().BlockedAddr(owner).Return(tc.ownerBlocked).Times(1)
			if !tc.ownerBlocked {
				bankKeeper.EXPECT().SendCoinsFromModuleToAccount(gomock.Any(), disttypes.ModuleName, owner, paid).Return(nil).Times(1)
			}

			before, err := distrKeeper.FeePool.Get(ctx)
			require.NoError(t, err)
			require.NoError(t, distrKeeper.Hooks().BeforeDelegationSharesModified(ctx, owner, valAddr))
			after, err := distrKeeper.FeePool.Get(ctx)
			require.NoError(t, err)

			got := after.CommunityPool.Sub(before.CommunityPool)
			if tc.ownerBlocked {
				require.Equal(t, sdk.NewDecCoinsFromCoins(paid...), got, "the community pool gets the rewards and the emission")
			} else {
				require.True(t, got.IsZero(), "the community pool gets nothing, got %s", got)
			}
		})
	}
}
