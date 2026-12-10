// Signs transactions the way wallets do, with CosmJS, and broadcasts them to a node: SIGN_MODE_DIRECT and
// SIGN_MODE_LEGACY_AMINO_JSON for transfers, contract messages, wasm authz grants and the messages of the Axiome
// modules. The amino converters below are what a wallet has to use for this chain.
//
//   NODE_PATH=<node_modules with @cosmjs/stargate 0.32 and cosmjs-types> node sign.cjs <config.json>
//
// config: {rpc, mnemonics: [amino, direct], addresses: [amino, direct], validator, validator2, codeId, referrer}
// Prints one JSON line per case and exits with 1 if a case did not end as expected.
"use strict";

const fs = require("fs");
const { Secp256k1HdWallet } = require("@cosmjs/amino");
const { DirectSecp256k1HdWallet, Registry } = require("@cosmjs/proto-signing");
const { SigningStargateClient, AminoTypes, defaultRegistryTypes, createDefaultAminoConverters } = require("@cosmjs/stargate");
const { stringToPath } = require("@cosmjs/crypto");
const { toUtf8, fromUtf8 } = require("@cosmjs/encoding");
const { BinaryWriter, BinaryReader } = require("cosmjs-types/binary");
const { Coin } = require("cosmjs-types/cosmos/base/v1beta1/coin");
const staking = require("cosmjs-types/cosmos/staking/v1beta1/tx");
const distribution = require("cosmjs-types/cosmos/distribution/v1beta1/tx");
const { MsgGrant } = require("cosmjs-types/cosmos/authz/v1beta1/tx");
const wasm = require("cosmjs-types/cosmwasm/wasm/v1/tx");
const wasmAuthz = require("cosmjs-types/cosmwasm/wasm/v1/authz");
const { Timestamp } = require("cosmjs-types/google/protobuf/timestamp");

const HD_PATH = "m/44'/546'/0'/0/0"; // the coin type of axmd
const PREFIX = "axm";
const FEE = { amount: [{ denom: "uaxm", amount: "100000" }], gas: "1000000" };

// ---------- protobuf of the Axiome messages that cosmjs-types does not have

// fields: [number, name in the object, "string" | "bool" | "coins"]
function messageType(fields) {
  return {
    encode(message, writer = BinaryWriter.create()) {
      for (const [number, name, kind] of fields) {
        const value = message[name];
        if (kind === "string" && value) writer.uint32((number << 3) | 2).string(value);
        if (kind === "bool" && value) writer.uint32(number << 3).bool(value);
        if (kind === "coins") for (const coin of value || []) Coin.encode(coin, writer.uint32((number << 3) | 2).fork()).ldelim();
      }
      return writer;
    },
    decode(input) {
      const reader = input instanceof BinaryReader ? input : new BinaryReader(input);
      const message = this.fromPartial({});
      while (reader.pos < reader.len) {
        const tag = reader.uint32();
        const field = fields.find(([number]) => number === tag >>> 3);
        if (!field) reader.skipType(tag & 7);
        else if (field[2] === "string") message[field[1]] = reader.string();
        else if (field[2] === "bool") message[field[1]] = reader.bool();
        else message[field[1]].push(Coin.decode(reader, reader.uint32()));
      }
      return message;
    },
    fromPartial(object) {
      const message = {};
      for (const [, name, kind] of fields) {
        message[name] = kind === "coins" ? (object[name] || []).map((c) => Coin.fromPartial(c)) : object[name] ?? (kind === "bool" ? false : "");
      }
      return message;
    },
  };
}

const MsgRegisterReferral = messageType([[1, "referralAddress", "string"], [2, "referrerAddress", "string"]]);
const MsgBurnPartnerFee = messageType([[1, "fromAddress", "string"], [3, "amount", "coins"]]);
const MsgVote = messageType([[1, "voter", "string"], [2, "agree", "bool"]]);
const MsgRequestStakeMove = messageType([[1, "delegatorAddress", "string"], [2, "validatorAddress", "string"], [3, "dstDelegatorAddress", "string"]]);

