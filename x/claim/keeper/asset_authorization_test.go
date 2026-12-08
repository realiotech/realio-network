package keeper_test

import (
	"time"

	"cosmossdk.io/core/header"
	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	multistakingkeeper "github.com/realio-tech/multi-staking-module/x/multi-staking/keeper"
	multistakingtypes "github.com/realio-tech/multi-staking-module/x/multi-staking/types"

	"github.com/realiotech/realio-network/testutil"
	assetkeeper "github.com/realiotech/realio-network/x/asset/keeper"
	assettypes "github.com/realiotech/realio-network/x/asset/types"
	"github.com/realiotech/realio-network/x/claim/keeper"
	"github.com/realiotech/realio-network/x/claim/types"
	minttypes "github.com/realiotech/realio-network/x/mint/types"
)

// TestRecoveredRSTIsUsableOnceTheManagerAuthorizes takes a leaked RST holder
// through the whole recovery, with RST set up as on mainnet: denom arst, bank
// metadata symbol RST, x/asset token rst with a manager of its own. Neither
// the old nor the new address is authorized, as for mainnet's leaked holders.
//
// The claim does not wait for authorization: the bank sweep and the stake both
// reach the new address, and unbonding that stake pays the new address too.
// What authorization gates is the new address passing RST on, and that starts
// working the moment the token manager authorizes it.
func (suite *KeeperTestSuite) TestRecoveredRSTIsUsableOnceTheManagerAuthorizes() {
	const denom, symbol = "arst", "rst"
	manager := testutil.GenAddress()
	suite.app.BankKeeper.SetDenomMetaData(suite.ctx, banktypes.Metadata{
		Base: denom, Display: symbol, Symbol: "RST", Name: "Realio Security Token",
		DenomUnits: []*banktypes.DenomUnit{{Denom: denom}, {Denom: symbol, Exponent: 18}},
	})
	suite.Require().NoError(suite.app.AssetKeeper.Token.Set(suite.ctx, assettypes.TokenKey(symbol),
		assettypes.NewToken("Realio Security Token", symbol, "50000000", manager.String(), true)))
	rstValidator := suite.createTestValidator(denom)

	rst := func(amount math.Int) sdk.Coins { return sdk.NewCoins(sdk.NewCoin(denom, amount)) }
	balance := func(ctx sdk.Context, addr sdk.AccAddress) math.Int {
		return suite.app.BankKeeper.GetBalance(ctx, addr, denom).Amount
	}
	authorize := func(ctx sdk.Context, addr sdk.AccAddress) {
		_, err := assetkeeper.NewMsgServerImpl(suite.app.AssetKeeper).AuthorizeAddress(ctx, &assettypes.MsgAuthorizeAddress{
			Manager: manager.String(), Symbol: symbol, Address: addr.String(),
		})
		suite.Require().NoError(err)
	}

	// The old address holds RST in the bank and has more of it staked.
	oldAddr, newAddr := testutil.GenAddress(), testutil.GenAddress()
	held, staked := math.NewInt(600_000_000_000), math.NewInt(400_000_000_000)
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, minttypes.ModuleName, rst(held.Add(staked))))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, minttypes.ModuleName, oldAddr, rst(held.Add(staked))))
	staking := multistakingkeeper.NewMsgServerImpl(suite.app.MultiStakingKeeper)
	_, err := staking.Delegate(suite.ctx, &stakingtypes.MsgDelegate{
		DelegatorAddress: oldAddr.String(), ValidatorAddress: rstValidator.String(), Amount: sdk.NewCoin(denom, staked),
	})
	suite.Require().NoError(err)
	suite.link(oldAddr, newAddr)
	suite.Require().False(suite.app.AssetKeeper.IsAddressAuthorizedToSend(suite.ctx, symbol, newAddr))

	// The restriction is live: a plain transfer between the two is refused.
	suite.Require().ErrorIs(suite.app.BankKeeper.SendCoins(suite.ctx, oldAddr, newAddr, rst(math.NewInt(1))), assettypes.ErrNotAuthorized)

	// Both claims go through for the unauthorized new address.
	claim := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	_, err = claim.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().NoError(err)
	_, err = claim.MigrateBankBalance(suite.ctx, &types.MsgMigrateBankBalance{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().NoError(err)

	suite.Require().Equal(held, balance(suite.ctx, newAddr), "the bank RST arrived")
	suite.Require().True(balance(suite.ctx, oldAddr).IsZero())
	lock, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(newAddr.String(), rstValidator.String()))
	suite.Require().True(found, "the RST lock moved to the new address")
	suite.Require().Equal(sdk.NewCoin(denom, staked), sdk.NewCoin(lock.LockedCoin.Denom, lock.LockedCoin.Amount))
	_, found = suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(oldAddr.String(), rstValidator.String()))
	suite.Require().False(found)

	// Before authorization the new address cannot pass RST on, not even to
	// an authorized holder.
	recipient := testutil.GenAddress()
	authorize(suite.ctx, recipient)
	suite.Require().ErrorIs(suite.app.BankKeeper.SendCoins(suite.ctx, newAddr, recipient, rst(math.NewInt(1))), assettypes.ErrNotAuthorized)

	// Unbonding the recovered stake needs no authorization: the RST comes
	// back from a module account.
	_, err = staking.Undelegate(suite.ctx, &stakingtypes.MsgUndelegate{
		DelegatorAddress: newAddr.String(), ValidatorAddress: rstValidator.String(), Amount: sdk.NewCoin(denom, staked),
	})
	suite.Require().NoError(err)
	unbondingTime, err := suite.app.StakingKeeper.UnbondingTime(suite.ctx)
	suite.Require().NoError(err)
	later := suite.ctx.BlockTime().Add(unbondingTime + time.Hour)
	ctx := suite.ctx.WithBlockTime(later).WithBlockHeight(suite.ctx.BlockHeight() + 1).
		WithHeaderInfo(header.Info{Height: suite.ctx.BlockHeight() + 1, Time: later}).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter())
	_, err = suite.app.EndBlocker(ctx)
	suite.Require().NoError(err)
	suite.Require().Equal(held.Add(staked), balance(ctx, newAddr), "the unbonded RST came back to the new address")

	// Once the manager authorizes the new address, it sends to authorized
	// holders; unauthorized ones are still refused, as for anyone.
	authorize(ctx, newAddr)
	suite.Require().NoError(suite.app.BankKeeper.SendCoins(ctx, newAddr, recipient, rst(math.NewInt(100))))
	suite.Require().Equal(math.NewInt(100), balance(ctx, recipient))
	suite.Require().ErrorIs(suite.app.BankKeeper.SendCoins(ctx, newAddr, testutil.GenAddress(), rst(math.NewInt(1))), assettypes.ErrNotAuthorized)
}
