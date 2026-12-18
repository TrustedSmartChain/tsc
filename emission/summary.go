package emission

import (
	"fmt"
	"math/big"
	"sort"
)

// The reasons CheckSummary gives, one for each limit within Staking that a
// summary goes over.
const (
	// ReasonStakingStandardOverLimit: staking.validator and
	// staking.delegator together are over StakingLimits.Standard.
	ReasonStakingStandardOverLimit = "tsc.staking.standard_over_limit"
	// ReasonStakingExtendedOverLimit: staking.extended.delegator is over
	// StakingLimits.Extended.
	ReasonStakingExtendedOverLimit = "tsc.staking.extended_over_limit"
	// ReasonStakingValidatorOverLimit: staking.validator is over
	// StakingLimits.Validators.
	ReasonStakingValidatorOverLimit = "tsc.staking.validator_over_limit"
)

// Reasons is every reason CheckSummary can give, in the order it gives them,
// as a new slice.
func Reasons() []string {
	return []string{
		ReasonStakingStandardOverLimit,
		ReasonStakingExtendedOverLimit,
		ReasonStakingValidatorOverLimit,
	}
}

// rewardTypes is each distribution type's reward types.
var rewardTypes = map[string][]string{
	DistributionTypeNetwork: {RewardTypeNetworkNodeTrust, RewardTypeNetworkNodeNano},
	DistributionTypeStaking: {RewardTypeStakingValidator, RewardTypeStakingDelegator, RewardTypeStakingExtendedDelegator},
}

// CheckSummary is TSC's summary rule (TSC design D-20, D-21): given a
// distribution type, a day and the total of each of the summary's reward
// types in aTSC, it returns every limit within Staking the totals go over,
// in the order of Reasons, or none (nil). The chain's summary check and the
// Distributor App's check before voting both call it.
//
//   - staking: staking.validator + staking.delegator over
//     StakingLimits.Standard, staking.extended.delegator over
//     StakingLimits.Extended, and staking.validator over
//     StakingLimits.Validators, for day (StakingLimitsForDay).
//   - network: never a reason; its reward types share the whole network
//     allocation, which the distro module itself checks.
//
// A reward type missing from totals counts as 0. The input is checked for
// both types before any limit, and is an error, not a reason, since the
// caller has already checked the summary's reward types against the
// algorithm: a distribution type other than network or staking is
// ErrUnknownDistributionType; a reward type that is not one of the
// distribution type's own is ErrUnknownRewardType; a nil or negative total
// is ErrInvalidTotal. The error names the first reward type at fault in
// sorted order, so it is the same on every node. totals is never changed.
func CheckSummary(distributionType string, day uint32, totals map[string]*big.Int) ([]string, error) {
	known, ok := rewardTypes[distributionType]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownDistributionType, distributionType)
	}
	ids := make([]string, 0, len(totals))
	for id := range totals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !contains(known, id) {
			return nil, fmt.Errorf("%w: %q is not a reward type of %q", ErrUnknownRewardType, id, distributionType)
		}
		switch v := totals[id]; {
		case v == nil:
			return nil, fmt.Errorf("%w: %q has no total", ErrInvalidTotal, id)
		case v.Sign() < 0:
			return nil, fmt.Errorf("%w: %q has a negative total, %s", ErrInvalidTotal, id, v)
		}
	}
	if distributionType == DistributionTypeNetwork {
		return nil, nil
	}

	limits := StakingLimitsForDay(day)
	validator := totalOf(totals, RewardTypeStakingValidator)
	standard := new(big.Int).Add(validator, totalOf(totals, RewardTypeStakingDelegator))
	extended := totalOf(totals, RewardTypeStakingExtendedDelegator)

	var reasons []string
	if standard.Cmp(limits.Standard) > 0 {
		reasons = append(reasons, ReasonStakingStandardOverLimit)
	}
	if extended.Cmp(limits.Extended) > 0 {
		reasons = append(reasons, ReasonStakingExtendedOverLimit)
	}
	if validator.Cmp(limits.Validators) > 0 {
		reasons = append(reasons, ReasonStakingValidatorOverLimit)
	}
	return reasons, nil
}

// totalOf is totals[id], or 0 when it is missing. The result is only read.
func totalOf(totals map[string]*big.Int, id string) *big.Int {
	if v, ok := totals[id]; ok {
		return v
	}
	return new(big.Int)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
