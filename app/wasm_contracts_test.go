package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	appparams "github.com/axiome-pro/axm-node/app/params"
	sims "github.com/axiome-pro/axm-node/testutil/sims"
	"github.com/axiome-pro/axm-node/util"
	referralkeeper "github.com/axiome-pro/axm-node/x/referral/keeper"
	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	stakingkeeper "github.com/axiome-pro/axm-node/x/staking/keeper"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	votetypes "github.com/axiome-pro/axm-node/x/vote/types"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	"github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v2/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/client/flags"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
)

const axm = 1_000_000 // uaxm per AXM

// wasmTestEnv is a full AxmApp with two validators and a reflect contract owned
// by `owner`. The first genesis account delegates to both validators, so it and
// the referrer are top-level accounts of the referral tree.
type wasmTestEnv struct {
	app        *AxmApp
	ctx        sdk.Context
	contracts  *wasmkeeper.PermissionedKeeper
	validators []sdk.ValAddress
	referrer   sdk.AccAddress
	owner      sdk.AccAddress
	contract   sdk.AccAddress
	ownerKey   *secp256k1.PrivKey
	home       string // the wasm directory is <home>/wasm
}

// setupWasmTestEnv starts an app with a reflect contract; opts are added to its
// app options.
func setupWasmTestEnv(t *testing.T, opts ...sims.AppOptionsMap) wasmTestEnv {
	t.Helper()

	// `axmd init --default-denom uaxm` sets the bond denom the same way
	prevDenom := sdk.DefaultBondDenom
	sdk.DefaultBondDenom = appparams.DefaultBondDenom
	t.Cleanup(func() { sdk.DefaultBondDenom = prevDenom })

	home := t.TempDir()
	appOpts := sims.AppOptionsMap{flags.FlagHome: home}
	for _, o := range opts {
		for k, v := range o {
			appOpts[k] = v
		}
	}
	app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true, appOpts)
	require.NoError(t, err)

	var cmtValidators []*cmttypes.Validator
	for i := 0; i < 2; i++ {
		pk, err := cryptocodec.ToCmtPubKeyInterface(ed25519.GenPrivKey().PubKey())
		require.NoError(t, err)
		cmtValidators = append(cmtValidators, cmttypes.NewValidator(pk, 1))
	}
	valSet := cmttypes.NewValidatorSet(cmtValidators)

	newAddr := func() sdk.AccAddress { return sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address()) }
	ownerKey := secp256k1.GenPrivKey()
	delegator, referrer, owner := newAddr(), newAddr(), sdk.AccAddress(ownerKey.PubKey().Address())
	funds := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(1000*axm)))
	var (
		genAccs  []authtypes.GenesisAccount
		balances []banktypes.Balance
	)
	for _, addr := range []sdk.AccAddress{delegator, referrer, owner} {
		genAccs = append(genAccs, authtypes.NewBaseAccount(addr, nil, 0, 0))
		balances = append(balances, banktypes.Balance{Address: addr.String(), Coins: funds})
	}

	cdc := app.appCodec
	genesis, err := sims.GenesisStateWithValSet(cdc, app.DefaultGenesis(), valSet, genAccs, balances...)
	require.NoError(t, err)

	var referralGenesis referraltypes.GenesisState
	cdc.MustUnmarshalJSON(genesis[referraltypes.ModuleName], &referralGenesis)
	referralGenesis.TopLevelAccounts = append(referralGenesis.TopLevelAccounts,
		&referraltypes.RefInfo{Address: delegator.String(), Status: referraltypes.STATUS_NEW},
		// STARTER opens the first two lines, so the referrer earns referral fees
		&referraltypes.RefInfo{Address: referrer.String(), Status: referraltypes.STATUS_STARTER},
	)
	genesis[referraltypes.ModuleName] = cdc.MustMarshalJSON(&referralGenesis)

	stateBytes, err := json.Marshal(genesis)
	require.NoError(t, err)
	_, err = app.InitChain(&abci.RequestInitChain{ConsensusParams: sims.DefaultConsensusParams, AppStateBytes: stateBytes})
	require.NoError(t, err)
	header := cmtproto.Header{Height: 1, Time: time.Now().UTC()}
	_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: header.Height, Time: header.Time, NextValidatorsHash: valSet.Hash()})
	require.NoError(t, err)

	env := wasmTestEnv{
		app:       app,
		ctx:       app.BaseApp.NewContextLegacy(false, header),
		contracts: wasmkeeper.NewDefaultPermissionKeeper(&app.WasmKeeper),
		referrer:  referrer,
		owner:     owner,
		ownerKey:  ownerKey,
		home:      home,
	}
	for _, v := range valSet.Validators {
		env.validators = append(env.validators, sdk.ValAddress(v.Address))
	}

	codeID, _, err := env.contracts.Create(env.ctx, owner, testdata.ReflectContractWasm(), nil)
	require.NoError(t, err, "reflect requires the stargate capability")
	env.contract, _, err = env.contracts.Instantiate(env.ctx, codeID, owner, owner, []byte("{}"), "reflect",
		sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(100*axm))))
	require.NoError(t, err)

	return env
}

