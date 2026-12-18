package emission

import (
	"errors"
	"math/big"
	"reflect"
	"testing"
)

// The limits on 2027-01-01, written out (the design's cycle 1):
// Standard 718685831620000000000, Extended 718685831620000000000,
// Validators 28747433260000000000.
const (
	atValidator = "28747433260000000000"
	atDelegator = "689938398360000000000" // Standard less Validators
	atExtended  = "718685831620000000000"
)

func stakingTotals(t *testing.T, validator, delegator, extended string) map[string]*big.Int {
	t.Helper()
	return map[string]*big.Int{
		"staking.validator":          amountOf(t, validator),
		"staking.delegator":          amountOf(t, delegator),
		"staking.extended.delegator": amountOf(t, extended),
	}
}

func checkReasons(t *testing.T, what string, typ string, day uint32, totals map[string]*big.Int, want []string) {
	t.Helper()
	got, err := CheckSummary(typ, day, totals)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Fatalf("%s: reasons %q, want %q", what, got, want)
	}
}

func TestReasons(t *testing.T) {
	want := []string{"tsc.staking.standard_over_limit", "tsc.staking.extended_over_limit", "tsc.staking.validator_over_limit"}
	if got := Reasons(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Reasons %q, want %q", got, want)
	}
}

func TestCheckSummaryStaking(t *testing.T) {
	day := dayOf(t, "2027-01-01")
	const (
		standard  = "tsc.staking.standard_over_limit"
		extended  = "tsc.staking.extended_over_limit"
		validator = "tsc.staking.validator_over_limit"
	)
	for _, tc := range []struct {
		name                         string
		validator, delegator, extend string
		want                         []string
	}{
		{"each at its limit", atValidator, atDelegator, atExtended, nil},
		{"all zero", "0", "0", "0", nil},
		{"standard one over", atValidator, "689938398360000000001", atExtended, []string{standard}},
		{"extended one over", atValidator, atDelegator, "718685831620000000001", []string{extended}},
		{"validators one over, standard at its limit", "28747433260000000001", "689938398359999999999", atExtended, []string{validator}},
		{"validators one over and standard one over", "28747433260000000001", atDelegator, atExtended, []string{standard, validator}},
		{"all three over", "28747433260000000001", atDelegator, "718685831620000000001", []string{standard, extended, validator}},
		{"delegators alone fill standard", "0", "718685831620000000000", "0", nil},
		{"delegators alone one over", "0", "718685831620000000001", "0", []string{standard}},
	} {
		checkReasons(t, tc.name, DistributionTypeStaking, day, stakingTotals(t, tc.validator, tc.delegator, tc.extend), tc.want)
	}

	// A missing reward type counts as 0.
	checkReasons(t, "only validators, at the limit", DistributionTypeStaking, day,
		map[string]*big.Int{"staking.validator": amountOf(t, atValidator)}, nil)
	checkReasons(t, "only extended, one over", DistributionTypeStaking, day,
		map[string]*big.Int{"staking.extended.delegator": amountOf(t, "718685831620000000001")}, []string{extended})
	checkReasons(t, "no totals", DistributionTypeStaking, day, nil, nil)

	// Before the start every limit is 0.
	checkReasons(t, "1 aTSC to a validator before the start", DistributionTypeStaking, dayOf(t, "2025-03-28"),
		stakingTotals(t, "1", "0", "1"), []string{standard, extended, validator})
}

// The limits follow the day's precision and cycle: on 2037-03-29 (9 decimal
// places) the staking allocation is 179.671457905 TSC.
func TestCheckSummaryLaterCycle(t *testing.T) {
	day := dayOf(t, "2037-03-29")
	l := StakingLimitsForDay(day)
	requireAmount(t, "standard", "89835728952000000000", l.Standard)
	requireAmount(t, "extended", "89835728952000000000", l.Extended)
	requireAmount(t, "validators", "3593429158000000000", l.Validators)
	checkReasons(t, "at the limits", DistributionTypeStaking, day,
		stakingTotals(t, "3593429158000000000", "86242299794000000000", "89835728952000000000"), nil)
	checkReasons(t, "standard one over", DistributionTypeStaking, day,
		stakingTotals(t, "3593429158000000000", "86242299794000000001", "89835728952000000000"),
		[]string{"tsc.staking.standard_over_limit"})
}

