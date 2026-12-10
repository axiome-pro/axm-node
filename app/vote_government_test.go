package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	appparams "github.com/axiome-pro/axm-node/app/params"
	distrtypes "github.com/axiome-pro/axm-node/x/distribution/types"
	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	votetypes "github.com/axiome-pro/axm-node/x/vote/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	consensustypes "github.com/cosmos/cosmos-sdk/x/consensus/types"
)

// voteEnv is the test app with a government of x/vote. Messages go through the
// message router, as the messages of a transaction do.
type voteEnv struct {
	wasmTestEnv
	t          *testing.T
	authority  string // the module account of x/vote
	government []sdk.AccAddress
}

func setupGovernment(t *testing.T, members int) voteEnv {
	t.Helper()
	env := voteEnv{wasmTestEnv: setupWasmTestEnv(t), t: t, authority: authtypes.NewModuleAddress(votetypes.ModuleName).String()}
	var government votetypes.Government
	for i := 0; i < members; i++ {
		member := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
		env.government = append(env.government, member)
		government.Members = append(government.Members, member.String())
	}
	env.app.VoteKeeper.SetGovernment(env.ctx, government)
	return env
}

func (e voteEnv) send(msg sdk.Msg) error {
	e.t.Helper()
	if m, ok := msg.(sdk.HasValidateBasic); ok {
		if err := m.ValidateBasic(); err != nil {
			return err
		}
	}
	_, err := e.app.MsgServiceRouter().Handler(msg)(e.ctx, msg)
	return err
}

func (e voteEnv) propose(author sdk.AccAddress, name string, msgs ...sdk.Msg) error {
	e.t.Helper()
	proposal := &votetypes.MsgPropose{Author: author.String(), Name: name}
	for _, msg := range msgs {
		packed, err := codectypes.NewAnyWithValue(msg)
		require.NoError(e.t, err)
		proposal.Messages = append(proposal.Messages, packed)
	}
	return e.send(proposal)
}

func (e voteEnv) vote(voter sdk.AccAddress, agree bool) error {
	e.t.Helper()
	return e.send(&votetypes.MsgVote{Voter: voter.String(), Agree: agree})
}

// votePeriod is what the proposals of these tests change: the vote period of x/vote itself.
func (e voteEnv) votePeriod() int32 { return e.app.VoteKeeper.GetParams(e.ctx).VotePeriod }

func (e voteEnv) setVotePeriod(period int32) sdk.Msg {
	params := e.app.VoteKeeper.GetParams(e.ctx)
	params.VotePeriod = period
	return &votetypes.MsgUpdateParams{Authority: e.authority, Params: params}
}

func (e voteEnv) lastRecord() votetypes.ProposalHistoryRecord {
	e.t.Helper()
	history := e.app.VoteKeeper.GetHistory(e.ctx, 100, 1)
	require.NotEmpty(e.t, history)
	last := history[0]
	for _, record := range history {
		if record.Finished >= last.Finished && record.Started >= last.Started {
			last = record
		}
	}
	return last
}

