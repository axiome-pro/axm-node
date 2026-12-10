package wasm

import (
	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v2/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
)

// stargateMsgAllowlist lists the messages contracts may send as
// CosmosMsg::Stargate (CosmosMsg::Any since CosmWasm 2.0, wasmvm reads both):
// joining the referral tree and burning partner fees.
// wasmd additionally requires every signer of the message to be the contract,
// so a contract can only register or burn for itself.
var stargateMsgAllowlist = map[string]struct{}{
	sdk.MsgTypeURL(&referraltypes.MsgRegisterReferral{}): {},
	sdk.MsgTypeURL(&referraltypes.MsgBurnPartnerFee{}):   {},
}

// encodeAllowedStargateMsg decodes allowlisted Stargate messages with the
// default wasmd encoder and rejects everything else.
func encodeAllowedStargateMsg(unpacker codectypes.AnyUnpacker) func(sdk.Context, sdk.AccAddress, *wasmvmtypes.AnyMsg) ([]sdk.Msg, error) {
	encode := wasmkeeper.EncodeAnyMsg(unpacker)
	return func(ctx sdk.Context, sender sdk.AccAddress, msg *wasmvmtypes.AnyMsg) ([]sdk.Msg, error) {
		if _, ok := stargateMsgAllowlist[msg.TypeURL]; !ok {
			return nil, unsupportedForContract("Stargate message " + msg.TypeURL + " is not allowed")
		}
		return encode(ctx, sender, msg)
	}
}

// stargateQueryAllowlist lists the queries contracts may run as
// QueryRequest::Stargate and, since CosmWasm 2.0, QueryRequest::Grpc: every
// referral query. They read state deterministically and are paid for with the
// contract's gas. wasmd hands a Stargate response to the contract as JSON, a
// Grpc response as protobuf.
func stargateQueryAllowlist() wasmkeeper.AcceptedQueries {
	return wasmkeeper.AcceptedQueries{
		"/axiome.referral.v1beta1.Query/Get":         func() proto.Message { return &referraltypes.GetResponse{} },
		"/axiome.referral.v1beta1.Query/Coins":       func() proto.Message { return &referraltypes.CoinsResponse{} },
		"/axiome.referral.v1beta1.Query/CheckStatus": func() proto.Message { return &referraltypes.CheckStatusResponse{} },
		"/axiome.referral.v1beta1.Query/Params":      func() proto.Message { return &referraltypes.ParamsResponse{} },
		"/axiome.referral.v1beta1.Query/Children":    func() proto.Message { return &referraltypes.ChildrenResponse{} },
		"/axiome.referral.v1beta1.Query/Exists":      func() proto.Message { return &referraltypes.ExistsResponse{} },
	}
}
