package app

import (
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
)

// maxUnpackAnySubCalls is how many Any values one message may hold, nested ones
// included. The SDK allows 100 since v0.50.11; v2.2.1 (SDK v0.50.3) had no limit.
//
// A wasm authz grant spends two for every contract it names (limit and filter),
// so the default ends at 49 contracts, and mainnet has grants for 60: with the
// default the chain does not start from its own export (authz InitGenesis:
// "call limit exceeded"), and such a grant can be neither made, used nor
// exported. With 200 a transaction can make a grant for 99 contracts (the
// message and the authorization take one each). The depth of nesting
// (MaxUnpackAnyRecursionDepth, 10) stays as it is.
//
// The limit decides which transactions decode, so it is consensus: every node
// of a network runs the same value.
const maxUnpackAnySubCalls = 200

func init() {
	codectypes.MaxUnpackAnySubCalls = maxUnpackAnySubCalls
}
