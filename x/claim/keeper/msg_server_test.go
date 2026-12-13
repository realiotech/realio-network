package keeper_test

import (
	"errors"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	multistakingkeeper "github.com/realio-tech/multi-staking-module/x/multi-staking/keeper"
	multistakingtypes "github.com/realio-tech/multi-staking-module/x/multi-staking/types"

	"github.com/realiotech/realio-network/testutil"
	assettypes "github.com/realiotech/realio-network/x/asset/types"
	"github.com/realiotech/realio-network/x/claim/keeper"
	"github.com/realiotech/realio-network/x/claim/types"
	minttypes "github.com/realiotech/realio-network/x/mint/types"
)

// multiStakingCoinDenom is the denom app.Setup registers as the seed
// validator's multi-staking coin (see app.MultiStakingCoinA in
// app/test_helpers.go).
const multiStakingCoinDenom = "ario"

// delegate funds delAddr with amount of the validator's multi-staking coin
// and delegates it to suite.validator through the real multi-staking
// message flow (locks the coin, mints the bond coin, delegates natively),
// so both a native x/staking Delegation and an x/multi-staking
// MultiStakingLock exist for delAddr afterwards -- exactly the state
// MigrateDelegations is meant to re-key.
func (suite *KeeperTestSuite) delegate(delAddr sdk.AccAddress, amount math.Int) {
	suite.delegateTo(delAddr, suite.validator, amount)
}

// delegateTo is delegate against a validator of the caller's choosing.
func (suite *KeeperTestSuite) delegateTo(delAddr sdk.AccAddress, valAddr sdk.ValAddress, amount math.Int) {
	coins := sdk.NewCoins(sdk.NewCoin(multiStakingCoinDenom, amount))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, minttypes.ModuleName, coins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, minttypes.ModuleName, delAddr, coins))

	msMsgServer := multistakingkeeper.NewMsgServerImpl(suite.app.MultiStakingKeeper)
	_, err := msMsgServer.Delegate(suite.ctx, &stakingtypes.MsgDelegate{
		DelegatorAddress: delAddr.String(),
		ValidatorAddress: valAddr.String(),
		Amount:           sdk.NewCoin(multiStakingCoinDenom, amount),
	})
	suite.Require().NoError(err)
}

// leak puts addrs on x/blacklist, where every address this module recovers
// is: only a blacklisted address can be linked.
func (suite *KeeperTestSuite) leak(addrs ...sdk.AccAddress) {
	for _, addr := range addrs {
		suite.Require().NoError(suite.app.BlacklistKeeper.SetBlacklisted(suite.ctx, addr))
	}
}

func (suite *KeeperTestSuite) TestLinkAddressValidation() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()
	notLeaked := testutil.GenAddress()
	badAdmin := testutil.GenAddress().String()

	testCases := []struct {
		name      string
		msg       func() *types.MsgLinkAddress
		noAdmin   bool
		errString string
	}{
		{
			name: "invalid: wrong admin",
			msg: func() *types.MsgLinkAddress {
				return &types.MsgLinkAddress{Admin: badAdmin, OldAddress: oldAddr.String(), NewAddress: newAddr.String()}
			},
			errString: "invalid admin",
		},
		{
			name:    "invalid: no admin configured",
			noAdmin: true,
			msg: func() *types.MsgLinkAddress {
				return &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: newAddr.String()}
			},
			errString: "invalid admin",
		},
		{
			name: "invalid: bad old_address",
			msg: func() *types.MsgLinkAddress {
				return &types.MsgLinkAddress{Admin: suite.admin, OldAddress: "not-an-address", NewAddress: newAddr.String()}
			},
			errString: "invalid old_address",
		},
		{
			name: "invalid: bad new_address",
			msg: func() *types.MsgLinkAddress {
				return &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: "not-an-address"}
			},
			errString: "invalid new_address",
		},
		{
			name: "invalid: old and new are the same",
			msg: func() *types.MsgLinkAddress {
				return &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: oldAddr.String()}
			},
			errString: "must differ",
		},
		{
			name: "invalid: old_address is not blacklisted",
			msg: func() *types.MsgLinkAddress {
				return &types.MsgLinkAddress{Admin: suite.admin, OldAddress: notLeaked.String(), NewAddress: newAddr.String()}
			},
			errString: "is not blacklisted",
		},
	}

	for _, tc := range testCases {
		suite.Run(tc.name, func() {
			suite.SetupTest()
			suite.leak(oldAddr)
			if tc.noAdmin {
				suite.Require().NoError(suite.app.ClaimKeeper.SetAdmin(suite.ctx, nil))
			}

			srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
			_, err := srv.LinkAddress(suite.ctx, tc.msg())
			suite.Require().ErrorContains(err, tc.errString)
		})
	}
}