// TestGovernmentDecidesTogether: a proposal of a government of several members
// (four on mainnet) waits until every member has voted and then passes with two
// thirds in favour. A proposal that reaches its end time with a vote missing is
// rejected, whatever the votes given.
func TestGovernmentDecidesTogether(t *testing.T) {
	env := setupGovernment(t, 4)
	a, b, c, d := env.government[0], env.government[1], env.government[2], env.government[3]
	outsider := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	period := env.votePeriod()

	// who may propose, and what
	require.ErrorIs(t, env.propose(outsider, "by an outsider", env.setVotePeriod(7)), votetypes.ErrSignerNotAllowed)
	require.ErrorIs(t, env.propose(a, "a message of an account", banktypes.NewMsgSend(a, b, sdk.NewCoins(sdk.NewInt64Coin(appparams.DefaultBondDenom, 1)))),
		votetypes.ErrInvalidSigner)
	require.Nil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx))

	// three of four agree: the proposal waits for the fourth vote
	require.NoError(t, env.propose(a, "period 7", env.setVotePeriod(7)))
	require.ErrorIs(t, env.propose(b, "a second one", env.setVotePeriod(8)), votetypes.ErrOtherActive)
	require.ErrorIs(t, env.vote(a, true), votetypes.ErrAlreadyVoted, "the author has agreed by proposing")
	require.ErrorIs(t, env.vote(outsider, true), votetypes.ErrSignerNotAllowed)
	require.NoError(t, env.vote(b, true))
	require.ErrorIs(t, env.vote(b, false), votetypes.ErrAlreadyVoted)
	require.NoError(t, env.vote(c, true))
	require.NotNil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx))
	require.Equal(t, period, env.votePeriod(), "nothing runs before the last vote")

	// the fourth votes against: three of four are two thirds, the messages run
	require.NoError(t, env.vote(d, false))
	require.Nil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx))
	require.EqualValues(t, 7, env.votePeriod())
	record := env.lastRecord()
	require.Equal(t, "period 7", record.Proposal.Name)
	require.Len(t, record.Agreed, 3)
	require.Equal(t, []string{d.String()}, record.Disagreed)
	require.Len(t, record.Government, 4)
	require.ErrorIs(t, env.vote(b, true), votetypes.ErrNoActiveProposals)

	// two of four: rejected
	require.NoError(t, env.propose(a, "period 8", env.setVotePeriod(8)))
	require.NoError(t, env.vote(b, true))
	require.NoError(t, env.vote(c, false))
	require.NoError(t, env.vote(d, false))
	require.Nil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx))
	require.EqualValues(t, 7, env.votePeriod())

	// three agree and the fourth does not vote: at the end time the proposal is rejected
	require.NoError(t, env.propose(a, "period 9", env.setVotePeriod(9)))
	require.NoError(t, env.vote(b, true))
	require.NoError(t, env.vote(c, true))
	end := *env.app.VoteKeeper.GetCurrentProposal(env.ctx).EndTime
	require.Equal(t, env.ctx.BlockTime().Add(7*time.Minute), end, "the vote period is in minutes")
	require.NoError(t, env.app.VoteKeeper.BeginBlock(env.ctx.WithBlockTime(end)))
	require.NotNil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx), "the end time itself is still inside the period")
	require.NoError(t, env.app.VoteKeeper.BeginBlock(env.ctx.WithBlockTime(end.Add(time.Second))))
	require.Nil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx))
	require.EqualValues(t, 7, env.votePeriod(), "a missing vote rejects the proposal")
	require.Equal(t, "period 9", env.lastRecord().Proposal.Name)

	// a message that fails undoes the messages before it; the proposal is over
	rates := distrtypes.DefaultParams()
	rates.BurnRate = math.LegacyNewDec(300_000_000_000_000_000) // the vote of December 2025
	require.NoError(t, env.propose(a, "period 10 and broken rates", env.setVotePeriod(10),
		&distrtypes.MsgUpdateParams{Authority: env.authority, Params: rates}))
	for _, member := range []sdk.AccAddress{b, c, d} {
		require.NoError(t, env.vote(member, true))
	}
	require.Nil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx))
	require.EqualValues(t, 7, env.votePeriod())
	burnRate, err := env.app.DistrKeeper.GetBurnRate(env.ctx)
	require.NoError(t, err)
	require.True(t, burnRate.LTE(math.LegacyOneDec()), "burn rate %s", burnRate)

	// the government changes itself: a fifth member, then every proposal needs five votes
	e := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	require.NoError(t, env.propose(a, "a fifth member", &votetypes.MsgAddGovernor{Authority: env.authority, Governor: e.String()}))
	for _, member := range []sdk.AccAddress{b, c, d} {
		require.NoError(t, env.vote(member, true))
	}
	require.Len(t, env.app.VoteKeeper.GetGovernment(env.ctx).Members, 5)
	require.NoError(t, env.propose(e, "without the first member", &votetypes.MsgRemoveGovernor{Authority: env.authority, Governor: a.String()}))
	for _, member := range []sdk.AccAddress{a, b, c} {
		require.NoError(t, env.vote(member, true))
	}
	require.NotNil(t, env.app.VoteKeeper.GetCurrentProposal(env.ctx), "four votes of five")
	require.NoError(t, env.vote(d, true))
	government := env.app.VoteKeeper.GetGovernment(env.ctx)
	require.Len(t, government.Members, 4)
	require.False(t, government.Contains(a))
	require.ErrorIs(t, env.propose(a, "by the removed member", env.setVotePeriod(11)), votetypes.ErrSignerNotAllowed)
}

// TestGovernmentOfOneCannotRemoveItself: the last member stays.
func TestGovernmentOfOneCannotRemoveItself(t *testing.T) {
	env := setupGovernment(t, 1)
	only := env.government[0]
	// the proposal of a government of one runs at once; the failure of its message is only logged
	require.NoError(t, env.propose(only, "nobody governs", &votetypes.MsgRemoveGovernor{Authority: env.authority, Governor: only.String()}))
	require.Equal(t, []string{only.String()}, env.app.VoteKeeper.GetGovernment(env.ctx).Members)
}