// reflect makes the contract dispatch msgs as itself.
func (e wasmTestEnv) reflect(t *testing.T, ctx sdk.Context, msgs ...wasmvmtypes.CosmosMsg) error {
	t.Helper()
	bz, err := json.Marshal(testdata.ReflectHandleMsg{Reflect: &testdata.ReflectPayload{Msgs: msgs}})
	require.NoError(t, err)
	_, err = e.contracts.Execute(ctx, e.contract, e.owner, bz, nil)
	return err
}

// reflectFails runs msgs on a throwaway branch of the state and returns the error.
func (e wasmTestEnv) reflectFails(t *testing.T, msgs ...wasmvmtypes.CosmosMsg) error {
	t.Helper()
	cacheCtx, _ := e.ctx.CacheContext()
	err := e.reflect(t, cacheCtx, msgs...)
	require.Error(t, err)
	return err
}

func (e wasmTestEnv) stargateQuery(t *testing.T, path string, req sdk.Msg) ([]byte, error) {
	t.Helper()
	data, err := e.app.appCodec.Marshal(req)
	require.NoError(t, err)
	return e.chainQuery(t, wasmvmtypes.QueryRequest{Stargate: &wasmvmtypes.StargateQuery{Path: path, Data: data}})
}

// chainQuery makes the reflect contract run a query against the chain.
func (e wasmTestEnv) chainQuery(t *testing.T, request wasmvmtypes.QueryRequest) ([]byte, error) {
	t.Helper()
	bz, err := json.Marshal(testdata.ReflectQueryMsg{Chain: &testdata.ChainQuery{Request: &request}})
	require.NoError(t, err)
	res, err := e.app.WasmKeeper.QuerySmart(e.ctx, e.contract, bz)
	if err != nil {
		return nil, err
	}
	var chainRes testdata.ChainResponse
	require.NoError(t, json.Unmarshal(res, &chainRes))
	return chainRes.Data, nil
}

func stargateMsg(t *testing.T, msg sdk.Msg) wasmvmtypes.CosmosMsg {
	t.Helper()
	anyMsg, err := codectypes.NewAnyWithValue(msg)
	require.NoError(t, err)
	return wasmvmtypes.CosmosMsg{Any: &wasmvmtypes.AnyMsg{TypeURL: anyMsg.TypeUrl, Value: anyMsg.Value}}
}

func uaxm(amount int64) wasmvmtypes.Coin {
	return wasmvmtypes.NewCoin(uint64(amount), appparams.DefaultBondDenom)
}