func (suite *KeeperTestSuite) TestLinkAddressAlreadyLinked() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()
	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)

	suite.leak(oldAddr)
	_, err := srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: newAddr.String()})
	suite.Require().NoError(err)

	// old_address can't be linked twice.
	other := testutil.GenAddress()
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: other.String()})
	suite.Require().ErrorContains(err, "already linked")

	// new_address can't itself be an already-claimed old_address (no chaining).
	another := testutil.GenAddress()
	suite.leak(another)
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{Admin: suite.admin, OldAddress: another.String(), NewAddress: oldAddr.String()})
	suite.Require().ErrorContains(err, "someone else's old_address")
}

func (suite *KeeperTestSuite) TestUnlinkAddress() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()
	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)

	// Nothing to unlink yet, and a malformed address is refused.
	_, err := srv.UnlinkAddress(suite.ctx, &types.MsgUnlinkAddress{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().ErrorContains(err, "is not linked")
	_, err = srv.UnlinkAddress(suite.ctx, &types.MsgUnlinkAddress{Admin: suite.admin, OldAddress: "not-an-address"})
	suite.Require().ErrorContains(err, "invalid old_address")

	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: newAddr.String()})
	suite.Require().NoError(err)

	res, err := srv.UnlinkAddress(suite.ctx, &types.MsgUnlinkAddress{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().NoError(err)
	suite.Require().Equal(oldAddr.String(), res.OldAddress)
	_, found := suite.app.ClaimKeeper.GetLink(suite.ctx, oldAddr)
	suite.Require().False(found)

	// Unlinked, no claim reaches the old link's address any more.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().ErrorContains(err, "is not linked")
	_, err = srv.MigrateBankBalance(suite.ctx, &types.MsgMigrateBankBalance{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().ErrorContains(err, "is not linked")

	// Unlinking twice is refused.
	_, err = srv.UnlinkAddress(suite.ctx, &types.MsgUnlinkAddress{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().ErrorContains(err, "is not linked")

	// The old address can be linked again, to another address.
	other := testutil.GenAddress()
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: other.String()})
	suite.Require().NoError(err)
	got, found := suite.app.ClaimKeeper.GetLink(suite.ctx, oldAddr)
	suite.Require().True(found)
	suite.Require().Equal(other, got)
}

func (suite *KeeperTestSuite) TestClaimDelegationsNoDelegations() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err := srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: newAddr.String()})
	suite.Require().NoError(err)

	got, found := suite.app.ClaimKeeper.GetLink(suite.ctx, oldAddr)
	suite.Require().True(found)
	suite.Require().Equal(newAddr, got)

	// Claiming an address that has nothing staked is a no-op, not an error.
	res, err := srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)
	suite.Require().Equal(newAddr.String(), res.NewAddress)
}

// TestClaimDelegationsMigratesDelegation is the core behavioral test: an old
// address with an active multi-staking delegation gets linked to a new
// address, and the delegation (both the native x/staking Delegation and
// the backing x/multi-staking MultiStakingLock) must move over completely
// -- nothing left behind on the old address, nothing duplicated.
func (suite *KeeperTestSuite) TestClaimDelegationsMigratesDelegation() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()
	amount := math.NewInt(1_000_000_000_000)

	suite.delegate(oldAddr, amount)

	oldDelBefore, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(oldDelBefore.Shares.IsPositive())

	oldLockBefore, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(oldAddr.String(), suite.validator.String()))
	suite.Require().True(found)
	suite.Require().True(oldLockBefore.LockedCoin.Amount.Equal(amount))

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)
	// Linking only records where the address moved to. The
	// delegations come over in their own message.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	// old side is gone entirely
	_, err = suite.app.StakingKeeper.GetDelegation(suite.ctx, oldAddr, suite.validator)
	suite.Require().True(errors.Is(err, stakingtypes.ErrNoDelegation))

	_, found = suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(oldAddr.String(), suite.validator.String()))
	suite.Require().False(found)

	// new side has exactly what the old side had
	newDel, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(newDel.Shares.Equal(oldDelBefore.Shares))

	newLock, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(newAddr.String(), suite.validator.String()))
	suite.Require().True(found)
	suite.Require().True(newLock.LockedCoin.Amount.Equal(amount))

	// validator's aggregate totals are untouched by the re-key
	validator, err := suite.app.StakingKeeper.GetValidator(suite.ctx, suite.validator)
	suite.Require().NoError(err)
	suite.Require().Equal(stakingtypes.Bonded, validator.Status)
}

