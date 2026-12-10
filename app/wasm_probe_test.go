package app

import (
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	appparams "github.com/axiome-pro/axm-node/app/params"
	distrkeeper "github.com/axiome-pro/axm-node/x/distribution/keeper"
	distrtypes "github.com/axiome-pro/axm-node/x/distribution/types"
	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
)

// The tests of this file run axm-probe (tests/contracts/axm-probe), a contract
// written for this chain and built with cosmwasm-std 2.3.7 and its cosmwasm_2_2
// feature: the code requires every capability the chain announces, builds the
// referral messages and decodes the referral answers itself, and uses a feature
// of each capability. testdata/axm_probe.wasm.gz is made by
// tests/contracts/build.sh.

type probeEnv struct {
	wasmTestEnv
	code   []byte
	codeID uint64
	probe  sdk.AccAddress
}

// probeCode is the code of axm-probe, unpacked.
func probeCode(t *testing.T) []byte {
	t.Helper()
	file, err := os.Open("testdata/axm_probe.wasm.gz")
	require.NoError(t, err)
	defer file.Close()
	unpacked, err := gzip.NewReader(file)
	require.NoError(t, err)
	code, err := io.ReadAll(unpacked)
	require.NoError(t, err)
	return code
}

// setupProbe stores axm-probe and makes an instance owned by env.owner with
// `funds` AXM.
func setupProbe(t *testing.T, funds int64) probeEnv {
	t.Helper()
	env := probeEnv{wasmTestEnv: setupWasmTestEnv(t)}
	var err error
	env.code = probeCode(t)
	env.codeID, _, err = env.contracts.Create(env.ctx, env.owner, env.code, nil)
	require.NoError(t, err, "axm-probe requires cosmwasm_2_2 and every capability below it")
	env.probe = env.instantiateProbe(t, "probe")
	env.fund(t, env.probe, funds)
	return env
}

func (e probeEnv) instantiateProbe(t *testing.T, label string) sdk.AccAddress {
	t.Helper()
	addr, _, err := e.contracts.Instantiate(e.ctx, e.codeID, e.owner, e.owner, []byte("{}"), label, nil)
	require.NoError(t, err)
	return addr
}

// fund mints AXM for addr: the genesis accounts of the test hold 1000 AXM each.
func (e probeEnv) fund(t *testing.T, addr sdk.AccAddress, amount int64) {
	t.Helper()
	coins := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(amount*axm)))
	require.NoError(t, e.app.BankKeeper.MintCoins(e.ctx, referraltypes.ModuleName, coins))
	require.NoError(t, e.app.BankKeeper.SendCoinsFromModuleToAccount(e.ctx, referraltypes.ModuleName, addr, coins))
}

// exec calls the contract as its owner.
func (e probeEnv) exec(ctx sdk.Context, contract sdk.AccAddress, msg map[string]any) error {
	bz, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = e.contracts.Execute(ctx, contract, e.owner, bz, nil)
	return err
}

func (e probeEnv) mustExec(t *testing.T, contract sdk.AccAddress, msg map[string]any) {
	t.Helper()
	require.NoError(t, e.exec(e.ctx, contract, msg))
}

// execFails runs msg on a branch of the state and returns its error.
func (e probeEnv) execFails(t *testing.T, contract sdk.AccAddress, msg map[string]any) error {
	t.Helper()
	cacheCtx, _ := e.ctx.CacheContext()
	err := e.exec(cacheCtx, contract, msg)
	require.Error(t, err)
	return err
}

func dispatch(reply bool, msgs ...wasmvmtypes.CosmosMsg) map[string]any {
	return map[string]any{"dispatch": map[string]any{"msgs": msgs, "reply": reply}}
}

func (e probeEnv) query(t *testing.T, contract sdk.AccAddress, msg map[string]any, out any) {
	t.Helper()
	bz, err := json.Marshal(msg)
	require.NoError(t, err)
	res, err := e.app.WasmKeeper.QuerySmart(e.ctx, contract, bz)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(res, out), string(res))
}

type probeReferral struct {
	Exists         bool     `json:"exists"`
	Status         uint64   `json:"status"`
	Referrer       string   `json:"referrer"`
	Active         bool     `json:"active"`
	SelfDelegated  string   `json:"self_delegated"`
	ExistsStargate bool     `json:"exists_stargate"`
	StatusStargate string   `json:"status_stargate"`
	Children       []string `json:"children"`
}

