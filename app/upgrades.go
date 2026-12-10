package app

import (
	"context"
	"errors"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	distrkeeper "github.com/axiome-pro/axm-node/x/distribution/keeper"
	"github.com/axiome-pro/axm-node/x/referral"
	"github.com/axiome-pro/axm-node/x/referral/keeper"
	stakingkeeper "github.com/axiome-pro/axm-node/x/staking/keeper"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	consensuskeeper "github.com/cosmos/cosmos-sdk/x/consensus/keeper"

	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	// CosmWasm params
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
)

const UpgradeNameV102 = "v1.0.2"
const UpgradeNameV103 = "v1.0.3"
const UpgradeNameV104 = "v1.0.4"
const UpgradeNamev200 = "v2.0.0"
const UpgradeNameV210 = "v2.1.0"
const UpgradeNameV220 = "v2.2.0"
const UpgradeNameV221 = "v2.2.1"

// UpgradeNameV230 introduces IBC. It adds the ibc, transfer and ratelimit store
// keys, so it needs a store loader in addition to a handler.
const UpgradeNameV230 = "v2.3.0"

func (app *AxmApp) RegisterUpgradeHandlers() {
	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV102,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			err := upgradeToV102(ctx, app.ReferralKeeper)
			if err != nil {
				return nil, err
			}
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV103,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			err := upgradeToV103(ctx, *app.StakingKeeper, app.AccountKeeper)
			if err != nil {
				return nil, err
			}
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	// CosmWasm upgrade handler
	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNamev200,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			// Инициализация начальных параметров модулей, добавляемых в v2.0.0
			// 1) CosmWasm: выставляем параметры по умолчанию (как в генезисе)
			sdkCtx := sdk.UnwrapSDKContext(ctx)
			app.WasmKeeper.SetParams(sdkCtx, wasmtypes.DefaultParams())

			// 2) Authz: модуль не имеет параметров — генезис по умолчанию пустой, действий не требуется
			// 3) Feegrant: модуль не имеет параметров — генезис по умолчанию пустой, действий не требуется

			// Выполнить миграции состояния модулей
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV104,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	// v2.1.0: enable new referral minter capability is handled by app wiring.
	// This handler explicitly initializes referral params.UretMode to false.
	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV210,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			sdkCtx := sdk.UnwrapSDKContext(ctx)

			// Update referral module account permissions: add minter, burner
			macc := app.AccountKeeper.GetModuleAccount(sdkCtx, referraltypes.ReferralAccountName)
			if macc != nil {
				baseAcc := macc.(*authtypes.ModuleAccount)
				baseAcc.Permissions = []string{authtypes.Minter, authtypes.Burner}
				app.AccountKeeper.SetModuleAccount(sdkCtx, baseAcc)
			}

			// set referral params: UretMode = false (explicit initialization)
			params := app.ReferralKeeper.GetParams(sdkCtx)
			params.UretMode = false

			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV220,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			sdkCtx := sdk.UnwrapSDKContext(ctx)
			err := app.ReferralKeeper.UpgradeRecalculateStatuses(sdkCtx)
			if err != nil {
				return nil, err
			}
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV221,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			sdkCtx := sdk.UnwrapSDKContext(ctx)
			err := app.ReferralKeeper.UpgradeDeactivateBelowThreshold(sdkCtx)
			if err != nil {
				return nil, err
			}
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV230,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			if err := fixDistributionRatesV230(ctx, app.DistrKeeper); err != nil {
				return nil, err
			}
			if err := setValidatorCommissionsV230(ctx, app.StakingKeeper); err != nil {
				return nil, err
			}
			moved, err := app.StakingKeeper.MigrateStakeMoveVotingV230(ctx)
			if err != nil {
				return nil, err
			}
			sdk.UnwrapSDKContext(ctx).Logger().Info("Stake move voting flags moved", "count", moved)
			if err := setBlockGasLimitV230(ctx, app.ConsensusParamsKeeper); err != nil {
				return nil, err
			}

			// ibc, transfer and ratelimit are absent from fromVM, so
			// RunMigrations calls their InitGenesis and writes default state:
			// empty client, connection and channel sets, transfer enabled in
			// both directions, no rate limits and the hour epoch of the rate
			// limits at the hour of this block. No migration of existing state
			// is involved.
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)

	app.setIBCStoreLoader()
}

// setIBCStoreLoader mounts the store keys introduced by IBC when the chain
// reaches the upgrade height. Without it the node halts at that height with a
// missing store error, because the keys are registered in the app but have never
// been written to disk.
func (app *AxmApp) setIBCStoreLoader() {
	upgradeInfo, err := app.UpgradeKeeper.ReadUpgradeInfoFromDisk()
	if err != nil {
		panic(err)
	}

	if upgradeInfo.Name != UpgradeNameV230 || app.UpgradeKeeper.IsSkipHeight(upgradeInfo.Height) {
		return
	}

	app.SetStoreLoader(upgradetypes.UpgradeStoreLoader(upgradeInfo.Height, &storetypes.StoreUpgrades{
		Added: ibcStoreKeys,
	}))
}