// TestClaimDelegationsMergesIntoExistingNewDelegation covers the case where the
// new address already delegates to the same validator (e.g. it's the
// user's own separate wallet, already staking): migrating the old
// address's delegation must ADD to it, not clobber it.
func (suite *KeeperTestSuite) TestClaimDelegationsMergesIntoExistingNewDelegation() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()

	oldAmount := math.NewInt(1_000_000_000_000)
	newAmount := math.NewInt(500_000_000_000)

	suite.delegate(oldAddr, oldAmount)
	suite.delegate(newAddr, newAmount)

	oldDel, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldAddr, suite.validator)
	suite.Require().NoError(err)
	newDelBefore, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, suite.validator)
	suite.Require().NoError(err)
	wantShares := oldDel.Shares.Add(newDelBefore.Shares)

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)
	// Linking only records where the address moved to. The
	// delegations come over in their own message.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	newDelAfter, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(newDelAfter.Shares.Equal(wantShares))

	newLock, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(newAddr.String(), suite.validator.String()))
	suite.Require().True(found)
	suite.Require().True(newLock.LockedCoin.Amount.Equal(oldAmount.Add(newAmount)))
}

// allocateReward advances one block (a delegation earns nothing for the
// block it was created in -- DelegatorStartingInfo.Height == current
// height short-circuits CalculateDelegationRewards to zero, by design) and
// allocates amount of bond-denom reward to suite.validator, returning the
// bond denom used. The genesis validator's own tokens are enormous
// relative to a fresh test delegation (see app.MultiStakingCoinA), so any
// one delegation's proportional share of the pool is tiny -- callers
// should pass a large amount so that share survives the reward
// calculation's integer truncation.
func (suite *KeeperTestSuite) allocateReward(amount math.Int) string {
	suite.ctx = suite.ctx.WithBlockHeight(suite.ctx.BlockHeight() + 1)

	bondDenom, err := suite.app.StakingKeeper.BondDenom(suite.ctx)
	suite.Require().NoError(err)

	rewardCoins := sdk.NewCoins(sdk.NewCoin(bondDenom, amount))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, minttypes.ModuleName, rewardCoins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToModule(suite.ctx, minttypes.ModuleName, distrtypes.ModuleName, rewardCoins))

	validator, err := suite.app.StakingKeeper.GetValidator(suite.ctx, suite.validator)
	suite.Require().NoError(err)
	suite.Require().NoError(suite.app.DistrKeeper.AllocateTokensToValidator(suite.ctx, validator, sdk.NewDecCoinsFromCoins(rewardCoins...)))

	return bondDenom
}

// TestClaimDelegationsFreshCarriesOverPendingReward covers the common (no
// merge) case: migrating must NOT pay out oldAddr's pending reward as a
// side effect of the admin's LinkAddress call. Instead newAddr inherits
// the exact reward-accrual ledger and can withdraw it later, on its own,
// for the full amount -- and oldAddr must never be able to claim anything
// again once its delegation is gone.
func (suite *KeeperTestSuite) TestClaimDelegationsFreshCarriesOverPendingReward() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()

	suite.delegate(oldAddr, math.NewInt(1_000_000_000_000))
	bondDenom := suite.allocateReward(math.NewInt(1_000_000_000))

	oldBalanceBefore := suite.app.BankKeeper.GetBalance(suite.ctx, oldAddr, bondDenom)
	newBalanceBefore := suite.app.BankKeeper.GetBalance(suite.ctx, newAddr, bondDenom)

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err := srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)
	// Linking only records where the address moved to. The
	// delegations come over in their own message.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	// Nothing paid out yet, to either address -- the reward is carried
	// over as a still-pending claim, not flushed.
	oldBalanceAfterLink := suite.app.BankKeeper.GetBalance(suite.ctx, oldAddr, bondDenom)
	newBalanceAfterLink := suite.app.BankKeeper.GetBalance(suite.ctx, newAddr, bondDenom)
	suite.Require().True(oldBalanceAfterLink.Equal(oldBalanceBefore))
	suite.Require().True(newBalanceAfterLink.Equal(newBalanceBefore))

	// oldAddr has no delegation left at all -- it can never claim again.
	_, err = suite.app.DistrKeeper.WithdrawDelegationRewards(suite.ctx, oldAddr, suite.validator)
	suite.Require().Error(err)

	// newAddr withdraws on its own, whenever it likes, and gets the full
	// amount that had accrued on oldAddr's delegation.
	withdrawn, err := suite.app.DistrKeeper.WithdrawDelegationRewards(suite.ctx, newAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(withdrawn.AmountOf(bondDenom).IsPositive())

	newBalanceAfterWithdraw := suite.app.BankKeeper.GetBalance(suite.ctx, newAddr, bondDenom)
	suite.Require().True(newBalanceAfterWithdraw.Amount.GT(newBalanceBefore.Amount))
}

