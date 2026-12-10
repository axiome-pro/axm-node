//! Test contract of axm-node.
//!
//! It joins the referral tree and reads it the way a contract of this chain has to (the messages as
//! `CosmosMsg::Any`, the queries as `QueryRequest::Grpc` or `QueryRequest::Stargate`), stakes, and uses one
//! feature of every CosmWasm capability the chain turns on, so the tests of the node see each of them work
//! from inside a contract built with `cosmwasm_2_2`.
#![allow(deprecated)] // CosmosMsg::Stargate and QueryRequest::Stargate: old contracts still use them

use cosmwasm_std::{
    entry_point, from_json, instantiate2_address, to_json_binary, to_json_vec, AnyMsg, Binary, Coin, ContractResult,
    CosmosMsg, Deps, DepsMut, Empty, Env, HashFunction, MessageInfo, MigrateInfo, Order, PageRequest, QueryRequest,
    Reply, Response, StdError, StdResult, SubMsg, SubMsgResult, SystemResult, WasmMsg,
};
use serde::{Deserialize, Serialize};

const REFERRAL: &str = "/axiome.referral.v1beta1";

/// the migrate version of the code: the chain reads it from the custom section cw_migrate_version
const MIGRATE_VERSION: u64 = 2;

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ExecuteMsg {
    /// joins the referral tree under `referrer`; `stargate` sends the message the way CosmWasm 1 did
    RegisterReferral { referrer: String, stargate: Option<bool> },
    /// burns coins of the contract as a partner fee
    BurnPartnerFee { amount: Vec<Coin> },
    /// sends messages as the contract; with `reply` each one is a submessage whose reply is recorded
    Dispatch { msgs: Vec<CosmosMsg>, reply: Option<bool> },
    /// makes another instance of `code_id` at the address the contract computes first (cosmwasm_1_2)
    Instantiate2 { code_id: u64, salt: Binary },
    /// writes a storage entry for the iterator probes
    Store { key: String, value: String },
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum QueryMsg {
    /// what the referral module knows about an account, read three ways
    Referral { address: String },
    /// any query of the chain; the answer or the error text
    Chain { request: QueryRequest<Empty> },
    /// one typed query per capability
    Capabilities { validator: String },
    /// BLS12-381 host functions checked against each other (cosmwasm_2_1)
    Bls {},
    /// secp256r1 host functions (cosmwasm_2_1)
    Secp256r1 {
        hash: Binary,
        signature: Binary,
        public_key: Binary,
    },
    /// the replies recorded by Dispatch
    Replies {},
    /// what the last migration was told (cosmwasm_2_2)
    Migration {},
}

#[derive(Serialize, Deserialize, Default)]
pub struct ReferralView {
    /// QueryRequest::Grpc, the protobuf answer decoded by the contract
    pub exists: bool,
    pub status: u64,
    pub referrer: String,
    pub active: bool,
    pub self_delegated: String,
    /// QueryRequest::Stargate, the JSON answer
    pub exists_stargate: bool,
    pub status_stargate: String,
    pub children: Vec<String>,
}

#[derive(Serialize, Deserialize)]
pub struct ChainAnswer {
    pub ok: Option<Binary>,
    pub err: Option<String>,
}

#[derive(Serialize, Deserialize)]
pub struct ReplyRecord {
    pub id: u64,
    pub payload: Binary,
    pub ok: bool,
    pub error: String,
    /// the type URLs of SubMsgResponse::msg_responses (cosmwasm_2_0)
    pub msg_responses: Vec<String>,
}

#[derive(Serialize, Deserialize)]
pub struct MigrationRecord {
    pub sender: String,
    pub old_migrate_version: Option<u64>,
}

// ---------- protobuf, as much as the referral messages need

fn varint(out: &mut Vec<u8>, mut v: u64) {
    while v >= 0x80 {
        out.push((v as u8) | 0x80);
        v >>= 7;
    }
    out.push(v as u8);
}

fn bytes_field(out: &mut Vec<u8>, number: u64, value: &[u8]) {
    if value.is_empty() {
        return;
    }
    varint(out, number << 3 | 2);
    varint(out, value.len() as u64);
    out.extend_from_slice(value);
}

fn read_varint(data: &[u8], pos: &mut usize) -> StdResult<u64> {
    let (mut v, mut shift) = (0u64, 0u32);
    loop {
        let b = *data
            .get(*pos)
            .ok_or_else(|| StdError::generic_err("protobuf: truncated"))?;
        *pos += 1;
        v |= ((b & 0x7f) as u64) << shift;
        if b < 0x80 {
            return Ok(v);
        }
        shift += 7;
        if shift > 63 {
            return Err(StdError::generic_err("protobuf: varint too long"));
        }
    }
}

enum Field<'a> {
    Varint(u64),
    Bytes(&'a [u8]),
}

/// the fields of a protobuf message: (number, value)
fn fields(data: &[u8]) -> StdResult<Vec<(u64, Field<'_>)>> {
    let (mut pos, mut out) = (0usize, Vec::new());
    while pos < data.len() {
        let key = read_varint(data, &mut pos)?;
        match key & 7 {
            0 => out.push((key >> 3, Field::Varint(read_varint(data, &mut pos)?))),
            2 => {
                let len = read_varint(data, &mut pos)? as usize;
                let end = pos.checked_add(len).filter(|e| *e <= data.len());
                let end = end.ok_or_else(|| StdError::generic_err("protobuf: truncated"))?;
                out.push((key >> 3, Field::Bytes(&data[pos..end])));
                pos = end;
            }
            1 => pos += 8,
            5 => pos += 4,
            t => return Err(StdError::generic_err(format!("protobuf: wire type {t}"))),
        }
    }
    Ok(out)
}

fn text(value: &[u8]) -> String {
    String::from_utf8_lossy(value).into_owned()
}

fn address_request(address: &str) -> Binary {
    let mut out = Vec::new();
    bytes_field(&mut out, 1, address.as_bytes());
    out.into()
}

fn register_referral(contract: &str, referrer: &str, stargate: bool) -> CosmosMsg {
    let mut value = Vec::new();
    bytes_field(&mut value, 1, contract.as_bytes());
    bytes_field(&mut value, 2, referrer.as_bytes());
    let type_url = format!("{REFERRAL}.MsgRegisterReferral");
    if stargate {
        CosmosMsg::Stargate {
            type_url,
            value: value.into(),
        }
    } else {
        CosmosMsg::Any(AnyMsg {
            type_url,
            value: value.into(),
        })
    }
}

fn burn_partner_fee(contract: &str, amount: &[Coin]) -> CosmosMsg {
    let mut value = Vec::new();
    bytes_field(&mut value, 1, contract.as_bytes());
    for coin in amount {
        let mut c = Vec::new();
        bytes_field(&mut c, 1, coin.denom.as_bytes());
        bytes_field(&mut c, 2, coin.amount.to_string().as_bytes());
        bytes_field(&mut value, 3, &c);
    }
    CosmosMsg::Any(AnyMsg {
        type_url: format!("{REFERRAL}.MsgBurnPartnerFee"),
        value: value.into(),
    })
}

// ---------- entry points

#[entry_point]
pub fn instantiate(_deps: DepsMut, _env: Env, _info: MessageInfo, _msg: Empty) -> StdResult<Response> {
    Ok(Response::new())
}

#[entry_point]
pub fn execute(deps: DepsMut, env: Env, _info: MessageInfo, msg: ExecuteMsg) -> StdResult<Response> {
    let me = env.contract.address.as_str();
    match msg {
        ExecuteMsg::RegisterReferral { referrer, stargate } => {
            Ok(Response::new().add_message(register_referral(me, &referrer, stargate.unwrap_or(false))))
        }
        ExecuteMsg::BurnPartnerFee { amount } => Ok(Response::new().add_message(burn_partner_fee(me, &amount))),
        ExecuteMsg::Dispatch { msgs, reply } => {
            if !reply.unwrap_or(false) {
                return Ok(Response::new().add_messages(msgs));
            }
            let subs = msgs.into_iter().enumerate().map(|(i, m)| {
                let id = i as u64 + 1;
                SubMsg::reply_always(m, id).with_payload(format!("payload {id}").into_bytes())
            });
            Ok(Response::new().add_submessages(subs))
        }
        ExecuteMsg::Instantiate2 { code_id, salt } => {
            let code = deps.querier.query_wasm_code_info(code_id)?;
            let creator = deps.api.addr_canonicalize(me)?;
            let predicted = instantiate2_address(code.checksum.as_slice(), &creator, &salt)
                .map_err(|e| StdError::generic_err(e.to_string()))?;
            let instantiate = WasmMsg::Instantiate2 {
                admin: None,
                code_id,
                label: "made by Instantiate2".to_string(),
                msg: to_json_binary(&Empty {})?,
                funds: vec![],
                salt,
            };
            Ok(Response::new()
                .add_message(instantiate)
                .add_attribute("predicted", deps.api.addr_humanize(&predicted)?))
        }
        ExecuteMsg::Store { key, value } => {
            deps.storage.set(format!("kv/{key}").as_bytes(), value.as_bytes());
            Ok(Response::new())
        }
    }
}

#[entry_point]
pub fn reply(deps: DepsMut, _env: Env, msg: Reply) -> StdResult<Response> {
    let mut record = ReplyRecord {
        id: msg.id,
        payload: msg.payload,
        ok: false,
        error: String::new(),
        msg_responses: vec![],
    };
    match msg.result {
        SubMsgResult::Ok(res) => {
            record.ok = true;
            record.msg_responses = res.msg_responses.into_iter().map(|r| r.type_url).collect();
        }
        SubMsgResult::Err(e) => record.error = e,
    }
    let n = deps
        .storage
        .range_keys(Some(b"reply/"), Some(b"reply0"), Order::Ascending)
        .count();
    deps.storage
        .set(format!("reply/{n:04}").as_bytes(), &to_json_vec(&record)?);
    Ok(Response::new())
}

#[entry_point]
#[migrate_version(MIGRATE_VERSION)]
pub fn migrate(deps: DepsMut, _env: Env, _msg: Empty, info: MigrateInfo) -> StdResult<Response> {
    let record = MigrationRecord {
        sender: info.sender.into_string(),
        old_migrate_version: info.old_migrate_version,
    };
    deps.storage.set(b"migration", &to_json_vec(&record)?);
    Ok(Response::new())
}

#[entry_point]
pub fn query(deps: Deps, env: Env, msg: QueryMsg) -> StdResult<Binary> {
    match msg {
        QueryMsg::Referral { address } => to_json_binary(&referral(deps, &address)?),
        QueryMsg::Chain { request } => {
            let answer = match deps.querier.raw_query(&to_json_vec(&request)?) {
                SystemResult::Ok(ContractResult::Ok(data)) => ChainAnswer {
                    ok: Some(data),
                    err: None,
                },
                SystemResult::Ok(ContractResult::Err(e)) => ChainAnswer { ok: None, err: Some(e) },
                SystemResult::Err(e) => ChainAnswer {
                    ok: None,
                    err: Some(e.to_string()),
                },
            };
            to_json_binary(&answer)
        }
        QueryMsg::Capabilities { validator } => to_json_binary(&capabilities(deps, &env, &validator)),
        QueryMsg::Bls {} => to_json_binary(&bls(deps)),
        QueryMsg::Secp256r1 {
            hash,
            signature,
            public_key,
        } => to_json_binary(&secp256r1(deps, &hash, &signature, &public_key)),
        QueryMsg::Replies {} => {
            let mut records = Vec::new();
            for value in deps
                .storage
                .range_values(Some(b"reply/"), Some(b"reply0"), Order::Ascending)
            {
                records.push(from_json::<ReplyRecord>(value)?);
            }
            to_json_binary(&records)
        }
        QueryMsg::Migration {} => match deps.storage.get(b"migration") {
            Some(value) => to_json_binary(&from_json::<MigrationRecord>(value)?),
            None => to_json_binary(&Option::<MigrationRecord>::None),
        },
    }
}

// ---------- the referral module

#[derive(Deserialize)]
struct ExistsJson {
    #[serde(default)]
    exists: bool,
}

#[derive(Deserialize)]
struct InfoJson {
    #[serde(default)]
    status: String,
}

#[derive(Deserialize)]
struct GetJson {
    info: InfoJson,
}

fn referral(deps: Deps, address: &str) -> StdResult<ReferralView> {
    let mut view = ReferralView::default();
    let request = address_request(address);

    // protobuf answers
    let exists = deps
        .querier
        .query_grpc(format!("{REFERRAL}.Query/Exists"), request.clone())?;
    for (number, field) in fields(&exists)? {
        if let (1, Field::Varint(v)) = (number, field) {
            view.exists = v != 0;
        }
    }
    let stargate = |path: &str| QueryRequest::<Empty>::Stargate {
        path: format!("{REFERRAL}.Query/{path}"),
        data: request.clone(),
    };
    view.exists_stargate = deps.querier.query::<ExistsJson>(&stargate("Exists"))?.exists;
    if !view.exists {
        return Ok(view);
    }

    let get = deps
        .querier
        .query_grpc(format!("{REFERRAL}.Query/Get"), request.clone())?;
    for (number, field) in fields(&get)? {
        // GetResponse.info
        if let (1, Field::Bytes(info)) = (number, field) {
            for (number, field) in fields(info)? {
                match (number, field) {
                    (1, Field::Varint(v)) => view.status = v,
                    (2, Field::Bytes(v)) => view.referrer = text(v),
                    (4, Field::Varint(v)) => view.active = v != 0,
                    (9, Field::Bytes(v)) => view.self_delegated = text(v),
                    _ => {}
                }
            }
        }
    }
    let children = deps
        .querier
        .query_grpc(format!("{REFERRAL}.Query/Children"), request.clone())?;
    for (number, field) in fields(&children)? {
        if let (1, Field::Bytes(v)) = (number, field) {
            view.children.push(text(v));
        }
    }

    // the same account as JSON
    view.status_stargate = deps.querier.query::<GetJson>(&stargate("Get"))?.info.status;
    Ok(view)
}

// ---------- one query per capability

#[derive(Serialize, Deserialize, Default)]
pub struct Capabilities {
    /// iterator
    pub storage_entries: Vec<(String, String)>,
    /// cosmwasm_1_4: range_keys and range_values
    pub storage_keys: Vec<String>,
    pub storage_values: Vec<String>,
    /// staking
    pub bonded_denom: String,
    pub validators: Vec<String>,
    pub validator_commission: String,
    pub delegations: Vec<String>,
    pub delegation: String,
    /// cosmwasm_1_1
    pub supply: String,
    /// cosmwasm_1_2
    pub code_checksum: String,
    pub code_creator: String,
    /// cosmwasm_1_3
    pub denom_metadata: String,
    pub all_denom_metadata: u64,
    pub withdraw_address: String,
    /// cosmwasm_1_4
    pub delegation_rewards: String,
    pub total_rewards: String,
    pub delegator_validators: Vec<String>,
    /// cosmwasm_2_0: QueryRequest::Grpc
    pub referral_params_bytes: u64,
    /// the queries that failed: "name: error"
    pub errors: Vec<String>,
}

fn capabilities(deps: Deps, env: &Env, validator: &str) -> Capabilities {
    let (mut c, q, me) = (Capabilities::default(), deps.querier, env.contract.address.as_str());
    macro_rules! probe {
        ($name:literal, $query:expr, |$v:ident| $set:expr) => {
            match $query {
                Ok($v) => $set,
                Err(e) => c.errors.push(format!("{}: {}", $name, e)),
            }
        };
    }

    for (k, v) in deps.storage.range(Some(b"kv/"), Some(b"kv0"), Order::Descending) {
        c.storage_entries.push((text(&k), text(&v)));
    }
    c.storage_keys = deps
        .storage
        .range_keys(Some(b"kv/"), Some(b"kv0"), Order::Ascending)
        .map(|k| text(&k))
        .collect();
    c.storage_values = deps
        .storage
        .range_values(Some(b"kv/"), Some(b"kv0"), Order::Ascending)
        .map(|v| text(&v))
        .collect();

    probe!("bonded_denom", q.query_bonded_denom(), |v| c.bonded_denom = v);
    probe!("all_validators", q.query_all_validators(), |v| c.validators =
        v.into_iter().map(|x| x.address).collect());
    probe!("validator", q.query_validator(validator), |v| match v {
        Some(v) => c.validator_commission = v.commission.to_string(),
        None => c.errors.push("validator: not found".to_string()),
    });
    probe!("all_delegations", q.query_all_delegations(me), |v| c.delegations =
        v.into_iter().map(|d| format!("{} {}", d.validator, d.amount)).collect());
    probe!(
        "delegation",
        q.query_delegation(me, validator),
        |v| c.delegation = match v {
            Some(d) => format!("{} can redelegate {}", d.amount, d.can_redelegate),
            None => "none".to_string(),
        }
    );
    probe!("supply", q.query_supply(&c.bonded_denom), |v| c.supply = v.to_string());
    match q
        .query_wasm_contract_info(me)
        .and_then(|info| q.query_wasm_code_info(info.code_id))
    {
        Ok(code) => {
            c.code_checksum = code.checksum.to_hex();
            c.code_creator = code.creator.into_string();
        }
        Err(e) => c.errors.push(format!("code_info: {e}")),
    }
    probe!("denom_metadata", q.query_denom_metadata(&c.bonded_denom), |v| c
        .denom_metadata =
        format!("{} {}", v.base, v.display));
    probe!(
        "all_denom_metadata",
        q.query_all_denom_metadata(PageRequest {
            key: None,
            limit: 10,
            reverse: false
        }),
        |v| c.all_denom_metadata = v.metadata.len() as u64
    );
    probe!("withdraw_address", q.query_delegator_withdraw_address(me), |v| c
        .withdraw_address =
        v.into_string());
    probe!("delegation_rewards", q.query_delegation_rewards(me, validator), |v| c
        .delegation_rewards =
        v.iter()
            .map(|x| format!("{}{}", x.amount, x.denom))
            .collect::<Vec<_>>()
            .join(","));
    probe!("total_rewards", q.query_delegation_total_rewards(me), |v| c
        .total_rewards =
        v.total
            .iter()
            .map(|x| format!("{}{}", x.amount, x.denom))
            .collect::<Vec<_>>()
            .join(","));
    probe!("delegator_validators", q.query_delegator_validators(me), |v| c
        .delegator_validators =
        v);
    probe!(
        "grpc",
        q.query_grpc(format!("{REFERRAL}.Query/Params"), Binary::default()),
        |v| c.referral_params_bytes = v.len() as u64
    );
    c
}

// ---------- cosmwasm_2_1: the crypto host functions

#[derive(Serialize, Deserialize, Default)]
pub struct BlsChecks {
    /// e(g1, 2H) == e(2·g1, H), with 2·g1 from aggregate_g1 and 2H from aggregate_g2
    pub pairing_holds: bool,
    /// e(g1, H) != e(2·g1, H)
    pub wrong_pairing_refused: bool,
    /// e(P, 2H) == e(2P, H) with P from hash_to_g1
    pub hashed_g1_pairing_holds: bool,
    pub errors: Vec<String>,
}

/// the generator of G1, compressed
const G1: [u8; 48] = [
    0x97, 0xf1, 0xd3, 0xa7, 0x31, 0x97, 0xd7, 0x94, 0x26, 0x95, 0x63, 0x8c, 0x4f, 0xa9, 0xac, 0x0f, 0xc3, 0x68, 0x8c,
    0x4f, 0x97, 0x74, 0xb9, 0x05, 0xa1, 0x4e, 0x3a, 0x3f, 0x17, 0x1b, 0xac, 0x58, 0x6c, 0x55, 0xe8, 0x3f, 0xf9, 0x7a,
    0x1a, 0xef, 0xfb, 0x3a, 0xf0, 0x0a, 0xdb, 0x22, 0xc6, 0xbb,
];
const DST_G1: &[u8] = b"BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_";
const DST_G2: &[u8] = b"BLS_SIG_BLS12381G2_XMD:SHA-256_SSWU_RO_NUL_";

fn bls(deps: Deps) -> BlsChecks {
    let (mut c, api) = (BlsChecks::default(), deps.api);
    let run = || -> Result<(bool, bool, bool), String> {
        let e = |x: cosmwasm_std::VerificationError| x.to_string();
        let h = api
            .bls12_381_hash_to_g2(HashFunction::Sha256, b"axm-probe", DST_G2)
            .map_err(e)?;
        let p = api
            .bls12_381_hash_to_g1(HashFunction::Sha256, b"axm-probe", DST_G1)
            .map_err(e)?;
        let g1x2 = api.bls12_381_aggregate_g1(&[G1, G1].concat()).map_err(e)?;
        let hx2 = api.bls12_381_aggregate_g2(&[h, h].concat()).map_err(e)?;
        let px2 = api.bls12_381_aggregate_g1(&[p, p].concat()).map_err(e)?;
        Ok((
            api.bls12_381_pairing_equality(&G1, &hx2, &g1x2, &h).map_err(e)?,
            !api.bls12_381_pairing_equality(&G1, &h, &g1x2, &h).map_err(e)?,
            api.bls12_381_pairing_equality(&p, &hx2, &px2, &h).map_err(e)?,
        ))
    };
    match run() {
        Ok((a, b, d)) => (c.pairing_holds, c.wrong_pairing_refused, c.hashed_g1_pairing_holds) = (a, b, d),
        Err(e) => c.errors.push(e),
    }
    c
}

#[derive(Serialize, Deserialize, Default)]
pub struct Secp256r1Checks {
    pub verifies: bool,
    /// one of the two keys the signature recovers to is the signer's
    pub recovers: bool,
    pub errors: Vec<String>,
}

fn secp256r1(deps: Deps, hash: &[u8], signature: &[u8], public_key: &[u8]) -> Secp256r1Checks {
    let mut c = Secp256r1Checks::default();
    match deps.api.secp256r1_verify(hash, signature, public_key) {
        Ok(v) => c.verifies = v,
        Err(e) => c.errors.push(format!("verify: {e}")),
    }
    for param in 0..2u8 {
        match deps.api.secp256r1_recover_pubkey(hash, signature, param) {
            Ok(key) => c.recovers |= key == public_key,
            Err(e) => c.errors.push(format!("recover {param}: {e}")),
        }
    }
    c
}