// fixDistributionRatesV230 stores the burn and validator commission rates the
// chain actually applies.
//
// The "Update validators commission rate to 30%" vote (December 2025) set both
// rates to 300000000000000000 instead of 0.3, and x/distribution has since
// ignored the stored values and hard-coded 0.3 for both. From v2.3.0 the burn
// rate is read from the params again and validators set their own commission,
// which leaves validator_commission_rate deprecated. Both stored values are set
// to 0.3 unconditionally so the params are valid and report the rates that were
// in effect before the upgrade.
func fixDistributionRatesV230(ctx context.Context, k distrkeeper.Keeper) error {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}

	oldBurnRate, oldCommissionRate := params.BurnRate, params.ValidatorCommissionRate
	params.BurnRate = math.LegacyNewDecWithPrec(3, 1)
	params.ValidatorCommissionRate = math.LegacyNewDecWithPrec(3, 1)
	if err := params.ValidateBasic(); err != nil {
		return err
	}
	if err := k.Params.Set(ctx, params); err != nil {
		return err
	}

	k.Logger(ctx).Info("Distribution rates fixed",
		"burn_rate_old", oldBurnRate, "burn_rate", params.BurnRate,
		"validator_commission_rate_old", oldCommissionRate, "validator_commission_rate", params.ValidatorCommissionRate,
	)
	return nil
}

// Commission of every existing validator after v2.3.0: the 30% all validators
// charged so far, a 70% ceiling and at most one percentage point of increase per
// day. New validators must charge at least 5%.
var (
	v230CommissionRate          = math.LegacyNewDecWithPrec(30, 2)
	v230CommissionMaxRate       = math.LegacyNewDecWithPrec(70, 2)
	v230CommissionMaxChangeRate = math.LegacyNewDecWithPrec(1, 2)
	v230MinCommissionRate       = math.LegacyNewDecWithPrec(5, 2)
)

// setValidatorCommissionsV230 lets validators set their own commission on fee
// rewards. Every validator, whatever its status, starts at the rate that applied
// to all of them before, so fee distribution in the upgrade block is unchanged;
// the update time is the upgrade block, so the first change is possible a day
// later. The emission share stays the chain-wide validator_emission_rate.
func setValidatorCommissionsV230(ctx context.Context, k *stakingkeeper.Keeper) error {
	params, err := k.GetParams(ctx)
	if err != nil {
		return err
	}
	params.MinCommissionRate = v230MinCommissionRate
	if err := params.Validate(); err != nil {
		return err
	}
	if err := k.SetParams(ctx, params); err != nil {
		return err
	}

	commission := stakingtypes.NewCommissionWithTime(v230CommissionRate, v230CommissionMaxRate,
		v230CommissionMaxChangeRate, sdk.UnwrapSDKContext(ctx).BlockTime())
	if err := commission.Validate(); err != nil {
		return err
	}

	validators, err := k.GetAllValidators(ctx)
	if err != nil {
		return err
	}
	for _, validator := range validators {
		validator.Commission = commission
		if err := k.SetValidator(ctx, validator); err != nil {
			return err
		}
	}

	k.Logger(ctx).Info("Validator commissions set", "validators", len(validators),
		"rate", commission.Rate, "max_rate", commission.MaxRate, "max_change_rate", commission.MaxChangeRate,
		"min_commission_rate", params.MinCommissionRate)
	return nil
}

// V230BlockMaxGas is the block gas limit v2.3.0 sets on a network that has
// none; scripts/migrate-genesis-axiome-3.py sets the same in the genesis of axiome-3.
//
// It is the limit of the Cosmos Hub (cosmoshub-4, December 2026). The heaviest
// transactions of mainnet axiome-1 want up to 20.5M gas (batches of a reward
// distribution contract) and use up to 14.6M. Transactions that want more than
// the limit are rejected in CheckTx.
const V230BlockMaxGas = 75_000_000

