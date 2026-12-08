package v191_test

import (
	"encoding/csv"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"
	"cosmossdk.io/store/prefix"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/cosmos/evm/x/erc20"
	erc20types "github.com/cosmos/evm/x/erc20/types"
	ibcwasmtypes "github.com/cosmos/ibc-go/modules/light-clients/08-wasm/v10/types"
	ibcerrors "github.com/cosmos/ibc-go/v10/modules/core/errors"

	"github.com/realiotech/realio-network/app"
	v191 "github.com/realiotech/realio-network/app/upgrades/v1.9.1"
	"github.com/realiotech/realio-network/testutil"
	claimtypes "github.com/realiotech/realio-network/x/claim/types"
)

// mainnetFixture is the one genesis file the tests run on: an export of
// mainnet at height 20,855,576, taken on app v1.8.0 before this upgrade. The
// testnet test runs on the same state under a testnet chain ID.
const mainnetFixture = "../../testdata/mainnet_genesis.json"

func TestStoreUpgradesFor(t *testing.T) {
	// Testnet mounted x/wasm and 08-wasm in v1.9.0: only claim is new.
	require.Equal(t, []string{claimtypes.ModuleName}, v191.StoreUpgradesFor("realionetwork_3300-6").Added)

	// Mainnet takes everything in this one upgrade, and so does any chain
	// that is not the testnet.
	all := []string{wasmtypes.ModuleName, ibcwasmtypes.ModuleName, claimtypes.ModuleName}
	require.Equal(t, all, v191.StoreUpgradesFor("realionetwork_3301-1").Added)
	require.Equal(t, all, v191.StoreUpgradesFor("local-1").Added)
}

// setup loads the chain exported in fixture, after dropping the modules in
// notInstalled from its version map to look like the chain before the
// upgrade. A non-empty chainIDOverride replaces the fixture's chain ID.
func setup(t *testing.T, fixture, chainIDOverride string, notInstalled []string) (*app.RealioNetwork, sdk.Context) {
	t.Helper()
	realioApp, chainID, initialHeight, proposerAddr, blockTime := app.SetupWithGenesisFile(t, fixture)
	if chainIDOverride != "" {
		chainID = chainIDOverride
	}
	ctx := app.NewHeaderCtx(realioApp, initialHeight, proposerAddr, blockTime).WithChainID(chainID)

	versionMap := prefix.NewStore(ctx.KVStore(realioApp.GetKey(upgradetypes.StoreKey)), []byte{upgradetypes.VersionMapByte})
	for _, module := range notInstalled {
		versionMap.Delete([]byte(module))
	}
	return realioApp, ctx
}

// apply schedules and applies the v1.9.1 upgrade on ctx.
func apply(t *testing.T, realioApp *app.RealioNetwork, ctx sdk.Context) (sdk.Context, error) {
	t.Helper()
	plan := upgradetypes.Plan{Name: v191.UpgradeName, Height: ctx.BlockHeight()}
	require.NoError(t, realioApp.UpgradeKeeper.ScheduleUpgrade(ctx, plan))
	ctx = ctx.WithBlockTime(time.Now())
	return ctx, realioApp.UpgradeKeeper.ApplyUpgrade(ctx, plan)
}

// upgrade runs v1.9.1 on the mainnet fixture; see setup.
func upgrade(t *testing.T, chainIDOverride string, notInstalled []string) (*app.RealioNetwork, sdk.Context, error) {
	t.Helper()
	realioApp, ctx := setup(t, mainnetFixture, chainIDOverride, notInstalled)
	ctx, err := apply(t, realioApp, ctx)
	return realioApp, ctx, err
}

// withClaimConfig swaps in a claim configuration for one test.
func withClaimConfig(t *testing.T, target *v191.ClaimConfig, cfg v191.ClaimConfig) {
	t.Helper()
	saved := *target
	*target = cfg
	t.Cleanup(func() { *target = saved })
}

