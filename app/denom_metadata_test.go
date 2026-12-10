package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"regexp"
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
	distrtypes "github.com/axiome-pro/axm-node/x/distribution/types"
	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"
	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
)

// migratedDenomMetadata reads the bank metadata scripts/migrate-genesis-axiome-3.py
// writes into the genesis of axiome-3.
func migratedDenomMetadata(t *testing.T) []banktypes.Metadata {
	t.Helper()
	script, err := os.ReadFile("../scripts/migrate-genesis-axiome-3.py")
	require.NoError(t, err)
	block := regexp.MustCompile(`(?s)DENOM_METADATA = json\.loads\("""(.*?)"""\)`).FindSubmatch(script)
	require.NotNil(t, block, "no DENOM_METADATA in the migration script")
	var raw []json.RawMessage
	require.NoError(t, json.Unmarshal(block[1], &raw))
	var metadata []banktypes.Metadata
	for _, entry := range raw {
		var m banktypes.Metadata
		require.NoError(t, codec.NewProtoCodec(codectypes.NewInterfaceRegistry()).UnmarshalJSON(entry, &m))
		metadata = append(metadata, m)
	}
	return metadata
}

// TestGenesisDenomMetadata: the metadata of uaxm and uret that the genesis of
// axiome-3 gets is valid for the bank module, is what the queries return, and
// changes how SIGN_MODE_TEXTUAL shows an amount without breaking it: a
// transaction signed that way passes with the metadata and without it.
func TestGenesisDenomMetadata(t *testing.T) {
	metadata := migratedDenomMetadata(t)
	require.Len(t, metadata, 2)
	for i, want := range [][4]string{{"uaxm", "axm", "Axiome", "AXM"}, {"uret", "ret", "RET", "RET"}} {
		m := metadata[i]
		require.NoError(t, m.Validate())
		require.Equal(t, want, [4]string{m.Base, m.Display, m.Name, m.Symbol})
		require.Equal(t, []*banktypes.DenomUnit{{Denom: m.Base, Aliases: []string{}}, {Denom: m.Display, Exponent: 6, Aliases: []string{}}}, m.DenomUnits)
	}

	signBytes := map[bool][]byte{}
	for _, withMetadata := range []bool{false, true} {
		prevDenom := sdk.DefaultBondDenom
		sdk.DefaultBondDenom = appparams.DefaultBondDenom
		t.Cleanup(func() { sdk.DefaultBondDenom = prevDenom })

		const chainID = "axm-metadata-test"
		app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true,
			sims.AppOptionsMap{flags.FlagHome: t.TempDir()}, baseapp.SetChainID(chainID))
		require.NoError(t, err)
		pk, err := cryptocodec.ToCmtPubKeyInterface(ed25519.GenPrivKey().PubKey())
		require.NoError(t, err)
		valSet := cmttypes.NewValidatorSet([]*cmttypes.Validator{cmttypes.NewValidator(pk, 1)})
		key := secp256k1.GenPrivKey()
		sender, recipient := sdk.AccAddress(key.PubKey().Address()), sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
		funds := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(1000*axm)))
		cdc := app.appCodec
		genesis, err := sims.GenesisStateWithValSet(cdc, app.DefaultGenesis(), valSet,
			[]authtypes.GenesisAccount{authtypes.NewBaseAccount(sender, nil, 0, 0)}, banktypes.Balance{Address: sender.String(), Coins: funds})
		require.NoError(t, err)
		if withMetadata {
			var bankGenesis banktypes.GenesisState
			cdc.MustUnmarshalJSON(genesis[banktypes.ModuleName], &bankGenesis)
			bankGenesis.DenomMetadata = metadata
			require.NoError(t, bankGenesis.Validate())
			genesis[banktypes.ModuleName] = cdc.MustMarshalJSON(&bankGenesis)
		}
		stateBytes, err := json.Marshal(genesis)
		require.NoError(t, err)
		now := time.Now().UTC()
		_, err = app.InitChain(&abci.RequestInitChain{ChainId: chainID, Time: now, ConsensusParams: sims.DefaultConsensusParams, AppStateBytes: stateBytes})
		require.NoError(t, err)
		_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: 1, Time: now})
		require.NoError(t, err)
		_, err = app.Commit()
		require.NoError(t, err)
		ctx := app.NewUncachedContext(false, cmtproto.Header{ChainID: chainID, Height: 1, Time: now})

		// what the bank module answers
		all, err := app.BankKeeper.DenomsMetadata(ctx, &banktypes.QueryDenomsMetadataRequest{})
		require.NoError(t, err)
		_, err = app.BankKeeper.DenomMetadata(ctx, &banktypes.QueryDenomMetadataRequest{Denom: appparams.DefaultBondDenom})
		if withMetadata {
			require.NoError(t, err)
			require.Len(t, all.Metadatas, len(metadata))
			for i := range metadata {
				require.Equal(t, metadata[i].String(), all.Metadatas[i].String())
			}
		} else {
			require.Error(t, err)
			require.Empty(t, all.Metadatas)
		}
		supply := app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom)

		// 2.5 AXM sent with SIGN_MODE_TEXTUAL
		txConfig := app.txConfig
		builder := txConfig.NewTxBuilder()
		amount := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(2_500_000)))
		require.NoError(t, builder.SetMsgs(banktypes.NewMsgSend(sender, recipient, amount)))
		builder.SetGasLimit(200_000)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(20_000))))
		account := app.AccountKeeper.GetAccount(ctx, sender)
		signerData := authsigning.SignerData{
			ChainID: chainID, AccountNumber: account.GetAccountNumber(), Sequence: account.GetSequence(),
			PubKey: key.PubKey(), Address: sender.String(),
		}
		mode := signing.SignMode_SIGN_MODE_TEXTUAL
		require.NoError(t, builder.SetSignatures(signing.SignatureV2{
			PubKey: key.PubKey(), Data: &signing.SingleSignatureData{SignMode: mode}, Sequence: account.GetSequence(),
		}))
		signBytes[withMetadata], err = authsigning.GetSignBytesAdapter(ctx, txConfig.SignModeHandler(), mode, signerData, builder.GetTx())
		require.NoError(t, err)
		signature, err := clienttx.SignWithPrivKey(ctx, mode, signerData, builder, key, txConfig, account.GetSequence())
		require.NoError(t, err)
		require.NoError(t, builder.SetSignatures(signature))
		txBytes, err := txConfig.TxEncoder()(builder.GetTx())
		require.NoError(t, err)
		res, err := app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: 2, Time: now.Add(time.Second), Txs: [][]byte{txBytes}})
		require.NoError(t, err)
		require.Zero(t, res.TxResults[0].Code, res.TxResults[0].Log)
		_, err = app.Commit()
		require.NoError(t, err)
		ctx = app.NewUncachedContext(false, cmtproto.Header{ChainID: chainID, Height: 2})
		require.Equal(t, amount, app.BankKeeper.GetAllBalances(ctx, recipient))
		// the balances, the supply and the amounts of the events stay in uaxm
		require.Equal(t, supply.Denom, app.BankKeeper.GetSupply(ctx, appparams.DefaultBondDenom).Denom)
		for _, event := range res.TxResults[0].Events {
			for _, attr := range event.Attributes {
				if attr.Key == sdk.AttributeKeyAmount {
					require.Contains(t, attr.Value, appparams.DefaultBondDenom)
				}
			}
		}
	}
	// the signer sees the display unit with the metadata, the base unit without
	require.True(t, bytes.Contains(signBytes[true], []byte("2.5 axm")), "%q", signBytes[true])
	require.True(t, bytes.Contains(signBytes[false], []byte("2'500'000 uaxm")), "%q", signBytes[false])
}

