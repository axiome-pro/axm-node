package keeper

import (
	"bytes"
	"context"

	storetypes "cosmossdk.io/store/types"

	"github.com/axiome-pro/axm-node/x/staking/types"
)

// stakeMoveVotingKeyV221 is the prefix of the stake move voting flags up to
// v2.2.1. It lies in 0x81–0x87, the range upstream reserves for the liquid
// staking forks, so v2.3.0 keeps the flags under types.StakeMoveVotingKey.
var stakeMoveVotingKeyV221 = []byte{0x81}

// MigrateStakeMoveVotingV230 moves the stake move voting flags written before
// v2.3.0 to types.StakeMoveVotingKey, with the rest of the key and the value as
// they were, and returns how many it moved.
//
// Without it a pair whose request is being voted on loses its flag at the
// upgrade: the delegator can undelegate before the vote confirms the move, and
// can request another move of the same stake. Only an upgrade in place needs
// it, an export carries no flags.
func (k Keeper) MigrateStakeMoveVotingV230(ctx context.Context) (int, error) {
	store := k.storeService.OpenKVStore(ctx)

	// read first, then write: the store is not changed under an open iterator
	it, err := store.Iterator(stakeMoveVotingKeyV221, storetypes.PrefixEndBytes(stakeMoveVotingKeyV221))
	if err != nil {
		return 0, err
	}
	var keys, values [][]byte
	for ; it.Valid(); it.Next() {
		keys = append(keys, bytes.Clone(it.Key()))
		values = append(values, bytes.Clone(it.Value()))
	}
	if err := it.Close(); err != nil {
		return 0, err
	}

	for i, key := range keys {
		moved := append(bytes.Clone(types.StakeMoveVotingKey), key[len(stakeMoveVotingKeyV221):]...)
		if err := store.Set(moved, values[i]); err != nil {
			return 0, err
		}
		if err := store.Delete(key); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}