func (e probeEnv) referral(t *testing.T, address sdk.AccAddress) probeReferral {
	t.Helper()
	var view probeReferral
	e.query(t, e.probe, map[string]any{"referral": map[string]any{"address": address.String()}}, &view)
	return view
}

// chain makes the contract run a query of the chain and returns the answer or
// the error the contract was given.
func (e probeEnv) chain(t *testing.T, request wasmvmtypes.QueryRequest) ([]byte, string) {
	t.Helper()
	var answer struct {
		Ok  []byte  `json:"ok"`
		Err *string `json:"err"`
	}
	e.query(t, e.probe, map[string]any{"chain": map[string]any{"request": request}}, &answer)
	if answer.Err != nil {
		return nil, *answer.Err
	}
	return answer.Ok, ""
}

func delegateMsg(val sdk.ValAddress, amount int64) wasmvmtypes.CosmosMsg {
	return wasmvmtypes.CosmosMsg{Staking: &wasmvmtypes.StakingMsg{
		Delegate: &wasmvmtypes.DelegateMsg{Validator: val.String(), Amount: uaxm(amount)},
	}}
}

// TestProbeContractUsesTheReferralModule: a contract joins the referral tree,
// stakes as a participant and reads the tree, with the messages and the queries
// it builds itself.
func TestProbeContractUsesTheReferralModule(t *testing.T) {
	env := setupProbe(t, 2_000)
	ctx, app := env.ctx, env.app
	val0 := env.validators[0]

	// outside the tree: the module says so both ways, and the stake is refused
	view := env.referral(t, env.probe)
	require.False(t, view.Exists)
	require.False(t, view.ExistsStargate)
	require.ErrorContains(t, env.execFails(t, env.probe, dispatch(false, delegateMsg(val0, 10*axm))), "account is out of the referral structure")

	// the contract registers itself (CosmosMsg::Any) and a second instance does
	// the same the old way (CosmosMsg::Stargate), under the first
	env.mustExec(t, env.probe, map[string]any{"register_referral": map[string]any{"referrer": env.referrer.String()}})
	second := env.instantiateProbe(t, "second")
	env.mustExec(t, second, map[string]any{"register_referral": map[string]any{"referrer": env.probe.String(), "stargate": true}})
	// once: the module refuses an account that is in the tree
	require.ErrorContains(t, env.execFails(t, env.probe, map[string]any{"register_referral": map[string]any{"referrer": env.referrer.String()}}), "already exists")

	view = env.referral(t, env.probe)
	require.Equal(t, probeReferral{
		Exists: true, Status: uint64(referraltypes.STATUS_NEW), Referrer: env.referrer.String(), SelfDelegated: "0",
		ExistsStargate: true, StatusStargate: "STATUS_NEW", Children: []string{second.String()},
	}, view)
	require.Equal(t, env.probe.String(), env.referral(t, second).Referrer)

	// 1200 AXM: the fee of the delegation goes to the referrer, the rest is
	// above the activation threshold and the contract becomes a STARTER
	referrerBefore := app.BankKeeper.GetBalance(ctx, env.referrer, appparams.DefaultBondDenom).Amount
	env.mustExec(t, env.probe, dispatch(false, delegateMsg(val0, 1_200*axm)))
	info, err := app.ReferralKeeper.Get(ctx, env.probe.String())
	require.NoError(t, err)
	require.True(t, info.Active)
	require.Equal(t, referraltypes.STATUS_STARTER, info.Status)
	view = env.referral(t, env.probe)
	require.Equal(t, uint64(referraltypes.STATUS_STARTER), view.Status)
	require.Equal(t, "STATUS_STARTER", view.StatusStargate)
	require.True(t, view.Active)
	require.Equal(t, info.SelfDelegated.String(), view.SelfDelegated)
	firstLine := app.ReferralKeeper.GetParams(ctx).DelegatingAward.Network[0]
	require.Equal(t, referrerBefore.AddRaw(firstLine.MulInt64(1_200*axm).Int64()), app.BankKeeper.GetBalance(ctx, env.referrer, appparams.DefaultBondDenom).Amount)

	// the contract earns the fee of its own referral: a STARTER has the first line open
	env.fund(t, second, 100)
	probeBefore := app.BankKeeper.GetBalance(ctx, env.probe, appparams.DefaultBondDenom).Amount
	env.mustExec(t, second, dispatch(false, delegateMsg(val0, 100*axm)))
	require.Equal(t, probeBefore.AddRaw(firstLine.MulInt64(100*axm).Int64()), app.BankKeeper.GetBalance(ctx, env.probe, appparams.DefaultBondDenom).Amount)

	// a partner fee is burned
	supply := app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom).Amount
	env.mustExec(t, env.probe, map[string]any{"burn_partner_fee": map[string]any{"amount": []wasmvmtypes.Coin{uaxm(3 * axm)}}})
	require.Equal(t, supply.SubRaw(3*axm), app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom).Amount)

	// every query of the module answers both ways: Grpc in protobuf, Stargate in JSON
	for path, request := range map[string]sdk.Msg{
		"Get":         &referraltypes.GetRequest{AccAddress: env.probe.String()},
		"Coins":       &referraltypes.CoinsRequest{AccAddress: env.probe.String(), MaxDepth: 2},
		"CheckStatus": &referraltypes.CheckStatusRequest{AccAddress: env.probe.String(), Status: referraltypes.STATUS_LEADER},
		"Params":      &referraltypes.ParamsRequest{},
		"Children":    &referraltypes.ChildrenRequest{AccAddress: env.probe.String()},
		"Exists":      &referraltypes.ExistsRequest{AccAddress: env.probe.String()},
	} {
		data, err := app.appCodec.Marshal(request)
		require.NoError(t, err)
		path = "/axiome.referral.v1beta1.Query/" + path
		answer, errText := env.chain(t, wasmvmtypes.QueryRequest{Grpc: &wasmvmtypes.GrpcQuery{Path: path, Data: data}})
		require.Empty(t, errText, path)
		require.NotEmpty(t, answer, path)
		answer, errText = env.chain(t, wasmvmtypes.QueryRequest{Stargate: &wasmvmtypes.StargateQuery{Path: path, Data: data}})
		require.Empty(t, errText, path)
		require.True(t, json.Valid(answer), "%s: %s", path, answer)
	}
	data, err := app.appCodec.Marshal(&referraltypes.CheckStatusRequest{AccAddress: env.probe.String(), Status: referraltypes.STATUS_LEADER})
	require.NoError(t, err)
	answer, _ := env.chain(t, wasmvmtypes.QueryRequest{Grpc: &wasmvmtypes.GrpcQuery{Path: "/axiome.referral.v1beta1.Query/CheckStatus", Data: data}})
	var check referraltypes.CheckStatusResponse
	require.NoError(t, app.appCodec.Unmarshal(answer, &check))
	require.False(t, check.Result.Overall, "a STARTER does not meet LEADER")
	require.NotEmpty(t, check.Result.Criteria)

	// nothing else: not the queries of other modules, not their messages, and
	// not a registration of another account
	data, err = app.appCodec.Marshal(&banktypes.QueryBalanceRequest{Address: env.probe.String(), Denom: appparams.DefaultBondDenom})
	require.NoError(t, err)
	for _, request := range []wasmvmtypes.QueryRequest{
		{Grpc: &wasmvmtypes.GrpcQuery{Path: "/cosmos.bank.v1beta1.Query/Balance", Data: data}},
		{Stargate: &wasmvmtypes.StargateQuery{Path: "/cosmos.bank.v1beta1.Query/Balance", Data: data}},
	} {
		answer, errText := env.chain(t, request)
		require.Empty(t, answer)
		require.NotEmpty(t, errText)
	}
	require.ErrorContains(t, env.execFails(t, env.probe, dispatch(false, stargateMsg(t, &banktypes.MsgSend{
		FromAddress: env.probe.String(), ToAddress: env.owner.String(),
		Amount: sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(1))),
	}))), "is not allowed")
	require.ErrorContains(t, env.execFails(t, env.probe, dispatch(false, stargateMsg(t, &referraltypes.MsgRegisterReferral{
		ReferralAddress: env.owner.String(), ReferrerAddress: env.referrer.String(),
	}))), "contract doesn't have permission")
}