// closedWasmParams is what both chains must end with: nobody uploads or
// instantiates, so contracts come in only through governance.
var closedWasmParams = wasmtypes.Params{
	CodeUploadAccess:             wasmtypes.AllowNobody,
	InstantiateDefaultPermission: wasmtypes.AccessTypeNobody,
}

// TestV191OnMainnet is the single step from v1.8.0: x/wasm and x/claim are
// both installed and configured, and x/erc20 keeps its state.
func TestV191OnMainnet(t *testing.T) {
	admin := testutil.GenAddress().String()
	withClaimConfig(t, &v191.MainnetClaim, v191.ClaimConfig{
		Admin:      admin,
		Attacker:   v191.MainnetClaim.Attacker,
		InflowsCSV: v191.MainnetClaim.InflowsCSV,
	})

	// Before the upgrade none of these modules is in the version map.
	realioApp, ctx, err := upgrade(t, "", []string{
		erc20types.ModuleName, wasmtypes.ModuleName, ibcwasmtypes.ModuleName, "claim",
	})
	require.NoError(t, err)

	// x/wasm was set up, closed to everyone but governance.
	require.Equal(t, closedWasmParams, realioApp.WasmKeeper.GetParams(ctx))

	// x/claim has the admin, the attacker, and one hacked amount per row of
	// the incident's figures.
	gotAdmin, ok := realioApp.ClaimKeeper.GetAdmin(ctx)
	require.True(t, ok)
	require.Equal(t, admin, gotAdmin.String())
	gotAttacker, ok := realioApp.ClaimKeeper.GetAttacker(ctx)
	require.True(t, ok)
	require.Equal(t, v191.MainnetClaim.Attacker, gotAttacker.String())

	f, err := os.Open("mainnet-hacked-amounts.csv")
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	hacked, err := realioApp.ClaimKeeper.GetAllHackedAmounts(ctx)
	require.NoError(t, err)
	require.Len(t, hacked, len(rows)-1)
	require.NotEmpty(t, hacked, "mainnet records the incident's figures")

	// The figures add up to exactly what the attacker holds, which is what
	// lets every victim be paid in full.
	recorded := sdk.NewCoins()
	for _, h := range hacked {
		recorded = recorded.Add(h.Amount...)
	}
	require.Equal(t, realioApp.BankKeeper.GetBalance(ctx, gotAttacker, v191.HackedDenom).Amount, recorded.AmountOf(v191.HackedDenom))

	// x/erc20 keeps its params, so permissionless registration stays off.
	require.False(t, realioApp.Erc20Keeper.GetParams(ctx).PermissionlessRegistration)
	vm, err := realioApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	require.Equal(t, erc20.AppModuleBasic{}.ConsensusVersion(), vm[erc20types.ModuleName])
}