// metadataChain is a chain with two validators and two funded accounts, the
// first of them in the referral tree, started with or without the metadata of
// the native tokens. Keys and times are fixed: two chains differ in nothing
// but the metadata.
type metadataChain struct {
	t        *testing.T
	app      *AxmApp
	vals     []sdk.ValAddress
	keys     []*secp256k1.PrivKey
	sequence map[string]uint64
	height   int64
	results  [][]byte // the result of every transaction, encoded
}

const metadataChainID = "axm-metadata-test"

var metadataChainStart = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func startMetadataChain(t *testing.T, withMetadata bool) *metadataChain {
	t.Helper()
	prevDenom := sdk.DefaultBondDenom
	sdk.DefaultBondDenom = appparams.DefaultBondDenom
	t.Cleanup(func() { sdk.DefaultBondDenom = prevDenom })

	c := &metadataChain{t: t, sequence: map[string]uint64{}, height: 1}
	app, err := NewAxmApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true,
		sims.AppOptionsMap{flags.FlagHome: t.TempDir()}, baseapp.SetChainID(metadataChainID))
	require.NoError(t, err)
	c.app = app
	var cmtValidators []*cmttypes.Validator
	for _, secret := range []string{"metadata/val0", "metadata/val1"} {
		pk, err := cryptocodec.ToCmtPubKeyInterface(ed25519.GenPrivKeyFromSecret([]byte(secret)).PubKey())
		require.NoError(t, err)
		cmtValidators = append(cmtValidators, cmttypes.NewValidator(pk, 1))
	}
	valSet := cmttypes.NewValidatorSet(cmtValidators)
	for _, v := range valSet.Validators {
		c.vals = append(c.vals, sdk.ValAddress(v.Address))
	}

	var (
		genAccs  []authtypes.GenesisAccount
		balances []banktypes.Balance
	)
	funds := sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(100_000*axm)))
	for _, secret := range []string{"metadata/first", "metadata/second"} {
		key := secp256k1.GenPrivKeyFromSecret([]byte(secret))
		c.keys = append(c.keys, key)
		addr := sdk.AccAddress(key.PubKey().Address())
		genAccs = append(genAccs, authtypes.NewBaseAccount(addr, nil, 0, 0))
		balances = append(balances, banktypes.Balance{Address: addr.String(), Coins: funds})
	}
	cdc := app.appCodec
	genesis, err := sims.GenesisStateWithValSet(cdc, app.DefaultGenesis(), valSet, genAccs, balances...)
	require.NoError(t, err)
	var referralGenesis referraltypes.GenesisState
	cdc.MustUnmarshalJSON(genesis[referraltypes.ModuleName], &referralGenesis)
	// as on mainnet: the referral fees are paid in uret
	referralGenesis.Params.UretMode = true
	referralGenesis.TopLevelAccounts = append(referralGenesis.TopLevelAccounts,
		&referraltypes.RefInfo{Address: c.addr(0).String(), Status: referraltypes.STATUS_NEW})
	genesis[referraltypes.ModuleName] = cdc.MustMarshalJSON(&referralGenesis)
	if withMetadata {
		var bankGenesis banktypes.GenesisState
		cdc.MustUnmarshalJSON(genesis[banktypes.ModuleName], &bankGenesis)
		bankGenesis.DenomMetadata = migratedDenomMetadata(t)
		require.NoError(t, bankGenesis.Validate())
		genesis[banktypes.ModuleName] = cdc.MustMarshalJSON(&bankGenesis)
	}
	stateBytes, err := json.Marshal(genesis)
	require.NoError(t, err)
	_, err = app.InitChain(&abci.RequestInitChain{
		ChainId: metadataChainID, Time: metadataChainStart, ConsensusParams: sims.DefaultConsensusParams, AppStateBytes: stateBytes,
	})
	require.NoError(t, err)
	_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: 1, Time: metadataChainStart})
	require.NoError(t, err)
	_, err = app.Commit()
	require.NoError(t, err)
	return c
}

