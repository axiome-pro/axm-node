package app

import (
	"encoding/json"
	"math/rand"
	"os"
	"regexp"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/tmhash"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	appparams "github.com/axiome-pro/axm-node/app/params"
	votetypes "github.com/axiome-pro/axm-node/x/vote/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	ratelimittypes "github.com/cosmos/ibc-apps/modules/rate-limiting/v10/types"
	transfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v10/modules/core/02-client/types"
	connectiontypes "github.com/cosmos/ibc-go/v10/modules/core/03-connection/types"
	channeltypes "github.com/cosmos/ibc-go/v10/modules/core/04-channel/types"
	porttypes "github.com/cosmos/ibc-go/v10/modules/core/05-port/types"
	commitmenttypes "github.com/cosmos/ibc-go/v10/modules/core/23-commitment/types"
	ibcexported "github.com/cosmos/ibc-go/v10/modules/core/exported"
	ibctm "github.com/cosmos/ibc-go/v10/modules/light-clients/07-tendermint"
)

// ratelimitChain is the chain of the metadata tests with open transfer channels
// and a government of one member, the first account. Blocks take their time
// from the test: the limits of x/ratelimit live in windows of hours.
type ratelimitChain struct {
	*metadataChain
	now time.Time
}

// otherChannel is the channel of the other chain on every channel of the tests.
const otherChannel = "channel-77"

func startRatelimitChain(t *testing.T) *ratelimitChain {
	t.Helper()
	c := &ratelimitChain{metadataChain: startMetadataChain(t, true), now: metadataChainStart}
	ctx := c.at()
	c.app.VoteKeeper.SetGovernment(ctx, votetypes.Government{Members: []string{c.addr(0).String()}})

	// A client of another chain, a connection and two transfer channels, as a
	// relayer leaves them after the handshakes. The handshakes need the other
	// chain; the rate limits only need the channels to exist and to send.
	clientState := ibctm.NewClientState("other-1", ibctm.DefaultTrustLevel, 14*24*time.Hour, 21*24*time.Hour, 10*time.Second,
		clienttypes.NewHeight(1, 100), commitmenttypes.GetSDKSpecs(), []string{"upgrade", "upgradedIBCState"})
	consensusState := ibctm.NewConsensusState(c.now, commitmenttypes.NewMerkleRoot([]byte("root")), tmhash.Sum([]byte("validators")))
	clientID, err := c.app.IBCKeeper.ClientKeeper.CreateClient(ctx, ibcexported.Tendermint,
		c.app.appCodec.MustMarshal(clientState), c.app.appCodec.MustMarshal(consensusState))
	require.NoError(t, err)
	c.app.IBCKeeper.ConnectionKeeper.SetConnection(ctx, "connection-0", connectiontypes.NewConnectionEnd(
		connectiontypes.OPEN, clientID,
		connectiontypes.NewCounterparty("07-tendermint-5", "connection-9", commitmenttypes.NewMerklePrefix([]byte("ibc"))),
		connectiontypes.GetCompatibleVersions(), 0))
	for _, channel := range []string{"channel-0", "channel-1"} {
		c.app.IBCKeeper.ChannelKeeper.SetChannel(ctx, transfertypes.PortID, channel, channeltypes.NewChannel(
			channeltypes.OPEN, channeltypes.UNORDERED, channeltypes.NewCounterparty(transfertypes.PortID, otherChannel),
			[]string{"connection-0"}, transfertypes.V1))
		c.app.IBCKeeper.ChannelKeeper.SetNextSequenceSend(ctx, transfertypes.PortID, channel, 1)
	}
	c.run(c.now.Add(time.Second))
	return c
}

// at is a context that writes to the state of the chain, at the last block.
func (c *ratelimitChain) at() sdk.Context {
	return c.app.NewUncachedContext(false, cmtproto.Header{ChainID: metadataChainID, Height: c.height, Time: c.now})
}

