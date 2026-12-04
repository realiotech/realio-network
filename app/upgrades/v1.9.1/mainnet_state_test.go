package v191_test

import (
	"fmt"
	"math/big"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/cosmos/evm/contracts"
	erc20types "github.com/cosmos/evm/x/erc20/types"
	ibcwasmtypes "github.com/cosmos/ibc-go/modules/light-clients/08-wasm/v10/types"
	ethcommon "github.com/ethereum/go-ethereum/common"

	multistakingtypes "github.com/realio-tech/multi-staking-module/x/multi-staking/types"

	"github.com/realiotech/realio-network/app"
	v191 "github.com/realiotech/realio-network/app/upgrades/v1.9.1"
	"github.com/realiotech/realio-network/testutil"
	realionetworktypes "github.com/realiotech/realio-network/types"
	"github.com/realiotech/realio-network/x/claim/keeper"
	claimtypes "github.com/realiotech/realio-network/x/claim/types"
)

// dstrxContract is the only ERC-20 registered with x/erc20 on mainnet with
// real bytecode, so the only token MsgClaimTokens can sweep there.
const dstrxContract = "0xb841F365D5221Bed66d60E69094418D8C2aa5A44"

// mainnetExportEnv names an export of mainnet to run on instead of the
// committed fixture, so a fresh export can be used without committing it.
const mainnetExportEnv = "REALIO_MAINNET_EXPORT"

// mainnetExport is the export TestMainnetStateEveryoneRecovers runs on.
func mainnetExport() string {
	if path := os.Getenv(mainnetExportEnv); path != "" {
		return path
	}
	return mainnetFixture
}

// delegationSnapshot is one delegation of a victim, with everything the
// claim has to carry over to the new address.
type delegationSnapshot struct {
	validator sdk.ValAddress
	shares    math.LegacyDec
	rewards   sdk.DecCoins
	lock      string // "" if the delegation has no multi-staking lock
	// self is the validator's own operator bond, which a claim leaves in place.
	self bool
}

// victimSnapshot is what one address holds before its claim.
type victimSnapshot struct {
	addr     sdk.AccAddress
	balances sdk.Coins
	dels     []delegationSnapshot
	dstrx    *big.Int
	hacked   sdk.Coins
}

func (v victimSnapshot) hasAssets() bool {
	return !v.balances.IsZero() || len(v.dels) > 0 || v.dstrx.Sign() > 0 || !v.hacked.IsZero()
}

// rewardsOf is the pending reward of one delegation, read on a throwaway
// branch because the query closes a distribution period.
func rewardsOf(t *testing.T, realioApp *app.RealioNetwork, ctx sdk.Context, del sdk.AccAddress, val sdk.ValAddress) sdk.DecCoins {
	t.Helper()
	branch, _ := ctx.CacheContext()
	res, err := distrkeeper.NewQuerier(realioApp.DistrKeeper).DelegationRewards(branch, &distrtypes.QueryDelegationRewardsRequest{
		DelegatorAddress: del.String(),
		ValidatorAddress: val.String(),
	})
	require.NoError(t, err)
	return res.Rewards
}

func lockOf(realioApp *app.RealioNetwork, ctx sdk.Context, del sdk.AccAddress, val sdk.ValAddress) (string, bool) {
	lock, found := realioApp.MultiStakingKeeper.GetMultiStakingLock(ctx,
		multistakingtypes.MultiStakingLockID(del.String(), val.String()))
	if !found {
		return "", false
	}
	return lock.LockedCoin.String(), true
}

func dstrxBalance(realioApp *app.RealioNetwork, ctx sdk.Context, addr sdk.AccAddress) *big.Int {
	return realioApp.Erc20Keeper.BalanceOf(ctx, contracts.ERC20MinterBurnerDecimalsContract.ABI,
		ethcommon.HexToAddress(dstrxContract), ethcommon.BytesToAddress(addr.Bytes()))
}