func (c *metadataChain) addr(i int) sdk.AccAddress {
	return sdk.AccAddress(c.keys[i].PubKey().Address())
}

func (c *metadataChain) ctx() sdk.Context {
	return c.app.NewUncachedContext(false, cmtproto.Header{ChainID: metadataChainID, Height: c.height, Time: c.blockTime()})
}

func (c *metadataChain) blockTime() time.Time {
	return metadataChainStart.Add(time.Duration(c.height) * 5 * time.Second)
}

// block runs one block of transactions, each one message signed by its sender
// with SIGN_MODE_DIRECT; every transaction has to pass.
func (c *metadataChain) block(txs ...metadataTx) {
	c.t.Helper()
	var encoded [][]byte
	for i, tx := range txs {
		key := c.keys[tx.signer]
		account := c.app.AccountKeeper.GetAccount(c.ctx(), c.addr(tx.signer))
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
	res, err := c.app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: c.height, Time: c.blockTime(), Txs: encoded,
	})
	require.NoError(c.t, err)
	for i, result := range res.TxResults {
		require.Zero(c.t, result.Code, "%T: %s", txs[i].msg, result.Log)
		// The results are compared as they are, the order of the event attributes included: util.EmitEvent,
		// which the referral module uses, sorts them (it used to list them in the order of a Go map).
		bz, err := result.Marshal()
		require.NoError(c.t, err)
		c.results = append(c.results, bz)
	}
	_, err = c.app.Commit()
	require.NoError(c.t, err)
}