// TestProposalsOfMainnet runs through x/vote the kinds of messages the proposals
// of mainnet carry: params of staking, distribution and referral, a software
// upgrade, the block gas limit.
func TestProposalsOfMainnet(t *testing.T) {
	env := setupGovernment(t, 1)
	governor := env.government[0]
	app, ctx := env.app, env.ctx

	t.Run("staking params", func(t *testing.T) {
		params, err := app.StakingKeeper.GetParams(ctx)
		require.NoError(t, err)
		params.UnbondingTime += time.Hour
		require.NoError(t, env.propose(governor, "unbonding time", &stakingtypes.MsgUpdateParams{Authority: env.authority, Params: params}))
		stored, err := app.StakingKeeper.GetParams(ctx)
		require.NoError(t, err)
		require.Equal(t, params.UnbondingTime, stored.UnbondingTime)

		// A proposal written for v2.2.1 has no min_commission_rate. It must not
		// store a nil rate: the proposal passes and changes nothing.
		old := params
		old.UnbondingTime += time.Hour
		old.MinCommissionRate = math.LegacyDec{}
		require.NoError(t, env.propose(governor, "params of v2.2.1", &stakingtypes.MsgUpdateParams{Authority: env.authority, Params: old}))
		stored, err = app.StakingKeeper.GetParams(ctx)
		require.NoError(t, err)
		require.Equal(t, params.UnbondingTime, stored.UnbondingTime)
		require.Equal(t, params.MinCommissionRate.String(), stored.MinCommissionRate.String())
	})

	t.Run("distribution params", func(t *testing.T) {
		params, err := app.DistrKeeper.Params.Get(ctx)
		require.NoError(t, err)
		params.BurnRate = math.LegacyNewDecWithPrec(25, 2)
		// the deprecated commission rate may be left out
		params.ValidatorCommissionRate = math.LegacyDec{}
		require.NoError(t, env.propose(governor, "burn rate", &distrtypes.MsgUpdateParams{Authority: env.authority, Params: params}))
		burnRate, err := app.DistrKeeper.GetBurnRate(ctx)
		require.NoError(t, err)
		require.Equal(t, "0.250000000000000000", burnRate.String())
	})

	t.Run("referral params", func(t *testing.T) {
		params := app.ReferralKeeper.GetParams(ctx)
		params.UretMode = !params.UretMode
		require.NoError(t, env.propose(governor, "uret mode", &referraltypes.MsgUpdateParams{Authority: env.authority, Params: params}))
		require.Equal(t, params.UretMode, app.ReferralKeeper.GetParams(ctx).UretMode)
	})

	t.Run("software upgrade", func(t *testing.T) {
		plan := upgradetypes.Plan{Name: "next", Height: ctx.BlockHeight() + 100}
		require.NoError(t, env.propose(governor, "upgrade", &upgradetypes.MsgSoftwareUpgrade{Authority: env.authority, Plan: plan}))
		stored, err := app.UpgradeKeeper.GetUpgradePlan(ctx)
		require.NoError(t, err)
		require.Equal(t, plan.Name, stored.Name)
		require.Equal(t, plan.Height, stored.Height)
		require.NoError(t, env.propose(governor, "no upgrade", &upgradetypes.MsgCancelUpgrade{Authority: env.authority}))
		_, err = app.UpgradeKeeper.GetUpgradePlan(ctx)
		require.ErrorIs(t, err, upgradetypes.ErrNoUpgradePlanFound)
	})

	t.Run("block gas limit", func(t *testing.T) {
		params, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
		require.NoError(t, err)
		block := *params.Block
		block.MaxGas = 40_000_000
		require.NoError(t, env.propose(governor, "max gas", &consensustypes.MsgUpdateParams{
			Authority: env.authority, Block: &block, Evidence: params.Evidence, Validator: params.Validator, Abci: params.Abci,
		}))
		stored, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 40_000_000, stored.Block.MaxGas)
	})
}

