package migrations_test

import (
	"encoding/json"
	"testing"

	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/realiotech/realio-network/app"
	"github.com/realiotech/realio-network/app/migrations"
	"github.com/realiotech/realio-network/testutil"
)

// TestRevokeLeakedAuthzGrants proves the authz bypass is closed: a
// blacklisted account can't act via authz.MsgExec through an outstanding
// grant, because the grant itself is gone by the time ScheduleForkUpgrade
// finishes. Seeds one grant from a leaked granter and one from a clean
// granter, and checks only the leaked one is revoked.
func TestRevokeLeakedAuthzGrants(t *testing.T) {
	realio := app.Setup(false, nil, 1)
	ak := realio.AuthzKeeper

	origHeight, origJSON, origAssetRotations := migrations.BlacklistForkHeight, migrations.LeakedAddressesJSON, migrations.AssetManagerRotations
	t.Cleanup(func() {
		migrations.BlacklistForkHeight, migrations.LeakedAddressesJSON, migrations.AssetManagerRotations = origHeight, origJSON, origAssetRotations
	})

	leakedGranter := testutil.GenAddress()
	cleanGranter := testutil.GenAddress()
	grantee := testutil.GenAddress()

	leakedJSON, err := json.Marshal([]string{leakedGranter.String()})
	require.NoError(t, err)
	migrations.LeakedAddressesJSON = leakedJSON
	migrations.AssetManagerRotations = nil
	migrations.BlacklistForkHeight = 12345

	ctx := realio.BaseApp.NewContextLegacy(false, tmproto.Header{Height: migrations.BlacklistForkHeight})

	msgType := sdk.MsgTypeURL(&banktypes.MsgSend{})
	require.NoError(t, ak.SaveGrant(ctx, grantee, leakedGranter, authz.NewGenericAuthorization(msgType), nil))
	require.NoError(t, ak.SaveGrant(ctx, grantee, cleanGranter, authz.NewGenericAuthorization(msgType), nil))

	before, err := ak.GetAuthorizations(ctx, grantee, leakedGranter)
	require.NoError(t, err)
	require.Len(t, before, 1, "sanity: leaked granter's grant must exist before the fork runs")

	realio.ScheduleForkUpgrade(ctx)

	afterLeaked, err := ak.GetAuthorizations(ctx, grantee, leakedGranter)
	require.NoError(t, err)
	require.Empty(t, afterLeaked, "grant from a leaked (blacklisted) granter must be revoked by the fork")

	afterClean, err := ak.GetAuthorizations(ctx, grantee, cleanGranter)
	require.NoError(t, err)
	require.Len(t, afterClean, 1, "grant from a non-leaked granter must be untouched")
}