// The staking and distribution modules of this chain are forks: the messages have the fields and the amino names
// of the Cosmos SDK ones under the type URLs /axiome.staking.v1beta1.* and /axiome.distribution.v1beta1.*
const registry = new Registry([
  ...defaultRegistryTypes,
  ["/axiome.staking.v1beta1.MsgDelegate", staking.MsgDelegate],
  ["/axiome.staking.v1beta1.MsgUndelegate", staking.MsgUndelegate],
  ["/axiome.staking.v1beta1.MsgBeginRedelegate", staking.MsgBeginRedelegate],
  ["/axiome.staking.v1beta1.MsgRequestStakeMove", MsgRequestStakeMove],
  ["/axiome.distribution.v1beta1.MsgWithdrawDelegatorReward", distribution.MsgWithdrawDelegatorReward],
  ["/axiome.distribution.v1beta1.MsgSetWithdrawAddress", distribution.MsgSetWithdrawAddress],
  ["/axiome.referral.v1beta1.MsgRegisterReferral", MsgRegisterReferral],
  ["/axiome.referral.v1beta1.MsgBurnPartnerFee", MsgBurnPartnerFee],
  ["/axiome.vote.v1beta1.MsgVote", MsgVote],
  ["/cosmwasm.wasm.v1.MsgExecuteContract", wasm.MsgExecuteContract],
  ["/cosmwasm.wasm.v1.MsgInstantiateContract", wasm.MsgInstantiateContract],
]);

const coin = (amount) => ({ denom: "uaxm", amount: String(amount) });
const any = (typeUrl, type, value) => ({ typeUrl, value: type.encode(type.fromPartial(value)).finish() });

// ---------- amino JSON

// renamed(aminoType, {protoField: "amino_field"}): a message whose amino JSON only renames the fields
function renamed(aminoType, names) {
  return {
    aminoType,
    toAmino: (msg) => Object.fromEntries(Object.entries(names).map(([field, name]) => [name, msg[field]])),
    fromAmino: (json) => Object.fromEntries(Object.entries(names).map(([field, name]) => [field, json[name]])),
  };
}

const wasmAminoNames = {
  "/cosmwasm.wasm.v1.MaxFundsLimit": "wasm/MaxFundsLimit",
  "/cosmwasm.wasm.v1.MaxCallsLimit": "wasm/MaxCallsLimit",
  "/cosmwasm.wasm.v1.AcceptedMessageKeysFilter": "wasm/AcceptedMessageKeysFilter",
  "/cosmwasm.wasm.v1.AcceptedMessagesFilter": "wasm/AcceptedMessagesFilter",
  "/cosmwasm.wasm.v1.AllowAllMessagesFilter": "wasm/AllowAllMessagesFilter",
};
function limitOrFilterToAmino(any) {
  const type = wasmAminoNames[any.typeUrl];
  switch (any.typeUrl) {
    case "/cosmwasm.wasm.v1.MaxFundsLimit":
      return { type, value: { amounts: wasmAuthz.MaxFundsLimit.decode(any.value).amounts } };
    case "/cosmwasm.wasm.v1.MaxCallsLimit":
      return { type, value: { remaining: wasmAuthz.MaxCallsLimit.decode(any.value).remaining.toString() } };
    case "/cosmwasm.wasm.v1.AcceptedMessageKeysFilter":
      return { type, value: { keys: wasmAuthz.AcceptedMessageKeysFilter.decode(any.value).keys } };
    case "/cosmwasm.wasm.v1.AcceptedMessagesFilter":
      // each message as inline JSON, like msg of MsgExecuteContract
      return { type, value: { messages: wasmAuthz.AcceptedMessagesFilter.decode(any.value).messages.map((m) => JSON.parse(fromUtf8(m))) } };
    case "/cosmwasm.wasm.v1.AllowAllMessagesFilter":
      return { type, value: {} };
  }
  throw new Error(`no amino JSON for ${any.typeUrl}`);
}

function limitOrFilterFromAmino({ type, value }) {
  const typeUrl = Object.keys(wasmAminoNames).find((url) => wasmAminoNames[url] === type);
  switch (type) {
    case "wasm/MaxFundsLimit":
      return any(typeUrl, wasmAuthz.MaxFundsLimit, { amounts: value.amounts });
    case "wasm/MaxCallsLimit":
      return any(typeUrl, wasmAuthz.MaxCallsLimit, { remaining: BigInt(value.remaining) });
    case "wasm/AcceptedMessageKeysFilter":
      return any(typeUrl, wasmAuthz.AcceptedMessageKeysFilter, { keys: value.keys });
    case "wasm/AcceptedMessagesFilter":
      return any(typeUrl, wasmAuthz.AcceptedMessagesFilter, { messages: value.messages.map((m) => toUtf8(JSON.stringify(m))) });
    case "wasm/AllowAllMessagesFilter":
      return any(typeUrl, wasmAuthz.AllowAllMessagesFilter, {});
  }
  throw new Error(`no protobuf for ${type}`);
}

