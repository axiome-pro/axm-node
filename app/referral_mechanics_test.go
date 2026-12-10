package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"
	"cosmossdk.io/math"

	appparams "github.com/axiome-pro/axm-node/app/params"
	sims "github.com/axiome-pro/axm-node/testutil/sims"
	"github.com/axiome-pro/axm-node/util"
	referralkeeper "github.com/axiome-pro/axm-node/x/referral/keeper"
	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	stakingkeeper "github.com/axiome-pro/axm-node/x/staking/keeper"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/client/flags"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
)

// The referral module has no tests of its own. This file pins its mechanics to
// what v2.2.1 (mainnet axiome-1) does: the scenario below ran on the code of the
// tag v2.2.1 and its record is testdata/referral_mechanics_v2.2.1.golden. The
// same scenario must leave the same record here: the tree, the statuses and
// their requirements, the fees of a delegation on 14 levels in both fee modes,
// the scheduled downgrades, the events, the balances and the supply.
//
// The file uses only what both versions have, so it compiles on v2.2.1 as it
// is: copy it to app/ of a checkout of the tag and run it with -update-golden
// to make the record again.
//
//	go test ./app -run TestReferralMechanicsMatchV221 -update-golden
var updateReferralGolden = flag.Bool("update-golden", false, "write the record of the referral scenario instead of comparing it")

const referralGoldenFile = "testdata/referral_mechanics_v2.2.1.golden"

type refScenario struct {
	t      *testing.T
	app    *AxmApp
	ctx    sdk.Context
	names  []string // in the order they were made
	addrs  map[string]sdk.AccAddress
	byAddr *strings.Replacer // addresses to names
	vals   []sdk.ValAddress
	last   []string // the snapshot of the last dump
	out    strings.Builder
}

func refAddr(name string) sdk.AccAddress {
	return sdk.AccAddress(crypto.AddressHash([]byte("referral-mechanics/" + name)))
}

// newRefScenario starts a chain with two validators and funded accounts; the
// genesis delegator and "root" are the top of the referral tree.
func newRefScenario(t *testing.T, names []string) *refScenario {
	t.Helper()

	prevDenom := sdk.DefaultBondDenom
	sdk.DefaultBondDenom = appparams.DefaultBondDenom
	t.Cleanup(func() { sdk.DefaultBondDenom = prevDenom })

	s := &refScenario{t: t, addrs: map[string]sdk.AccAddress{}}
	app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true, sims.AppOptionsMap{flags.FlagHome: t.TempDir()})
	require.NoError(t, err)
	s.app = app

	var cmtValidators []*cmttypes.Validator
	for i := 0; i < 2; i++ {
		pk, err := cryptocodec.ToCmtPubKeyInterface(ed25519.GenPrivKeyFromSecret([]byte(fmt.Sprintf("referral-mechanics/val%d", i))).PubKey())
		require.NoError(t, err)
		cmtValidators = append(cmtValidators, cmttypes.NewValidator(pk, 1))
	}
	valSet := cmttypes.NewValidatorSet(cmtValidators)

	var (
		genAccs  []authtypes.GenesisAccount
		balances []banktypes.Balance
		replace  []string
	)
	funds := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(2_000_000*1_000_000)))
	for _, name := range append([]string{"genesis", "root"}, names...) {
		addr := refAddr(name)
		s.names = append(s.names, name)
		s.addrs[name] = addr
		replace = append(replace, addr.String(), name)
		genAccs = append(genAccs, authtypes.NewBaseAccount(addr, nil, 0, 0))
		balances = append(balances, banktypes.Balance{Address: addr.String(), Coins: funds})
	}
	s.byAddr = strings.NewReplacer(replace...)

	cdc := app.appCodec
	genesis, err := sims.GenesisStateWithValSet(cdc, app.DefaultGenesis(), valSet, genAccs, balances...)
	require.NoError(t, err)
	var referralGenesis referraltypes.GenesisState
	cdc.MustUnmarshalJSON(genesis[referraltypes.ModuleName], &referralGenesis)
	referralGenesis.TopLevelAccounts = append(referralGenesis.TopLevelAccounts,
		&referraltypes.RefInfo{Address: s.addrs["genesis"].String(), Status: referraltypes.STATUS_NEW},
		&referraltypes.RefInfo{Address: s.addrs["root"].String(), Status: referraltypes.STATUS_NEW},
	)
	genesis[referraltypes.ModuleName] = cdc.MustMarshalJSON(&referralGenesis)
	// the bonded pool holds the stake of both validators: the helper of v2.2.1
	// gave it the stake of one, and the genesis of the bank did not add up
	var bankGenesis banktypes.GenesisState
	cdc.MustUnmarshalJSON(genesis[banktypes.ModuleName], &bankGenesis)
	bondedPool := authtypes.NewModuleAddress(stakingtypes.BondedPoolName).String()
	for i, balance := range bankGenesis.Balances {
		if balance.Address == bondedPool {
			bankGenesis.Balances[i].Coins = sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, sdk.DefaultPowerReduction.MulRaw(int64(len(cmtValidators)))))
		}
	}
	genesis[banktypes.ModuleName] = cdc.MustMarshalJSON(&bankGenesis)
	stateBytes, err := json.Marshal(genesis)
	require.NoError(t, err)

	s.start(stateBytes, 1, refStart)
	for _, v := range valSet.Validators {
		s.vals = append(s.vals, sdk.ValAddress(v.Address))
	}
	return s
}

var refStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// start initializes the chain of s.app and opens its first block.
func (s *refScenario) start(appState []byte, height int64, at time.Time) {
	_, err := s.app.InitChain(&abci.RequestInitChain{
		ConsensusParams: sims.DefaultConsensusParams, AppStateBytes: appState, InitialHeight: height, Time: at,
	})
	require.NoError(s.t, err)
	header := cmtproto.Header{Height: height, Time: at}
	_, err = s.app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: height, Time: at})
	require.NoError(s.t, err)
	_, err = s.app.Commit()
	require.NoError(s.t, err)
	// the scenario writes to the store of the chain itself, so an export sees it
	s.ctx = s.app.NewUncachedContext(false, header)
}

func (s *refScenario) addr(name string) string { return s.addrs[name].String() }

func (s *refScenario) logf(format string, args ...interface{}) {
	fmt.Fprintf(&s.out, format+"\n", args...)
}

// step runs fn on a branch of the state, as a transaction would, and records
// whether it passed and the events of the referral module.
func (s *refScenario) step(name string, fn func(ctx sdk.Context) error) {
	cacheCtx, write := s.ctx.CacheContext()
	cacheCtx = cacheCtx.WithEventManager(sdk.NewEventManager())
	if err := fn(cacheCtx); err != nil {
		s.logf("%s: FAILED", name)
		return
	}
	write()
	s.logf("%s: ok", name)
	for _, e := range cacheCtx.EventManager().Events() {
		if !strings.Contains(e.Type, "referral") && e.Type != referraltypes.EventTypeRefFee {
			continue
		}
		var attrs []string
		for _, a := range e.Attributes {
			attrs = append(attrs, a.Key+"="+a.Value)
		}
		sort.Strings(attrs)
		s.logf("  event %s %s", e.Type, s.byAddr.Replace(strings.Join(attrs, " ")))
	}
}

func axmCoin(amount int64) sdk.Coin {
	return sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(amount*1_000_000))
}

func (s *refScenario) register(name, parent string) {
	s.step(name+" registers under "+parent, func(ctx sdk.Context) error {
		_, err := referralkeeper.NewMsgServer(s.app.ReferralKeeper).RegisterReferral(ctx, &referraltypes.MsgRegisterReferral{
			ReferralAddress: s.addr(name), ReferrerAddress: refAddr(parent).String(),
		})
		return err
	})
}

func (s *refScenario) delegate(name string, val int, amount int64) {
	s.step(fmt.Sprintf("%s delegates %d AXM to val%d", name, amount, val), func(ctx sdk.Context) error {
		_, err := stakingkeeper.NewMsgServerImpl(s.app.StakingKeeper).Delegate(ctx, &stakingtypes.MsgDelegate{
			DelegatorAddress: s.addr(name), ValidatorAddress: s.vals[val].String(), Amount: axmCoin(amount),
		})
		return err
	})
}

func (s *refScenario) undelegate(name string, val int, amount sdk.Coin) {
	s.step(fmt.Sprintf("%s undelegates %s from val%d", name, amount, val), func(ctx sdk.Context) error {
		_, err := stakingkeeper.NewMsgServerImpl(s.app.StakingKeeper).Undelegate(ctx, &stakingtypes.MsgUndelegate{
			DelegatorAddress: s.addr(name), ValidatorAddress: s.vals[val].String(), Amount: amount,
		})
		return err
	})
}