// TestProbeContractUsesEveryCapability: the code requires every capability the
// chain announces, and one feature of each works from inside the contract.
func TestProbeContractUsesEveryCapability(t *testing.T) {
	env := setupProbe(t, 2_000)
	ctx, app := env.ctx, env.app
	val0, val1 := env.validators[0], env.validators[1]

	// the exports cosmwasm-std adds for the features the contract was built with
	var required []string
	for _, m := range regexp.MustCompile(`requires_([a-z0-9_]+)`).FindAllSubmatch(env.code, -1) {
		required = append(required, string(m[1]))
	}
	require.ElementsMatch(t, []string{
		"iterator", "staking", "stargate",
		"cosmwasm_1_1", "cosmwasm_1_2", "cosmwasm_1_3", "cosmwasm_1_4", "cosmwasm_2_0", "cosmwasm_2_1", "cosmwasm_2_2",
	}, required)

	app.BankKeeper.SetDenomMetaData(ctx, banktypes.Metadata{
		Base: appparams.DefaultBondDenom, Display: "axm", Name: "Axiome", Symbol: "AXM",
		DenomUnits: []*banktypes.DenomUnit{{Denom: appparams.DefaultBondDenom}, {Denom: "axm", Exponent: 6}},
	})
	env.mustExec(t, env.probe, map[string]any{"register_referral": map[string]any{"referrer": env.referrer.String()}})
	env.mustExec(t, env.probe, dispatch(false, delegateMsg(val0, 1_200*axm)))
	for key, value := range map[string]string{"a": "1", "b": "2", "c": "3"} {
		env.mustExec(t, env.probe, map[string]any{"store": map[string]any{"key": key, "value": value}})
	}
	// rewards of the delegation in the next block (a delegation earns nothing in
	// the block it was made in), so the distribution queries have something to say
	env.ctx = env.ctx.WithBlockHeight(env.ctx.BlockHeight() + 1)
	ctx = env.ctx
	reward := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(50*axm)))
	require.NoError(t, app.BankKeeper.MintCoins(ctx, referraltypes.ModuleName, reward))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToModule(ctx, referraltypes.ModuleName, distrtypes.ModuleName, reward))
	validator, err := app.StakingKeeper.GetValidator(ctx, val0)
	require.NoError(t, err)
	require.NoError(t, app.DistrKeeper.AllocateTokensToValidator(ctx, validator, sdk.NewDecCoinsFromCoins(reward...)))

	var caps struct {
		StorageEntries      [][2]string `json:"storage_entries"`
		StorageKeys         []string    `json:"storage_keys"`
		StorageValues       []string    `json:"storage_values"`
		BondedDenom         string      `json:"bonded_denom"`
		Validators          []string    `json:"validators"`
		ValidatorCommission string      `json:"validator_commission"`
		Delegations         []string    `json:"delegations"`
		Delegation          string      `json:"delegation"`
		Supply              string      `json:"supply"`
		CodeChecksum        string      `json:"code_checksum"`
		CodeCreator         string      `json:"code_creator"`
		DenomMetadata       string      `json:"denom_metadata"`
		AllDenomMetadata    uint64      `json:"all_denom_metadata"`
		WithdrawAddress     string      `json:"withdraw_address"`
		DelegationRewards   string      `json:"delegation_rewards"`
		TotalRewards        string      `json:"total_rewards"`
		DelegatorValidators []string    `json:"delegator_validators"`
		ReferralParamsBytes uint64      `json:"referral_params_bytes"`
		Errors              []string    `json:"errors"`
	}
	capabilities := map[string]any{"capabilities": map[string]any{"validator": val0.String()}}
	env.query(t, env.probe, capabilities, &caps)
	require.Empty(t, caps.Errors)

	// iterator, and range_keys / range_values of cosmwasm_1_4
	require.Equal(t, [][2]string{{"kv/c", "3"}, {"kv/b", "2"}, {"kv/a", "1"}}, caps.StorageEntries)
	require.Equal(t, []string{"kv/a", "kv/b", "kv/c"}, caps.StorageKeys)
	require.Equal(t, []string{"1", "2", "3"}, caps.StorageValues)

	// staking: the forked module behind the wrapped keeper
	delegation, err := app.StakingKeeper.GetDelegation(ctx, env.probe, val0)
	require.NoError(t, err)
	delegated := validator.TokensFromShares(delegation.Shares).TruncateInt().String() + appparams.DefaultBondDenom
	require.Equal(t, appparams.DefaultBondDenom, caps.BondedDenom)
	require.ElementsMatch(t, []string{val0.String(), val1.String()}, caps.Validators)
	require.Equal(t, "0", caps.ValidatorCommission)
	require.Equal(t, []string{val0.String() + " " + delegated}, caps.Delegations)
	require.Equal(t, delegated+" can redelegate "+delegated, caps.Delegation)

	// cosmwasm_1_1: BankQuery::Supply
	require.Equal(t, app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom).String(), caps.Supply)
	// cosmwasm_1_2: WasmQuery::CodeInfo
	checksum := sha256.Sum256(env.code)
	require.Equal(t, hex.EncodeToString(checksum[:]), caps.CodeChecksum)
	require.Equal(t, env.owner.String(), caps.CodeCreator)
	// cosmwasm_1_3: the denom metadata and the withdraw address
	require.Equal(t, "uaxm axm", caps.DenomMetadata)
	require.Equal(t, uint64(1), caps.AllDenomMetadata)
	require.Equal(t, env.probe.String(), caps.WithdrawAddress)
	// cosmwasm_1_4: the rewards, with the emission the fork pays on withdrawal
	rewards, err := distrkeeper.NewQuerier(app.DistrKeeper).DelegationRewards(ctx, &distrtypes.QueryDelegationRewardsRequest{
		DelegatorAddress: env.probe.String(), ValidatorAddress: val0.String(),
	})
	require.NoError(t, err)
	total := rewards.Rewards.Add(rewards.Emitted...).AmountOf(appparams.DefaultBondDenom)
	require.True(t, total.IsPositive(), "the delegation earned nothing")
	seen, err := sdk.ParseDecCoin(caps.DelegationRewards)
	require.NoError(t, err)
	require.Equal(t, sdk.NewDecCoinFromDec(appparams.DefaultBondDenom, total).String(), seen.String())
	require.Equal(t, caps.DelegationRewards, caps.TotalRewards)
	require.Equal(t, []string{val0.String()}, caps.DelegatorValidators)
	// cosmwasm_2_0: QueryRequest::Grpc
	require.NotZero(t, caps.ReferralParamsBytes)

	// DistributionMsg: the withdraw address changes and the rewards go there
	ownerBefore := app.BankKeeper.GetBalance(ctx, env.owner, appparams.DefaultBondDenom).Amount
	env.mustExec(t, env.probe, dispatch(false,
		wasmvmtypes.CosmosMsg{Distribution: &wasmvmtypes.DistributionMsg{SetWithdrawAddress: &wasmvmtypes.SetWithdrawAddressMsg{Address: env.owner.String()}}},
		wasmvmtypes.CosmosMsg{Distribution: &wasmvmtypes.DistributionMsg{WithdrawDelegatorReward: &wasmvmtypes.WithdrawDelegatorRewardMsg{Validator: val0.String()}}},
	))
	env.query(t, env.probe, capabilities, &caps)
	require.Empty(t, caps.Errors)
	require.Equal(t, env.owner.String(), caps.WithdrawAddress)
	require.True(t, app.BankKeeper.GetBalance(ctx, env.owner, appparams.DefaultBondDenom).Amount.GT(ownerBefore))

	// cosmwasm_1_2: WasmMsg::Instantiate2 at the address the contract computed
	// with instantiate2_address
	salt := []byte("axm-probe salt")
	execCtx := ctx.WithEventManager(sdk.NewEventManager())
	require.NoError(t, env.exec(execCtx, env.probe, map[string]any{"instantiate2": map[string]any{"code_id": env.codeID, "salt": salt}}))
	var predicted string
	for _, event := range execCtx.EventManager().Events() {
		for _, attr := range event.Attributes {
			if event.Type == "wasm" && attr.Key == "predicted" {
				predicted = attr.Value
			}
		}
	}
	child := wasmkeeper.BuildContractAddressPredictable(checksum[:], env.probe, salt, []byte{})
	require.Equal(t, child.String(), predicted)
	require.True(t, app.WasmKeeper.HasContractInfo(ctx, child))

	// cosmwasm_2_0: SubMsg payloads and the typed responses of the messages
	env.mustExec(t, env.probe, dispatch(true,
		wasmvmtypes.CosmosMsg{Bank: &wasmvmtypes.BankMsg{Send: &wasmvmtypes.SendMsg{ToAddress: env.owner.String(), Amount: []wasmvmtypes.Coin{uaxm(1)}}}},
		delegateMsg(val1, 20*axm),
		stargateMsg(t, &referraltypes.MsgBurnPartnerFee{
			FromAddress: env.probe.String(), Amount: sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(axm))),
		}),
		// refused: its reply carries the error
		stargateMsg(t, &banktypes.MsgSend{
			FromAddress: env.probe.String(), ToAddress: env.owner.String(),
			Amount: sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(1))),
		}),
	))
	var replies []struct {
		ID           uint64   `json:"id"`
		Payload      []byte   `json:"payload"`
		Ok           bool     `json:"ok"`
		Error        string   `json:"error"`
		MsgResponses []string `json:"msg_responses"`
	}
	env.query(t, env.probe, map[string]any{"replies": map[string]any{}}, &replies)
	require.Len(t, replies, 4)
	for i, want := range []string{
		"/cosmos.bank.v1beta1.MsgSendResponse",
		"/axiome.staking.v1beta1.MsgDelegateResponse",
		"/axiome.referral.v1beta1.MsgBurnPartnerFeeResponse",
		"",
	} {
		require.Equal(t, uint64(i+1), replies[i].ID)
		require.Equal(t, "payload "+string(rune('1'+i)), string(replies[i].Payload))
		if want == "" {
			require.False(t, replies[i].Ok)
			require.NotEmpty(t, replies[i].Error)
			continue
		}
		require.True(t, replies[i].Ok, replies[i].Error)
		require.Equal(t, []string{want}, replies[i].MsgResponses)
	}

	// cosmwasm_2_1: BLS12-381 and secp256r1 in the host
	var blsChecks struct {
		PairingHolds         bool     `json:"pairing_holds"`
		WrongPairingRefused  bool     `json:"wrong_pairing_refused"`
		HashedG1PairingHolds bool     `json:"hashed_g1_pairing_holds"`
		Errors               []string `json:"errors"`
	}
	env.query(t, env.probe, map[string]any{"bls": map[string]any{}}, &blsChecks)
	require.Empty(t, blsChecks.Errors)
	require.True(t, blsChecks.PairingHolds && blsChecks.WrongPairingRefused && blsChecks.HashedG1PairingHolds, "%+v", blsChecks)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	hash := sha256.Sum256([]byte("signed for axm-probe"))
	r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
	require.NoError(t, err)
	if half := new(big.Int).Rsh(elliptic.P256().Params().N, 1); s.Cmp(half) > 0 {
		s.Sub(elliptic.P256().Params().N, s)
	}
	signature := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	publicKey, err := key.PublicKey.ECDH()
	require.NoError(t, err)
	var p256 struct {
		Verifies bool     `json:"verifies"`
		Recovers bool     `json:"recovers"`
		Errors   []string `json:"errors"`
	}
	secp := func(hash []byte) {
		env.query(t, env.probe, map[string]any{"secp256r1": map[string]any{"hash": hash, "signature": signature, "public_key": publicKey.Bytes()}}, &p256)
	}
	secp(hash[:])
	require.Empty(t, p256.Errors)
	require.True(t, p256.Verifies && p256.Recovers, "%+v", p256)
	other := sha256.Sum256([]byte("something else"))
	secp(other[:])
	require.False(t, p256.Verifies || p256.Recovers, "%+v", p256)

	// cosmwasm_2_2: the migration is told the migrate version of the old code,
	// which the chain reads from a custom section at the end of the code, and
	// is not called when the new code has the same one
	type migration struct {
		Sender            string  `json:"sender"`
		OldMigrateVersion *uint64 `json:"old_migrate_version"`
	}
	var migrated *migration
	migrationQuery := map[string]any{"migration": map[string]any{}}
	env.query(t, env.probe, migrationQuery, &migrated)
	require.Nil(t, migrated)
	require.True(t, bytes.HasSuffix(env.code, []byte("cw_migrate_version2")))
	codeV3 := append(bytes.Clone(env.code[:len(env.code)-1]), '3')
	v3, _, err := env.contracts.Create(ctx, env.owner, codeV3, nil)
	require.NoError(t, err)
	_, err = env.contracts.Migrate(ctx, env.probe, env.owner, v3, []byte("{}"))
	require.NoError(t, err)
	env.query(t, env.probe, migrationQuery, &migrated)
	two, three := uint64(2), uint64(3)
	require.Equal(t, &migration{Sender: env.owner.String(), OldMigrateVersion: &two}, migrated)
	// back to the code of version 2, by another admin
	require.NoError(t, env.contracts.UpdateContractAdmin(ctx, env.probe, env.owner, env.referrer))
	_, err = env.contracts.Migrate(ctx, env.probe, env.referrer, env.codeID, []byte("{}"))
	require.NoError(t, err)
	env.query(t, env.probe, migrationQuery, &migrated)
	require.Equal(t, &migration{Sender: env.referrer.String(), OldMigrateVersion: &three}, migrated)
	// the same code stored again has the same migrate version: migrate is not called
	again, _, err := env.contracts.Create(ctx, env.referrer, env.code, nil)
	require.NoError(t, err)
	_, err = env.contracts.Migrate(ctx, env.probe, env.referrer, again, []byte(`{"not":"read"}`))
	require.NoError(t, err)
	require.Equal(t, again, app.WasmKeeper.GetContractInfo(ctx, env.probe).CodeID)
}