// The forked modules keep the amino names of the Cosmos SDK ("cosmos-sdk/MsgDelegate"), and CosmJS takes one type
// URL per amino name: the converters of cosmos.staking and cosmos.distribution, which this chain does not route,
// have to go, or signing fails with "Multiple types are registered with Amino type identifier".
const defaultConverters = Object.fromEntries(Object.entries(createDefaultAminoConverters())
  .filter(([typeUrl]) => !/^\/cosmos\.(staking|distribution)\./.test(typeUrl)));

const aminoTypes = new AminoTypes({
  ...defaultConverters,
  "/axiome.staking.v1beta1.MsgDelegate": renamed("cosmos-sdk/MsgDelegate",
    { delegatorAddress: "delegator_address", validatorAddress: "validator_address", amount: "amount" }),
  "/axiome.staking.v1beta1.MsgUndelegate": renamed("cosmos-sdk/MsgUndelegate",
    { delegatorAddress: "delegator_address", validatorAddress: "validator_address", amount: "amount" }),
  "/axiome.staking.v1beta1.MsgBeginRedelegate": renamed("cosmos-sdk/MsgBeginRedelegate",
    { delegatorAddress: "delegator_address", validatorSrcAddress: "validator_src_address", validatorDstAddress: "validator_dst_address", amount: "amount" }),
  "/axiome.staking.v1beta1.MsgRequestStakeMove": renamed("axiome/staking/MsgRequestStakeMove",
    { delegatorAddress: "delegator_address", validatorAddress: "validator_address", dstDelegatorAddress: "dst_delegator_address" }),
  "/axiome.distribution.v1beta1.MsgWithdrawDelegatorReward": renamed("cosmos-sdk/MsgWithdrawDelegationReward",
    { delegatorAddress: "delegator_address", validatorAddress: "validator_address" }),
  "/axiome.distribution.v1beta1.MsgSetWithdrawAddress": renamed("cosmos-sdk/MsgModifyWithdrawAddress",
    { delegatorAddress: "delegator_address", withdrawAddress: "withdraw_address" }),
  "/axiome.referral.v1beta1.MsgRegisterReferral": renamed("axiome/MsgRegisterReferral",
    { referralAddress: "referral_address", referrerAddress: "referrer_address" }),
  "/axiome.referral.v1beta1.MsgBurnPartnerFee": renamed("axiome/MsgBurnPartnerFee", { fromAddress: "from_address", amount: "amount" }),
  "/axiome.vote.v1beta1.MsgVote": {
    aminoType: "axiome/v1beta1/MsgVote",
    // a false agree is left out, as every default value in amino JSON
    toAmino: ({ voter, agree }) => ({ voter, agree: agree || undefined }),
    fromAmino: ({ voter, agree }) => ({ voter, agree: !!agree }),
  },
  // as @cosmjs/cosmwasm-stargate: msg is inline JSON, funds is always a list
  "/cosmwasm.wasm.v1.MsgExecuteContract": {
    aminoType: "wasm/MsgExecuteContract",
    toAmino: ({ sender, contract, msg, funds }) => ({ sender, contract, msg: JSON.parse(fromUtf8(msg)), funds }),
    fromAmino: ({ sender, contract, msg, funds }) => ({ sender, contract, msg: toUtf8(JSON.stringify(msg)), funds: [...funds] }),
  },
  "/cosmwasm.wasm.v1.MsgInstantiateContract": {
    aminoType: "wasm/MsgInstantiateContract",
    toAmino: ({ sender, codeId, label, msg, funds, admin }) =>
      ({ sender, code_id: codeId.toString(), label, msg: JSON.parse(fromUtf8(msg)), funds, admin: admin || undefined }),
    fromAmino: ({ sender, code_id, label, msg, funds, admin }) =>
      ({ sender, codeId: BigInt(code_id), label, msg: toUtf8(JSON.stringify(msg)), funds: [...funds], admin: admin ?? "" }),
  },
  // a grant of a wasm ContractExecutionAuthorization
  "/cosmos.authz.v1beta1.MsgGrant": {
    aminoType: "cosmos-sdk/MsgGrant",
    toAmino: ({ granter, grantee, grant }) => {
      if (grant.authorization.typeUrl !== "/cosmwasm.wasm.v1.ContractExecutionAuthorization") throw new Error("only contract execution grants");
      const authorization = wasmAuthz.ContractExecutionAuthorization.decode(grant.authorization.value);
      const expiration = grant.expiration ? new Date(Number(grant.expiration.seconds) * 1000).toISOString().replace(".000Z", "Z") : undefined;
      return {
        granter, grantee,
        grant: {
          authorization: {
            type: "wasm/ContractExecutionAuthorization",
            value: { grants: authorization.grants.map((g) => ({ contract: g.contract, limit: limitOrFilterToAmino(g.limit), filter: limitOrFilterToAmino(g.filter) })) },
          },
          expiration,
        },
      };
    },
    fromAmino: ({ granter, grantee, grant }) => MsgGrant.fromPartial({
      granter, grantee,
      grant: {
        authorization: any("/cosmwasm.wasm.v1.ContractExecutionAuthorization", wasmAuthz.ContractExecutionAuthorization, {
          grants: grant.authorization.value.grants.map((g) => ({ contract: g.contract, limit: limitOrFilterFromAmino(g.limit), filter: limitOrFilterFromAmino(g.filter) })),
        }),
        expiration: grant.expiration ? Timestamp.fromPartial({ seconds: BigInt(Date.parse(grant.expiration) / 1000), nanos: 0 }) : undefined,
      },
    }),
  },
});