// TestV191OnTestnet is the step from v1.9.0: x/wasm is already there, with an
// uploader allowed, and the upgrade closes it. x/claim is the new module.
func TestV191OnTestnet(t *testing.T) {
	admin, attacker := testutil.GenAddress().String(), testutil.GenAddress().String()
	victimA, victimB := testutil.GenAddress().String(), testutil.GenAddress().String()
	withClaimConfig(t, &v191.TestnetClaim, v191.ClaimConfig{
		Admin:    admin,
		Attacker: attacker,
		InflowsCSV: []byte("address,sent_to_attacker_ario\n" +
			victimA + ",1000\n" +
			victimB + ",2500\n"),
	})

	// Same state as mainnet, under the testnet's chain ID, which is what
	// selects the testnet configuration and store list.
	realioApp, ctx := setup(t, mainnetFixture, "realionetwork_3300-6", nil)

	// The params testnet runs with after v1.9.0, read from the live chain:
	// one uploader allowed, and instantiation open to listed addresses.
	uploader := sdk.MustAccAddressFromBech32("realio10y2gan5zaxvl94gtw3fhrghasvsr3kzq5ah35a")
	require.NoError(t, realioApp.WasmKeeper.SetParams(ctx, wasmtypes.Params{
		CodeUploadAccess:             wasmtypes.AccessTypeAnyOfAddresses.With(uploader),
		InstantiateDefaultPermission: wasmtypes.AccessTypeAnyOfAddresses,
	}))

	versionMap := prefix.NewStore(ctx.KVStore(realioApp.GetKey(upgradetypes.StoreKey)), []byte{upgradetypes.VersionMapByte})
	versionMap.Delete([]byte("claim"))

	// Testnet stored its Ethereum light client in 08-wasm by governance
	// (proposal 16). That store is separate from x/wasm's and must come out of
	// the upgrade exactly as it went in.
	ctx.KVStore(realioApp.GetKey(ibcwasmtypes.StoreKey)).Set([]byte("checksum-sentinel"), []byte("685238149918ee9d"))
	lightClient := dumpStore(ctx, realioApp.GetKey(ibcwasmtypes.StoreKey))

	ctx, err := apply(t, realioApp, ctx)
	require.NoError(t, err)

	require.Equal(t, closedWasmParams, realioApp.WasmKeeper.GetParams(ctx), "the uploader is shut out")
	require.Equal(t, lightClient, dumpStore(ctx, realioApp.GetKey(ibcwasmtypes.StoreKey)), "08-wasm's store is untouched")

	gotAdmin, ok := realioApp.ClaimKeeper.GetAdmin(ctx)
	require.True(t, ok)
	require.Equal(t, admin, gotAdmin.String())

	// Testnet records its own figures: these two rows, none of mainnet's.
	hacked, err := realioApp.ClaimKeeper.GetAllHackedAmounts(ctx)
	require.NoError(t, err)
	require.Len(t, hacked, 2)
	got := map[string]sdk.Coins{}
	for _, h := range hacked {
		got[h.Address] = h.Amount
	}
	require.Equal(t, sdk.NewCoins(sdk.NewInt64Coin(v191.HackedDenom, 1000)), got[victimA])
	require.Equal(t, sdk.NewCoins(sdk.NewInt64Coin(v191.HackedDenom, 2500)), got[victimB])
}

// TestV191WithTheTestnetConfiguration runs the upgrade with the testnet
// configuration exactly as shipped, nothing swapped in: it is complete, passes
// validation, and records the ten victims of the testnet scenario.
func TestV191WithTheTestnetConfiguration(t *testing.T) {
	realioApp, ctx := setup(t, mainnetFixture, "realionetwork_3300-6", nil)
	versionMap := prefix.NewStore(ctx.KVStore(realioApp.GetKey(upgradetypes.StoreKey)), []byte{upgradetypes.VersionMapByte})
	versionMap.Delete([]byte("claim"))

	ctx, err := apply(t, realioApp, ctx)
	require.NoError(t, err)

	admin, ok := realioApp.ClaimKeeper.GetAdmin(ctx)
	require.True(t, ok)
	require.Equal(t, v191.TestnetClaim.Admin, admin.String())
	attacker, ok := realioApp.ClaimKeeper.GetAttacker(ctx)
	require.True(t, ok)
	require.Equal(t, v191.TestnetClaim.Attacker, attacker.String())

	hacked, err := realioApp.ClaimKeeper.GetAllHackedAmounts(ctx)
	require.NoError(t, err)
	require.Len(t, hacked, 10)
	total := sdk.NewCoins()
	for _, h := range hacked {
		total = total.Add(h.Amount...)
	}
	require.Equal(t, sdk.NewCoins(sdk.NewCoin(v191.HackedDenom, math.NewInt(55).MulRaw(1e18))), total)
}

// A chain with no claim admin configured halts the upgrade, before it
// changes anything.
func TestV191HaltsWithoutAClaimAdmin(t *testing.T) {
	withClaimConfig(t, &v191.MainnetClaim, v191.ClaimConfig{})

	_, _, err := upgrade(t, "", []string{"claim"})
	require.ErrorContains(t, err, "no admin configured")
}