// TestClaimDelegationsMergeFlushesRewardToNewAddress covers the merge case:
// unlike the fresh path above, two independent reward ledgers can't be
// combined losslessly, so migrating must flush oldAddr's pending reward
// immediately -- and it must still land on newAddr, never oldAddr.
func (suite *KeeperTestSuite) TestClaimDelegationsMergeFlushesRewardToNewAddress() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()

	suite.delegate(oldAddr, math.NewInt(1_000_000_000_000))
	suite.delegate(newAddr, math.NewInt(500_000_000_000))
	bondDenom := suite.allocateReward(math.NewInt(1_000_000_000))

	oldBalanceBefore := suite.app.BankKeeper.GetBalance(suite.ctx, oldAddr, bondDenom)
	newBalanceBefore := suite.app.BankKeeper.GetBalance(suite.ctx, newAddr, bondDenom)

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err := srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)
	// Linking only records where the address moved to. The
	// delegations come over in their own message.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	oldBalanceAfter := suite.app.BankKeeper.GetBalance(suite.ctx, oldAddr, bondDenom)
	newBalanceAfter := suite.app.BankKeeper.GetBalance(suite.ctx, newAddr, bondDenom)

	suite.Require().True(oldBalanceAfter.Equal(oldBalanceBefore), "the compromised old address must never receive a payout")
	suite.Require().True(newBalanceAfter.Amount.GT(newBalanceBefore.Amount), "the merge must flush the accrued reward to the new address immediately")
}

// TestClaimDelegationsFreshPreservesExactRewardAmount tightens the "some reward
// arrived" check in TestClaimDelegationsFreshCarriesOverPendingReward into an
// exact one: newAddr must withdraw precisely what a `distribution rewards`
// query against oldAddr would have shown one instant before the migration
// -- the same Querier.DelegationRewards RPC any wallet/CLI calls to preview
// a pending reward, not a hand-rolled substitute. This proves the
// carried-over DelegatorStartingInfo (PreviousPeriod, Stake, Height) is a
// lossless copy, not just "close enough".
//
// The query mutates the context it's handed (it calls
// IncrementValidatorPeriod for real, same as an actual withdrawal) -- in
// production that's harmless because ABCI query requests run against a
// context baseapp never commits back to app state. A keeper-level test has
// no such isolation, so CacheContext() recreates it by hand: the query runs
// for real, then its branch is discarded, leaving the ledger the actual
// migration below runs against untouched.
func (suite *KeeperTestSuite) TestClaimDelegationsFreshPreservesExactRewardAmount() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()

	suite.delegate(oldAddr, math.NewInt(1_000_000_000_000))
	bondDenom := suite.allocateReward(math.NewInt(1_000_000_000))

	previewCtx, _ := suite.ctx.CacheContext()
	querier := distrkeeper.NewQuerier(suite.app.DistrKeeper)
	preview, err := querier.DelegationRewards(previewCtx, &distrtypes.QueryDelegationRewardsRequest{
		DelegatorAddress: oldAddr.String(),
		ValidatorAddress: suite.validator.String(),
	})
	suite.Require().NoError(err)
	wantReward, _ := preview.Rewards.TruncateDecimal()
	suite.Require().True(wantReward.AmountOf(bondDenom).IsPositive())

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)
	// Linking only records where the address moved to. The
	// delegations come over in their own message.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	gotReward, err := suite.app.DistrKeeper.WithdrawDelegationRewards(suite.ctx, newAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(gotReward.Equal(wantReward),
		"newAddr should inherit exactly what a rewards query against oldAddr showed pre-migration, got %s want %s", gotReward, wantReward)
}

