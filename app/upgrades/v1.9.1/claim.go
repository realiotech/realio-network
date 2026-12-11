package v191

import (
	"bytes"
	_ "embed"
	"encoding/csv"
	"fmt"
	"strings"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	realionetworktypes "github.com/realiotech/realio-network/types"
	claimkeeper "github.com/realiotech/realio-network/x/claim/keeper"
	claimtypes "github.com/realiotech/realio-network/x/claim/types"
)

// HackedDenom is the denom the incident's figures are in.
const HackedDenom = "ario"

// The incident's own accounting of what each address lost: how much it sent
// to the attacker, one file per chain. A genesis snapshot cannot supply this
// -- it records final balances, not the transfers behind them -- so the
// figures come from transaction analysis done off-chain. On mainnet their
// sum is exactly the attacker's balance.
//
// Both files have a header row with the columns "address" and
// "sent_to_attacker_ario"; a file with only the header records nothing.

//go:embed mainnet-hacked-amounts.csv
var mainnetInflowsCSV []byte

//go:embed testnet-hacked-amounts.csv
var testnetInflowsCSV []byte

// ClaimConfig is what x/claim starts with on one chain. x/claim has no
// message that sets any of it, so this upgrade is the only place it can come
// from.
type ClaimConfig struct {
	// Admin is the bech32 address allowed to submit x/claim messages.
	// Required: an empty Admin halts the upgrade rather than leave the
	// module with nobody able to use it.
	Admin string

	// Attacker is the bech32 address payouts are drawn from. Required when
	// InflowsCSV records anything to pay.
	Attacker string

	// InflowsCSV records what the attacker took from each address, with
	// columns "address" and "sent_to_attacker_ario". Nil, or a file with
	// only the header, records nothing.
	InflowsCSV []byte
}

// MainnetClaim is the mainnet configuration. Admin is 0xc7b8c21d...35a5.
var MainnetClaim = ClaimConfig{
	Admin:      "realio1c7uvy8t8g0q920rlcy4ey2tanhjlqdd9a0kmct",
	Attacker:   "realio1uzkdrfnjv53rt0cf4ltszffpd7mvkpd2cv794j",
	InflowsCSV: mainnetInflowsCSV,
}

// TestnetClaim is the testnet configuration. Admin is 0xeDa3c930...6dd9.
var TestnetClaim = ClaimConfig{
	Admin:      "realio1ak3ujvzgus5n3h6hqxdqqxkszehqjmwere5t3l",
	Attacker:   "realio1f6qratq5hp0xgt5y2ams5naej28sktshhlegnn",
	InflowsCSV: testnetInflowsCSV,
}

// ClaimConfigFor returns the configuration for chainID: each chain gets only
// its own, so mainnet's figures can never land on the testnet or the other
// way round. A chain ID that is neither is an error and halts the upgrade,
// rather than guess which figures apply.
func ClaimConfigFor(chainID string) (ClaimConfig, error) {
	switch {
	case realionetworktypes.IsTestnet(chainID):
		return TestnetClaim, nil
	case realionetworktypes.IsMainnet(chainID):
		return MainnetClaim, nil
	default:
		return ClaimConfig{}, fmt.Errorf("claim: no configuration for chain %q", chainID)
	}
}

// genesis turns the configuration into the x/claim genesis it describes, and
// validates it the way InitGenesis would.
func (c ClaimConfig) genesis() (claimtypes.GenesisState, error) {
	if c.Admin == "" {
		return claimtypes.GenesisState{}, fmt.Errorf("claim: no admin configured")
	}
	gs := claimtypes.GenesisState{Admin: c.Admin, Attacker: c.Attacker}

	if c.InflowsCSV != nil {
		hacked, err := parseInflows(c.InflowsCSV)
		if err != nil {
			return claimtypes.GenesisState{}, err
		}
		gs.HackedAmounts = hacked
	}
	if len(gs.HackedAmounts) > 0 && gs.Attacker == "" {
		return claimtypes.GenesisState{}, fmt.Errorf("claim: %d hacked amounts recorded but no attacker configured", len(gs.HackedAmounts))
	}
	if err := gs.Validate(); err != nil {
		return claimtypes.GenesisState{}, err
	}
	return gs, nil
}

// parseInflows reads the CSV into one hacked amount per row, in file order.
func parseInflows(data []byte) ([]claimtypes.HackedAmount, error) {
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("claim: reading inflows csv: %w", err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("claim: inflows csv has no header row")
	}

	col := func(name string) (int, error) {
		for i, h := range records[0] {
			if strings.TrimSpace(h) == name {
				return i, nil
			}
		}
		return 0, fmt.Errorf("claim: inflows csv has no %q column", name)
	}
	addrCol, err := col("address")
	if err != nil {
		return nil, err
	}
	sentCol, err := col("sent_to_attacker_ario")
	if err != nil {
		return nil, err
	}

	hacked := make([]claimtypes.HackedAmount, 0, len(records)-1)
	for _, r := range records[1:] {
		addr := strings.TrimSpace(r[addrCol])
		amount, ok := math.NewIntFromString(strings.TrimSpace(r[sentCol]))
		if !ok || !amount.IsPositive() {
			return nil, fmt.Errorf("claim: inflows csv has no positive amount for %s", addr)
		}
		hacked = append(hacked, claimtypes.HackedAmount{
			Address: addr,
			Amount:  sdk.NewCoins(sdk.NewCoin(HackedDenom, amount)),
		})
	}
	return hacked, nil
}

// apply writes the configuration into x/claim. Run after RunMigrations,
// whose x/claim InitGenesis starts the module from an empty genesis.
func apply(ctx sdk.Context, k claimkeeper.Keeper, gs claimtypes.GenesisState) error {
	admin, err := sdk.AccAddressFromBech32(gs.Admin)
	if err != nil {
		return fmt.Errorf("claim: invalid admin %q: %w", gs.Admin, err)
	}
	if err := k.SetAdmin(ctx, admin); err != nil {
		return err
	}

	if gs.Attacker != "" {
		attacker, err := sdk.AccAddressFromBech32(gs.Attacker)
		if err != nil {
			return fmt.Errorf("claim: invalid attacker %q: %w", gs.Attacker, err)
		}
		if err := k.SetAttacker(ctx, attacker); err != nil {
			return err
		}
	}

	for _, h := range gs.HackedAmounts {
		addr, err := sdk.AccAddressFromBech32(h.Address)
		if err != nil {
			return fmt.Errorf("claim: invalid hacked amount address %q: %w", h.Address, err)
		}
		if err := k.SetHackedAmount(ctx, addr, h.Amount); err != nil {
			return err
		}
	}
	return nil
}
