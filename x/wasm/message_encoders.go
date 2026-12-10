package wasm

import (
	"encoding/json"

	axmdisttypes "github.com/axiome-pro/axm-node/x/distribution/types"
	axmstakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	errorsmod "cosmossdk.io/errors"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v2/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// axmMessageEncoders overrides the staking and distribution messages so
// CosmWasm routes them into this chain's axiome protobuf types, limits Stargate
// messages to an allowlist and rejects IBC messages.
func axmMessageEncoders(unpacker codectypes.AnyUnpacker) *wasmkeeper.MessageEncoders {
	return &wasmkeeper.MessageEncoders{
		Distribution: encodeAxmDistributionMsg,
		Staking:      encodeAxmStakingMsg,
		Custom:       unsupportedCustomMsg,
		Any:          encodeAllowedStargateMsg(unpacker),
		IBC:          rejectIBCMsg,
	}
}

func unsupportedCustomMsg(_ sdk.AccAddress, _ json.RawMessage) ([]sdk.Msg, error) {
	return nil, unsupportedForContract("custom messages are not supported")
}

func singleSDKMsg(msg sdk.Msg) []sdk.Msg {
	return []sdk.Msg{msg}
}

func unknownVariantError(kind string) error {
	return errorsmod.Wrapf(wasmtypes.ErrUnknownMsg, "unknown variant of %s", kind)
}

func encodeWithSingleCoin(amount wasmvmtypes.Coin, build func(sdk.Coin) sdk.Msg) ([]sdk.Msg, error) {
	coin, err := wasmkeeper.ConvertWasmCoinToSdkCoin(amount)
	if err != nil {
		return nil, err
	}

	return singleSDKMsg(build(coin)), nil
}

// unsupportedForContract rejects a message with ErrUnsupportedForContract.
// It must not wrap ErrUnknownMsg: that error makes the wasmd handler chain try
// the next handler instead of returning the reason to the contract.
func unsupportedForContract(reason string) error {
	return errorsmod.Wrap(wasmtypes.ErrUnsupportedForContract, reason)
}

func encodeAxmDistributionMsg(sender sdk.AccAddress, msg *wasmvmtypes.DistributionMsg) ([]sdk.Msg, error) {
	switch {
	case msg.SetWithdrawAddress != nil:
		return singleSDKMsg(&axmdisttypes.MsgSetWithdrawAddress{
			DelegatorAddress: sender.String(),
			WithdrawAddress:  msg.SetWithdrawAddress.Address,
		}), nil

	case msg.WithdrawDelegatorReward != nil:
		return singleSDKMsg(&axmdisttypes.MsgWithdrawDelegatorReward{
			DelegatorAddress: sender.String(),
			ValidatorAddress: msg.WithdrawDelegatorReward.Validator,
		}), nil

	case msg.FundCommunityPool != nil:
		// the community pool is not used on this chain
		return nil, unsupportedForContract("DistributionMsg::FundCommunityPool is not supported")

	default:
		return nil, unknownVariantError("Distribution")
	}
}

func encodeAxmStakingMsg(sender sdk.AccAddress, msg *wasmvmtypes.StakingMsg) ([]sdk.Msg, error) {
	senderAddress := sender.String()

	switch {
	case msg.Delegate != nil:
		return encodeWithSingleCoin(msg.Delegate.Amount, func(coin sdk.Coin) sdk.Msg {
			return &axmstakingtypes.MsgDelegate{
				DelegatorAddress: senderAddress,
				ValidatorAddress: msg.Delegate.Validator,
				Amount:           coin,
			}
		})

	case msg.Redelegate != nil:
		return encodeWithSingleCoin(msg.Redelegate.Amount, func(coin sdk.Coin) sdk.Msg {
			return &axmstakingtypes.MsgBeginRedelegate{
				DelegatorAddress:    senderAddress,
				ValidatorSrcAddress: msg.Redelegate.SrcValidator,
				ValidatorDstAddress: msg.Redelegate.DstValidator,
				Amount:              coin,
			}
		})

	case msg.Undelegate != nil:
		return encodeWithSingleCoin(msg.Undelegate.Amount, func(coin sdk.Coin) sdk.Msg {
			return &axmstakingtypes.MsgUndelegate{
				DelegatorAddress: senderAddress,
				ValidatorAddress: msg.Undelegate.Validator,
				Amount:           coin,
			}
		})

	default:
		return nil, unknownVariantError("Staking")
	}
}