// TestClaimDelegationsSkipsValidatorSelfDelegation covers the safety check added
// to migrateOneDelegation: if old_address is itself a validator's operator
// account, that validator's self-delegation must be left exactly where it
// is, not migrated -- see migrateOneDelegation's doc comment for why
// (moving it would silently and permanently defeat MinSelfDelegation/
// jailing enforcement, since that check only fires for the operator
// address itself). Self-bond remediation is deliberately deferred to a
// separate follow-up, not handled by LinkAddress.
func (suite *KeeperTestSuite) TestClaimDelegationsSkipsValidatorSelfDelegation() {
	oldAddr := sdk.AccAddress(suite.validator)
	newAddr := testutil.GenAddress()

	selfDelBefore, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(selfDelBefore.Shares.IsPositive())

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)
	// Linking only records where the address moved to. The
	// delegations come over in their own message.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	// The self-delegation is untouched: still under oldAddr, same shares.
	selfDelAfter, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(selfDelAfter.Shares.Equal(selfDelBefore.Shares))

	// Nothing was created for newAddr on this validator.
	_, err = suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, suite.validator)
	suite.Require().True(errors.Is(err, stakingtypes.ErrNoDelegation))

	// The validator itself is unaffected -- still bonded, not jailed.
	validator, err := suite.app.StakingKeeper.GetValidator(suite.ctx, suite.validator)
	suite.Require().NoError(err)
	suite.Require().Equal(stakingtypes.Bonded, validator.Status)
	suite.Require().False(validator.Jailed)

	// The skip was surfaced, not silent.
	var found bool
	for _, event := range suite.ctx.EventManager().Events() {
		if event.Type != types.EventTypeSkippedSelfDelegation {
			continue
		}
		found = true
		for _, attr := range event.Attributes {
			switch attr.Key {
			case types.AttributeKeyOldAddress:
				suite.Require().Equal(oldAddr.String(), attr.Value)
			case types.AttributeKeyValidator:
				suite.Require().Equal(suite.validator.String(), attr.Value)
			}
		}
	}
	suite.Require().True(found, "expected an %s event", types.EventTypeSkippedSelfDelegation)
}

// TestLinkAddressesBatch covers the plural, batch form of LinkAddress: one
// message links several old_address/new_address pairs, each going through
// the exact same checks as a standalone LinkAddress call. Delegations are
// then claimed per address, which is the step the batch does not fold in.
func (suite *KeeperTestSuite) TestLinkAddressesBatch() {
	oldA, newA := testutil.GenAddress(), testutil.GenAddress()
	oldB, newB := testutil.GenAddress(), testutil.GenAddress()

	suite.delegate(oldA, math.NewInt(1_000_000_000_000))
	// oldB has no delegation at all -- exercises the no-op migration path
	// (MigrateDelegations returns early).

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldA, oldB)
	_, err := srv.LinkAddresses(suite.ctx, &types.MsgLinkAddresses{
		Admin: suite.admin,
		Links: []*types.LinkAddressPair{
			{OldAddress: oldA.String(), NewAddress: newA.String()},
			{OldAddress: oldB.String(), NewAddress: newB.String()},
		},
	})
	suite.Require().NoError(err)

	gotA, found := suite.app.ClaimKeeper.GetLink(suite.ctx, oldA)
	suite.Require().True(found)
	suite.Require().Equal(newA, gotA)
	gotB, found := suite.app.ClaimKeeper.GetLink(suite.ctx, oldB)
	suite.Require().True(found)
	suite.Require().Equal(newB, gotB)

	for _, old := range []sdk.AccAddress{oldA, oldB} {
		_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
			Admin:      suite.admin,
			OldAddress: old.String(),
		})
		suite.Require().NoError(err)
	}

	_, err = suite.app.StakingKeeper.GetDelegation(suite.ctx, oldA, suite.validator)
	suite.Require().True(errors.Is(err, stakingtypes.ErrNoDelegation))
	newDelA, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, newA, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(newDelA.Shares.IsPositive())
}

