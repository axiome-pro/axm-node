package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"
	"cosmossdk.io/math"

	appparams "github.com/axiome-pro/axm-node/app/params"
	sims "github.com/axiome-pro/axm-node/testutil/sims"
	distrtypes "github.com/axiome-pro/axm-node/x/distribution/types"
	genutiltypes "github.com/axiome-pro/axm-node/x/genutil/types"
	"github.com/axiome-pro/axm-node/x/referral"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"
)

// mainnetGenesisEnv names a genesis of axiome-3: an export of mainnet axiome-1 after
// scripts/migrate-genesis-axiome-3.py. The tests of this file run on that state and are
// skipped without it:
//
//	AXM_MAINNET_GENESIS=genesis.json TMPDIR=<a disk with 2 GB> go test -run TestMainnetState -timeout 30m ./app/
const mainnetGenesisEnv = "AXM_MAINNET_GENESIS"

// TestMainnetState starts the chain from the migrated mainnet state and checks what
// no test network has: every delegation, validator and authz grant of mainnet.
// Each check works on a branch of the state after the first block and writes
// nothing back.
func TestMainnetState(t *testing.T) {
	file := os.Getenv(mainnetGenesisEnv)
	if file == "" {
		t.Skipf("set %s to a migrated mainnet genesis", mainnetGenesisEnv)
	}
	prevDenom := sdk.DefaultBondDenom
	sdk.DefaultBondDenom = appparams.DefaultBondDenom
	t.Cleanup(func() { sdk.DefaultBondDenom = prevDenom })

	genesis, err := genutiltypes.AppGenesisFromFile(file)
	require.NoError(t, err)
	app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true,
		sims.AppOptionsMap{flags.FlagHome: t.TempDir()}, baseapp.SetChainID(genesis.ChainID))
	require.NoError(t, err)
	_, err = app.InitChain(&abci.RequestInitChain{
		ChainId:         genesis.ChainID,
		Time:            genesis.GenesisTime,
		InitialHeight:   genesis.InitialHeight,
		ConsensusParams: ptr(genesis.Consensus.Params.ToProto()),
		AppStateBytes:   genesis.AppState,
	})
	require.NoError(t, err)
	header := cmtproto.Header{ChainID: genesis.ChainID, Height: genesis.InitialHeight, Time: genesis.GenesisTime}
	_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: header.Height, Time: header.Time})
	require.NoError(t, err)
	// committed: the checks iterate, and iterators over a state of this size that
	// is still in the write cache of the block are slow
	_, err = app.Commit()
	require.NoError(t, err)
	state := app.NewUncachedContext(false, header)

	delegations, err := app.StakingKeeper.GetAllDelegations(state)
	require.NoError(t, err)
	validators, err := app.StakingKeeper.GetAllValidators(state)
	require.NoError(t, err)
	t.Logf("%s at %d: %d validators, %d delegations", genesis.ChainID, genesis.InitialHeight, len(validators), len(delegations))
	require.NotEmpty(t, delegations)

	// A delegation whose starting period has no historical rewards cannot be
	// withdrawn, undelegated or redelegated: since #26518 the missing record is an
	// error. Every delegation of mainnet withdraws, and the validators are left
	// with nothing below zero (the can-withdraw invariant of the SDK, which this
	// chain never ran: it has no x/crisis).
	t.Run("every delegation withdraws its rewards", func(t *testing.T) {
		ctx, _ := state.CacheContext()
		var failed []string
		total := sdk.NewCoins()
		for _, val := range validators {
			valAddr, err := app.StakingKeeper.ValidatorAddressCodec().StringToBytes(val.GetOperator())
			require.NoError(t, err)
			if _, err := app.DistrKeeper.WithdrawValidatorCommission(ctx, valAddr); err != nil && !errors.Is(err, distrtypes.ErrNoValidatorCommission) {
				failed = append(failed, fmt.Sprintf("commission of %s: %v", val.GetOperator(), err))
			}
		}
		for i, del := range delegations {
			if i > 0 && i%10000 == 0 {
				t.Logf("%d delegations, %d failed", i, len(failed))
			}
			delAddr, err := app.AccountKeeper.AddressCodec().StringToBytes(del.GetDelegatorAddr())
			require.NoError(t, err)
			valAddr, err := app.StakingKeeper.ValidatorAddressCodec().StringToBytes(del.GetValidatorAddr())
			require.NoError(t, err)
			rewards, err := app.DistrKeeper.WithdrawDelegationRewards(ctx, delAddr, valAddr)
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s from %s: %v", del.GetDelegatorAddr(), del.GetValidatorAddr(), err))
				continue
			}
			total = total.Add(rewards...)
		}
		require.Empty(t, failed, "%d of %d withdrawals fail", len(failed), len(delegations))
		t.Logf("%d delegations withdraw %s", len(delegations), total)

		for _, val := range validators {
			valAddr, err := app.StakingKeeper.ValidatorAddressCodec().StringToBytes(val.GetOperator())
			require.NoError(t, err)
			remaining, err := app.DistrKeeper.GetValidatorOutstandingRewardsCoins(ctx, valAddr)
			require.NoError(t, err)
			require.False(t, remaining.IsAnyNegative(), "%s is left with %s", val.GetOperator(), remaining)
		}
	})

	// axiome-1 has no bank metadata and no message sets it: the migration writes
	// that of the native tokens, which queries, contracts and SIGN_MODE_TEXTUAL read
	t.Run("the native tokens have metadata", func(t *testing.T) {
		for base, want := range map[string][2]string{"uaxm": {"axm", "AXM"}, "uret": {"ret", "RET"}} {
			metadata, found := app.BankKeeper.GetDenomMetaData(state, base)
			require.True(t, found, base)
			require.NoError(t, metadata.Validate())
			require.Equal(t, want, [2]string{metadata.Display, metadata.Symbol})
			require.Len(t, metadata.DenomUnits, 2)
			require.Equal(t, uint32(6), metadata.DenomUnits[1].Exponent)
			require.True(t, app.BankKeeper.GetSupply(state, base).IsPositive(), "no supply of %s", base)
		}
		require.Len(t, app.BankKeeper.GetAllDenomMetaData(state), 2)
	})

	// IBC and the rate limits of transfers start empty: no channel exists yet,
	// and a rate limit names one. The hour epoch of the limits starts at the hour
	// of the genesis time.
	t.Run("ibc starts empty", func(t *testing.T) {
		require.Empty(t, app.IBCKeeper.ChannelKeeper.GetAllChannels(state))
		require.True(t, app.TransferKeeper.GetParams(state).SendEnabled)
		require.True(t, app.TransferKeeper.GetParams(state).ReceiveEnabled)
		require.Empty(t, app.RatelimitKeeper.GetAllRateLimits(state))
		require.Empty(t, app.RatelimitKeeper.GetAllBlacklistedDenoms(state))
		epoch := app.RatelimitKeeper.GetHourEpoch(state)
		require.Equal(t, genesis.GenesisTime.Truncate(time.Hour), epoch.EpochStartTime)
		require.EqualValues(t, genesis.GenesisTime.Hour(), epoch.EpochNumber)
	})

	// the invariants of x/distribution that the SDK dropped in v0.53
	t.Run("distribution accounts", func(t *testing.T) {
		var outstanding sdk.DecCoins
		app.DistrKeeper.IterateValidatorOutstandingRewards(state, func(val sdk.ValAddress, rewards distrtypes.ValidatorOutstandingRewards) bool {
			require.False(t, rewards.Rewards.IsAnyNegative(), "%s: %s", val, rewards.Rewards)
			outstanding = outstanding.Add(rewards.Rewards...)
			return false
		})
		feePool, err := app.DistrKeeper.FeePool.Get(state)
		require.NoError(t, err)
		owed, _ := outstanding.Add(feePool.CommunityPool...).TruncateDecimal()
		held := app.BankKeeper.GetAllBalances(state, app.DistrKeeper.GetDistributionAccount(state).GetAddress())
		t.Logf("the distribution account holds %s and owes %s", held, owed)
		require.True(t, held.IsAllGTE(owed), "the distribution account holds %s and owes %s", held, owed)

		// one record per validator, per delegation and per slash
		slashes := 0
		app.DistrKeeper.IterateValidatorSlashEvents(state, func(sdk.ValAddress, uint64, distrtypes.ValidatorSlashEvent) bool {
			slashes++
			return false
		})
		require.Equal(t, uint64(len(validators)+len(delegations)+slashes), app.DistrKeeper.GetValidatorHistoricalReferenceCount(state),
			"historical reward references: %d validators + %d delegations + %d slashes", len(validators), len(delegations), slashes)
	})

	// the invariants of x/staking
	t.Run("staking pools and shares", func(t *testing.T) {
		bonded, notBonded := math.ZeroInt(), math.ZeroInt()
		shares := map[string]math.LegacyDec{}
		for _, val := range validators {
			require.False(t, val.Tokens.IsNegative(), val.GetOperator())
			if val.GetStatus() == stakingtypes.Bonded {
				bonded = bonded.Add(val.GetTokens())
			} else {
				notBonded = notBonded.Add(val.GetTokens())
			}
			shares[val.GetOperator()] = math.LegacyZeroDec()
		}
		require.NoError(t, app.StakingKeeper.IterateUnbondingDelegations(state, func(_ int64, ubd stakingtypes.UnbondingDelegation) bool {
			for _, entry := range ubd.Entries {
				notBonded = notBonded.Add(entry.Balance)
			}
			return false
		}))
		denom, err := app.StakingKeeper.BondDenom(state)
		require.NoError(t, err)
		require.Equal(t, bonded.String(), app.BankKeeper.GetBalance(state, app.StakingKeeper.GetBondedPool(state).GetAddress(), denom).Amount.String(), "bonded pool")
		require.Equal(t, notBonded.String(), app.BankKeeper.GetBalance(state, app.StakingKeeper.GetNotBondedPool(state).GetAddress(), denom).Amount.String(), "not bonded pool")

		for _, del := range delegations {
			require.True(t, del.Shares.IsPositive(), "%s to %s: %s shares", del.GetDelegatorAddr(), del.GetValidatorAddr(), del.Shares)
			sum, ok := shares[del.GetValidatorAddr()]
			require.True(t, ok, "delegation to an unknown validator %s", del.GetValidatorAddr())
			shares[del.GetValidatorAddr()] = sum.Add(del.Shares)
		}
		for _, val := range validators {
			require.Equal(t, val.GetDelegatorShares().String(), shares[val.GetOperator()].String(), "delegator shares of %s", val.GetOperator())
		}

		iterator, err := app.StakingKeeper.ValidatorsPowerStoreIterator(state)
		require.NoError(t, err)
		defer iterator.Close()
		for ; iterator.Valid(); iterator.Next() {
			val, err := app.StakingKeeper.GetValidator(state, iterator.Value())
			require.NoError(t, err)
			key := stakingtypes.GetValidatorsByPowerIndexKey(val, app.StakingKeeper.PowerReduction(state), app.StakingKeeper.ValidatorAddressCodec())
			require.True(t, bytes.Equal(iterator.Key(), key), "power index of %s", val.GetOperator())
		}
	})

	// The authz grants of mainnet let a grantee call contracts for the granter
	// (wasm ContractExecutionAuthorization). They were made on wasmd v0.50; each
	// one still validates and authorizes the calls it names, up to the contract.
	t.Run("authz grants authorize their contract calls", func(t *testing.T) {
		grants, generics, contracts, calls := 0, 0, 0, 0
		refused := map[string]int{} // why the contracts refuse the empty calls
		app.AuthzKeeper.IterateGrants(state, func(granter, grantee sdk.AccAddress, grant authz.Grant) bool {
			grants++
			authorization, err := grant.GetAuthorization()
			require.NoError(t, err)
			require.NoError(t, authorization.ValidateBasic(), "%s to %s", granter, grantee)
			if generic, ok := authorization.(*authz.GenericAuthorization); ok {
				// a message type this chain still routes
				require.NotNil(t, app.MsgServiceRouter().HandlerByTypeURL(generic.Msg), "%s to %s: %s", granter, grantee, generic.Msg)
				generics++
				return false
			}
			execution, ok := authorization.(*wasmtypes.ContractExecutionAuthorization)
			require.True(t, ok, "%s to %s: %T", granter, grantee, authorization)
			for _, g := range execution.Grants {
				contracts++
				for _, msg := range grantedCalls(t, app, granter, g) {
					// on its own branch: a call uses up the limit of the grant
					ctx, _ := state.CacheContext()
					_, err := app.AuthzKeeper.DispatchActions(ctx, grantee, []sdk.Msg{msg})
					calls++
					// the contract may reject the empty message; the grant must not
					if err != nil {
						reason := err.Error()
						if i := strings.LastIndex(reason, ": "); i >= 0 {
							reason = reason[i+2:]
						}
						refused[reason]++
						require.NotErrorIs(t, err, authz.ErrNoAuthorizationFound, "%s to %s, %s", granter, grantee, g.Contract)
						require.NotErrorIs(t, err, sdkerrors.ErrUnauthorized, "%s to %s, %s", granter, grantee, g.Contract)
						require.NotErrorIs(t, err, wasmtypes.ErrInvalid, "%s to %s, %s", granter, grantee, g.Contract)
					}
				}
				// a call the filter does not name
				ctx, _ := state.CacheContext()
				other := &wasmtypes.MsgExecuteContract{Sender: granter.String(), Contract: g.Contract, Msg: []byte(`{"not_granted":{}}`)}
				_, err := app.AuthzKeeper.DispatchActions(ctx, grantee, []sdk.Msg{other})
				if _, all := g.GetFilter().(*wasmtypes.AllowAllMessagesFilter); !all {
					require.ErrorIs(t, err, sdkerrors.ErrUnauthorized, "%s to %s, %s", granter, grantee, g.Contract)
				}
			}
			return false
		})
		t.Logf("%d grants: %d generic, %d contract grants with %d calls; refused by the contracts: %v", grants, generics, contracts, calls, refused)
		require.NotZero(t, contracts)
	})

	// Forty days later, in one block: every unbonding validator and delegation of
	// the export matures (a tenth of each unbonding is burned) and every scheduled
	// status downgrade runs. The block is not committed.
	t.Run("the queues of the export mature", func(t *testing.T) {
		denom, err := app.StakingKeeper.BondDenom(state)
		require.NoError(t, err)
		unbonding, entries, toBurn := 0, 0, math.ZeroInt()
		for _, val := range validators {
			if val.IsUnbonding() {
				unbonding++
			}
		}
		require.NoError(t, app.StakingKeeper.IterateUnbondingDelegations(state, func(_ int64, ubd stakingtypes.UnbondingDelegation) bool {
			for _, entry := range ubd.Entries {
				entries++
				toBurn = toBurn.Add(entry.Balance.MulRaw(10).QuoRaw(100))
			}
			return false
		}))
		downgrades := len(referral.ExportGenesis(state, app.ReferralKeeper).Downgrades)
		supply := app.BankKeeper.GetSupply(state, denom).Amount

		later := cmtproto.Header{ChainID: genesis.ChainID, Height: genesis.InitialHeight + 1, Time: genesis.GenesisTime.Add(40 * 24 * time.Hour)}
		_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: later.Height, Time: later.Time})
		require.NoError(t, err)
		ctx := app.BaseApp.NewContextLegacy(false, later)

		after, err := app.StakingKeeper.GetAllValidators(ctx)
		require.NoError(t, err)
		notBonded := math.ZeroInt()
		for _, val := range after {
			require.False(t, val.IsUnbonding(), "%s is still unbonding", val.GetOperator())
			if !val.IsBonded() {
				notBonded = notBonded.Add(val.GetTokens())
			}
		}
		left := 0
		require.NoError(t, app.StakingKeeper.IterateUnbondingDelegations(ctx, func(int64, stakingtypes.UnbondingDelegation) bool {
			left++
			return false
		}))
		require.Zero(t, left, "unbonding delegations left")
		require.Equal(t, notBonded.String(), app.BankKeeper.GetBalance(ctx, app.StakingKeeper.GetNotBondedPool(ctx).GetAddress(), denom).Amount.String(), "not bonded pool")
		require.Equal(t, supply.Sub(toBurn).String(), app.BankKeeper.GetSupply(ctx, denom).Amount.String(), "a tenth of every unbonding is burned")
		for _, downgrade := range referral.ExportGenesis(ctx, app.ReferralKeeper).Downgrades {
			require.True(t, downgrade.Time.After(later.Time), "the downgrade of %s at %s did not run", downgrade.Account, downgrade.Time)
		}
		t.Logf("%d unbonding validators, %d unbonding entries (%s%s burned) and %d status downgrades matured",
			unbonding, entries, toBurn, denom, downgrades)
	})
}

