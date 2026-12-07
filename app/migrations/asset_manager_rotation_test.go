package migrations_test

import (
	"encoding/json"
	"testing"

	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	"github.com/realiotech/realio-network/app"
	"github.com/realiotech/realio-network/app/migrations"
	"github.com/realiotech/realio-network/testutil"
	assetmoduletypes "github.com/realiotech/realio-network/x/asset/types"
)

// TestRotateAssetManagers exercises ScheduleForkUpgrade end-to-end at
// BlacklistForkHeight: seeds a real rst Token record with an old manager,
// runs the real dispatch path, and checks the Manager field actually moved
// to the new address — with everything else about the token (name, total
// supply, authorization flag) untouched.
func TestRotateAssetManagers(t *testing.T) {
	realio := app.Setup(false, nil, 1)
	ak := realio.AssetKeeper

	origHeight, origRotations, origJSON := migrations.BlacklistForkHeight, migrations.AssetManagerRotations, migrations.LeakedAddressesJSON
	t.Cleanup(func() {
		migrations.BlacklistForkHeight, migrations.AssetManagerRotations, migrations.LeakedAddressesJSON = origHeight, origRotations, origJSON
	})

	// isolate from the real leaked_addresses.json embed - not what this test is about
	migrations.LeakedAddressesJSON, _ = json.Marshal([]string{})
	migrations.BlacklistForkHeight = 12345

	oldManager := testutil.GenAddress().String()
	newManager := testutil.GenAddress().String()
	migrations.AssetManagerRotations = []struct {
		Symbol     string
		NewManager string
	}{
		{Symbol: "rst", NewManager: newManager},
	}

	ctx := realio.BaseApp.NewContextLegacy(false, tmproto.Header{Height: migrations.BlacklistForkHeight})

	require.NoError(t, ak.Token.Set(ctx, assetmoduletypes.TokenKey("rst"), assetmoduletypes.Token{
		Name:                  "Realio Security Token",
		Symbol:                "rst",
		Total:                 "1000000",
		AuthorizationRequired: true,
		Manager:               oldManager,
	}))

	realio.ScheduleForkUpgrade(ctx)

	token, err := ak.Token.Get(ctx, assetmoduletypes.TokenKey("rst"))
	require.NoError(t, err)
	require.Equal(t, newManager, token.Manager, "manager must move to the replacement address")
	require.Equal(t, "Realio Security Token", token.Name, "everything else about the token must stay untouched")
	require.Equal(t, "1000000", token.Total)
	require.True(t, token.AuthorizationRequired)
}

// TestRotateAssetManagersPanicsOnMissingToken proves a typo'd or
// not-yet-created symbol in AssetManagerRotations fails loudly at fork time
// (chain halt, caught immediately) rather than silently skipping a manager
// rotation that was supposed to happen.
func TestRotateAssetManagersPanicsOnMissingToken(t *testing.T) {
	realio := app.Setup(false, nil, 1)

	origHeight, origRotations, origJSON := migrations.BlacklistForkHeight, migrations.AssetManagerRotations, migrations.LeakedAddressesJSON
	t.Cleanup(func() {
		migrations.BlacklistForkHeight, migrations.AssetManagerRotations, migrations.LeakedAddressesJSON = origHeight, origRotations, origJSON
	})

	migrations.LeakedAddressesJSON, _ = json.Marshal([]string{})
	migrations.BlacklistForkHeight = 1
	migrations.AssetManagerRotations = []struct {
		Symbol     string
		NewManager string
	}{
		{Symbol: "does-not-exist", NewManager: testutil.GenAddress().String()},
	}

	ctx := realio.BaseApp.NewContextLegacy(false, tmproto.Header{Height: 1})
	require.Panics(t, func() { realio.ScheduleForkUpgrade(ctx) })
}

// TestUnauthorizeLeakedAddresses exercises ScheduleForkUpgrade end-to-end at
// BlacklistForkHeight: a leaked address that's currently authorized on rst
// must come out unauthorized; a leaked address that was never authorized in
// the first place must be a no-op, not a panic; and an authorized address
// that ISN'T leaked must be left alone entirely — this only closes the
// receiving side for addresses actually on the leak list, not a blanket
// wipe of every authorization.
func TestUnauthorizeLeakedAddresses(t *testing.T) {
	realio := app.Setup(false, nil, 1)
	ak := realio.AssetKeeper

	origHeight, origJSON, origRotations := migrations.BlacklistForkHeight, migrations.LeakedAddressesJSON, migrations.AssetManagerRotations
	t.Cleanup(func() {
		migrations.BlacklistForkHeight, migrations.LeakedAddressesJSON, migrations.AssetManagerRotations = origHeight, origJSON, origRotations
	})

	leakedAuthorized := testutil.GenAddress()
	leakedNeverAuthorized := testutil.GenAddress()
	notLeakedAuthorized := testutil.GenAddress()

	migrations.LeakedAddressesJSON, _ = json.Marshal([]string{leakedAuthorized.String(), leakedNeverAuthorized.String()})
	migrations.BlacklistForkHeight = 12345
	migrations.AssetManagerRotations = []struct {
		Symbol     string
		NewManager string
	}{
		{Symbol: "rst", NewManager: testutil.GenAddress().String()},
	}

	ctx := realio.BaseApp.NewContextLegacy(false, tmproto.Header{Height: migrations.BlacklistForkHeight})

	token := assetmoduletypes.Token{
		Name:                  "Realio Security Token",
		Symbol:                "rst",
		Total:                 "1000000",
		AuthorizationRequired: true,
		Manager:               testutil.GenAddress().String(),
	}
	token.AuthorizeAddress(leakedAuthorized)
	token.AuthorizeAddress(notLeakedAuthorized)
	require.NoError(t, ak.Token.Set(ctx, assetmoduletypes.TokenKey("rst"), token))

	realio.ScheduleForkUpgrade(ctx)

	got, err := ak.Token.Get(ctx, assetmoduletypes.TokenKey("rst"))
	require.NoError(t, err)
	require.False(t, got.AddressIsAuthorized(leakedAuthorized), "leaked+authorized address must be unauthorized")
	require.True(t, got.AddressIsAuthorized(notLeakedAuthorized), "non-leaked authorized address must remain untouched")
	require.False(t, got.AddressIsAuthorized(leakedNeverAuthorized), "leaked-but-never-authorized address stays unauthorized (no-op, no panic)")
}