type metadataTx struct {
	signer int
	msg    sdk.Msg
}

// stateDifferences lists the keys of every store that two chains do not have in
// common or have with another value.
func stateDifferences(a, b *AxmApp) []string {
	var diffs []string
	for _, key := range a.GetStoreKeys() {
		if _, ok := key.(*storetypes.KVStoreKey); !ok {
			continue
		}
		var other storetypes.StoreKey
		for _, k := range b.GetStoreKeys() {
			if k.Name() == key.Name() {
				other = k
			}
		}
		x := a.CommitMultiStore().GetKVStore(key).Iterator(nil, nil)
		y := b.CommitMultiStore().GetKVStore(other).Iterator(nil, nil)
		for x.Valid() || y.Valid() {
			switch {
			case x.Valid() && y.Valid() && bytes.Equal(x.Key(), y.Key()):
				// the staking module keeps the header of every recent block, and a header
				// has the app hash of the block before it: no two chains share those
				history := key.Name() == stakingtypes.StoreKey && bytes.HasPrefix(x.Key(), stakingtypes.HistoricalInfoKey)
				if !bytes.Equal(x.Value(), y.Value()) && !history {
					diffs = append(diffs, fmt.Sprintf("%s: %q differs", key.Name(), x.Key()))
				}
				x.Next()
				y.Next()
			case !y.Valid() || x.Valid() && bytes.Compare(x.Key(), y.Key()) < 0:
				diffs = append(diffs, fmt.Sprintf("%s: %q only in the first", key.Name(), x.Key()))
				x.Next()
			default:
				diffs = append(diffs, fmt.Sprintf("%s: %q only in the second", key.Name(), y.Key()))
				y.Next()
			}
		}
		x.Close()
		y.Close()
	}
	return diffs
}