// TestContractsStakeAsReferralParticipants runs in both referral fee modes: the
// legacy one takes the fee out of the delegation in uaxm, uret mode delegates the
// full amount and mints uret for the beneficiaries instead.
func TestContractsStakeAsReferralParticipants(t *testing.T) {
	for _, uretMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("uret_mode=%t", uretMode), func(t *testing.T) {
			testContractStaking(t, uretMode)
		})
	}
}

func testContractStaking(t *testing.T, uretMode bool) {
	env := setupWasmTestEnv(t)
	ctx, app := env.ctx, env.app
	val0, val1 := env.validators[0], env.validators[1]

	params := app.ReferralKeeper.GetParams(ctx)
	params.UretMode = uretMode
	app.ReferralKeeper.SetParams(ctx, params)

	delegate := wasmvmtypes.CosmosMsg{Staking: &wasmvmtypes.StakingMsg{
		Delegate: &wasmvmtypes.DelegateMsg{Validator: val0.String(), Amount: uaxm(10 * axm)},
	}}

	// a contract outside the referral tree cannot delegate
	require.ErrorContains(t, env.reflectFails(t, delegate), "account is out of the referral structure")

	// the contract joins the tree under the referrer
	require.NoError(t, env.reflect(t, ctx, stargateMsg(t, &referraltypes.MsgRegisterReferral{
		ReferralAddress: env.contract.String(),
		ReferrerAddress: env.referrer.String(),
	})))
	parent, err := app.ReferralKeeper.GetParent(ctx, env.contract.String())
	require.NoError(t, err)
	require.Equal(t, env.referrer.String(), parent)

	exists, err := env.stargateQuery(t, "/axiome.referral.v1beta1.Query/Exists",
		&referraltypes.ExistsRequest{AccAddress: env.contract.String()})
	require.NoError(t, err)
	require.JSONEq(t, `{"exists":true}`, string(exists))

	// the contract and a regular account registered under the same referrer both
	// delegate 10 AXM; the referrer (STARTER, first line open) earns the
	// first-level fee from each
	balanceOf := func(addr sdk.AccAddress, denom string) math.Int {
		return app.BankKeeper.GetBalance(ctx, addr, denom).Amount
	}
	referrerAxmBefore := balanceOf(env.referrer, appparams.DefaultBondDenom)
	referrerUretBefore := balanceOf(env.referrer, util.ConfigReferralDenom)

	require.NoError(t, env.reflect(t, ctx, delegate))
	_, err = referralkeeper.NewMsgServer(app.ReferralKeeper).RegisterReferral(ctx, &referraltypes.MsgRegisterReferral{
		ReferralAddress: env.owner.String(),
		ReferrerAddress: env.referrer.String(),
	})
	require.NoError(t, err)
	_, err = stakingkeeper.NewMsgServerImpl(app.StakingKeeper).Delegate(ctx, &stakingtypes.MsgDelegate{
		DelegatorAddress: env.owner.String(),
		ValidatorAddress: val0.String(),
		Amount:           sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(10*axm)),
	})
	require.NoError(t, err)

	validator, err := app.StakingKeeper.GetValidator(ctx, val0)
	require.NoError(t, err)
	delegatedBy := func(addr sdk.AccAddress) math.Int {
		delegation, err := app.StakingKeeper.GetDelegation(ctx, addr, val0)
		require.NoError(t, err)
		return validator.TokensFromShares(delegation.Shares).TruncateInt()
	}
	delegated := delegatedBy(env.contract)
	require.Equal(t, delegatedBy(env.owner), delegated)
	info, err := app.ReferralKeeper.Get(ctx, env.contract.String())
	require.NoError(t, err)
	require.Equal(t, delegated, *info.SelfDelegated)

	referrerFee := math.NewInt(2 * params.DelegatingAward.Network[0].MulInt64(10*axm).Int64())
	require.True(t, referrerFee.IsPositive())
	if uretMode {
		require.Equal(t, math.NewInt(10*axm), delegated, "nothing is taken from the delegation")
		require.Equal(t, referrerUretBefore.Add(referrerFee), balanceOf(env.referrer, util.ConfigReferralDenom))
		require.Equal(t, referrerAxmBefore, balanceOf(env.referrer, appparams.DefaultBondDenom))
	} else {
		require.True(t, delegated.LT(math.NewInt(10*axm)), "delegated %s", delegated)
		require.Equal(t, referrerAxmBefore.Add(referrerFee), balanceOf(env.referrer, appparams.DefaultBondDenom))
		require.Equal(t, referrerUretBefore, balanceOf(env.referrer, util.ConfigReferralDenom))
	}

	// the other staking and distribution messages route to the axiome modules
	require.NoError(t, env.reflect(t, ctx,
		wasmvmtypes.CosmosMsg{Distribution: &wasmvmtypes.DistributionMsg{
			SetWithdrawAddress: &wasmvmtypes.SetWithdrawAddressMsg{Address: env.owner.String()},
		}},
		wasmvmtypes.CosmosMsg{Distribution: &wasmvmtypes.DistributionMsg{
			WithdrawDelegatorReward: &wasmvmtypes.WithdrawDelegatorRewardMsg{Validator: val0.String()},
		}},
		wasmvmtypes.CosmosMsg{Staking: &wasmvmtypes.StakingMsg{
			Redelegate: &wasmvmtypes.RedelegateMsg{SrcValidator: val0.String(), DstValidator: val1.String(), Amount: uaxm(axm)},
		}},
		wasmvmtypes.CosmosMsg{Staking: &wasmvmtypes.StakingMsg{
			Undelegate: &wasmvmtypes.UndelegateMsg{Validator: val0.String(), Amount: uaxm(axm)},
		}},
	))
	withdrawAddr, err := app.DistrKeeper.GetDelegatorWithdrawAddr(ctx, env.contract)
	require.NoError(t, err)
	require.Equal(t, env.owner, withdrawAddr)
	_, err = app.StakingKeeper.GetDelegation(ctx, env.contract, val1)
	require.NoError(t, err)
	_, err = app.StakingKeeper.GetUnbondingDelegation(ctx, env.contract, val0)
	require.NoError(t, err)

	// partner fees can be burned
	supplyBefore := app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom)
	require.NoError(t, env.reflect(t, ctx, stargateMsg(t, &referraltypes.MsgBurnPartnerFee{
		FromAddress: env.contract.String(),
		Amount:      sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(axm))),
	})))
	require.Equal(t, supplyBefore.Amount.SubRaw(axm), app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom).Amount)
}