// setBlockGasLimitV230 sets the block gas limit if the network has none, and
// keeps the one it has: a limit voted before the upgrade stays. CometBFT applies
// it from the next block.
func setBlockGasLimitV230(ctx context.Context, k consensuskeeper.Keeper) error {
	params, err := k.ParamsStore.Get(ctx)
	if err != nil {
		return err
	}
	if params.Block == nil {
		return errors.New("consensus params have no block params")
	}
	logger := sdk.UnwrapSDKContext(ctx).Logger()
	if params.Block.MaxGas > 0 {
		logger.Info("Block gas limit kept", "max_gas", params.Block.MaxGas)
		return nil
	}
	// a positive limit is always valid (CometBFT requires at least -1); the other
	// params are written back as they are
	old := params.Block.MaxGas
	params.Block.MaxGas = V230BlockMaxGas
	if err := k.ParamsStore.Set(ctx, params); err != nil {
		return err
	}
	logger.Info("Block gas limit set", "max_gas_old", old, "max_gas", params.Block.MaxGas)
	return nil
}

func upgradeToV102(ctx context.Context, k referral.Keeper) error {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	logger := k.Logger(sdkCtx)
	logger.Info("Starting account teams aggregation refresh ...")
	k.Iterate(sdkCtx, func(acc string, info *referraltypes.Info) (changed, checkForStatusUpdate bool) {
		oldACtiveCount := info.ActiveCount
		info.ActiveCount = &referraltypes.ActiveAggregations{}
		// Save 3x0 and 3x3 status aggregations, because it's not error on it
		info.ActiveCount.FirstLine = oldACtiveCount.FirstLine
		info.ActiveCount.FirstLineBy3 = oldACtiveCount.FirstLineBy3

		// Find all active children and recalculates it's team sizes
		children, err := k.GetChildren(sdkCtx, acc)
		if err != nil {
			panic(err)
		}
		for _, rAddr := range children {
			rInfo, err := k.Get(sdkCtx, rAddr)
			if err != nil {
				logger.Error("Account %s not found", rAddr)
				panic(err)
			}

			// If account is active, it impacts team aggregations
			if rInfo.Active {
				keeper.ChangeTeamActive(info.ActiveCount, rInfo.GetActiveRefsCountFromLevelToLevel(1, 13), 1)
			}
		}

		if !oldACtiveCount.Eqals(*info.ActiveCount) {
			logger.Info("Status aggregations updated", "acc", acc, "old", oldACtiveCount, "new", info.ActiveCount)
			return true, true
		}

		return false, false
	})
	logger.Info("... done")
	return nil
}

// warn: this upgrade complete all pending redelegations
func upgradeToV103(ctx context.Context, k stakingkeeper.Keeper, accountKeeper authkeeper.AccountKeeper) error {
	logger := k.Logger(ctx)
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	logger.Info("Starting redelegation queue cleaning ...")
	unbondingTime, err := k.UnbondingTime(ctx)
	if err != nil {
		panic(err)
	}

	// Remove all mature redelegations from the red queue.
	matureRedelegations, err := k.DequeueAllMatureRedelegationQueue(ctx, sdkCtx.BlockTime().Add(unbondingTime))
	if err != nil {
		panic(err)
	}

	for _, dvvTriplet := range matureRedelegations {
		addressCodec := k.ValidatorAddressCodec()
		valSrcAddr, err := addressCodec.StringToBytes(dvvTriplet.ValidatorSrcAddress)
		if err != nil {
			panic(err)
		}
		valDstAddr, err := addressCodec.StringToBytes(dvvTriplet.ValidatorDstAddress)
		if err != nil {
			panic(err)
		}
		delegatorAddress, err := accountKeeper.AddressCodec().StringToBytes(dvvTriplet.DelegatorAddress)
		if err != nil {
			panic(err)
		}

		red, err := k.GetRedelegation(ctx, delegatorAddress, valSrcAddr, valDstAddr)
		if err != nil {
			continue
		}

		// Fix completion time for all entries
		for i := 0; i < len(red.Entries); i++ {
			red.Entries[i].CompletionTime = sdkCtx.BlockTime()
		}

		// Save redelegation entries
		err = k.SetRedelegation(ctx, red)

		if err != nil {
			panic(err)
		}

		balances, err := k.CompleteRedelegation(
			ctx,
			delegatorAddress,
			valSrcAddr,
			valDstAddr,
		)

		logger.Info("... processing ", "del", dvvTriplet.DelegatorAddress, "err", err)

		if err != nil {
			continue
		}

		sdkCtx.EventManager().EmitEvent(
			sdk.NewEvent(
				stakingtypes.EventTypeCompleteRedelegation,
				sdk.NewAttribute(sdk.AttributeKeyAmount, balances.String()),
				sdk.NewAttribute(stakingtypes.AttributeKeyDelegator, dvvTriplet.DelegatorAddress),
				sdk.NewAttribute(stakingtypes.AttributeKeySrcValidator, dvvTriplet.ValidatorSrcAddress),
				sdk.NewAttribute(stakingtypes.AttributeKeyDstValidator, dvvTriplet.ValidatorDstAddress),
			),
		)
	}

	logger.Info("... done")
	return nil
}
