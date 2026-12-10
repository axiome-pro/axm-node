package app

import (
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

// rejectTimeoutTimestamp keeps a transaction with a timeout_timestamp out of
// the mempool, and fails its simulation.
//
// The ante handler of the SDK checks the timeouts of a transaction before it
// takes the fee, so a transaction that expires between CheckTx and its block
// fails there for free; with a gas limit of the whole block it also keeps every
// other transaction out of that block. CheckTx runs on the last committed block:
// for timeout_height the SDK rejects a timeout equal to the last height, and the
// transaction can then run in the next block. For timeout_timestamp it rejects
// only a timeout equal to the time of the last block, while the time of the next
// block is not known: a timeout a nanosecond later passes CheckTx and has passed
// by the next block. No margin closes that, a block can always come later.
//
// Unordered transactions, the ones that need timeout_timestamp, are not enabled
// on this chain; with them this has to go. A transaction of a block is not
// affected, so this is not a rule of consensus: validators that run it do not
// propose such transactions, the others still agree on a block that has one.
func rejectTimeoutTimestamp(next sdk.AnteHandler) sdk.AnteHandler {
	if next == nil {
		return nil
	}
	return func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		if ctx.IsCheckTx() || simulate {
			if timeoutTx, ok := tx.(interface{ GetTimeoutTimeStamp() time.Time }); ok {
				// zero as the SDK reads it: unset, or the Unix epoch
				if ts := timeoutTx.GetTimeoutTimeStamp(); !ts.IsZero() && ts.Unix() != 0 {
					return ctx, sdkerrors.ErrNotSupported.Wrap("timeout_timestamp is not accepted on this chain: use timeout_height")
				}
			}
		}
		return next(ctx, tx, simulate)
	}
}
