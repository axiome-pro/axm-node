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
	"github.com/axiome-pro/axm-node/x/distribution/types"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	"github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

// A delegation whose starting period has no historical rewards record must not
// be paid from a zero ratio (cosmos-sdk #26518): read as empty, the missing
// record made the delegation earn the whole cumulative ratio of the ending
// period, as if it had been staked since the validator was created.
func TestCalculateDelegationRewardsMissingStartingPeriod(t *testing.T) {
	ctrl := gomock.NewController(t)
	key := storetypes.NewKVStoreKey(types.StoreKey)
	storeService := runtime.NewKVStoreService(key)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	encCfg := moduletestutil.MakeTestEncodingConfig(distribution.AppModuleBasic{})
	ctx := testCtx.Ctx.WithBlockHeader(cmtproto.Header{Height: 10})

	bankKeeper := distrtestutil.NewMockBankKeeper(ctrl)
	stakingKeeper := distrtestutil.NewMockStakingKeeper(ctrl)
	accountKeeper := distrtestutil.NewMockAccountKeeper(ctrl)
	accountKeeper.EXPECT().GetModuleAddress("distribution").Return(distrAcc.GetAddress())
	stakingKeeper.EXPECT().ValidatorAddressCodec().Return(address.NewBech32Codec(params.Bech32PrefixValAddr)).AnyTimes()
	accountKeeper.EXPECT().AddressCodec().Return(address.NewBech32Codec(params.Bech32PrefixAccAddr)).AnyTimes()

	distrKeeper := keeper.NewKeeper(encCfg.Codec, storeService, accountKeeper, bankKeeper, stakingKeeper,
		"fee_collector", authtypes.NewModuleAddress("gov").String())

	val, err := distrtestutil.CreateValidator(valConsPk0, math.NewInt(100), commissionRate)
	require.NoError(t, err)
	valAddr := sdk.ValAddress(valConsAddr0)
	delAddr := sdk.AccAddress(valAddr)
	del := stakingtypes.NewDelegation(delAddr.String(), valAddr.String(), val.DelegatorShares)

	// the delegation started after period 1, whose record is gone; period 2 ended
	// with a cumulative ratio of 5stake per token
	stake := math.LegacyNewDec(100)
	require.NoError(t, distrKeeper.SetDelegatorStartingInfo(ctx, valAddr, delAddr, types.NewDelegatorStartingInfo(1, stake, 5)))
	ratio := sdk.DecCoins{sdk.NewDecCoinFromDec(sdk.DefaultBondDenom, math.LegacyNewDec(5))}
	require.NoError(t, distrKeeper.SetValidatorHistoricalRewards(ctx, valAddr, 2, types.NewValidatorHistoricalRewards(ratio, 1)))

	rewards, err := distrKeeper.CalculateDelegationRewards(ctx, val, del, 2)
	require.ErrorIs(t, err, types.ErrNoValidatorDistInfo, "paid %s from a missing starting record", rewards)

	// queries and genesis export still read a missing record as empty
	_, err = distrKeeper.GetValidatorHistoricalRewards(ctx, valAddr, 1)
	require.NoError(t, err)
}