// TestDenomMetadataChangesNoTransaction: the same transfers, delegations and
// contract calls on a chain without the metadata and on one with it give the
// same results byte for byte (code, gas used, events, data) and leave the same
// state, but for the two metadata records. The one thing that answers
// differently is a query for the metadata itself.
func TestDenomMetadataChangesNoTransaction(t *testing.T) {
	code, err := os.ReadFile("testdata/axm_probe.wasm.gz")
	require.NoError(t, err)
	uaxmCoins := func(amount int64) sdk.Coins {
		return sdk.NewCoins(sdk.NewCoin(appparams.DefaultBondDenom, math.NewInt(amount)))
	}
	contract := wasmkeeper.BuildContractAddressClassic(1, 1)
	execute := func(msg string) sdk.Msg {
		return &wasmtypes.MsgExecuteContract{Sender: "", Contract: contract.String(), Msg: []byte(msg)}
	}

	var chains []*metadataChain
	for _, withMetadata := range []bool{false, true} {
		c := startMetadataChain(t, withMetadata)
		first, second, val0, val1 := c.addr(0).String(), c.addr(1).String(), c.vals[0].String(), c.vals[1].String()
		delegate := func(delegator string, amount int64) sdk.Msg {
			return &stakingtypes.MsgDelegate{DelegatorAddress: delegator, ValidatorAddress: val0, Amount: uaxmCoins(amount)[0]}
		}
		withSender := func(msg sdk.Msg) sdk.Msg {
			msg.(*wasmtypes.MsgExecuteContract).Sender = first
			return msg
		}

		// transfers, the referral tree, delegations with their fee in uret, the code of a contract
		c.block(
			metadataTx{0, banktypes.NewMsgSend(c.addr(0), c.addr(1), uaxmCoins(2_500_000))},
			metadataTx{0, &banktypes.MsgMultiSend{
				Inputs:  []banktypes.Input{{Address: first, Coins: uaxmCoins(3_000_000)}},
				Outputs: []banktypes.Output{{Address: second, Coins: uaxmCoins(1_000_000)}, {Address: contract.String(), Coins: uaxmCoins(2_000_000)}},
			}},
			metadataTx{1, &referraltypes.MsgRegisterReferral{ReferralAddress: second, ReferrerAddress: first}},
			metadataTx{0, delegate(first, 1_500*axm)},
			metadataTx{1, delegate(second, 100*axm)},
			metadataTx{0, &wasmtypes.MsgStoreCode{Sender: first, WASMByteCode: code}},
		)
		// the referral fee of the second delegation came in uret: it is sent on. A
		// contract is made, joins the tree, stakes and sends coins; a redelegation,
		// an undelegation and the rewards
		uret := c.app.BankKeeper.GetBalance(c.ctx(), c.addr(0), util.ConfigReferralDenom)
		require.True(t, uret.IsPositive())
		c.block(
			metadataTx{0, banktypes.NewMsgSend(c.addr(0), c.addr(1), sdk.NewCoins(uret))},
			metadataTx{0, &wasmtypes.MsgInstantiateContract{Sender: first, Admin: first, CodeID: 1, Label: "probe", Msg: []byte("{}"), Funds: uaxmCoins(2_000 * axm)}},
			metadataTx{0, withSender(execute(fmt.Sprintf(`{"register_referral":{"referrer":%q}}`, first)))},
			metadataTx{0, withSender(execute(fmt.Sprintf(`{"dispatch":{"msgs":[
				{"staking":{"delegate":{"validator":%q,"amount":{"denom":"uaxm","amount":"1200000000"}}}},
				{"bank":{"send":{"to_address":%q,"amount":[{"denom":"uaxm","amount":"1000000"}]}}}],"reply":true}}`, val0, second)))},
			metadataTx{0, &stakingtypes.MsgBeginRedelegate{DelegatorAddress: first, ValidatorSrcAddress: val0, ValidatorDstAddress: val1, Amount: uaxmCoins(100 * axm)[0]}},
			metadataTx{0, &stakingtypes.MsgUndelegate{DelegatorAddress: first, ValidatorAddress: val0, Amount: uaxmCoins(50 * axm)[0]}},
			metadataTx{1, &distrtypes.MsgWithdrawDelegatorReward{DelegatorAddress: second, ValidatorAddress: val0}},
		)
		// the contract works on what the first blocks left
		c.block(
			metadataTx{0, withSender(execute(`{"burn_partner_fee":{"amount":[{"denom":"uaxm","amount":"1000000"}]}}`))},
			metadataTx{0, withSender(execute(fmt.Sprintf(`{"dispatch":{"msgs":[
				{"staking":{"undelegate":{"validator":%q,"amount":{"denom":"uaxm","amount":"200000000"}}}},
				{"distribution":{"withdraw_delegator_reward":{"validator":%q}}}]}}`, val0, val0)))},
			metadataTx{1, delegate(second, 2_000*axm)},
		)
		chains = append(chains, c)
	}

	without, with := chains[0], chains[1]
	require.Len(t, without.results, 16)
	require.Equal(t, without.results, with.results, "the results of the transactions")
	require.Equal(t, []string{`bank: "\x01uaxm" only in the second`, `bank: "\x01uret" only in the second`}, stateDifferences(without.app, with.app))

	// what does differ: the answer to a query for the metadata, here from a contract
	var answers [2]struct {
		DenomMetadata    string   `json:"denom_metadata"`
		AllDenomMetadata uint64   `json:"all_denom_metadata"`
		Supply           string   `json:"supply"`
		Delegations      []string `json:"delegations"`
		Errors           []string `json:"errors"`
	}
	for i, c := range chains {
		res, err := c.app.WasmKeeper.QuerySmart(c.ctx(), contract, []byte(fmt.Sprintf(`{"capabilities":{"validator":%q}}`, c.vals[0].String())))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(res, &answers[i]))
	}
	require.Equal(t, "", answers[0].DenomMetadata)
	require.Len(t, answers[0].Errors, 1)
	require.Contains(t, answers[0].Errors[0], "denom_metadata")
	require.Equal(t, "uaxm axm", answers[1].DenomMetadata)
	require.Equal(t, uint64(2), answers[1].AllDenomMetadata)
	require.Empty(t, answers[1].Errors)
	require.Equal(t, answers[0].Supply, answers[1].Supply)
	require.Equal(t, answers[0].Delegations, answers[1].Delegations)
}
