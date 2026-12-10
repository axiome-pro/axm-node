package keeper_test

import (
	storetypes "cosmossdk.io/store/types"

	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

// The flags v2.2.1 wrote under 0x81 are found under the new prefix after the
// v2.3.0 upgrade, and they protect their pairs as before.
func (s *KeeperTestSuite) TestMigrateStakeMoveVotingV230() {
	ctx, keeper := s.ctx, s.stakingKeeper
	require := s.Require()
	store := ctx.KVStore(s.key)

	type pair struct {
		del sdk.AccAddress
		val sdk.ValAddress
	}
	accs, vals := createValAddrs(3)
	before := []pair{{accs[0], vals[1]}, {accs[1], vals[2]}}
	after := pair{accs[2], vals[0]}

	// as v2.2.1 wrote them: 0x81 | len | delegator | len | validator -> 0x01
	for _, p := range before {
		key := append([]byte{0x81}, stakingtypes.GetStakeMoveVotingKey(p.del, p.val)[1:]...)
		store.Set(key, []byte{1})
	}
	// a flag under the new prefix stays as it is
	require.NoError(keeper.SetStakeMoveVoting(ctx, after.del, after.val))

	moved, err := keeper.MigrateStakeMoveVotingV230(ctx)
	require.NoError(err)
	require.Equal(len(before), moved)

	for _, p := range append(before, after) {
		inProgress, err := keeper.IsStakeMoveVoting(ctx, p.del, p.val)
		require.NoError(err)
		require.True(inProgress, "no flag for %s / %s", p.del, p.val)
	}
	it := storetypes.KVStorePrefixIterator(store, []byte{0x81})
	require.False(it.Valid(), "a flag is left under 0x81")
	require.NoError(it.Close())

	// the delegator still cannot undelegate while the move is voted on
	_, err = s.msgServer.Undelegate(ctx, stakingtypes.NewMsgUndelegate(
		before[0].del.String(), before[0].val.String(), sdk.NewInt64Coin(sdk.DefaultBondDenom, 1)))
	require.ErrorIs(err, sdkerrors.ErrConflict)

	// the confirmation or cancellation of the vote clears the moved flag
	require.NoError(keeper.DeleteStakeMoveVoting(ctx, before[0].del, before[0].val))
	inProgress, err := keeper.IsStakeMoveVoting(ctx, before[0].del, before[0].val)
	require.NoError(err)
	require.False(inProgress)

	// a second run finds nothing to move
	moved, err = keeper.MigrateStakeMoveVotingV230(ctx)
	require.NoError(err)
	require.Zero(moved)
}