// TestLinkAddressesFailsAtomically covers what happens when one pair in a
// batch is invalid: the message must fail as a whole, not apply the pairs
// that came before the bad one and skip the rest. This module doesn't
// implement that rollback itself -- runMsgs (baseapp/baseapp.go) wraps an
// entire transaction, msg included, in one branched store and only writes
// it back if every message returns nil, so a real transaction gets this
// for free. A raw keeper-level test bypasses that wrapping, so it's
// reproduced by hand here with CacheContext to prove the property the real
// call site relies on: the earlier, "successful" pair is visible on the
// branch runMsgs would have (attemptCtx below) but never reaches the state
// anyone else can observe once the branch is discarded on error.
func (suite *KeeperTestSuite) TestLinkAddressesFailsAtomically() {
	oldA, newA := testutil.GenAddress(), testutil.GenAddress()
	oldB := testutil.GenAddress()
	// Pre-link oldB under the real ctx so the second pair in the batch
	// fails with "already linked".
	suite.Require().NoError(suite.app.ClaimKeeper.SetLink(suite.ctx, oldB, testutil.GenAddress()))

	attemptCtx, _ := suite.ctx.CacheContext()
	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldA, oldB)
	_, err := srv.LinkAddresses(attemptCtx, &types.MsgLinkAddresses{
		Admin: suite.admin,
		Links: []*types.LinkAddressPair{
			{OldAddress: oldA.String(), NewAddress: newA.String()},
			{OldAddress: oldB.String(), NewAddress: testutil.GenAddress().String()},
		},
	})
	suite.Require().ErrorContains(err, "already linked")

	// The loop really did apply the first pair before hitting the second,
	// failing one -- this module does not skip ahead or pre-validate the
	// whole batch before applying anything.
	suite.Require().True(suite.app.ClaimKeeper.IsLinked(attemptCtx, oldA))

	// But since attemptCtx's branch was never written back (exactly what
	// happens to runMsgs' branch when a message returns an error), nothing
	// from this failed attempt is visible on suite.ctx.
	suite.Require().False(suite.app.ClaimKeeper.IsLinked(suite.ctx, oldA))
}

// A batch with one address that is not blacklisted is refused as a whole.
func (suite *KeeperTestSuite) TestLinkAddressesRefusesAnAddressNotBlacklisted() {
	leaked, notLeaked := testutil.GenAddress(), testutil.GenAddress()
	suite.leak(leaked)

	attemptCtx, _ := suite.ctx.CacheContext()
	_, err := keeper.NewMsgServerImpl(suite.app.ClaimKeeper).LinkAddresses(attemptCtx, &types.MsgLinkAddresses{
		Admin: suite.admin,
		Links: []*types.LinkAddressPair{
			{OldAddress: leaked.String(), NewAddress: testutil.GenAddress().String()},
			{OldAddress: notLeaked.String(), NewAddress: testutil.GenAddress().String()},
		},
	})
	suite.Require().ErrorContains(err, "is not blacklisted")
	suite.Require().False(suite.app.ClaimKeeper.IsLinked(suite.ctx, leaked))
	suite.Require().False(suite.app.ClaimKeeper.IsLinked(suite.ctx, notLeaked))
}

// TestClaimDelegationsLeavesAssetAuthorizationAlone pins where this module
// stops. If the migrated stake's denom is a permissioned x/asset Token, the
// new address arrives holding it and still not on the Token's authorized
// list -- so it cannot move it until that Token's manager says so.
//
// Not an oversight. The authorized list answers to the Token's manager, and
// x/asset's MsgAuthorizeAddress is signed by that manager; the claim admin
// does not hold that signature and should not be able to forge it by
// writing into another module's permission state. The recovery is finished
// off by the manager submitting MsgAuthorizeAddress -- in the same
// transaction, if the two want it to land together.
func (suite *KeeperTestSuite) TestClaimDelegationsLeavesAssetAuthorizationAlone() {
	oldAddr := testutil.GenAddress()
	newAddr := testutil.GenAddress()

	token := assettypes.NewToken("Ario", multiStakingCoinDenom, "1000000000000000000000000", suite.admin, true)
	suite.Require().NoError(suite.app.AssetKeeper.Token.Set(suite.ctx, assettypes.TokenKey(multiStakingCoinDenom), token))

	suite.delegate(oldAddr, math.NewInt(1_000_000_000_000))

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err := srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	// The stake moved...
	newDel, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(newDel.Shares.IsPositive())

	// ...and x/asset's permission state was not touched on the way.
	suite.Require().False(suite.app.AssetKeeper.IsAddressAuthorizedToSend(suite.ctx, multiStakingCoinDenom, newAddr))
}