// run makes a block at the time now out of the transactions, each one message
// signed by its sender, and returns their results.
func (c *ratelimitChain) run(now time.Time, txs ...metadataTx) []*abci.ExecTxResult {
	c.t.Helper()
	var encoded [][]byte
	for i, tx := range txs {
		key := c.keys[tx.signer]
		account := c.app.AccountKeeper.GetAccount(c.at(), c.addr(tx.signer))
		fee := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(50_000)))
		signed, err := simtestutil.GenSignedMockTx(rand.New(rand.NewSource(int64(c.height)*100+int64(i))), c.app.txConfig, []sdk.Msg{tx.msg},
			fee, 8_000_000, metadataChainID, []uint64{account.GetAccountNumber()}, []uint64{c.sequence[key.PubKey().String()]}, key)
		require.NoError(c.t, err)
		c.sequence[key.PubKey().String()]++
		bz, err := c.app.txConfig.TxEncoder()(signed)
		require.NoError(c.t, err)
		encoded = append(encoded, bz)
	}
	c.height++
	c.now = now
	res, err := c.app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: c.height, Time: now, Txs: encoded})
	require.NoError(c.t, err)
	_, err = c.app.Commit()
	require.NoError(c.t, err)
	return res.TxResults
}

// pass runs one transaction in a block of its own, one second later; it has to pass.
func (c *ratelimitChain) pass(signer int, msg sdk.Msg) {
	c.t.Helper()
	res := c.run(c.now.Add(time.Second), metadataTx{signer, msg})[0]
	require.Zero(c.t, res.Code, "%T: %s", msg, res.Log)
}

// fail is pass for a transaction that has to fail with the code.
func (c *ratelimitChain) fail(signer int, msg sdk.Msg, codespace string, code uint32) {
	c.t.Helper()
	res := c.run(c.now.Add(time.Second), metadataTx{signer, msg})[0]
	require.Equal(c.t, codespace, res.Codespace, "%T: %s", msg, res.Log)
	require.Equal(c.t, code, res.Code, "%T: %s", msg, res.Log)
}

// decide is a proposal of the government with the messages; the government has
// one member, so the messages run in the transaction of the proposal.
func (c *ratelimitChain) decide(name string, msgs ...sdk.Msg) {
	c.t.Helper()
	proposal := &votetypes.MsgPropose{Author: c.addr(0).String(), Name: name}
	for _, msg := range msgs {
		packed, err := codectypes.NewAnyWithValue(msg)
		require.NoError(c.t, err)
		proposal.Messages = append(proposal.Messages, packed)
	}
	c.pass(0, proposal)
	require.Nil(c.t, c.app.VoteKeeper.GetCurrentProposal(c.at()), "the proposal is decided at once")
}

func (c *ratelimitChain) authority() string {
	return authtypes.NewModuleAddress(votetypes.ModuleName).String()
}

func (c *ratelimitChain) limit(denom, channel string) ratelimittypes.RateLimit {
	c.t.Helper()
	limit, found := c.app.RatelimitKeeper.GetRateLimit(c.at(), denom, channel)
	require.True(c.t, found, "no rate limit of %s on %s", denom, channel)
	return limit
}

func (c *ratelimitChain) balance(i int, denom string) math.Int {
	return c.app.BankKeeper.GetBalance(c.at(), c.addr(i), denom).Amount
}

// transfer is the message of an IBC transfer of the account from this chain.
func (c *ratelimitChain) transfer(signer int, channel, denom string, amount math.Int) sdk.Msg {
	return transfertypes.NewMsgTransfer(transfertypes.PortID, channel, sdk.NewCoin(denom, amount),
		c.addr(signer).String(), "other1receiver", clienttypes.NewHeight(1, 100_000), 0, "")
}