func TestContractsCannotUseOtherChainFeatures(t *testing.T) {
	env := setupWasmTestEnv(t)

	// only the referral messages are allowed as Stargate messages
	err := env.reflectFails(t, stargateMsg(t, &banktypes.MsgSend{
		FromAddress: env.contract.String(),
		ToAddress:   env.owner.String(),
		Amount:      sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(1))),
	}))
	require.ErrorContains(t, err, "is not allowed")

	// a contract cannot register another account
	err = env.reflectFails(t, stargateMsg(t, &referraltypes.MsgRegisterReferral{
		ReferralAddress: env.owner.String(),
		ReferrerAddress: env.referrer.String(),
	}))
	require.ErrorContains(t, err, "contract doesn't have permission")

	err = env.reflectFails(t, wasmvmtypes.CosmosMsg{Distribution: &wasmvmtypes.DistributionMsg{
		FundCommunityPool: &wasmvmtypes.FundCommunityPoolMsg{Amount: wasmvmtypes.Array[wasmvmtypes.Coin]{uaxm(1)}},
	}})
	require.ErrorContains(t, err, "FundCommunityPool is not supported")

	err = env.reflectFails(t, wasmvmtypes.CosmosMsg{IBC: &wasmvmtypes.IBCMsg{
		Transfer: &wasmvmtypes.TransferMsg{ChannelID: "channel-0", ToAddress: env.owner.String(), Amount: uaxm(1),
			Timeout: wasmvmtypes.IBCTimeout{Timestamp: uint64(time.Now().Add(time.Hour).UnixNano())}},
	}})
	require.ErrorContains(t, err, "IBC messages from contracts are not supported")

	err = env.reflectFails(t, wasmvmtypes.CosmosMsg{Custom: []byte(`{"debug":"hi"}`)})
	require.ErrorContains(t, err, "custom messages are not supported")

	// the wasm keeper has no IBC keepers: IBC queries are refused rather than
	// reaching a nil channel keeper; wasmd redacts query errors to their code
	unsupported := fmt.Sprintf("codespace: %s, code: %d",
		wasmtypes.ErrUnsupportedForContract.Codespace(), wasmtypes.ErrUnsupportedForContract.ABCICode())
	for name, query := range map[string]wasmvmtypes.IBCQuery{
		"list channels": {ListChannels: &wasmvmtypes.ListChannelsQuery{PortID: "transfer"}},
		"channel":       {Channel: &wasmvmtypes.ChannelQuery{PortID: "transfer", ChannelID: "channel-0"}},
		"port id":       {PortID: &wasmvmtypes.PortIDQuery{}},
	} {
		_, err = env.chainQuery(t, wasmvmtypes.QueryRequest{IBC: &query})
		require.ErrorContains(t, err, unsupported, name)
	}

	// only referral queries are allowed as Stargate queries
	_, err = env.stargateQuery(t, "/cosmos.bank.v1beta1.Query/Balance",
		&banktypes.QueryBalanceRequest{Address: env.contract.String(), Denom: appparams.DefaultBondDenom})
	require.ErrorContains(t, err, "is not allowed")

	// contracts with IBC entry points cannot be stored
	_, _, err = env.contracts.Create(env.ctx, env.owner, testdata.IBCReflectContractWasm(), nil)
	require.ErrorContains(t, err, "contracts with IBC entry points are not supported")
}

