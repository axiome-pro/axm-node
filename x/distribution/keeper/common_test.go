package keeper_test

import (
	"github.com/axiome-pro/axm-node/x/distribution/types"
	"cosmossdk.io/math"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	protocolpooltypes "github.com/cosmos/cosmos-sdk/x/protocolpool/types"
)

var (
	PKS = simtestutil.CreateTestPubKeys(5)

	valConsPk0 = PKS[0]
	valConsPk1 = PKS[1]
	valConsPk2 = PKS[2]

	valConsAddr0 = sdk.ConsAddress(valConsPk0.Address())
	valConsAddr1 = sdk.ConsAddress(valConsPk1.Address())
	valConsAddr2 = sdk.ConsAddress(valConsPk2.Address())

	distrAcc        = authtypes.NewEmptyModuleAccount(types.ModuleName)
	protocolPoolAcc = authtypes.NewEmptyModuleAccount(protocolpooltypes.ProtocolPoolEscrowAccount)
	feeCollectorAcc = authtypes.NewEmptyModuleAccount("fee_collector")

	// commissionRate is the commission of the test validators: the rate every
	// validator had before validators could set their own
	commissionRate = math.LegacyNewDecWithPrec(3, 1)
)