func (c *ratelimitChain) transferModule() porttypes.IBCModule {
	c.t.Helper()
	module, found := c.app.IBCKeeper.PortKeeper.Route(transfertypes.ModuleName)
	require.True(c.t, found)
	return module
}

// receive delivers a transfer packet from the other chain, as IBC core does
// after it has verified the proof: the state is kept only if the
// acknowledgement is a success. It tells whether it was.
func (c *ratelimitChain) receive(channel string, sequence uint64, denom string, amount math.Int, receiver int) bool {
	c.t.Helper()
	data := transfertypes.NewFungibleTokenPacketData(denom, amount.String(), "other1sender", c.addr(receiver).String(), "")
	packet := channeltypes.NewPacket(data.GetBytes(), sequence, transfertypes.PortID, otherChannel, transfertypes.PortID, channel,
		clienttypes.NewHeight(1, 100_000), 0)
	ctx, write := c.at().CacheContext()
	ack := c.transferModule().OnRecvPacket(ctx, transfertypes.V1, packet, c.addr(1))
	require.NotNil(c.t, ack)
	if ack.Success() {
		write()
	}
	return ack.Success()
}

// TestRateLimitModuleIsWired: the node has x/ratelimit as the Cosmos Hub wires
// it: its store, its genesis, its begin blocker, the middleware on the route of
// transfer and its messages on the router, signed by x/vote only.
func TestRateLimitModuleIsWired(t *testing.T) {
	c := startRatelimitChain(t)

	require.Contains(t, ibcStoreKeys, ratelimittypes.StoreKey, "the store is added by the upgrade to v2.3.0 too")
	require.NotNil(t, c.app.GetKey(ratelimittypes.StoreKey))
	require.Contains(t, c.app.ModuleManager.OrderBeginBlockers, ratelimittypes.ModuleName)
	require.Contains(t, c.app.ModuleManager.OrderInitGenesis, ratelimittypes.ModuleName)
	require.Contains(t, c.app.ModuleManager.GetVersionMap(), ratelimittypes.ModuleName)

	// the genesis of `axmd init`: no limits, and the hour epoch starts at the
	// hour of the first block
	genesis := c.app.RatelimitKeeper.ExportGenesis(c.at())
	require.NoError(t, genesis.Validate())
	require.Empty(t, genesis.RateLimits)
	require.Empty(t, genesis.BlacklistedDenoms)
	require.Empty(t, genesis.WhitelistedAddressPairs)
	require.Equal(t, metadataChainStart, genesis.HourEpoch.EpochStartTime)
	require.Equal(t, time.Hour, genesis.HourEpoch.Duration)

	// A chain that starts at height 1 in another hour than 00 UTC has an hour
	// epoch with a number at once. Its export has to be a valid genesis from the
	// first block on (see ratelimitModule).
	fresh, _ := c.at().WithBlockHeight(0).WithBlockTime(metadataChainStart.Add(13*time.Hour + 20*time.Minute)).CacheContext()
	c.app.ModuleManager.Modules[ratelimittypes.ModuleName].(module.HasABCIGenesis).InitGenesis(fresh, c.app.appCodec,
		c.app.DefaultGenesis()[ratelimittypes.ModuleName])
	genesis = c.app.RatelimitKeeper.ExportGenesis(fresh)
	require.EqualValues(t, 13, genesis.HourEpoch.EpochNumber)
	require.EqualValues(t, 1, genesis.HourEpoch.EpochStartHeight)
	require.NoError(t, genesis.Validate())

	// every message of the module belongs to the authority, the account of x/vote
	uaxm := appparams.DefaultBondDenom
	for _, msg := range []sdk.Msg{
		&ratelimittypes.MsgAddRateLimit{Authority: c.addr(1).String(), Denom: uaxm, ChannelOrClientId: "channel-0",
			MaxPercentSend: math.NewInt(1), MaxPercentRecv: math.NewInt(1), DurationHours: 24},
		&ratelimittypes.MsgUpdateRateLimit{Authority: c.addr(1).String(), Denom: uaxm, ChannelOrClientId: "channel-0",
			MaxPercentSend: math.NewInt(1), MaxPercentRecv: math.NewInt(1), DurationHours: 24},
		&ratelimittypes.MsgRemoveRateLimit{Authority: c.addr(1).String(), Denom: uaxm, ChannelOrClientId: "channel-0"},
		&ratelimittypes.MsgResetRateLimit{Authority: c.addr(1).String(), Denom: uaxm, ChannelOrClientId: "channel-0"},
	} {
		c.fail(1, msg, "gov", 13) // govtypes.ErrInvalidSigner: the signer is not the authority
	}
	require.Empty(t, c.app.RatelimitKeeper.GetAllRateLimits(c.at()))

	// a limit needs its channel
	proposal := &votetypes.MsgPropose{Author: c.addr(0).String(), Name: "a limit of a channel that does not exist"}
	packed, err := codectypes.NewAnyWithValue(&ratelimittypes.MsgAddRateLimit{Authority: c.authority(), Denom: uaxm,
		ChannelOrClientId: "channel-9", MaxPercentSend: math.NewInt(1), MaxPercentRecv: math.NewInt(1), DurationHours: 24})
	require.NoError(t, err)
	proposal.Messages = append(proposal.Messages, packed)
	c.pass(0, proposal) // x/vote records the failure of the messages, the transaction of the vote passes
	require.Empty(t, c.app.RatelimitKeeper.GetAllRateLimits(c.at()))
}