// ---------- cases

function contractGrant(granter, grantee, contract, filter) {
  return {
    typeUrl: "/cosmos.authz.v1beta1.MsgGrant",
    value: MsgGrant.fromPartial({
      granter, grantee,
      grant: {
        authorization: any("/cosmwasm.wasm.v1.ContractExecutionAuthorization", wasmAuthz.ContractExecutionAuthorization, {
          grants: [{ contract, limit: any("/cosmwasm.wasm.v1.MaxFundsLimit", wasmAuthz.MaxFundsLimit, { amounts: [coin(5)] }), filter }],
        }),
        expiration: Timestamp.fromPartial({ seconds: BigInt(Math.floor(Date.now() / 1000) + 30 * 86400), nanos: 0 }),
      },
    }),
  };
}

// cases(account, other, cfg, contract): [name, messages, expected]. expected is "ok" or a part of the error of a
// transaction whose signature the chain accepted and whose message it then refused.
function cases(me, other, cfg, contract) {
  const execute = (msg, funds) => ({
    typeUrl: "/cosmwasm.wasm.v1.MsgExecuteContract",
    value: wasm.MsgExecuteContract.fromPartial({ sender: me, contract, msg: toUtf8(JSON.stringify(msg)), funds }),
  });
  return [
    ["bank send", [{ typeUrl: "/cosmos.bank.v1beta1.MsgSend", value: { fromAddress: me, toAddress: other, amount: [coin(1)] } }], "ok"],
    ["referral register", [{ typeUrl: "/axiome.referral.v1beta1.MsgRegisterReferral", value: { referralAddress: me, referrerAddress: cfg.referrer } }], "ok"],
    ["staking delegate", [{ typeUrl: "/axiome.staking.v1beta1.MsgDelegate", value: { delegatorAddress: me, validatorAddress: cfg.validator, amount: coin(3000000) } }], "ok"],
    ["staking redelegate", [{ typeUrl: "/axiome.staking.v1beta1.MsgBeginRedelegate",
      value: { delegatorAddress: me, validatorSrcAddress: cfg.validator, validatorDstAddress: cfg.validator2, amount: coin(1000000) } }], "ok"],
    ["distribution withdraw rewards", [{ typeUrl: "/axiome.distribution.v1beta1.MsgWithdrawDelegatorReward", value: { delegatorAddress: me, validatorAddress: cfg.validator } }], "ok"],
    ["distribution set withdraw address", [{ typeUrl: "/axiome.distribution.v1beta1.MsgSetWithdrawAddress", value: { delegatorAddress: me, withdrawAddress: other } }], "ok"],
    ["staking undelegate", [{ typeUrl: "/axiome.staking.v1beta1.MsgUndelegate", value: { delegatorAddress: me, validatorAddress: cfg.validator, amount: coin(1000000) } }], "ok"],
    ["staking request stake move", [{ typeUrl: "/axiome.staking.v1beta1.MsgRequestStakeMove",
      value: { delegatorAddress: me, validatorAddress: cfg.validator, dstDelegatorAddress: other } }], "ok"],
    ["referral burn partner fee", [{ typeUrl: "/axiome.referral.v1beta1.MsgBurnPartnerFee", value: { fromAddress: me, amount: [coin(10)] } }], "ok"],
    // the account is not in the government: the vote is refused after the signature is checked
    ["vote agree", [{ typeUrl: "/axiome.vote.v1beta1.MsgVote", value: { voter: me, agree: true } }], "no active proposals|signer not in government"],
    ["vote disagree", [{ typeUrl: "/axiome.vote.v1beta1.MsgVote", value: { voter: me, agree: false } }], "no active proposals|signer not in government"],
    ["wasm execute with funds", [execute({ release: {} }, [coin(1)])], "ok"],
    ["wasm execute without funds", [{ typeUrl: "/cosmos.bank.v1beta1.MsgSend", value: { fromAddress: me, toAddress: contract, amount: [coin(2)] } },
      execute({ release: {} }, [])], "ok"],
    ["authz grant with message keys", [contractGrant(me, other, contract,
      any("/cosmwasm.wasm.v1.AcceptedMessageKeysFilter", wasmAuthz.AcceptedMessageKeysFilter, { keys: ["release"] }))], "ok"],
    ["authz grant with messages", [contractGrant(me, other, contract,
      any("/cosmwasm.wasm.v1.AcceptedMessagesFilter", wasmAuthz.AcceptedMessagesFilter,
        { messages: [toUtf8('{"release":{}}'), toUtf8('{"transfer":{"amount":"1","recipient":"x"}}')] }))], "ok"],
  ];
}

