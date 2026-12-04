package v191

import (
	"context"

	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	"github.com/cosmos/evm/x/erc20"
	erc20types "github.com/cosmos/evm/x/erc20/types"

	v9 "github.com/realiotech/realio-network/app/upgrades/v1.9"
	claimkeeper "github.com/realiotech/realio-network/x/claim/keeper"
)

// CreateUpgradeHandler creates the v1.9.1 handler for both chains.
//
// What it does depends on the chain's own module version map, not on the
// chain ID: x/wasm is set up only if the chain does not have it yet. Mainnet
// does not, testnet got it in v1.9.0 and keeps its params as they are. x/claim
// is new on both and is configured from ClaimConfigFor(chainID), which picks that chain's own
// data and rejects a chain it does not know; the chain ID picks data, not steps.
func CreateUpgradeHandler(
	mm *module.Manager,
	configurator module.Configurator,
	wasmkeeper wasmkeeper.Keeper,
	claimKeeper claimkeeper.Keeper,
) upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
		sdkCtx := sdk.UnwrapSDKContext(ctx)
		sdkCtx.Logger().Info("Starting upgrade for v1.9.1...")

		// Resolve the claim configuration before touching state, so a
		// chain without one halts here instead of half-upgraded.
		claimConfig, err := ClaimConfigFor(sdkCtx.ChainID())
		if err != nil {
			return vm, err
		}
		claimGenesis, err := claimConfig.genesis()
		if err != nil {
			return vm, err
		}

		_, wasmInstalled := vm[wasmtypes.ModuleName]

		// Same as v1.9.0: x/erc20 state exists but the module was never in
		// the version map, and without a version RunMigrations would reset
		// its params. A no-op where v1.9.0 already ran.
		if _, ok := vm[erc20types.ModuleName]; !ok {
			vm[erc20types.ModuleName] = erc20.AppModuleBasic{}.ConsensusVersion()
		}

		vm, err = mm.RunMigrations(ctx, configurator, vm)
		if err != nil {
			return vm, err
		}

		if !wasmInstalled {
			if err := v9.SetCosmWasmParams(ctx, wasmkeeper); err != nil {
				return vm, err
			}
		}

		if err := apply(sdkCtx, claimKeeper, claimGenesis); err != nil {
			return vm, err
		}
		return vm, nil
	}
}