// TestGovernmentMovesStake: a delegator asks to move its stake to another
// account, the request blocks its undelegation, and a proposal confirms or
// cancels it. Mainnet has confirmed six such requests.
func TestGovernmentMovesStake(t *testing.T) {
	env := setupGovernment(t, 1)
	governor := env.government[0]
	app, ctx := env.app, env.ctx
	val := env.validators[0]
	from, to := env.referrer, env.owner
	amount := sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(100*axm))

	require.NoError(t, env.send(&referraltypes.MsgRegisterReferral{ReferralAddress: to.String(), ReferrerAddress: from.String()}))
	require.NoError(t, env.send(&stakingtypes.MsgDelegate{DelegatorAddress: from.String(), ValidatorAddress: val.String(), Amount: amount}))
	delegation, err := app.StakingKeeper.GetDelegation(ctx, from, val)
	require.NoError(t, err)
	selfDelegated := func(addr sdk.AccAddress) math.Int {
		info, err := app.ReferralKeeper.Get(ctx, addr.String())
		require.NoError(t, err)
		if info.SelfDelegated == nil {
			return math.ZeroInt()
		}
		return *info.SelfDelegated
	}
	delegated := selfDelegated(from)
	require.True(t, delegated.IsPositive())

	request := &stakingtypes.MsgRequestStakeMove{DelegatorAddress: from.String(), ValidatorAddress: val.String(), DstDelegatorAddress: to.String()}
	undelegate := &stakingtypes.MsgUndelegate{DelegatorAddress: from.String(), ValidatorAddress: val.String(), Amount: sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(axm))}
	voting := func() bool {
		inProgress, err := app.StakingKeeper.IsStakeMoveVoting(ctx, from, val)
		require.NoError(t, err)
		return inProgress
	}

	// a cancelled request leaves the stake where it was
	require.NoError(t, env.send(request))
	require.ErrorIs(t, env.send(request), sdkerrors.ErrConflict)
	require.ErrorIs(t, env.send(undelegate), sdkerrors.ErrConflict, "the request blocks the undelegation")
	require.NoError(t, env.propose(governor, "cancel", &stakingtypes.MsgCancelRequestStakeMove{
		Authority: env.authority, DelegatorAddress: from.String(), ValidatorAddress: val.String(), DstDelegatorAddress: to.String(),
	}))
	require.False(t, voting())
	_, err = app.StakingKeeper.GetDelegation(ctx, to, val)
	require.ErrorIs(t, err, stakingtypes.ErrNoDelegation)

	// a confirmed one moves the whole delegation and what the referral tree counts for it
	require.NoError(t, env.send(request))
	require.NoError(t, env.propose(governor, "confirm", &stakingtypes.MsgConfirmRequestStakeMove{
		Authority: env.authority, DelegatorAddress: from.String(), ValidatorAddress: val.String(), DstDelegatorAddress: to.String(),
	}))
	require.False(t, voting())
	_, err = app.StakingKeeper.GetDelegation(ctx, from, val)
	require.ErrorIs(t, err, stakingtypes.ErrNoDelegation)
	moved, err := app.StakingKeeper.GetDelegation(ctx, to, val)
	require.NoError(t, err)
	require.Equal(t, delegation.Shares.String(), moved.Shares.String())
	require.True(t, selfDelegated(from).IsZero())
	require.Equal(t, delegated.String(), selfDelegated(to).String())

	// the new owner of the stake can undelegate it
	undelegate.DelegatorAddress = to.String()
	require.NoError(t, env.send(undelegate))

	// without a request there is nothing to confirm: the proposal passes and moves nothing
	require.NoError(t, env.propose(governor, "confirm nothing", &stakingtypes.MsgConfirmRequestStakeMove{
		Authority: env.authority, DelegatorAddress: to.String(), ValidatorAddress: val.String(), DstDelegatorAddress: from.String(),
	}))
	_, err = app.StakingKeeper.GetDelegation(ctx, from, val)
	require.ErrorIs(t, err, stakingtypes.ErrNoDelegation)
}

// TestPollsAreDisabled: MsgStartPoll is refused, whoever sends it, and writes
// nothing. Before, it stored a poll under a key nothing reads, and took the
// word of the message for its author: an account outside the government could
// send a poll in the name of a member.
func TestPollsAreDisabled(t *testing.T) {
	env := setupGovernment(t, 2)
	member := env.government[0].String()
	outsider := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address()).String()
	voteStore := func() map[string]string {
		state := map[string]string{}
		store := env.ctx.KVStore(env.app.GetKey(votetypes.ModuleName))
		it := store.Iterator(nil, nil)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			state[string(it.Key())] = string(it.Value())
		}
		return state
	}
	before := voteStore()

	poll := votetypes.Poll{Name: "poll", Question: "is it on?", Author: member,
		Requirements: &votetypes.Poll_CanValidate{CanValidate: &votetypes.Poll_Unit{}}}
	for _, msg := range []*votetypes.MsgStartPoll{
		{Poll: poll, Author: member},   // a member of the government
		{Poll: poll, Author: outsider}, // anybody, in the name of a member
	} {
		require.NoError(t, msg.ValidateBasic())
		require.ErrorIs(t, env.send(msg), votetypes.ErrPollsDisabled, msg.Author)
	}
	require.Equal(t, before, voteStore(), "a refused poll wrote to the store")
	_, active := env.app.VoteKeeper.GetCurrentPoll(env.ctx)
	require.False(t, active)
	// with no poll there is nothing to answer
	require.ErrorIs(t, env.send(&votetypes.MsgAnswerPoll{Respondent: member, Yes: true}), votetypes.ErrNoActivePoll)
}
