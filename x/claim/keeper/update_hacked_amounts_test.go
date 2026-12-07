package keeper_test

import (
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/realiotech/realio-network/testutil"
	"github.com/realiotech/realio-network/x/claim/keeper"
	"github.com/realiotech/realio-network/x/claim/types"
)

func (suite *KeeperTestSuite) updateHackedAmounts(msg *types.MsgUpdateHackedAmounts) error {
	_, err := keeper.NewMsgServerImpl(suite.app.ClaimKeeper).UpdateHackedAmounts(suite.ctx, msg)
	return err
}

func (suite *KeeperTestSuite) entry(addr sdk.AccAddress, amount int64) types.HackedAmountEntry {
	return types.HackedAmountEntry{OldAddress: addr.String(), Amount: coins(amount)}
}

func (suite *KeeperTestSuite) authority() string {
	return suite.app.ClaimKeeper.GetAuthority()
}

func (suite *KeeperTestSuite) hacked(addr sdk.AccAddress) sdk.Coins {
	got, err := suite.app.ClaimKeeper.GetHackedAmount(suite.ctx, addr)
	suite.Require().NoError(err)
	return got
}

// The authority is the x/gov module account, so only a passed proposal can
// reach the message.
func (suite *KeeperTestSuite) TestUpdateHackedAmountsAuthorityIsGov() {
	suite.Require().Equal(
		suite.app.AccountKeeper.GetModuleAddress("gov").String(),
		suite.authority(),
	)
}

func (suite *KeeperTestSuite) TestUpdateHackedAmounts() {
	a, b, c := testutil.GenAddress(), testutil.GenAddress(), testutil.GenAddress()
	suite.owe(a, 100)
	suite.owe(b, 200)
	suite.owe(c, 300)

	suite.Require().NoError(suite.updateHackedAmounts(&types.MsgUpdateHackedAmounts{
		Authority: suite.authority(),
		Updates:   []types.HackedAmountEntry{suite.entry(a, 150), suite.entry(b, 5)},
	}))

	suite.Require().Equal(coins(150), suite.hacked(a), "replaced, not added to")
	suite.Require().Equal(coins(5), suite.hacked(b), "it may go down as well as up")
	suite.Require().Equal(coins(300), suite.hacked(c), "an address not named is untouched")
}

func (suite *KeeperTestSuite) TestUpdateHackedAmountsReplacesEveryDenom() {
	a := testutil.GenAddress()
	suite.Require().NoError(suite.app.ClaimKeeper.SetHackedAmount(suite.ctx, a,
		sdk.NewCoins(sdk.NewInt64Coin("ario", 5), sdk.NewInt64Coin("arst", 7))))

	suite.Require().NoError(suite.updateHackedAmounts(&types.MsgUpdateHackedAmounts{
		Authority: suite.authority(),
		Updates:   []types.HackedAmountEntry{suite.entry(a, 9)},
	}))

	suite.Require().Equal(coins(9), suite.hacked(a), "the denom left out of the new amount does not linger")
}

func (suite *KeeperTestSuite) TestUpdateHackedAmountsValidation() {
	a, b, unrecorded := testutil.GenAddress(), testutil.GenAddress(), testutil.GenAddress()
	attacker := suite.setupAttacker(math.NewInt(1))
	suite.owe(a, 100)
	suite.owe(b, 200)

	cases := []struct {
		name string
		msg  *types.MsgUpdateHackedAmounts
		err  string
	}{
		{
			"admin is not the authority",
			&types.MsgUpdateHackedAmounts{Authority: suite.admin, Updates: []types.HackedAmountEntry{suite.entry(a, 1)}},
			"invalid authority",
		},
		{
			"stranger is not the authority",
			&types.MsgUpdateHackedAmounts{Authority: testutil.GenAddress().String(), Updates: []types.HackedAmountEntry{suite.entry(a, 1)}},
			"invalid authority",
		},
		{
			"nothing to update",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority()},
			"must not be empty",
		},
		{
			"bad address",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority(), Updates: []types.HackedAmountEntry{{OldAddress: "nope", Amount: coins(1)}}},
			"invalid",
		},
		{
			"empty amount",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority(), Updates: []types.HackedAmountEntry{{OldAddress: a.String()}}},
			"must be valid and not empty",
		},
		{
			"unsorted amount",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority(), Updates: []types.HackedAmountEntry{{
				OldAddress: a.String(),
				Amount:     sdk.Coins{sdk.NewInt64Coin("bbb", 1), sdk.NewInt64Coin("aaa", 1)},
			}}},
			"must be valid and not empty",
		},
		{
			"address with no record",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority(), Updates: []types.HackedAmountEntry{suite.entry(unrecorded, 1)}},
			"no hacked amount recorded",
		},
		{
			"same address twice",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority(), Updates: []types.HackedAmountEntry{suite.entry(a, 1), suite.entry(a, 2)}},
			"more than once",
		},
		{
			"attacker",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority(), Updates: []types.HackedAmountEntry{suite.entry(attacker, 1)}},
			"is the attacker",
		},
		{
			"one bad entry rejects the valid ones with it",
			&types.MsgUpdateHackedAmounts{Authority: suite.authority(), Updates: []types.HackedAmountEntry{suite.entry(a, 1), suite.entry(unrecorded, 1)}},
			"no hacked amount recorded",
		},
	}
	for _, tc := range cases {
		suite.Run(tc.name, func() {
			suite.Require().ErrorContains(suite.updateHackedAmounts(tc.msg), tc.err)
		})
	}

	// None of the rejected messages changed anything, and none created a record.
	suite.Require().Equal(coins(100), suite.hacked(a))
	suite.Require().Equal(coins(200), suite.hacked(b))
	suite.Require().True(suite.hacked(unrecorded).IsZero())
}