func (suite *KeeperTestSuite) TestLinkAddressDoesNotMigrateDelegations() {
	oldAddr, newAddr := testutil.GenAddress(), testutil.GenAddress()
	suite.delegate(oldAddr, math.NewInt(1_000_000_000_000))

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err := srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin:      suite.admin,
		OldAddress: oldAddr.String(),
		NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)

	// Still exactly where it was.
	oldDel, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(oldDel.Shares.IsPositive())

	_, err = suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, suite.validator)
	suite.Require().True(errors.Is(err, stakingtypes.ErrNoDelegation))

	_, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(newAddr.String(), suite.validator.String()))
	suite.Require().False(found)
}

// TestEveryMsgIsAdminGated walks the whole Msg service with a signer that
// is not the admin. The module has no governance route and no self-service
// route; the admin is the only authority there is, and that has to hold
// for every message, not just the ones that obviously move funds.
func (suite *KeeperTestSuite) TestEveryMsgIsAdminGated() {
	oldAddr, newAddr := testutil.GenAddress(), testutil.GenAddress()
	suite.link(oldAddr, newAddr)
	notAdmin := testutil.GenAddress().String()

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	calls := map[string]func() error{
		"LinkAddress": func() error {
			_, err := srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
				Admin: notAdmin, OldAddress: testutil.GenAddress().String(), NewAddress: testutil.GenAddress().String(),
			})
			return err
		},
		"UnlinkAddress": func() error {
			_, err := srv.UnlinkAddress(suite.ctx, &types.MsgUnlinkAddress{Admin: notAdmin, OldAddress: oldAddr.String()})
			return err
		},
		"LinkAddresses": func() error {
			_, err := srv.LinkAddresses(suite.ctx, &types.MsgLinkAddresses{
				Admin: notAdmin,
				Links: []*types.LinkAddressPair{{OldAddress: testutil.GenAddress().String(), NewAddress: testutil.GenAddress().String()}},
			})
			return err
		},
		"ClaimDelegations": func() error {
			_, err := srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{Admin: notAdmin, OldAddress: oldAddr.String()})
			return err
		},
		"MigrateBankBalance": func() error {
			_, err := srv.MigrateBankBalance(suite.ctx, &types.MsgMigrateBankBalance{
				Admin: notAdmin, OldAddress: oldAddr.String(),
			})
			return err
		},
		"ClaimTokens": func() error {
			_, err := srv.ClaimTokens(suite.ctx, &types.MsgClaimTokens{
				Admin: notAdmin, OldAddress: oldAddr.String(), Erc20Contracts: []string{"0x0000000000000000000000000000000000000001"},
			})
			return err
		},
	}

	for name, call := range calls {
		suite.Run(name, func() {
			suite.Require().ErrorContains(call(), "invalid admin")
		})
	}
}