// TestRateLimitOfTransfers walks through a limit with the numbers the Cosmos
// Hub uses for its channels: 1% of the supply of the native token out and 1% in
// through one channel in 24 hours.
func TestRateLimitOfTransfers(t *testing.T) {
	c := startRatelimitChain(t)
	uaxm := appparams.DefaultBondDenom
	hour := func(n int) time.Time { return metadataChainStart.Add(time.Duration(n)*time.Hour + time.Minute) }

	// The hour epoch moves one hour per block: bring it to 10:00.
	for n := 1; n <= 10; n++ {
		c.run(hour(n))
	}
	require.EqualValues(t, 10, c.app.RatelimitKeeper.GetHourEpoch(c.at()).EpochNumber)

	// Without a limit a transfer of any size passes.
	supply := c.app.BankKeeper.GetSupply(c.at(), uaxm).Amount
	threshold := supply.QuoRaw(100)
	c.pass(1, c.transfer(1, "channel-0", uaxm, threshold.MulRaw(2)))

	// The government limits uaxm on channel-0. The limit counts from its
	// creation, against the supply of that moment.
	c.decide("limit uaxm on channel-0 as the Cosmos Hub does", &ratelimittypes.MsgAddRateLimit{
		Authority: c.authority(), Denom: uaxm, ChannelOrClientId: "channel-0",
		MaxPercentSend: math.NewInt(1), MaxPercentRecv: math.NewInt(1), DurationHours: 24,
	})
	limit := c.limit(uaxm, "channel-0")
	supply = c.app.BankKeeper.GetSupply(c.at(), uaxm).Amount
	threshold = supply.QuoRaw(100)
	require.Equal(t, supply, limit.Flow.ChannelValue)
	require.True(t, limit.Flow.Outflow.IsZero() && limit.Flow.Inflow.IsZero())

	// Exactly 1% of the supply leaves; one uaxm more does not, and the tokens of
	// the refused transfer stay with the sender (the fee is paid).
	c.pass(0, c.transfer(0, "channel-0", uaxm, threshold))
	require.Equal(t, threshold, c.limit(uaxm, "channel-0").Flow.Outflow)
	before := c.balance(0, uaxm)
	c.fail(0, c.transfer(0, "channel-0", uaxm, math.NewInt(1)), ratelimittypes.ModuleName, 4) // ErrQuotaExceeded
	require.Equal(t, before.SubRaw(50_000), c.balance(0, uaxm))
	require.Equal(t, threshold, c.limit(uaxm, "channel-0").Flow.Outflow)
	// the other sender shares the limit of the channel
	c.fail(1, c.transfer(1, "channel-0", uaxm, math.NewInt(1)), ratelimittypes.ModuleName, 4)

	// A channel without a limit is not limited, and neither is another denom.
	c.pass(0, c.transfer(0, "channel-1", uaxm, threshold.MulRaw(2)))
	require.Len(t, c.app.RatelimitKeeper.GetAllRateLimits(c.at()), 1)

	// The limit is on the net flow: what comes back through the channel may leave again.
	back := math.NewInt(1000 * axm)
	returning := transfertypes.PortID + "/" + otherChannel + "/" + uaxm
	require.True(t, c.receive("channel-0", 1, returning, back, 1))
	limit = c.limit(uaxm, "channel-0")
	require.Equal(t, back, limit.Flow.Inflow)
	c.pass(0, c.transfer(0, "channel-0", uaxm, back))
	c.fail(0, c.transfer(0, "channel-0", uaxm, math.NewInt(1)), ratelimittypes.ModuleName, 4)

	// A transfer that timed out is refunded and gives its part of the limit back.
	sequence, found := c.app.IBCKeeper.ChannelKeeper.GetNextSequenceSend(c.at(), transfertypes.PortID, "channel-0")
	require.True(t, found)
	timedOut := channeltypes.NewPacket(
		transfertypes.NewFungibleTokenPacketData(uaxm, back.String(), c.addr(0).String(), "other1receiver", "").GetBytes(),
		sequence-1, transfertypes.PortID, "channel-0", transfertypes.PortID, otherChannel, clienttypes.NewHeight(1, 100_000), 0)
	before = c.balance(0, uaxm)
	require.NoError(t, c.transferModule().OnTimeoutPacket(c.at(), transfertypes.V1, timedOut, c.addr(1)))
	require.Equal(t, before.Add(back), c.balance(0, uaxm))
	require.Equal(t, threshold, c.limit(uaxm, "channel-0").Flow.Outflow)
	c.pass(0, c.transfer(0, "channel-0", uaxm, back))

	// The inflow has its own 1%: more than that of uaxm cannot return in the
	// window. The packet gets an error acknowledgement (the other chain refunds
	// its sender) and nothing changes here.
	limit = c.limit(uaxm, "channel-0")
	room := threshold.Add(limit.Flow.Outflow).Sub(limit.Flow.Inflow)
	before = c.balance(1, uaxm)
	require.False(t, c.receive("channel-0", 2, returning, room.AddRaw(1), 1))
	require.Equal(t, before, c.balance(1, uaxm))
	require.Equal(t, limit.Flow, c.limit(uaxm, "channel-0").Flow)
	require.True(t, c.receive("channel-0", 2, returning, room, 1))
	require.Equal(t, before.Add(room), c.balance(1, uaxm))
	// the room freed by the inflow is used up again, to the last uaxm
	limit = c.limit(uaxm, "channel-0")
	c.pass(0, c.transfer(0, "channel-0", uaxm, threshold.Add(limit.Flow.Inflow).Sub(limit.Flow.Outflow)))
	c.fail(0, c.transfer(0, "channel-0", uaxm, math.NewInt(1)), ratelimittypes.ModuleName, 4)

	// A token of the other chain gets a limit of its own, on its voucher here.
	voucher := transfertypes.NewDenom("uother", transfertypes.NewHop(transfertypes.PortID, "channel-0")).IBCDenom()
	require.True(t, c.receive("channel-0", 3, "uother", math.NewInt(1000), 0))
	require.Equal(t, math.NewInt(1000), c.balance(0, voucher))
	c.decide("limit the token of the other chain", &ratelimittypes.MsgAddRateLimit{
		Authority: c.authority(), Denom: voucher, ChannelOrClientId: "channel-0",
		MaxPercentSend: math.NewInt(10), MaxPercentRecv: math.NewInt(10), DurationHours: 1,
	})
	require.Equal(t, math.NewInt(1000), c.limit(voucher, "channel-0").Flow.ChannelValue)
	require.True(t, c.receive("channel-0", 4, "uother", math.NewInt(100), 0))
	require.False(t, c.receive("channel-0", 5, "uother", math.NewInt(1), 0))
	c.pass(0, c.transfer(0, "channel-0", voucher, math.NewInt(200))) // 100 came in, so the net outflow is 100
	c.fail(0, c.transfer(0, "channel-0", voucher, math.NewInt(1)), ratelimittypes.ModuleName, 4)

	// The government changes a limit (the Cosmos Hub gives 5% to its channel to
	// Osmosis) and removes one; a change starts the count again.
	c.decide("raise the limit of uaxm, drop the limit of the voucher",
		&ratelimittypes.MsgUpdateRateLimit{Authority: c.authority(), Denom: uaxm, ChannelOrClientId: "channel-0",
			MaxPercentSend: math.NewInt(5), MaxPercentRecv: math.NewInt(5), DurationHours: 24},
		&ratelimittypes.MsgRemoveRateLimit{Authority: c.authority(), Denom: voucher, ChannelOrClientId: "channel-0"})
	limit = c.limit(uaxm, "channel-0")
	require.Equal(t, math.NewInt(5), limit.Quota.MaxPercentSend)
	require.True(t, limit.Flow.Outflow.IsZero() && limit.Flow.Inflow.IsZero())
	_, found = c.app.RatelimitKeeper.GetRateLimit(c.at(), voucher, "channel-0")
	require.False(t, found)
	c.pass(0, c.transfer(0, "channel-0", voucher, math.NewInt(500)))
	c.decide("back to 1%", &ratelimittypes.MsgUpdateRateLimit{Authority: c.authority(), Denom: uaxm, ChannelOrClientId: "channel-0",
		MaxPercentSend: math.NewInt(1), MaxPercentRecv: math.NewInt(1), DurationHours: 24})
	threshold = c.limit(uaxm, "channel-0").Flow.ChannelValue.QuoRaw(100)
	c.pass(0, c.transfer(0, "channel-0", uaxm, threshold))
	c.fail(0, c.transfer(0, "channel-0", uaxm, math.NewInt(1)), ratelimittypes.ModuleName, 4)

	// The window of 24 hours ends at midnight UTC, with the hour epoch 24: the
	// begin blocker of the module resets the flow and takes the supply of that
	// moment. Until then the limit holds.
	for n := 11; n <= 23; n++ {
		c.run(hour(n))
	}
	require.EqualValues(t, 23, c.app.RatelimitKeeper.GetHourEpoch(c.at()).EpochNumber)
	require.Equal(t, threshold, c.limit(uaxm, "channel-0").Flow.Outflow)
	c.fail(0, c.transfer(0, "channel-0", uaxm, math.NewInt(1)), ratelimittypes.ModuleName, 4)
	c.run(hour(24))
	limit = c.limit(uaxm, "channel-0")
	require.EqualValues(t, 24, c.app.RatelimitKeeper.GetHourEpoch(c.at()).EpochNumber)
	require.True(t, limit.Flow.Outflow.IsZero() && limit.Flow.Inflow.IsZero())
	require.Equal(t, c.app.BankKeeper.GetSupply(c.at(), uaxm).Amount, limit.Flow.ChannelValue)
	require.True(t, limit.Flow.ChannelValue.LT(supply), "fees were burned since the limit was created")
	c.pass(0, c.transfer(0, "channel-0", uaxm, limit.Flow.ChannelValue.QuoRaw(100)))
	c.fail(0, c.transfer(0, "channel-0", uaxm, math.NewInt(1)), ratelimittypes.ModuleName, 4)

	// The limits and their flows are in the exported genesis.
	genesis := c.app.RatelimitKeeper.ExportGenesis(c.at())
	require.NoError(t, genesis.Validate())
	require.Len(t, genesis.RateLimits, 1)
	require.Equal(t, uaxm, genesis.RateLimits[0].Path.Denom)
	require.Equal(t, "channel-0", genesis.RateLimits[0].Path.ChannelOrClientId)
}