// grantedCalls builds one call for each message a contract grant names.
func grantedCalls(t *testing.T, app *AxmApp, granter sdk.AccAddress, g wasmtypes.ContractGrant) []sdk.Msg {
	t.Helper()
	var bodies [][]byte
	switch filter := g.GetFilter().(type) {
	case *wasmtypes.AcceptedMessageKeysFilter:
		for _, key := range filter.Keys {
			bodies = append(bodies, []byte(fmt.Sprintf(`{%q:{}}`, key)))
		}
	case *wasmtypes.AcceptedMessagesFilter:
		for _, msg := range filter.Messages {
			bodies = append(bodies, msg)
		}
	case *wasmtypes.AllowAllMessagesFilter:
		bodies = append(bodies, []byte(`{}`))
	default:
		t.Fatalf("filter %T", filter)
	}
	var funds sdk.Coins
	if limit, ok := g.GetLimit().(*wasmtypes.MaxFundsLimit); ok && !limit.Amounts.IsZero() {
		funds = sdk.NewCoins(sdk.NewCoin(limit.Amounts[0].Denom, math.OneInt()))
	}
	var msgs []sdk.Msg
	for _, body := range bodies {
		msgs = append(msgs, &wasmtypes.MsgExecuteContract{Sender: granter.String(), Contract: g.Contract, Msg: body, Funds: funds})
	}
	return msgs
}

func ptr[T any](v T) *T { return &v }
