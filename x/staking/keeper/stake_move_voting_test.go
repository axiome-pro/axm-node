package keeper_test

import (
	"testing"

	"cosmossdk.io/math"

	stakingkeeper "github.com/axiome-pro/axm-node/x/staking/keeper"
	"github.com/axiome-pro/axm-node/x/staking/testutil"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// Test that SetStakeMoveVoting sets the in-progress flag and IsStakeMoveVoting returns true
func (s *KeeperTestSuite) TestStakeMoveVoting_FlagSet() {
	ctx, keeper := s.ctx, s.stakingKeeper
	require := s.Require()

	// prepare accounts and a validator
	accs, vals := createValAddrs(1)
	val := testutilNewValidator(s, vals[0], 100)
	_ = val // ensure validator is stored

	// check not set initially
	inProgress, err := keeper.IsStakeMoveVoting(ctx, accs[0], vals[0])
	require.NoError(err)
	require.False(inProgress)

	// set flag
	require.NoError(keeper.SetStakeMoveVoting(ctx, accs[0], vals[0]))

	// verify flag set
	inProgress, err = keeper.IsStakeMoveVoting(ctx, accs[0], vals[0])
	require.NoError(err)
	require.True(inProgress)
}

// Test that DeleteStakeMoveVoting clears the flag and IsStakeMoveVoting returns false
func (s *KeeperTestSuite) TestStakeMoveVoting_FlagDelete() {
	ctx, keeper := s.ctx, s.stakingKeeper
	require := s.Require()

	accs, vals := createValAddrs(1)
	_ = testutilNewValidator(s, vals[0], 50)

	require.NoError(keeper.SetStakeMoveVoting(ctx, accs[0], vals[0]))
	inProgress, err := keeper.IsStakeMoveVoting(ctx, accs[0], vals[0])
	require.NoError(err)
	require.True(inProgress)

	// delete
	require.NoError(keeper.DeleteStakeMoveVoting(ctx, accs[0], vals[0]))

	inProgress, err = keeper.IsStakeMoveVoting(ctx, accs[0], vals[0])
	require.NoError(err)
	require.False(inProgress)
}

// Test that MoveDelegation preserves value invariants (coins from shares) and updates delegations correctly
func (s *KeeperTestSuite) TestMoveDelegation_DoesNotBreakInvariant() {
	ctx, keeper := s.ctx, s.stakingKeeper
	require := s.Require()

	// create two delegators and one validator
	accs, vals := createValAddrs(2)
	val := testutilNewValidator(s, vals[0], 1_000)

	// Source delegator with 100 shares; destination with either 0 or some shares
	src := accs[0]
	dst := accs[1]

	// existing dst delegation with 40 shares
	dstDel := stakingtypes.NewDelegation(dst.String(), vals[0].String(), math.LegacyNewDec(40))
	require.NoError(keeper.SetDelegation(ctx, dstDel))

	// source delegation with 60 shares
	srcDel := stakingtypes.NewDelegation(src.String(), vals[0].String(), math.LegacyNewDec(60))
	require.NoError(keeper.SetDelegation(ctx, srcDel))

	// compute expected coins amounts using validator conversions
	oldSrcCoins := val.TokensFromSharesTruncated(srcDel.GetShares()).TruncateInt()
	oldDstCoins := val.TokensFromSharesTruncated(dstDel.GetShares()).TruncateInt()
	expectedDstCoins := oldDstCoins.Add(oldSrcCoins)

	// set voting flag for src->val pair to ensure it doesn't affect invariants
	require.NoError(keeper.SetStakeMoveVoting(ctx, src, vals[0]))
	inProgress, err := keeper.IsStakeMoveVoting(ctx, src, vals[0])
	require.NoError(err)
	require.True(inProgress)

	// perform move
	require.NoError(keeper.MoveDelegation(ctx, src.String(), dst.String(), vals[0].String()))

	// 1) source delegation should be removed
	_, err = keeper.GetDelegation(ctx, src, vals[0])
	require.ErrorIs(err, stakingtypes.ErrNoDelegation)

	// 2) destination delegation should exist and have updated shares such that coins equal expected
	resDstDel, err := keeper.GetDelegation(ctx, dst, vals[0])
	require.NoError(err)

	// reload validator for share->coin conversion (it didn't change in this flow)
	valReloaded, err := keeper.GetValidator(ctx, vals[0])
	require.NoError(err)
	newDstCoins := valReloaded.TokensFromSharesTruncated(resDstDel.GetShares()).TruncateInt()
	require.True(expectedDstCoins.Equal(newDstCoins))

	// 3) flag is independent of move operation; ensure it remains as-is (no implicit clearing here)
	inProgress, err = keeper.IsStakeMoveVoting(ctx, src, vals[0])
	require.NoError(err)
	require.True(inProgress)
}

// helper to create, fund and store a validator with some tokens for conversions
func testutilNewValidator(s *KeeperTestSuite, valAddr sdk.ValAddress, addTokens int64) stakingtypes.Validator {
	v := testutil.NewValidator(s.T(), valAddr, PKs[0])
	var issuedShares math.LegacyDec
	v, issuedShares = v.AddTokensFromDel(math.NewInt(addTokens))
	_ = issuedShares
	v = stakingkeeper.TestingUpdateValidator(s.stakingKeeper, s.ctx, v, true)
	return v
}

// Ensure the suite compiles in this file too
func TestStakeMoveVotingTestsCompile(t *testing.T) { /* noop */ }