// TestMigrationScriptWritesTheGenesisOfInit: the sections that
// scripts/migrate-genesis-axiome-3.py adds to an export for the modules that are new
// in v2.3.0 are the default genesis of this binary, the one `axmd init` writes.
// A module added to the app without its section would start axiome-3 without
// its InitGenesis.
func TestMigrationScriptWritesTheGenesisOfInit(t *testing.T) {
	script, err := os.ReadFile("../scripts/migrate-genesis-axiome-3.py")
	require.NoError(t, err)
	found := regexp.MustCompile(`(?s)NEW_SECTIONS = json\.loads\("""(.*?)"""\)`).FindSubmatch(script)
	require.NotNil(t, found, "NEW_SECTIONS of the script")
	var sections map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(found[1], &sections))

	c := startRatelimitChain(t)
	defaults := c.app.DefaultGenesis()
	var names []string
	for name := range sections {
		names = append(names, name)
		var want, got any
		require.NoError(t, json.Unmarshal(defaults[name], &want), name)
		require.NoError(t, json.Unmarshal(sections[name], &got), name)
		require.Equal(t, want, got, "the section %s of the script and the default genesis", name)
	}
	require.ElementsMatch(t, ibcStoreKeys, names, "a section for every module the upgrade to v2.3.0 adds")
}