// The point of the message: the corrected figure is what gets paid.
func (suite *KeeperTestSuite) TestUpdatedHackedAmountIsWhatIsPaid() {
	oldAddr, newAddr := testutil.GenAddress(), testutil.GenAddress()
	suite.setupAttacker(math.NewInt(1_000))
	suite.owe(oldAddr, 100) // the figure the upgrade recorded
	suite.link(oldAddr, newAddr)

	suite.Require().NoError(suite.updateHackedAmounts(&types.MsgUpdateHackedAmounts{
		Authority: suite.authority(),
		Updates:   []types.HackedAmountEntry{suite.entry(oldAddr, 250)}, // governance corrects it
	}))

	res, err := keeper.NewMsgServerImpl(suite.app.ClaimKeeper).MigrateBankBalance(suite.ctx,
		&types.MsgMigrateBankBalance{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().NoError(err)
	suite.Require().Equal(math.NewInt(250), res.ClaimedFromAttacker.AmountOf(multiStakingCoinDenom))
	suite.Require().Equal(math.NewInt(250), suite.balance(newAddr))
}

// A paid record is deleted, so a later update cannot make the victim be paid
// a second time.
func (suite *KeeperTestSuite) TestUpdateCannotRepayAPaidVictim() {
	oldAddr, newAddr := testutil.GenAddress(), testutil.GenAddress()
	suite.setupAttacker(math.NewInt(1_000))
	suite.owe(oldAddr, 100)
	suite.link(oldAddr, newAddr)

	_, err := keeper.NewMsgServerImpl(suite.app.ClaimKeeper).MigrateBankBalance(suite.ctx,
		&types.MsgMigrateBankBalance{Admin: suite.admin, OldAddress: oldAddr.String()})
	suite.Require().NoError(err)
	suite.Require().Equal(math.NewInt(100), suite.balance(newAddr))

	suite.Require().ErrorContains(suite.updateHackedAmounts(&types.MsgUpdateHackedAmounts{
		Authority: suite.authority(),
		Updates:   []types.HackedAmountEntry{suite.entry(oldAddr, 500)},
	}), "already paid")
}

// A passed proposal runs the message through the app's router, signed by the
// gov module account. This is the path that has to work on chain.
func (suite *KeeperTestSuite) TestUpdateHackedAmountsRunsThroughTheRouter() {
	a := testutil.GenAddress()
	suite.owe(a, 10)
	msg := &types.MsgUpdateHackedAmounts{
		Authority: suite.authority(),
		Updates:   []types.HackedAmountEntry{suite.entry(a, 42)},
	}

	signers, _, err := suite.app.AppCodec().GetMsgV1Signers(msg)
	suite.Require().NoError(err)
	suite.Require().Equal([][]byte{suite.app.AccountKeeper.GetModuleAddress("gov")}, signers)

	handler := suite.app.MsgServiceRouter().Handler(msg)
	suite.Require().NotNil(handler, "the message is registered with the router")
	_, err = handler(suite.ctx, msg)
	suite.Require().NoError(err)
	suite.Require().Equal(coins(42), suite.hacked(a))
}