async function main() {
  const cfg = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
  const options = { prefix: PREFIX, hdPaths: [stringToPath(HD_PATH)] };
  const signers = {
    amino: await Secp256k1HdWallet.fromMnemonic(cfg.mnemonics[0], options),
    direct: await DirectSecp256k1HdWallet.fromMnemonic(cfg.mnemonics[1], options),
  };
  let failed = 0;
  const report = (record) => {
    if (!record.ok) failed++;
    console.log(JSON.stringify(record));
  };
  const addresses = {};
  for (const [i, mode] of ["amino", "direct"].entries()) {
    addresses[mode] = (await signers[mode].getAccounts())[0].address;
    // the keys of axmd and of the wallet come from one mnemonic
    report({ mode, case: "address derived as by axmd", ok: addresses[mode] === cfg.addresses[i], address: addresses[mode] });
  }
  for (const mode of ["amino", "direct"]) {
    const me = addresses[mode], other = addresses[mode === "amino" ? "direct" : "amino"];
    const client = await SigningStargateClient.connectWithSigner(cfg.rpc, signers[mode], { registry, aminoTypes });
    const send = async (name, messages, expected) => {
      let code, log;
      try {
        const res = await client.signAndBroadcast(me, messages, FEE, `jscheck ${mode}: ${name}`);
        code = res.code;
        log = res.rawLog || "";
      } catch (e) { // refused by CheckTx
        code = e.code ?? -1;
        log = e.log || e.message;
      }
      const ok = expected === "ok" ? code === 0 : code !== 0 && new RegExp(expected).test(log) && !/signature verification failed/.test(log);
      report({ mode, case: name, ok, code, log: ok && code === 0 ? undefined : String(log).slice(0, 300) });
      return ok && code === 0;
    };
    // a contract of the account itself, so that its calls succeed
    const instantiate = { typeUrl: "/cosmwasm.wasm.v1.MsgInstantiateContract", value: wasm.MsgInstantiateContract.fromPartial({
      sender: me, codeId: BigInt(cfg.codeId), label: `jscheck ${mode}`, msg: toUtf8(JSON.stringify({ verifier: me, beneficiary: other })), funds: [] }) };
    let contract;
    try {
      const res = await client.signAndBroadcast(me, [instantiate], FEE, `jscheck ${mode}: wasm instantiate`);
      contract = res.events.find((e) => e.type === "instantiate")?.attributes.find((a) => a.key === "_contract_address")?.value;
      report({ mode, case: "wasm instantiate", ok: res.code === 0 && !!contract, code: res.code, log: res.code ? res.rawLog.slice(0, 300) : undefined });
    } catch (e) {
      report({ mode, case: "wasm instantiate", ok: false, code: e.code ?? -1, log: String(e.log || e.message).slice(0, 300) });
    }
    if (!contract) continue;
    for (const [name, messages, expected] of cases(me, other, cfg, contract)) await send(name, messages, expected);
    client.disconnect();
  }
  process.exit(failed ? 1 : 0);
}

main().catch((e) => {
  console.error(e);
  process.exit(2);
});