// propose is a proposal of a member of the government; it waits for the votes.
func (c *ratelimitChain) propose(signer int, name string, msgs ...sdk.Msg) {
	c.t.Helper()
	proposal := &votetypes.MsgPropose{Author: c.addr(signer).String(), Name: name}
	for _, msg := range msgs {
		packed, err := codectypes.NewAnyWithValue(msg)
		require.NoError(c.t, err)
		proposal.Messages = append(proposal.Messages, packed)
	}
	c.pass(signer, proposal)
	require.NotNil(c.t, c.app.VoteKeeper.GetCurrentProposal(c.at()), "the proposal waits for the other member")
}

func (c *ratelimitChain) vote(signer int, agree bool) {
	c.t.Helper()
	c.pass(signer, &votetypes.MsgVote{Voter: c.addr(signer).String(), Agree: agree})
}

// TestGovernmentVotesOnRateLimits: a government of several members, as on
// mainnet, sets, changes and removes a rate limit by voting. A limit changes
// only when every member has voted and two thirds agree: a proposal that waits
// for a vote, one that is voted down and one whose time runs out change nothing.
func TestGovernmentVotesOnRateLimits(t *testing.T) {
	c := startRatelimitChain(t)
	uaxm := appparams.DefaultBondDenom
	c.app.VoteKeeper.SetGovernment(c.at(), votetypes.Government{Members: []string{c.addr(0).String(), c.addr(1).String()}})
	c.run(c.now.Add(time.Second))
	quota := func(send, recv int64, hours uint64) ratelimittypes.Quota {
		return ratelimittypes.Quota{MaxPercentSend: math.NewInt(send), MaxPercentRecv: math.NewInt(recv), DurationHours: hours}
	}
	exists := func() bool {
		_, found := c.app.RatelimitKeeper.GetRateLimit(c.at(), uaxm, "channel-0")
		return found
	}

	// set: the limit appears with the last vote, not with the proposal
	c.propose(0, "limit uaxm on channel-0", &ratelimittypes.MsgAddRateLimit{Authority: c.authority(), Denom: uaxm,
		ChannelOrClientId: "channel-0", MaxPercentSend: math.NewInt(1), MaxPercentRecv: math.NewInt(1), DurationHours: 24})
	require.False(t, exists(), "one vote of two")
	c.vote(1, true)
	require.Nil(t, c.app.VoteKeeper.GetCurrentProposal(c.at()))
	require.Equal(t, quota(1, 1, 24), *c.limit(uaxm, "channel-0").Quota)

	// the limit works, and its flow is what the next proposals may or may not reset
	sent := math.NewInt(1000 * axm)
	c.pass(0, c.transfer(0, "channel-0", uaxm, sent))
	require.Equal(t, sent, c.limit(uaxm, "channel-0").Flow.Outflow)

	// change, voted down: nothing changes
	raise := &ratelimittypes.MsgUpdateRateLimit{Authority: c.authority(), Denom: uaxm, ChannelOrClientId: "channel-0",
		MaxPercentSend: math.NewInt(5), MaxPercentRecv: math.NewInt(3), DurationHours: 12}
	c.propose(1, "raise the limit", raise)
	c.vote(0, false)
	require.Nil(t, c.app.VoteKeeper.GetCurrentProposal(c.at()))
	require.Equal(t, quota(1, 1, 24), *c.limit(uaxm, "channel-0").Quota)
	require.Equal(t, sent, c.limit(uaxm, "channel-0").Flow.Outflow)

	// change, a vote missing until the end of the vote period: nothing changes
	c.propose(1, "raise the limit again", raise)
	period := time.Duration(c.app.VoteKeeper.GetParams(c.at()).VotePeriod) * time.Minute
	c.run(c.now.Add(period + time.Minute))
	require.Nil(t, c.app.VoteKeeper.GetCurrentProposal(c.at()), "the proposal ends with its vote period")
	require.Equal(t, quota(1, 1, 24), *c.limit(uaxm, "channel-0").Quota)
	c.fail(0, &votetypes.MsgVote{Voter: c.addr(0).String(), Agree: true}, votetypes.ModuleName, votetypes.ErrNoActiveProposals.ABCICode())

	// change, both agree: the quota is the new one and the count starts again
	c.propose(1, "raise the limit, agreed", raise)
	require.Equal(t, quota(1, 1, 24), *c.limit(uaxm, "channel-0").Quota)
	c.vote(0, true)
	limit := c.limit(uaxm, "channel-0")
	require.Equal(t, quota(5, 3, 12), *limit.Quota)
	require.True(t, limit.Flow.Outflow.IsZero())
	// 1% and one uaxm more: refused before the change, within 5% now
	c.pass(0, c.transfer(0, "channel-0", uaxm, limit.Flow.ChannelValue.QuoRaw(100).AddRaw(1)))

	// reset by vote: the flow is zero again, the quota stays
	c.propose(0, "reset the flow", &ratelimittypes.MsgResetRateLimit{Authority: c.authority(), Denom: uaxm, ChannelOrClientId: "channel-0"})
	require.False(t, c.limit(uaxm, "channel-0").Flow.Outflow.IsZero())
	c.vote(1, true)
	limit = c.limit(uaxm, "channel-0")
	require.True(t, limit.Flow.Outflow.IsZero())
	require.Equal(t, quota(5, 3, 12), *limit.Quota)

	// remove by vote: the channel is not limited any more
	c.propose(0, "remove the limit", &ratelimittypes.MsgRemoveRateLimit{Authority: c.authority(), Denom: uaxm, ChannelOrClientId: "channel-0"})
	require.True(t, exists())
	c.vote(1, true)
	require.False(t, exists())
	c.pass(0, c.transfer(0, "channel-0", uaxm, limit.Flow.ChannelValue.QuoRaw(10)))

	// every decision is in the history of x/vote
	history := c.app.VoteKeeper.GetHistory(c.at(), 100, 1)
	require.Len(t, history, 6)
}