// TestClaimDelegationsLeavesOrphanedLockBehind pins what happens to a
// MultiStakingLock whose native delegation no longer exists: nothing. The
// lock stays on the old address, the coins behind it stay in the
// multi-staking module account, and the claim reports success anyway.
//
// This is not hypothetical. Real mainnet has five of them among frozen
// addresses, worth 19.998 RIO and 124 RST between them. The clearest one
// is a redelegation residue: the lock records escrowed coin 1:1 and a
// downtime slash never touches it, while the delegation's token value
// drops by the slash fraction. Redelegating moves the delegation's value,
// multi-staking subtracts exactly that from the lock rather than zeroing
// it, and the slashed-away 0.01% is left behind as a lock with no
// delegation pointing at it.
//
// MigrateDelegations iterates delegations, so such a lock is never
// visited. Reaching it would mean iterating locks instead, which is a
// different traversal with its own failure modes -- see x/claim/README.md.
func (suite *KeeperTestSuite) TestClaimDelegationsLeavesOrphanedLockBehind() {
	oldAddr, newAddr := testutil.GenAddress(), testutil.GenAddress()
	healthy := suite.validator
	stranded := suite.createTestValidator(multiStakingCoinDenom)

	// One good position, and one that will be left holding only a lock --
	// the same shape as the real mainnet addresses, which each have many
	// working delegations plus one orphan.
	suite.delegateTo(oldAddr, healthy, math.NewInt(1_000_000_000_000))
	suite.delegateTo(oldAddr, stranded, math.NewInt(500_000_000_000))

	// Strip the native delegation but leave the lock, which is the state a
	// slashed redelegation leaves behind.
	strandedDel, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldAddr, stranded)
	suite.Require().NoError(err)
	suite.Require().NoError(suite.app.StakingKeeper.RemoveDelegation(suite.ctx, strandedDel))

	orphan, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(oldAddr.String(), stranded.String()))
	suite.Require().True(found, "fixture assumption broken: the lock should outlive the delegation")

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	suite.leak(oldAddr)
	_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
		Admin: suite.admin, OldAddress: oldAddr.String(), NewAddress: newAddr.String(),
	})
	suite.Require().NoError(err)

	// The claim succeeds. It does not warn, and it does not fail.
	_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{
		Admin: suite.admin, OldAddress: oldAddr.String(),
	})
	suite.Require().NoError(err)

	// The healthy position moved, lock and all.
	_, err = suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, healthy)
	suite.Require().NoError(err)
	_, found = suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(newAddr.String(), healthy.String()))
	suite.Require().True(found)

	// The orphan did not. It is still keyed to the old, frozen address,
	// with the same amount as before.
	stillOld, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(oldAddr.String(), stranded.String()))
	suite.Require().True(found, "the orphaned lock should still be on the old address")
	suite.Require().True(stillOld.LockedCoin.Amount.Equal(orphan.LockedCoin.Amount))

	// And nothing was created for the new address to claim it with.
	_, found = suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(newAddr.String(), stranded.String()))
	suite.Require().False(found, "the new address should have no lock for the stranded validator")
}

// TestTwoOldAddressesOneNewAddress: a holder who leaked two wallets links
// both to one new address with two LinkAddress messages. Bank coins and
// delegations from both end up on that address; the second delegation claim
// takes the merge path into the delegation the first one created.
func (suite *KeeperTestSuite) TestTwoOldAddressesOneNewAddress() {
	oldA, oldB, newAddr := testutil.GenAddress(), testutil.GenAddress(), testutil.GenAddress()
	amountA, amountB := math.NewInt(1_000_000_000_000), math.NewInt(500_000_000_000)

	suite.fund(oldA, math.NewInt(100))
	suite.fund(oldB, math.NewInt(250))
	suite.delegate(oldA, amountA)
	suite.delegate(oldB, amountB)

	delA, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldA, suite.validator)
	suite.Require().NoError(err)
	delB, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, oldB, suite.validator)
	suite.Require().NoError(err)
	wantShares := delA.Shares.Add(delB.Shares)

	srv := keeper.NewMsgServerImpl(suite.app.ClaimKeeper)
	for _, old := range []sdk.AccAddress{oldA, oldB} {
		suite.leak(old)
		_, err = srv.LinkAddress(suite.ctx, &types.MsgLinkAddress{
			Admin: suite.admin, OldAddress: old.String(), NewAddress: newAddr.String(),
		})
		suite.Require().NoError(err, "linking %s to the shared new address", old)
	}

	for _, old := range []sdk.AccAddress{oldA, oldB} {
		_, err = srv.MigrateBankBalance(suite.ctx, &types.MsgMigrateBankBalance{Admin: suite.admin, OldAddress: old.String()})
		suite.Require().NoError(err)
		_, err = srv.ClaimDelegations(suite.ctx, &types.MsgClaimDelegations{Admin: suite.admin, OldAddress: old.String()})
		suite.Require().NoError(err)
	}

	suite.Require().Equal(math.NewInt(350), suite.balance(newAddr))

	newDel, err := suite.app.StakingKeeper.GetDelegation(suite.ctx, newAddr, suite.validator)
	suite.Require().NoError(err)
	suite.Require().True(newDel.Shares.Equal(wantShares), "shares from both old addresses")

	lock, found := suite.app.MultiStakingKeeper.GetMultiStakingLock(suite.ctx,
		multistakingtypes.MultiStakingLockID(newAddr.String(), suite.validator.String()))
	suite.Require().True(found)
	suite.Require().True(lock.LockedCoin.Amount.Equal(amountA.Add(amountB)))

	for _, old := range []sdk.AccAddress{oldA, oldB} {
		suite.Require().True(suite.balance(old).IsZero())
		_, err = suite.app.StakingKeeper.GetDelegation(suite.ctx, old, suite.validator)
		suite.Require().Error(err, "old delegation is gone")
	}
}
