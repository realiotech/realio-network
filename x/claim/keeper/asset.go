package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	sdk "github.com/cosmos/cosmos-sdk/types"

	multistakingtypes "github.com/realio-tech/multi-staking-module/x/multi-staking/types"

	assetkeeper "github.com/realiotech/realio-network/x/asset/keeper"
	assettypes "github.com/realiotech/realio-network/x/asset/types"
)

// authorizeAssets authorizes newAddr for every x/asset token among denoms it
// is not authorized for yet, so a recovered holder can move what it got back.
// It goes through x/asset's own MsgAuthorizeAddress, as the token's manager.
// A denom that is not an x/asset token is skipped.
func (k Keeper) authorizeAssets(ctx context.Context, newAddr sdk.AccAddress, denoms []string) error {
	srv := assetkeeper.NewMsgServerImpl(k.assetKeeper)
	for _, denom := range denoms {
		// Same denom -> symbol mapping as x/asset's send restriction.
		symbol := denom
		if md, found := k.bankKeeper.GetDenomMetaData(ctx, denom); found {
			symbol = md.Symbol
		}
		token, err := k.assetKeeper.Token.Get(ctx, assettypes.TokenKey(symbol))
		if errors.Is(err, collections.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if k.assetKeeper.IsAddressAuthorizedToSend(ctx, symbol, newAddr) {
			continue
		}
		if _, err := srv.AuthorizeAddress(ctx, &assettypes.MsgAuthorizeAddress{
			Manager: token.Manager, Symbol: symbol, Address: newAddr.String(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// delegatedValidators lists the validators addr delegates to.
func (k Keeper) delegatedValidators(ctx context.Context, addr sdk.AccAddress) ([]string, error) {
	dels, err := k.stakingKeeper.GetDelegatorDelegations(ctx, addr, maxDelegatorValidators)
	if err != nil {
		return nil, err
	}
	vals := make([]string, 0, len(dels))
	for _, d := range dels {
		vals = append(vals, d.ValidatorAddress)
	}
	return vals, nil
}

// lockDenoms returns the denoms of addr's multi-staking locks with validators.
func (k Keeper) lockDenoms(ctx context.Context, addr sdk.AccAddress, validators []string) []string {
	denoms := make([]string, 0, len(validators))
	for _, val := range validators {
		if lock, found := k.multiStakingKeeper.GetMultiStakingLock(ctx, multistakingtypes.MultiStakingLockID(addr.String(), val)); found {
			denoms = append(denoms, lock.LockedCoin.Denom)
		}
	}
	return denoms
}