func TestContractsSeeValidatorCommission(t *testing.T) {
	env := setupWasmTestEnv(t)
	ctx, app := env.ctx, env.app

	val, err := app.StakingKeeper.GetValidator(ctx, env.validators[0])
	require.NoError(t, err)
	val.Commission = stakingtypes.NewCommissionWithTime(
		math.LegacyNewDecWithPrec(3, 1), math.LegacyNewDecWithPrec(7, 1), math.LegacyNewDecWithPrec(1, 2), ctx.BlockTime())
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, val))

	bz, err := json.Marshal(testdata.ReflectQueryMsg{Chain: &testdata.ChainQuery{Request: &wasmvmtypes.QueryRequest{
		Staking: &wasmvmtypes.StakingQuery{Validator: &wasmvmtypes.ValidatorQuery{Address: env.validators[0].String()}},
	}}})
	require.NoError(t, err)
	res, err := app.WasmKeeper.QuerySmart(ctx, env.contract, bz)
	require.NoError(t, err)

	var chainRes testdata.ChainResponse
	require.NoError(t, json.Unmarshal(res, &chainRes))
	var validatorRes wasmvmtypes.ValidatorResponse
	require.NoError(t, json.Unmarshal(chainRes.Data, &validatorRes))
	require.NotNil(t, validatorRes.Validator)
	require.Equal(t, "0.300000000000000000", validatorRes.Validator.Commission)
	require.Equal(t, "0.700000000000000000", validatorRes.Validator.MaxCommission)
	require.Equal(t, "0.010000000000000000", validatorRes.Validator.MaxChangeRate)
}

