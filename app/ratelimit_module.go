package app

import (
	"encoding/json"

	abci "github.com/cometbft/cometbft/abci/types"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	ratelimit "github.com/cosmos/ibc-apps/modules/rate-limiting/v10"
	ratelimitkeeper "github.com/cosmos/ibc-apps/modules/rate-limiting/v10/keeper"
)

// ratelimitModule is x/ratelimit of ibc-apps with one correction to its
// InitGenesis.
//
// The module starts its hour epoch at the height of the context, and the
// context of InitChain of a chain that starts at height 1 has height 0. Until
// the next hour begins, such a chain exports an hour epoch with a number and no
// start height, which the genesis validation of the module itself rejects ("if
// hour epoch number is non-empty, epoch height must be initialized"): the export
// cannot start a network. The first block of that chain is block 1, so that is
// the start height. Nothing reads the start height but that validation.
type ratelimitModule struct {
	ratelimit.AppModule
	keeper ratelimitkeeper.Keeper
}

func newRatelimitModule(cdc codec.Codec, keeper ratelimitkeeper.Keeper) ratelimitModule {
	return ratelimitModule{AppModule: ratelimit.NewAppModule(cdc, keeper), keeper: keeper}
}

func (m ratelimitModule) InitGenesis(ctx sdk.Context, cdc codec.JSONCodec, gs json.RawMessage) []abci.ValidatorUpdate {
	updates := m.AppModule.InitGenesis(ctx, cdc, gs)
	if epoch := m.keeper.GetHourEpoch(ctx); epoch.EpochStartHeight == 0 {
		epoch.EpochStartHeight = 1
		m.keeper.SetHourEpoch(ctx, epoch)
	}
	return updates
}