func snapshotVictim(t *testing.T, realioApp *app.RealioNetwork, ctx sdk.Context, addr sdk.AccAddress) victimSnapshot {
	t.Helper()
	v := victimSnapshot{
		addr:     addr,
		balances: realioApp.BankKeeper.GetAllBalances(ctx, addr),
		dstrx:    dstrxBalance(realioApp, ctx, addr),
	}
	hacked, err := realioApp.ClaimKeeper.GetHackedAmount(ctx, addr)
	require.NoError(t, err)
	v.hacked = hacked

	dels, err := realioApp.StakingKeeper.GetDelegatorDelegations(ctx, addr, ^uint16(0))
	require.NoError(t, err)
	for _, d := range dels {
		val, err := sdk.ValAddressFromBech32(d.ValidatorAddress)
		require.NoError(t, err)
		lock, _ := lockOf(realioApp, ctx, addr, val)
		v.dels = append(v.dels, delegationSnapshot{
			validator: val,
			shares:    d.Shares,
			rewards:   rewardsOf(t, realioApp, ctx, addr, val),
			lock:      lock,
			self:      sdk.AccAddress(val).Equals(addr),
		})
	}
	return v
}

// chainTotals captures the figures a claim must leave exactly as they were:
// supply, the pools that back stake and rewards, and each validator's stake,
// power and outstanding rewards. Values are strings so they compare exactly.
func chainTotals(t *testing.T, realioApp *app.RealioNetwork, ctx sdk.Context) map[string]string {
	t.Helper()
	totals := map[string]string{}

	supply, _, err := realioApp.BankKeeper.GetPaginatedTotalSupply(ctx, &query.PageRequest{Limit: 1_000})
	require.NoError(t, err)
	totals["supply"] = supply.String()

	for _, module := range []string{
		stakingtypes.BondedPoolName, stakingtypes.NotBondedPoolName,
		distrtypes.ModuleName, multistakingtypes.ModuleName,
	} {
		totals["module/"+module] = realioApp.BankKeeper.GetAllBalances(ctx, authtypes.NewModuleAddress(module)).String()
	}

	validators, err := realioApp.StakingKeeper.GetAllValidators(ctx)
	require.NoError(t, err)
	for _, val := range validators {
		valAddr, err := sdk.ValAddressFromBech32(val.OperatorAddress)
		require.NoError(t, err)
		power, err := realioApp.StakingKeeper.GetLastValidatorPower(ctx, valAddr)
		require.NoError(t, err)
		outstanding, err := realioApp.DistrKeeper.GetValidatorOutstandingRewards(ctx, valAddr)
		require.NoError(t, err)
		totals["validator/"+val.OperatorAddress] = fmt.Sprintf("tokens=%s shares=%s power=%d outstanding=%s",
			val.Tokens, val.DelegatorShares, power, outstanding.Rewards)
	}
	return totals
}