func TestCheckSummaryNetwork(t *testing.T) {
	huge := amountOf(t, "1000000000000000000000000000000")
	for _, day := range []uint32{0, dayOf(t, "2027-01-01"), 4294967295} {
		checkReasons(t, "network", DistributionTypeNetwork, day, map[string]*big.Int{
			"network.node.trust": huge,
			"network.node.nano":  huge,
		}, nil)
		checkReasons(t, "network, no totals", DistributionTypeNetwork, day, nil, nil)
	}
}

func TestCheckSummaryErrors(t *testing.T) {
	day := dayOf(t, "2027-01-01")
	for _, tc := range []struct {
		name   string
		typ    string
		totals map[string]*big.Int
		want   error
	}{
		{"unknown type", "other", nil, ErrUnknownDistributionType},
		{"empty type", "", nil, ErrUnknownDistributionType},
		{"unknown reward type", "staking", map[string]*big.Int{"staking.other": big.NewInt(0)}, ErrUnknownRewardType},
		{"network reward type under staking", "staking", map[string]*big.Int{"network.node.trust": big.NewInt(0)}, ErrUnknownRewardType},
		{"staking reward type under network", "network", map[string]*big.Int{"staking.validator": big.NewInt(0)}, ErrUnknownRewardType},
		{"nil total", "staking", map[string]*big.Int{"staking.validator": nil}, ErrInvalidTotal},
		{"negative total", "staking", map[string]*big.Int{"staking.delegator": big.NewInt(-1)}, ErrInvalidTotal},
		{"nil total under network", "network", map[string]*big.Int{"network.node.nano": nil}, ErrInvalidTotal},
		{"negative total under network", "network", map[string]*big.Int{"network.node.trust": big.NewInt(-5)}, ErrInvalidTotal},
	} {
		reasons, err := CheckSummary(tc.typ, day, tc.totals)
		if !errors.Is(err, tc.want) || reasons != nil {
			t.Fatalf("%s: reasons %q, error %v; want error %v", tc.name, reasons, err, tc.want)
		}
	}

	// With several faults, the error names the first reward type in sorted
	// order, every time.
	totals := map[string]*big.Int{
		"staking.validator":          big.NewInt(-1),
		"staking.delegator":          nil,
		"staking.extended.delegator": big.NewInt(-2),
	}
	_, first := CheckSummary(DistributionTypeStaking, day, totals)
	for i := 0; i < 50; i++ {
		if _, err := CheckSummary(DistributionTypeStaking, day, totals); err == nil || err.Error() != first.Error() {
			t.Fatalf("error %v, then %v", first, err)
		}
	}
	if !errors.Is(first, ErrInvalidTotal) || first.Error() != `invalid reward type total: "staking.delegator" has no total` {
		t.Fatalf("error %q", first)
	}
}

// CheckSummary never changes the totals it is given.
func TestCheckSummaryLeavesTotalsAlone(t *testing.T) {
	totals := stakingTotals(t, "28747433260000000001", atDelegator, "718685831620000000001")
	if _, err := CheckSummary(DistributionTypeStaking, dayOf(t, "2027-01-01"), totals); err != nil {
		t.Fatal(err)
	}
	requireAmount(t, "validator", "28747433260000000001", totals["staking.validator"])
	requireAmount(t, "delegator", atDelegator, totals["staking.delegator"])
	requireAmount(t, "extended", "718685831620000000001", totals["staking.extended.delegator"])
	if len(totals) != 3 {
		t.Fatalf("totals has %d entries", len(totals))
	}
}
