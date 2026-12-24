package types

import (
	"fmt"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/third_party/osmoutils"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// Parameter store keys.
var (
	KeyPoolCreationFee                                = []byte("PoolCreationFee")
	KeyDefaultTakerFee                                = []byte("DefaultTakerFee")
	KeyOsmoTakerFeeDistribution                       = []byte("OsmoTakerFeeDistribution")
	KeyNonOsmoTakerFeeDistribution                    = []byte("NonOsmoTakerFeeDistribution")
	KeyAdminAddresses                                 = []byte("AdminAddresses")
	KeyCommunityPoolDenomToSwapNonWhitelistedAssetsTo = []byte("CommunityPoolDenomToSwapNonWhitelistedAssetsTo")
	KeyAuthorizedQuoteDenoms                          = []byte("AuthorizedQuoteDenoms")
	KeyReducedTakerFeeByWhitelist                     = []byte("ReducedTakerFeeByWhitelist")
	KeyCommunityPoolDenomWhitelist                    = []byte("CommunityPoolDenomWhitelist")

	ZeroDec = osmomath.ZeroDec()
	OneDec  = osmomath.OneDec()
	// MaxDenomPairTakerFee caps per-pair taker fees at 5% (aligned with upstream Osmosis).
	MaxDenomPairTakerFee = osmomath.MustNewDecFromStr("0.05")
)

func NewParams(poolCreationFee sdk.Coins,
	defaultTakerFee osmomath.Dec,
	osmoTakerFeeDistribution, nonOsmoTakerFeeDistribution TakerFeeDistributionPercentage,
	adminAddresses, authorizedQuoteDenoms []string,
	communityPoolDenomToSwapNonWhitelistedAssetsTo string) Params {
	return Params{
		TakerFeeParams: TakerFeeParams{
			DefaultTakerFee:                                defaultTakerFee,
			OsmoTakerFeeDistribution:                       osmoTakerFeeDistribution,
			NonOsmoTakerFeeDistribution:                    nonOsmoTakerFeeDistribution,
			AdminAddresses:                                 adminAddresses,
			CommunityPoolDenomToSwapNonWhitelistedAssetsTo: communityPoolDenomToSwapNonWhitelistedAssetsTo,
		},
	}
}

// DefaultParams are the default poolmanager module parameters.
func DefaultParams() Params {
	return Params{
		TakerFeeParams: TakerFeeParams{
			DefaultTakerFee: ZeroDec, // 0%
			OsmoTakerFeeDistribution: TakerFeeDistributionPercentage{
				StakingRewards: osmomath.MustNewDecFromStr("1"), // 100%
				CommunityPool:  osmomath.MustNewDecFromStr("0"), // 0%
			},
			NonOsmoTakerFeeDistribution: TakerFeeDistributionPercentage{
				StakingRewards: osmomath.MustNewDecFromStr("0.67"), // 67%
				CommunityPool:  osmomath.MustNewDecFromStr("0.33"), // 33%
			},
			AdminAddresses: []string{},
			// Stage 1 of a two-stage plan: use native abadge (deep native
			// liquidity, always exists) as the community-pool swap target. The
			// previous value was Osmosis's USDC IBC denom inherited from the
			// upstream fork, which has zero supply on BitBadges. Stage 2:
			// switch to canonical USDC
			// (ibc/E1116484B327AEE59CDC3DA73D319834781A13DB2A7DFC1F38A30CD45ABF58B8)
			// via governance once an abadge/USDC pool exists. Note: no non-test
			// code reads this param today (the epoch community-pool swap path
			// was not ported), so this value is inert until that path exists.
			CommunityPoolDenomToSwapNonWhitelistedAssetsTo: "abadge",
			ReducedFeeWhitelist:                            []string{},
			CommunityPoolDenomWhitelist:                    []string{},
		},
	}
}

// validate params.
func (p Params) Validate() error {
	if err := validateDefaultTakerFee(p.TakerFeeParams.DefaultTakerFee); err != nil {
		return err
	}
	if err := validateTakerFeeDistribution(p.TakerFeeParams.OsmoTakerFeeDistribution); err != nil {
		return err
	}
	if err := validateTakerFeeDistribution(p.TakerFeeParams.NonOsmoTakerFeeDistribution); err != nil {
		return err
	}
	if err := validateAdminAddresses(p.TakerFeeParams.AdminAddresses); err != nil {
		return err
	}
	if err := validateCommunityPoolDenomToSwapNonWhitelistedAssetsTo(p.TakerFeeParams.CommunityPoolDenomToSwapNonWhitelistedAssetsTo); err != nil {
		return err
	}
	if err := osmoutils.ValidateAddressList(p.TakerFeeParams.ReducedFeeWhitelist); err != nil {
		return err
	}
	if err := validateCommunityPoolDenomWhitelist(p.TakerFeeParams.CommunityPoolDenomWhitelist); err != nil {
		return err
	}

	return nil
}

func validatePoolCreationFee(i interface{}) error {
	v, ok := i.(sdk.Coins)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	if v.Validate() != nil {
		return fmt.Errorf("invalid pool creation fee: %+v", i)
	}

	return nil
}

func validateDefaultTakerFee(i interface{}) error {
	// Convert the given parameter to osmomath.Dec.
	defaultTakerFee, ok := i.(osmomath.Dec)

	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	// Ensure that the passed in taker fee is in [0, 1); a fee of 1 leaves nothing to swap.
	if defaultTakerFee.IsNil() || defaultTakerFee.IsNegative() || defaultTakerFee.GTE(OneDec) {
		return fmt.Errorf("invalid default taker fee: %s", defaultTakerFee)
	}

	return nil
}

func validateTakerFeeDistribution(i interface{}) error {
	// Convert the given parameter to osmomath.Dec.
	takerFeeDistribution, ok := i.(TakerFeeDistributionPercentage)

	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	if takerFeeDistribution.StakingRewards.IsNil() || takerFeeDistribution.StakingRewards.IsNegative() || takerFeeDistribution.StakingRewards.GT(OneDec) {
		return fmt.Errorf("invalid staking rewards distribution: %s", takerFeeDistribution.StakingRewards)
	}
	if takerFeeDistribution.CommunityPool.IsNil() || takerFeeDistribution.CommunityPool.IsNegative() || takerFeeDistribution.CommunityPool.GT(OneDec) {
		return fmt.Errorf("invalid community pool distribution: %s", takerFeeDistribution.CommunityPool)
	}

	return nil
}

func validateAdminAddresses(i interface{}) error {
	adminAddresses, ok := i.([]string)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	if len(adminAddresses) > 0 {
		for _, adminAddress := range adminAddresses {
			if _, err := sdk.AccAddressFromBech32(adminAddress); err != nil {
				return fmt.Errorf("invalid account address: %s", adminAddress)
			}
		}
	}

	return nil
}

// validateAuthorizedQuoteDenoms validates a slice of authorized quote denoms.
//
// Parameters:
// - i: The parameter to validate.
//
// Returns:
// - An error if given type is not string slice.
// - An error if given slice is empty.
// - An error if any of the denoms are invalid.
func validateAuthorizedQuoteDenoms(i interface{}) error {
	authorizedQuoteDenoms, ok := i.([]string)

	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	if len(authorizedQuoteDenoms) == 0 {
		return fmt.Errorf("authorized quote denoms cannot be empty")
	}

	for _, denom := range authorizedQuoteDenoms {
		if err := sdk.ValidateDenom(denom); err != nil {
			return err
		}
	}

	return nil
}

func validateCommunityPoolDenomToSwapNonWhitelistedAssetsTo(i interface{}) error {
	communityPoolDenomToSwapNonWhitelistedAssetsTo, ok := i.(string)

	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	if err := sdk.ValidateDenom(communityPoolDenomToSwapNonWhitelistedAssetsTo); err != nil {
		return err
	}

	return nil
}

func validateCommunityPoolDenomWhitelist(i interface{}) error {
	communityPoolDenomWhitelist, ok := i.([]string)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}

	if len(communityPoolDenomWhitelist) > 0 {
		for _, denom := range communityPoolDenomWhitelist {
			if err := sdk.ValidateDenom(denom); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateDenomPairTakerFees(pairs []DenomPairTakerFee) error {
	if len(pairs) == 0 {
		return fmt.Errorf("Empty denom pair taker fee")
	}

	for _, record := range pairs {
		if record.TokenInDenom == record.TokenOutDenom {
			return fmt.Errorf("TokenInDenom and TokenOutDenom must be different")
		}

		if sdk.ValidateDenom(record.TokenInDenom) != nil {
			return fmt.Errorf("TokenInDenom is invalid: %s", sdk.ValidateDenom(record.TokenInDenom))
		}

		if sdk.ValidateDenom(record.TokenOutDenom) != nil {
			return fmt.Errorf("TokenOutDenom is invalid: %s", sdk.ValidateDenom(record.TokenOutDenom))
		}

		takerFee := record.TakerFee
		if takerFee.IsNil() || takerFee.IsNegative() || takerFee.GT(MaxDenomPairTakerFee) {
			return fmt.Errorf("taker fee must be between 0 and %s: %s", MaxDenomPairTakerFee.String(), takerFee.String())
		}
	}
	return nil
}