// TestMainnetStateEveryoneRecovers runs the whole recovery on the real
// mainnet export, for every address that holds anything: the v1.9.1 upgrade,
// then a link and the three claims for each victim. It checks that each
// holder ends with every coin, every delegation and lock, every pending
// reward and every DSTRX, that the attacker's pool pays out to exactly zero,
// and that supply, pools and validator power did not move.
//
// The export (app/testdata/mainnet_genesis.json) is mainnet at height
// 20,855,576 on app v1.8.0, not the live chain. Replace it with a fresh export
// taken just before v1.9.1 is proposed and this test answers for the state
// that will actually be upgraded; REALIO_MAINNET_EXPORT runs it on another file
// without replacing this one.
func TestMainnetStateEveryoneRecovers(t *testing.T) {
	admin := testutil.GenAddress()
	withClaimConfig(t, &v191.MainnetClaim, v191.ClaimConfig{
		Admin:      admin.String(),
		Attacker:   v191.MainnetClaim.Attacker,
		InflowsCSV: v191.MainnetClaim.InflowsCSV,
	})

	// Exports made through a local node can carry a made-up chain ID, so the
	// chain ID is always set to mainnet's, which is what picks its claim
	// configuration.
	t.Logf("running on %s", mainnetExport())
	realioApp, ctx := setup(t, mainnetExport(), realionetworktypes.MainnetChainID+"-1", []string{
		erc20types.ModuleName, wasmtypes.ModuleName, ibcwasmtypes.ModuleName, "claim",
	})
	t.Logf("export height %d", ctx.BlockHeight())

	// ---- the upgrade moves no funds ----
	beforeUpgrade := chainTotals(t, realioApp, ctx)
	ctx, err := apply(t, realioApp, ctx)
	require.NoError(t, err)
	afterUpgrade := chainTotals(t, realioApp, ctx)
	require.Equal(t, beforeUpgrade, afterUpgrade, "the v1.9.1 upgrade changed supply, pools or validators")

	// ---- who is a victim ----
	require.NotEmpty(t, realioApp.Erc20Keeper.GetTokenPairID(ctx, dstrxContract), "DSTRX is registered with x/erc20")

	attacker, ok := realioApp.ClaimKeeper.GetAttacker(ctx)
	require.True(t, ok)
	require.True(t, realioApp.BlacklistKeeper.IsBlacklisted(ctx, attacker), "the attacker is frozen")
	attackerBefore := realioApp.BankKeeper.GetAllBalances(ctx, attacker)

	blacklisted, err := realioApp.BlacklistKeeper.GetAllBlacklisted(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, blacklisted)

	// Every blacklisted address, plus every address the attacker took from
	// that was not blacklisted, minus the attacker itself.
	candidates := map[string]sdk.AccAddress{}
	for _, bech := range blacklisted {
		candidates[bech] = sdk.MustAccAddressFromBech32(bech)
	}
	recorded, err := realioApp.ClaimKeeper.GetAllHackedAmounts(ctx)
	require.NoError(t, err)
	for _, h := range recorded {
		candidates[h.Address] = sdk.MustAccAddressFromBech32(h.Address)
	}
	delete(candidates, attacker.String())

	order := make([]string, 0, len(candidates))
	for bech := range candidates {
		order = append(order, bech)
	}
	sort.Strings(order)

	var victims []victimSnapshot
	for _, bech := range order {
		if v := snapshotVictim(t, realioApp, ctx, candidates[bech]); v.hasAssets() {
			victims = append(victims, v)
		}
	}
	require.NotEmpty(t, victims)

	// ---- claim everything, for everyone ----
	srv := keeper.NewMsgServerImpl(realioApp.ClaimKeeper)
	recovery := make(map[string]sdk.AccAddress, len(victims))
	for _, v := range victims {
		newAddr := testutil.GenAddress()
		recovery[v.addr.String()] = newAddr

		_, err := srv.LinkAddress(ctx, &claimtypes.MsgLinkAddress{
			Admin: admin.String(), OldAddress: v.addr.String(), NewAddress: newAddr.String(),
		})
		require.NoError(t, err, "linking %s", v.addr)
		_, err = srv.MigrateBankBalance(ctx, &claimtypes.MsgMigrateBankBalance{Admin: admin.String(), OldAddress: v.addr.String()})
		require.NoError(t, err, "bank claim for %s", v.addr)
		if len(v.dels) > 0 {
			_, err = srv.ClaimDelegations(ctx, &claimtypes.MsgClaimDelegations{Admin: admin.String(), OldAddress: v.addr.String()})
			require.NoError(t, err, "delegation claim for %s", v.addr)
		}
		if v.dstrx.Sign() > 0 {
			_, err = srv.ClaimTokens(ctx, &claimtypes.MsgClaimTokens{
				Admin: admin.String(), OldAddress: v.addr.String(), Erc20Contracts: []string{dstrxContract},
			})
			require.NoError(t, err, "DSTRX claim for %s", v.addr)
		}
	}

	// ---- every holder has everything back ----
	var stats struct{ bank, delegators, delegations, locks, selfBonds, dstrx int }
	paid := sdk.NewCoins()
	for _, v := range victims {
		newAddr := recovery[v.addr.String()]
		label := v.addr.String()

		// Bank: nothing is left on the old address, and the new one holds
		// the whole balance plus what the attacker took.
		require.True(t, realioApp.BankKeeper.SpendableCoins(ctx, v.addr).IsZero(), "%s still holds spendable coins", label)
		require.Equal(t, v.balances.Add(v.hacked...).String(), realioApp.BankKeeper.GetAllBalances(ctx, newAddr).String(),
			"%s: new address does not hold its whole balance plus its payout", label)
		paid = paid.Add(v.hacked...)
		if !v.balances.IsZero() {
			stats.bank++
		}

		// Delegations, their multi-staking locks and their pending rewards.
		if len(v.dels) > 0 {
			stats.delegators++
		}
		for _, d := range v.dels {
			if d.self {
				// A validator's own bond is left exactly where it was.
				stats.selfBonds++
				kept, err := realioApp.StakingKeeper.GetDelegation(ctx, v.addr, d.validator)
				require.NoError(t, err, "%s: self-bond was moved", label)
				require.True(t, kept.Shares.Equal(d.shares))
				_, err = realioApp.StakingKeeper.GetDelegation(ctx, newAddr, d.validator)
				require.Error(t, err, "%s: self-bond reached the new address", label)
				continue
			}

			stats.delegations++
			moved, err := realioApp.StakingKeeper.GetDelegation(ctx, newAddr, d.validator)
			require.NoError(t, err, "%s: delegation to %s did not arrive", label, d.validator)
			require.True(t, moved.Shares.Equal(d.shares), "%s: shares to %s changed", label, d.validator)
			_, err = realioApp.StakingKeeper.GetDelegation(ctx, v.addr, d.validator)
			require.Error(t, err, "%s: delegation to %s was left behind", label, d.validator)

			require.Equal(t, d.rewards.String(), rewardsOf(t, realioApp, ctx, newAddr, d.validator).String(),
				"%s: pending reward on %s changed", label, d.validator)

			gotLock, _ := lockOf(realioApp, ctx, newAddr, d.validator)
			require.Equal(t, d.lock, gotLock, "%s: multi-staking lock on %s changed", label, d.validator)
			if d.lock != "" {
				stats.locks++
				_, oldFound := lockOf(realioApp, ctx, v.addr, d.validator)
				require.False(t, oldFound, "%s: lock on %s was left behind", label, d.validator)
			}
		}

		// ERC-20.
		if v.dstrx.Sign() > 0 {
			stats.dstrx++
			require.Zero(t, dstrxBalance(realioApp, ctx, v.addr).Sign(), "%s: DSTRX left on the old address", label)
			require.Zero(t, v.dstrx.Cmp(dstrxBalance(realioApp, ctx, newAddr)), "%s: DSTRX did not all arrive", label)
		}
	}

	// ---- the attacker's pool pays out to exactly zero ----
	require.Equal(t, attackerBefore.Sub(paid...).String(), realioApp.BankKeeper.GetAllBalances(ctx, attacker).String())
	require.True(t, realioApp.BankKeeper.GetAllBalances(ctx, attacker).IsZero(), "the attacker should be emptied exactly")
	left, err := realioApp.ClaimKeeper.GetAllHackedAmounts(ctx)
	require.NoError(t, err)
	require.Empty(t, left, "every recorded amount was paid")
	require.True(t, realioApp.BankKeeper.GetAllBalances(ctx, authtypes.NewModuleAddress(claimtypes.ModuleName)).IsZero(),
		"nothing stays in the claim module account")

	// ---- nothing else moved ----
	require.Equal(t, afterUpgrade, chainTotals(t, realioApp, ctx),
		"claims changed supply, pools, validator stake or outstanding rewards")

	// ---- the new addresses can withdraw every reward the old ones had ----
	withdrawn := sdk.NewCoins()
	for _, v := range victims {
		newAddr := recovery[v.addr.String()]
		for _, d := range v.dels {
			if d.self {
				continue
			}
			got, err := realioApp.DistrKeeper.WithdrawDelegationRewards(ctx, newAddr, d.validator)
			require.NoError(t, err, "%s: withdrawing from %s", v.addr, d.validator)
			want, _ := d.rewards.TruncateDecimal()
			// A reward under one unit comes back as a zero coin, which is
			// the same as none.
			got = sdk.NewCoins(got...)
			require.Equal(t, want.String(), got.String(), "%s: withdrew a different reward from %s", v.addr, d.validator)
			withdrawn = withdrawn.Add(got...)
		}
	}

	// ---- the chain keeps producing blocks ----
	//
	// Unbonding delegations and redelegations stay on the old addresses and
	// mature to them. Run the end blockers far enough ahead for all of them
	// to mature, which is where a mismatched multi-staking unlock would panic.
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(90 * 24 * time.Hour)).WithBlockHeight(ctx.BlockHeight() + 1)
	_, err = realioApp.EndBlocker(ctx)
	require.NoError(t, err, "end blockers after every unbonding matured")

	t.Logf("MAINNET STATE: %d victims recovered (%d candidates scanned: %d blacklisted + recorded amounts)",
		len(victims), len(candidates), len(blacklisted))
	t.Logf("  bank holders: %d | delegators: %d | delegations moved: %d | locks moved: %d | validator self-bonds left in place: %d | DSTRX holders: %d",
		stats.bank, stats.delegators, stats.delegations, stats.locks, stats.selfBonds, stats.dstrx)
	t.Logf("  paid out of the attacker: %s (attacker now empty) | rewards withdrawn by new addresses: %s", paid, withdrawn)
}