// A chain that is neither mainnet nor testnet halts the upgrade instead of
// being given one of their configurations.
func TestV191HaltsOnAnUnknownChain(t *testing.T) {
	withClaimConfig(t, &v191.MainnetClaim, v191.ClaimConfig{Admin: testutil.GenAddress().String()})
	withClaimConfig(t, &v191.TestnetClaim, v191.ClaimConfig{Admin: testutil.GenAddress().String()})

	_, _, err := upgrade(t, "local-1", []string{"claim"})
	require.ErrorContains(t, err, `no configuration for chain "local-1"`)
}

// TestClaimConfigForChain: each chain gets its own figures, from its own file.
func TestClaimConfigForChain(t *testing.T) {
	mainnetFile, err := os.ReadFile("mainnet-hacked-amounts.csv")
	require.NoError(t, err)
	testnetFile, err := os.ReadFile("testnet-hacked-amounts.csv")
	require.NoError(t, err)

	mainnet, err := v191.ClaimConfigFor("realionetwork_3301-1")
	require.NoError(t, err)
	require.Equal(t, mainnetFile, mainnet.InflowsCSV)

	testnet, err := v191.ClaimConfigFor("realionetwork_3300-6")
	require.NoError(t, err)
	require.Equal(t, testnetFile, testnet.InflowsCSV)

	require.NotEqual(t, mainnet.InflowsCSV, testnet.InflowsCSV)

	_, err = v191.ClaimConfigFor("local-1")
	require.Error(t, err)
}

// dumpStore returns every key and value of a store, for comparing it before
// and after an upgrade.
func dumpStore(ctx sdk.Context, key *storetypes.KVStoreKey) map[string]string {
	out := map[string]string{}
	iter := ctx.KVStore(key).Iterator(nil, nil)
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		out[string(iter.Key())] = string(iter.Value())
	}
	return out
}

// Closing x/wasm must not lock governance out: a proposal's MsgStoreCode is
// still let through, where the same message from anyone else is refused.
func TestWasmClosedToEveryoneButGov(t *testing.T) {
	withClaimConfig(t, &v191.MainnetClaim, v191.ClaimConfig{
		Admin:      testutil.GenAddress().String(),
		Attacker:   v191.MainnetClaim.Attacker,
		InflowsCSV: v191.MainnetClaim.InflowsCSV,
	})
	realioApp, ctx, err := upgrade(t, "", []string{
		erc20types.ModuleName, wasmtypes.ModuleName, ibcwasmtypes.ModuleName, "claim",
	})
	require.NoError(t, err)

	srv := wasmkeeper.NewMsgServerImpl(&realioApp.WasmKeeper)
	notWasm := []byte("not a wasm file")

	// A former uploader, or anyone: refused before the code is even read.
	_, err = srv.StoreCode(ctx, &wasmtypes.MsgStoreCode{Sender: testutil.GenAddress().String(), WASMByteCode: notWasm})
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)

	// Governance gets past the permission: the failure is the bytes, not the sender.
	gov := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	_, err = srv.StoreCode(ctx, &wasmtypes.MsgStoreCode{Sender: gov, WASMByteCode: notWasm})
	require.Error(t, err)
	require.NotErrorIs(t, err, sdkerrors.ErrUnauthorized)

	// The Ethereum light client goes in through 08-wasm, which has its own
	// keeper and VM and never reads x/wasm's params: governance still stores
	// light clients, and nobody else does.
	_, err = realioApp.WasmClientKeeper.StoreCode(ctx, &ibcwasmtypes.MsgStoreCode{Signer: testutil.GenAddress().String(), WasmByteCode: notWasm})
	require.ErrorIs(t, err, ibcerrors.ErrUnauthorized)
	_, err = realioApp.WasmClientKeeper.StoreCode(ctx, &ibcwasmtypes.MsgStoreCode{Signer: gov, WasmByteCode: notWasm})
	require.Error(t, err)
	require.NotErrorIs(t, err, ibcerrors.ErrUnauthorized, "past the authority check; only the bytes are wrong")
}
