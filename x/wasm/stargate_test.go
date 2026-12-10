package wasm

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/axiome-pro/axm-node/x/referral"
	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	axmstakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	"github.com/CosmWasm/wasmd/x/wasm/keeper/wasmtesting"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvm "github.com/CosmWasm/wasmvm/v2"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v2/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdktestutil "github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/stretchr/testify/require"
)

func testEncodingConfig() moduletestutil.TestEncodingConfig {
	return moduletestutil.MakeTestEncodingConfig(referral.AppModuleBasic{})
}

func stargateMsgOf(t *testing.T, msg sdk.Msg) *wasmvmtypes.AnyMsg {
	t.Helper()
	anyMsg, err := codectypes.NewAnyWithValue(msg)
	require.NoError(t, err)
	return &wasmvmtypes.AnyMsg{TypeURL: anyMsg.TypeUrl, Value: anyMsg.Value}
}

func requireUnsupported(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, wasmtypes.ErrUnsupportedForContract)
	require.NotErrorIs(t, err, wasmtypes.ErrUnknownMsg)
}

func TestStargateMsgAllowlist(t *testing.T) {
	require.Equal(t, map[string]struct{}{
		"/axiome.referral.v1beta1.MsgRegisterReferral": {},
		"/axiome.referral.v1beta1.MsgBurnPartnerFee":   {},
	}, stargateMsgAllowlist)
}

func TestStargateEncoderAcceptsReferralMsgs(t *testing.T) {
	contract := sdk.AccAddress(bytes.Repeat([]byte{0x5}, 20))
	referrer := sdk.AccAddress(bytes.Repeat([]byte{0x6}, 20))
	encoders := axmMessageEncoders(testEncodingConfig().Codec)

	register := &referraltypes.MsgRegisterReferral{ReferralAddress: contract.String(), ReferrerAddress: referrer.String()}
	got, err := encoders.Any(gasCtx(), contract, stargateMsgOf(t, register))
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, register, got[0])

	burn := &referraltypes.MsgBurnPartnerFee{FromAddress: contract.String(), Amount: sdk.NewCoins(sdk.NewCoin("uaxm", math.NewInt(7)))}
	got, err = encoders.Any(gasCtx(), contract, stargateMsgOf(t, burn))
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, burn, got[0])
}

func TestStargateEncoderRejectsOtherMsgs(t *testing.T) {
	contract := sdk.AccAddress(bytes.Repeat([]byte{0x7}, 20))
	encoders := axmMessageEncoders(testEncodingConfig().Codec)

	for name, msg := range map[string]sdk.Msg{
		"bank send":          &banktypes.MsgSend{FromAddress: contract.String(), ToAddress: contract.String()},
		"staking stake move": &axmstakingtypes.MsgRequestStakeMove{},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := encoders.Any(gasCtx(), contract, stargateMsgOf(t, msg))
			requireUnsupported(t, err)
		})
	}

	// an allowlisted type URL still has to decode
	_, err := encoders.Any(gasCtx(), contract, &wasmvmtypes.AnyMsg{
		TypeURL: "/axiome.referral.v1beta1.MsgRegisterReferral",
		Value:   []byte{0xff, 0xff, 0xff},
	})
	require.ErrorIs(t, err, wasmtypes.ErrInvalidMsg)
}

func TestIBCMsgsAreRejected(t *testing.T) {
	contract := sdk.AccAddress(bytes.Repeat([]byte{0x8}, 20))
	encoders := axmMessageEncoders(testEncodingConfig().Codec)

	for name, msg := range map[string]*wasmvmtypes.IBCMsg{
		"transfer":      {Transfer: &wasmvmtypes.TransferMsg{ChannelID: "channel-0", ToAddress: "axm1to", Amount: wasmvmtypes.NewCoin(1, "uaxm")}},
		"send packet":   {SendPacket: &wasmvmtypes.SendPacketMsg{ChannelID: "channel-0", Data: []byte("{}")}},
		"close channel": {CloseChannel: &wasmvmtypes.CloseChannelMsg{ChannelID: "channel-0"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := encoders.IBC(sdk.Context{}, contract, "", msg)
			requireUnsupported(t, err)
		})
	}
}