// delegated returns what name has at the validator, in uaxm.
func (s *refScenario) delegated(name string, val int) sdk.Coin {
	amount := math.ZeroInt()
	if delegation, err := s.app.StakingKeeper.GetDelegation(s.ctx, s.addrs[name], s.vals[val]); err == nil {
		validator, err := s.app.StakingKeeper.GetValidator(s.ctx, s.vals[val])
		require.NoError(s.t, err)
		amount = validator.TokensFromShares(delegation.Shares).TruncateInt()
	}
	return sdk.NewCoin(appparams.DefaultBondDenom, amount)
}

func (s *refScenario) setUretMode(on bool) {
	params := s.app.ReferralKeeper.GetParams(s.ctx)
	params.UretMode = on
	s.app.ReferralKeeper.SetParams(s.ctx, params)
	s.logf("uret_mode = %t", on)
}

// advance moves the block time and runs the begin blocker of the referral
// module, which performs the downgrades that are due.
func (s *refScenario) advance(d time.Duration) {
	s.ctx = s.ctx.WithBlockTime(s.ctx.BlockTime().Add(d))
	s.step(fmt.Sprintf("%s later, the begin blocker", d), func(ctx sdk.Context) error {
		return s.app.ReferralKeeper.PerfomStatusDowngradeSchedule(ctx)
	})
}

// snapshot is the state of every account of the scenario, the queue of the
// downgrades and the supply, a line each.
func (s *refScenario) snapshot() []string {
	ctx := s.ctx
	var lines []string
	for _, name := range s.names {
		addr := s.addrs[name]
		line := name + ":"
		info, err := s.app.ReferralKeeper.Get(ctx, addr.String())
		if err != nil || info.IsEmpty() {
			line += " not in the tree"
		} else {
			info.Normalize()
			downgradeAt := "-"
			if info.StatusDowngradeAt != nil {
				downgradeAt = info.StatusDowngradeAt.UTC().Format(time.RFC3339)
			}
			ac := info.ActiveCount
			line += fmt.Sprintf(" status=%d parent=%s active=%t self=%s team=%s refs=%v first=%d by3=%d teams=%d/%d/%d/%d/%d downgrade=%s",
				int32(info.Status), s.byAddr.Replace(info.Referrer), info.Active, info.SelfDelegated, info.TeamDelegated,
				info.ActiveRefCounts, ac.FirstLine, ac.FirstLineBy3, ac.Team0, ac.Team15, ac.Team50, ac.Team100, ac.Team300, downgradeAt)
		}
		line += fmt.Sprintf(" | uaxm=%s uret=%s", s.app.BankKeeper.GetBalance(ctx, addr, appparams.DefaultBondDenom).Amount,
			s.app.BankKeeper.GetBalance(ctx, addr, util.ConfigReferralDenom).Amount)
		for i := range s.vals {
			line += fmt.Sprintf(" val%d=%s", i, s.delegated(name, i).Amount)
		}
		lines = append(lines, line)
	}
	exported, err := s.app.ReferralKeeper.ExportToGenesis(ctx)
	require.NoError(s.t, err)
	var queue []string
	for _, d := range exported.Downgrades {
		queue = append(queue, fmt.Sprintf("%s %s from status %d", d.Time.UTC().Format(time.RFC3339), s.byAddr.Replace(d.Account), int32(d.Current)))
	}
	sort.Strings(queue)
	lines = append(lines, "downgrades: "+strings.Join(queue, "; "))
	return append(lines, fmt.Sprintf("supply: uaxm=%s uret=%s", s.app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom).Amount,
		s.app.BankKeeper.GetSupply(ctx, util.ConfigReferralDenom).Amount))
}

// dump records the lines of the snapshot that changed since the last dump.
func (s *refScenario) dump(label string) {
	s.logf("--- %s", label)
	lines := s.snapshot()
	for i, line := range lines {
		if i >= len(s.last) || s.last[i] != line {
			s.logf("%s", line)
		}
	}
	s.last = lines
}