// TestContractCallDepthIsLimited: a contract that calls itself without end
// (message_loop of cyberpunk) stops at the call depth limit of wasmd
// (types.DefaultMaxCallDepth), both under the gas limit of a transaction in a
// block and under the infinite gas meter of a simulation. wasmd v0.50.0 runs out
// of gas in the first case and overflows the stack in the second, which kills
// the node (here: the test binary).
func TestContractCallDepthIsLimited(t *testing.T) {
	env := setupWasmTestEnv(t)
	codeID, _, err := env.contracts.Create(env.ctx, env.owner, testdata.CyberpunkContractWasm(), nil)
	require.NoError(t, err)
	contract, _, err := env.contracts.Instantiate(env.ctx, codeID, env.owner, nil, []byte("{}"), "cyberpunk", nil)
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		ctx  sdk.Context
	}{
		{"block", env.ctx.WithExecMode(sdk.ExecModeFinalize).WithGasMeter(storetypes.NewGasMeter(300_000_000))},
		{"simulation", env.ctx.WithExecMode(sdk.ExecModeSimulate).WithGasMeter(storetypes.NewInfiniteGasMeter())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := tc.ctx.CacheContext()
			err := func() (err error) {
				defer func() {
					if r := recover(); r != nil {
						oog, ok := r.(storetypes.ErrorOutOfGas)
						if !ok {
							panic(r)
						}
						err = fmt.Errorf("out of gas in %s", oog.Descriptor)
					}
				}()
				_, err = env.contracts.Execute(ctx, contract, env.owner, []byte(`{"message_loop":{}}`), nil)
				return err
			}()
			require.ErrorIs(t, err, wasmtypes.ErrExceedMaxCallDepth)
		})
	}
}

// TestStoreCodeSimulationWritesNothing: a simulated MsgStoreCode leaves no file
// in the wasm directory and costs as much gas as the real one, which stores the
// code. wasmd v0.50.0 alone stores and compiles the code in the simulation too.
func TestStoreCodeSimulationWritesNothing(t *testing.T) {
	env := setupWasmTestEnv(t)
	// hackatom with an extra custom section: a code this node has not stored
	code := append(append([]byte{}, testdata.HackatomContractWasm()...), 0x00, 0x05, 0x04, 's', 'i', 'm', 'x')
	sum := sha256.Sum256(code)
	checksum := hex.EncodeToString(sum[:])
	files := func() []string {
		var found []string
		require.NoError(t, filepath.WalkDir(filepath.Join(env.home, "wasm"), func(path string, d fs.DirEntry, err error) error {
			if err == nil && strings.Contains(strings.ToLower(d.Name()), checksum) {
				found = append(found, path)
			}
			return err
		}))
		return found
	}

	msg := &wasmtypes.MsgStoreCode{Sender: env.owner.String(), WASMByteCode: code}
	handler := env.app.MsgServiceRouter().Handler(msg)
	store := func(mode sdk.ExecMode) (uint64, wasmtypes.MsgStoreCodeResponse) {
		ctx, _ := env.ctx.WithExecMode(mode).WithGasMeter(storetypes.NewGasMeter(50_000_000)).CacheContext()
		res, err := handler(ctx, msg)
		require.NoError(t, err)
		var resp wasmtypes.MsgStoreCodeResponse
		require.NoError(t, env.app.appCodec.Unmarshal(res.MsgResponses[0].Value, &resp))
		return ctx.GasMeter().GasConsumed(), resp
	}

	simGas, simulated := store(sdk.ExecModeSimulate)
	require.Equal(t, checksum, hex.EncodeToString(simulated.Checksum))
	require.Empty(t, files(), "the simulation wrote the code")

	gas, stored := store(sdk.ExecModeFinalize)
	require.NotEmpty(t, files(), "the code is not stored")
	require.Equal(t, stored, simulated)
	require.Equal(t, gas, simGas, "the simulation must cost the gas of the real store")

	// a simulation of a code the node has stored analyses it as usual
	_, again := store(sdk.ExecModeSimulate)
	require.Equal(t, stored, again)
}