func TestIBCQueriesAreRejected(t *testing.T) {
	contract := sdk.AccAddress(bytes.Repeat([]byte{0x8}, 20))

	for name, query := range map[string]*wasmvmtypes.IBCQuery{
		"port id":       {PortID: &wasmvmtypes.PortIDQuery{}},
		"list channels": {ListChannels: &wasmvmtypes.ListChannelsQuery{PortID: "transfer"}},
		"channel":       {Channel: &wasmvmtypes.ChannelQuery{PortID: "transfer", ChannelID: "channel-0"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := rejectIBCQuery(sdk.Context{}, contract, query)
			requireUnsupported(t, err)
		})
	}
}

func TestIBCContractsAreRejectedOnAnalyze(t *testing.T) {
	analyzeErr := errors.New("analyze failed")
	for name, spec := range map[string]struct {
		report  *wasmvmtypes.AnalysisReport
		err     error
		wantErr error
	}{
		"plain contract":   {report: &wasmvmtypes.AnalysisReport{RequiredCapabilities: "staking"}},
		"IBC entry points": {report: &wasmvmtypes.AnalysisReport{HasIBCEntryPoints: true}, wantErr: wasmtypes.ErrUnsupportedForContract},
		"engine error":     {err: analyzeErr, wantErr: analyzeErr},
	} {
		t.Run(name, func(t *testing.T) {
			engine := rejectIBCContracts(&wasmtesting.MockWasmEngine{
				AnalyzeCodeFn: func(wasmvm.Checksum) (*wasmvmtypes.AnalysisReport, error) { return spec.report, spec.err },
			})

			report, err := engine.AnalyzeCode(wasmvm.Checksum{})
			if spec.wantErr != nil {
				require.ErrorIs(t, err, spec.wantErr)
				require.Nil(t, report)
				return
			}
			require.NoError(t, err)
			require.Equal(t, spec.report, report)
		})
	}
}

// existsQueryServer answers referral Exists queries; other methods are unimplemented.
type existsQueryServer struct {
	referraltypes.UnimplementedQueryServer
}

func (existsQueryServer) Exists(_ context.Context, req *referraltypes.ExistsRequest) (*referraltypes.ExistsResponse, error) {
	return &referraltypes.ExistsResponse{Exists: req.AccAddress == "axm1member"}, nil
}

func TestStargateQueryAllowlist(t *testing.T) {
	encCfg := testEncodingConfig()
	router := baseapp.NewGRPCQueryRouter()
	router.SetInterfaceRegistry(encCfg.InterfaceRegistry)
	referraltypes.RegisterQueryServer(router, &existsQueryServer{})

	allowlist := stargateQueryAllowlist()
	require.Len(t, allowlist, 6)
	for path := range allowlist {
		require.NotNil(t, router.Route(path), "no route for %s", path)
	}

	querier := wasmkeeper.AcceptListStargateQuerier(allowlist, router, encCfg.Codec)
	ctx := sdktestutil.DefaultContext(storetypes.NewKVStoreKey("test"), storetypes.NewTransientStoreKey("transient_test"))

	req, err := encCfg.Codec.Marshal(&referraltypes.ExistsRequest{AccAddress: "axm1member"})
	require.NoError(t, err)
	res, err := querier(ctx, &wasmvmtypes.StargateQuery{Path: "/axiome.referral.v1beta1.Query/Exists", Data: req})
	require.NoError(t, err)
	require.JSONEq(t, `{"exists":true}`, string(res))

	_, err = querier(ctx, &wasmvmtypes.StargateQuery{Path: "/cosmos.bank.v1beta1.Query/Balance"})
	require.ErrorAs(t, err, &wasmvmtypes.UnsupportedRequest{})
}

// gasCtx is a context with a gas meter: wasmd charges gas for unpacking an Any.
func gasCtx() sdk.Context {
	return sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
}