// referralPart leaves what the referral module holds in a snapshot: no
// balances, no delegations, no supply.
func referralPart(snapshot []string) []string {
	var lines []string
	for _, line := range snapshot {
		if !strings.HasPrefix(line, "supply:") {
			lines = append(lines, strings.SplitN(line, " | ", 2)[0])
		}
	}
	return lines
}

func TestReferralMechanicsMatchV221(t *testing.T) {
	// a chain of 16 below root: deeper than the 14 levels the fees and the team
	// aggregates reach
	var chain []string
	for i := 1; i <= 16; i++ {
		chain = append(chain, fmt.Sprintf("c%02d", i))
	}
	// a leader with three legs of 16: each leg has 3 referrals with 4 referrals each
	var legs, second, third []string
	for i := 1; i <= 3; i++ {
		legs = append(legs, fmt.Sprintf("f%d", i))
		for j := 1; j <= 3; j++ {
			second = append(second, fmt.Sprintf("g%d%d", i, j))
			for k := 1; k <= 4; k++ {
				third = append(third, fmt.Sprintf("h%d%d%d", i, j, k))
			}
		}
	}
	names := append(append(append(append(append([]string{}, chain...), "leader"), legs...), second...), third...)
	names = append(names, "m1", "m2", "x1", "x2")
	s := newRefScenario(t, names)
	day := 24 * time.Hour

	// --- the tree
	parent := "root"
	for _, c := range chain {
		s.register(c, parent)
		parent = c
	}
	s.register("leader", "root")
	for _, f := range legs {
		s.register(f, "leader")
	}
	for _, g := range second {
		s.register(g, "f"+g[1:2])
	}
	for _, h := range third {
		s.register(h, "g"+h[1:3])
	}
	s.register("m1", "root")
	s.register("m2", "root")
	// what the module refuses
	s.register("c01", "root")  // already in the tree
	s.register("x1", "x2")     // the parent is not in the tree
	s.delegate("x1", 0, 2_000) // not in the tree
	s.dump("the tree, nobody has delegated")

	// --- activation and the fees of a chain: from the top, so each delegation
	// pays the ancestors that already opened their lines
	s.delegate("root", 0, 1_500)
	for _, c := range chain {
		s.delegate(c, 0, 1_500)
	}
	s.dump("the chain delegated")

	// --- the legs from the bottom: the ancestors have no lines open yet
	for _, h := range third {
		s.delegate(h, 0, 3_500)
	}
	for _, g := range second {
		s.delegate(g, 1, 3_500)
	}
	for _, f := range legs {
		s.delegate(f, 0, 12_000)
	}
	s.dump("the legs delegated, the leader has not")

	// --- the leader climbs: STARTER, LEADER, GURU, BOSS
	for _, amount := range []int64{1_200, 11_000, 18_000, 41_000} {
		s.delegate("leader", 0, amount)
		s.dump(fmt.Sprintf("the leader delegated %d AXM more", amount))
	}

	// --- with the lines of the leader open, in both fee modes
	s.delegate("h111", 0, 500)
	s.delegate("g21", 0, 700)
	s.setUretMode(true)
	s.delegate("h222", 1, 500)
	s.delegate("c16", 0, 900)
	s.delegate("f3", 1, 1_000)
	s.setUretMode(false)
	s.delegate("h333", 0, 250)
	s.dump("delegations in both fee modes")

	// --- a redelegation changes nothing in the tree
	s.step("h112 redelegates 1000 AXM to val1", func(ctx sdk.Context) error {
		_, err := stakingkeeper.NewMsgServerImpl(s.app.StakingKeeper).BeginRedelegate(ctx, &stakingtypes.MsgBeginRedelegate{
			DelegatorAddress: s.addr("h112"), ValidatorSrcAddress: s.vals[0].String(), ValidatorDstAddress: s.vals[1].String(), Amount: axmCoin(1_000),
		})
		return err
	})

	// --- a leg loses four active accounts: the leader does not meet BOSS any more
	unbondHeight := s.ctx.BlockHeight()
	for _, h := range []string{"h111", "h112", "h113", "h114"} {
		for val := range s.vals {
			if amount := s.delegated(h, val); amount.IsPositive() {
				s.undelegate(h, val, amount)
			}
		}
	}
	s.dump("four accounts of the first leg left")

	// --- three days later a referral of f2 leaves, f2 does not meet LEADER;
	// two days later the referral is back and the downgrade of f2 is cancelled
	s.advance(3 * day)
	s.undelegate("g21", 1, s.delegated("g21", 1))
	s.undelegate("g21", 0, s.delegated("g21", 0))
	s.dump("g21 left")
	s.advance(2 * day)
	s.delegate("g21", 1, 3_500)
	s.dump("g21 is back")

	// --- the downgrade of the leader is due: BOSS to GURU
	s.advance(2*day + time.Second)
	s.dump("seven days after the leg shrank")

	// --- an undelegation taken back makes the account active again
	s.step("h111 cancels the undelegation of 1500 AXM", func(ctx sdk.Context) error {
		_, err := stakingkeeper.NewMsgServerImpl(s.app.StakingKeeper).CancelUnbondingDelegation(ctx, &stakingtypes.MsgCancelUnbondingDelegation{
			DelegatorAddress: s.addr("h111"), ValidatorAddress: s.vals[0].String(), Amount: axmCoin(1_500), CreationHeight: unbondHeight,
		})
		return err
	})
	s.dump("h111 is back")

	// --- f3 takes everything out: it falls to NEW in two steps, and the leader,
	// with two active referrals, to STARTER in two steps
	for val := range s.vals {
		s.undelegate("f3", val, s.delegated("f3", val))
	}
	s.dump("f3 left")
	s.advance(7*day + time.Second)
	s.dump("seven days after f3 left")
	s.advance(7*day + time.Second)
	s.dump("fourteen days after f3 left")

	// --- a stake moved by the government from one account to another
	s.delegate("m1", 0, 5_000)
	s.step("m1 asks to move its stake to m2", func(ctx sdk.Context) error {
		_, err := stakingkeeper.NewMsgServerImpl(s.app.StakingKeeper).RequestStakeMove(ctx, &stakingtypes.MsgRequestStakeMove{
			DelegatorAddress: s.addr("m1"), ValidatorAddress: s.vals[0].String(), DstDelegatorAddress: s.addr("m2"),
		})
		return err
	})
	s.step("the government confirms the move", func(ctx sdk.Context) error {
		_, err := stakingkeeper.NewMsgServerImpl(s.app.StakingKeeper).ConfirmRequestStakeMove(ctx, &stakingtypes.MsgConfirmRequestStakeMove{
			Authority:        authtypes.NewModuleAddress("vote").String(),
			DelegatorAddress: s.addr("m1"), ValidatorAddress: s.vals[0].String(), DstDelegatorAddress: s.addr("m2"),
		})
		return err
	})

	// --- a partner fee burned, an account that joins late and stays below the threshold
	s.step("c01 burns a partner fee of 3 AXM", func(ctx sdk.Context) error {
		_, err := referralkeeper.NewMsgServer(s.app.ReferralKeeper).BurnPartnerFee(ctx, &referraltypes.MsgBurnPartnerFee{
			FromAddress: s.addr("c01"), Amount: sdk.NewCoins(axmCoin(3)),
		})
		return err
	})
	s.register("x1", "c16")
	s.delegate("x1", 0, 100)
	s.dump("the end of the scenario")

	// --- the tree survives an export: the new chain computes the aggregates
	// again from the delegations and must arrive at the same ones
	state := s.snapshot()
	exported, err := s.app.ExportAppStateAndValidators(false, nil, nil)
	require.NoError(t, err)
	app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true, sims.AppOptionsMap{flags.FlagHome: t.TempDir()})
	require.NoError(t, err)
	at := s.ctx.BlockTime()
	s.app = app
	s.start(exported.AppState, exported.Height, at)
	// the first block of the new chain completes the undelegations that are due
	// and burns a tenth of each: the balances are compared with v2.2.1 only
	require.Equal(t, referralPart(state), referralPart(s.snapshot()), "the tree after an export and an import")
	s.dump("the first block of a chain started from the export")

	record := s.out.String()
	if *updateReferralGolden {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(referralGoldenFile, []byte(record), 0o644))
		return
	}
	golden, err := os.ReadFile(referralGoldenFile)
	require.NoError(t, err)
	if string(golden) != record {
		actual := referralGoldenFile + ".actual"
		require.NoError(t, os.WriteFile(actual, []byte(record), 0o644))
		t.Fatalf("the referral scenario differs from its record on v2.2.1: diff %s %s", referralGoldenFile, actual)
	}
}