// TestSimulationGasIsLimited: a simulation runs with the block gas limit instead
// of the infinite gas meter of the SDK, so a contract that loops runs out of gas.
// Without the limit the simulation of cpu_loop keeps a CPU core busy for hours.
func TestSimulationGasIsLimited(t *testing.T) {
	env := setupWasmTestEnv(t)
	codeID, _, err := env.contracts.Create(env.ctx, env.owner, testdata.CyberpunkContractWasm(), nil)
	require.NoError(t, err)
	contract, _, err := env.contracts.Instantiate(env.ctx, codeID, env.owner, nil, []byte("{}"), "cyberpunk", nil)
	require.NoError(t, err)
	// a low block gas limit, so that the loop ends quickly
	const limit = 10_000_000
	params, err := env.app.ConsensusParamsKeeper.ParamsStore.Get(env.ctx)
	require.NoError(t, err)
	params.Block.MaxGas = limit
	require.NoError(t, env.app.ConsensusParamsKeeper.ParamsStore.Set(env.ctx, params))
	acc := env.app.AccountKeeper.GetAccount(env.ctx, env.owner)
	// simulations run on the committed state; FinalizeBlock has already flushed
	// the block state once, the changes made after it are flushed here
	env.ctx.MultiStore().(storetypes.CacheMultiStore).Write()
	_, err = env.app.Commit()
	require.NoError(t, err)

	simulate := func(msg sdk.Msg) (sdk.GasInfo, error) {
		tx, err := simtestutil.GenSignedMockTx(rand.New(rand.NewSource(1)), env.app.txConfig, []sdk.Msg{msg}, sdk.NewCoins(),
			200_000, "", []uint64{acc.GetAccountNumber()}, []uint64{acc.GetSequence()}, env.ownerKey)
		require.NoError(t, err)
		bz, err := env.app.txConfig.TxEncoder()(tx)
		require.NoError(t, err)
		gas, _, err := env.app.Simulate(bz)
		return gas, err
	}

	gas, err := simulate(banktypes.NewMsgSend(env.owner, env.referrer, sdk.NewCoins(sdk.NewInt64Coin(appparams.DefaultBondDenom, 1))))
	require.NoError(t, err)
	require.Equal(t, uint64(limit), gas.GasWanted)

	_, err = simulate(&wasmtypes.MsgExecuteContract{Sender: env.owner.String(), Contract: contract.String(), Msg: []byte(`{"cpu_loop":{}}`)})
	require.ErrorIs(t, err, sdkerrors.ErrOutOfGas)
}

// TestVoteGovernsContracts: x/vote, the authority of every module, can run the
// messages of the wasm module. With the module name as its authority the wasm
// keeper rejected all of them ("invalid authority; expected vote").
func TestVoteGovernsContracts(t *testing.T) {
	env := setupWasmTestEnv(t)
	vote := authtypes.NewModuleAddress(votetypes.ModuleName).String()
	require.Equal(t, vote, env.app.WasmKeeper.GetAuthority())

	codeID, _, err := env.contracts.Create(env.ctx, env.owner, testdata.HackatomContractWasm(), nil)
	require.NoError(t, err)
	msg := &wasmtypes.MsgPinCodes{Authority: vote, CodeIDs: []uint64{codeID}}
	_, err = env.app.MsgServiceRouter().Handler(msg)(env.ctx, msg)
	require.NoError(t, err)
	require.True(t, env.app.WasmKeeper.IsPinnedCode(env.ctx, codeID))

	params := env.app.WasmKeeper.GetParams(env.ctx)
	params.CodeUploadAccess = wasmtypes.AllowNobody
	update := &wasmtypes.MsgUpdateParams{Authority: vote, Params: params}
	_, err = env.app.MsgServiceRouter().Handler(update)(env.ctx, update)
	require.NoError(t, err)
	require.Equal(t, wasmtypes.AllowNobody, env.app.WasmKeeper.GetParams(env.ctx).CodeUploadAccess)
}
