package app

import (
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// TestDistroParamsPin pins TSC's distro params, every field written out
// here: changing a value means editing this test too.
func TestDistroParamsPin(t *testing.T) {
	bond, ok := math.NewIntFromString("100000000000000000000")
	require.True(t, ok)
	want := distrotypes.Params{
		Owner: "",
		Approval: distrotypes.ApprovalParams{
			VotingPeriod:  24 * time.Hour,
			MinInterval:   12 * time.Hour,
			TallyInterval: time.Hour,
		},
		Finalization: distrotypes.FinalizationParams{
			ChallengePeriod: 48 * time.Hour,
			MinInterval:     12 * time.Hour,
		},
		Challenges: distrotypes.ChallengeParams{
			Bond: sdk.Coin{Denom: "aTSC", Amount: bond},
			Slashing: distrotypes.Slashing{
				Destination: distrotypes.SlashDestination_SLASH_DESTINATION_COMMUNITY_POOL,
				Recipient:   "",
			},
		},
		Voting: distrotypes.VotingParams{
			Agents: distrotypes.VotingAgentParams{MaxPerOperator: 5, MaxChangesPerDay: 10, MaxVotesPerRound: 5},
		},
	}
	got := DistroParams()
	require.Equal(t, want, got)
	// The encoded form too, so a decimal that compares equal in memory but
	// not on the chain is caught.
	wantBz, err := want.Marshal()
	require.NoError(t, err)
	gotBz, err := got.Marshal()
	require.NoError(t, err)
	require.Equal(t, wantBz, gotBz)
	require.Equal(t, "100000000000000000000aTSC", DistroChallengeBond().String())
	require.Equal(t, 100, DistroChallengeBondTSC)
	require.NoError(t, got.Validate())
	require.False(t, got.ChallengeBondUnset())
}

// TestDistroConfigPin pins TSC's distro config, every field written out
// here: changing a value means editing this test too.
func TestDistroConfigPin(t *testing.T) {
	maxSupply, ok := math.NewIntFromString("21000000000000000000000000")
	require.True(t, ok)
	want := distrotypes.Config{
		RewardDenom: "aTSC",
		Approval:    distrotypes.ApprovalConfig{VotingPeriodTolerance: 10 * time.Minute, Lockstep: false},
		Extensions: distrotypes.ExtensionsConfig{
			Challenge: distrotypes.ExtensionRange{Min: 6 * time.Hour, Max: 168 * time.Hour},
			Resume:    distrotypes.ExtensionRange{Min: 6 * time.Hour, Max: 168 * time.Hour},
		},
		Limits: distrotypes.LimitsConfig{
			MaxEvidenceSummaryBytes:  1024,
			MaxEvidenceAdditions:     10,
			MaxReasonBytes:           512,
			MaxImplementationIdBytes: 32,
			MaxUriBytes:              256,
			MaxProofDepth:            32,
			MaxClaimsPerMsg:          100,
			MaxWalletsPerHoldMsg:     100,
			AllowLongRewardTypeIds:   false,
		},
		// Claim chunks kept (the module's default, D-188).
		Performance: distrotypes.PerformanceConfig{MaxFinalizationsPerBlock: 1, MaxPrunePerBlock: 500, PruneClaimChunks: false},
		// The check off here: DistroConfigFor sets it by network. The
		// maximum supply, 21,000,000 TSC, on every chain (the module's
		// D-189).
		Supply: distrotypes.SupplyConfig{Check: false, Base: math.ZeroInt(), MaxSupply: maxSupply},
		Voting: distrotypes.VotingConfig{Groups: distrotypes.VoterGroups{
			// TSC design decisions D-10, D-11 and D-12, confirmed by the
			// owner on 2026-12-11; a disabled group's threshold is 0 (the
			// module's D-156). The license weights are D-6 (a Trust license
			// 1, a Nano license 0.05) and the cap per holder D-7 (200).
			License: distrotypes.LicenseVoterGroup{
				Enabled: false, Threshold: math.LegacyZeroDec(),
				Weights: []distrotypes.LicenseWeight{
					{LicenseType: "tsc.node.trust", Weight: math.LegacyMustNewDecFromStr("1")},
					{LicenseType: "tsc.node.nano", Weight: math.LegacyMustNewDecFromStr("0.05")},
				},
				MaxWeightPerHolder: math.LegacyMustNewDecFromStr("200"),
			},
			Validator:   distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.51")},
			Stakeholder: distrotypes.VoterGroup{Enabled: false, Threshold: math.LegacyZeroDec()},
			Trusted:     distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.75")},
		}},
	}
	require.Equal(t, want, DistroConfig())
	// The encoded form too, so a decimal that compares equal in memory but
	// not on the chain is caught.
	wantBz, err := want.Marshal()
	require.NoError(t, err)
	got := DistroConfig()
	gotBz, err := got.Marshal()
	require.NoError(t, err)
	require.Equal(t, wantBz, gotBz)
	require.NoError(t, DistroConfig().Validate())

	// DistroConfigFor is DistroConfig with the chain's supply check: on with
	// base 0 for mainnet's chain ID, off with base 0 for testnet's and for
	// every chain not in the table built without DistroLocalSupply.
	for chainID, check := range map[string]bool{"tsc_87878-1": true, "tsc_8878788-4": false, "tsc_87878-2": false, "chain-test": false, "": false} {
		c, err := DistroConfigFor(chainID)
		require.NoError(t, err, chainID)
		w := want
		w.Supply = distrotypes.SupplyConfig{Check: check, Base: math.ZeroInt(), MaxSupply: maxSupply}
		require.Equal(t, w, c, chainID)
		require.True(t, c.Supply.Base.IsZero(), chainID)
		require.Equal(t, "21000000000000000000000000", c.Supply.MaxSupply.String(), chainID)
	}
}

// The fields of the params and the config that TSC leaves at their zero
// value on purpose, each with its reason. Any other zero field fails
// TestDistroParamsAndConfigSetEveryField: a field the module adds later, or
// one TSC forgot, must be set in DistroParams or DistroConfig, or added here
// with its reason.
var (
	distroParamsZeroOnPurpose = map[string]string{
		"Owner":                         "differs by network; the v4.3 upgrade sets it (distroOwner)",
		"Challenges.Slashing.Recipient": "the community pool destination takes no recipient",
	}
	distroConfigZeroOnPurpose = map[string]string{
		"Approval.Lockstep":                   "lockstep is deferred in the module and must be false",
		"Limits.AllowLongRewardTypeIds":       "reward type ids longer than 32 bytes are refused (the module's FB-4 and its default); every TSC id fits",
		"Performance.PruneClaimChunks":        "claim chunks are kept (the module's default, D-188; the TSC design's Technical reference, section 3)",
		"Supply.Check":                        "differs by network; DistroConfigFor sets it (on for mainnet)",
		"Supply.Base":                         "differs by network; DistroConfigFor sets it (0 on mainnet)",
		"Voting.Groups.License.Enabled":       "disabled at launch (TSC design decision D-10); the weights are set so an upgrade can enable it",
		"Voting.Groups.License.Threshold":     "a disabled group's threshold is 0 (the module's D-156)",
		"Voting.Groups.Stakeholder.Enabled":   "disabled at launch (TSC design decision D-10)",
		"Voting.Groups.Stakeholder.Threshold": "a disabled group's threshold is 0 (the module's D-156)",
	}
)

// zeroLeaves walks v and returns the path of every leaf at its zero value.
// A math.Int, math.LegacyDec or time.Duration is a leaf; a struct is walked
// field by field and a slice element by element (an empty slice is a zero
// leaf).
func zeroLeaves(t *testing.T, v reflect.Value, path string, out *[]string) {
	t.Helper()
	add := func() { *out = append(*out, path) }
	switch x := v.Interface().(type) {
	case math.Int:
		if x.IsNil() || x.IsZero() {
			add()
		}
		return
	case math.LegacyDec:
		if x.IsNil() || x.IsZero() {
			add()
		}
		return
	case time.Duration:
		if x == 0 {
			add()
		}
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			require.True(t, f.IsExported(), "%s.%s is unexported: teach zeroLeaves its type", path, f.Name)
			p := f.Name
			if path != "" {
				p = path + "." + f.Name
			}
			zeroLeaves(t, v.Field(i), p, out)
		}
	case reflect.Slice:
		if v.Len() == 0 {
			add()
		}
		for i := 0; i < v.Len(); i++ {
			zeroLeaves(t, v.Index(i), fmt.Sprintf("%s[%d]", path, i), out)
		}
	case reflect.Ptr, reflect.Map, reflect.Interface:
		t.Fatalf("%s is a %s: teach zeroLeaves how to read it", path, v.Kind())
	default:
		if v.IsZero() {
			add()
		}
	}
}

// Every leaf of DistroParams and DistroConfig is set, but for the fields
// listed above, which must be zero.
func TestDistroParamsAndConfigSetEveryField(t *testing.T) {
	for _, c := range []struct {
		name    string
		v       any
		allowed map[string]string
	}{
		{"params", DistroParams(), distroParamsZeroOnPurpose},
		{"config", DistroConfig(), distroConfigZeroOnPurpose},
	} {
		var zero []string
		zeroLeaves(t, reflect.ValueOf(c.v), "", &zero)
		var allowed []string
		for p := range c.allowed {
			allowed = append(allowed, p)
		}
		sort.Strings(zero)
		sort.Strings(allowed)
		require.Equal(t, allowed, zero, "%s: the zero fields must be exactly the ones listed with a reason", c.name)
	}
}
