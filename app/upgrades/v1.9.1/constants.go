package v191

import (
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	storetypes "cosmossdk.io/store/types"
	ibcwasmtypes "github.com/cosmos/ibc-go/modules/light-clients/08-wasm/v10/types"

	realionetworktypes "github.com/realiotech/realio-network/types"
	claimtypes "github.com/realiotech/realio-network/x/claim/types"
)

// UpgradeName defines the on-chain upgrade name.
//
// One upgrade for both chains, because mainnet takes it in a single step
// from v1.8.0 while testnet already ran v1.9.0 and cannot run that name
// again. Mainnet gets x/wasm, 08-wasm and x/claim; testnet only x/claim.
const UpgradeName = "v1.9.1"

// StoreUpgradesFor returns the stores this upgrade mounts on chainID.
//
// The list must be exact. Naming a store that already exists is not
// harmless: the multistore reloads it as a new store and the node fails to
// start. Testnet mounted x/wasm and 08-wasm in v1.9.0, so only x/claim is
// new there.
func StoreUpgradesFor(chainID string) storetypes.StoreUpgrades {
	if realionetworktypes.IsTestnet(chainID) {
		return storetypes.StoreUpgrades{Added: []string{claimtypes.ModuleName}}
	}
	return storetypes.StoreUpgrades{
		Added: []string{wasmtypes.ModuleName, ibcwasmtypes.ModuleName, claimtypes.ModuleName},
	}
}
