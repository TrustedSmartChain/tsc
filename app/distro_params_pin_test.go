package app

import (
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"
	"cosmossdk.io/math"

	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/client/flags"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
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
			// TSC design decision D-22.
			VotingPeriod:  4 * time.Hour,
			MinInterval:   12 * time.Hour,
			TallyInterval: time.Hour,
		},
		Finalization: distrotypes.FinalizationParams{
			ChallengePeriod: 48 * time.Hour,
			MinInterval:     12 * time.Hour,
			// TSC design decision D-23.
			MinChallengeWindow: 72 * time.Hour,
		},
		Challenges: distrotypes.ChallengeParams{
			Bond: sdk.Coin{Denom: "aTSC", Amount: bond},
			Slashing: distrotypes.Slashing{
				Destination: distrotypes.SlashDestination_SLASH_DESTINATION_COMMUNITY_POOL,
				Recipient:   "",
			},
		},
		Voting: distrotypes.VotingParams{
			Agents: distrotypes.VotingAgentParams{MaxPerOperator: 5, MaxChangesPerDay: 5, MaxVotesPerRound: 5},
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
			MaxChallengeSummaryBytes:  512,
			MaxEvidenceSummaryBytes:   1024,
			MaxEvidenceEntries:        10,
			MaxResolutionSummaryBytes: 512,
			MaxImplementationIdBytes:  32,
			MaxUriBytes:               256,
			MaxProofDepth:             32,
			MaxClaimsPerMsg:           100,
			AllowLongRewardTypeIds:    false,
		},
		Performance: distrotypes.PerformanceConfig{MaxFinalizationsPerBlock: 1},
		// Nothing pruned (the module's defaults); the interval and the most
		// records a block prunes are the module's defaults.
		Pruning: distrotypes.PruningConfig{Votes: false, VoteCounters: false, ClaimChunks: false, Interval: 10, MaxRecordsPerBlock: 500},
		// The maximum supply, 21,000,000 TSC, on every chain (the module's
		// D-189), and no other supply setting (D-164).
		Supply: distrotypes.SupplyConfig{MaxSupply: maxSupply},
		Voting: distrotypes.VotingConfig{Groups: distrotypes.VoterGroups{
			// TSC design decisions D-10, D-11 and D-25; a disabled group's
			// threshold is 0 (the module's D-156), and a disabled license
			// group has no weights and no cap (D-202). D-6 and D-7 hold the
			// weights and the cap for when an upgrade enables it.
			License: &distrotypes.LicenseVoterGroup{
				Enabled: false, Threshold: math.LegacyZeroDec(),
				Weights:            nil,
				MaxWeightPerHolder: math.LegacyZeroDec(),
			},
			Validator:       &distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.51")},
			Stakeholder:     &distrotypes.VoterGroup{Enabled: false, Threshold: math.LegacyZeroDec()},
			TrustedOperator: &distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.51")},
		}},
		// Claims and voting-agent messages pay the normal fee.
		FeeExemptions: distrotypes.FeeExemptionsConfig{SelfClaims: false, VotingAgentMessages: false},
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
	// The license group, disabled, has nothing else set.
	require.Empty(t, DistroConfig().Voting.Groups.License.Weights)
	require.True(t, DistroConfig().Voting.Groups.License.MaxWeightPerHolder.IsZero())
}

// The keeper's own check of the voter groups: the module refuses TSC's
// config with the license group given weights or a cap while it is
// disabled (the module's D-202), and with any group left undefined, so the
// node does not start; TSC's own config passes.
func TestDistroConfigLicenseGroupDisabled(t *testing.T) {
	require.NoError(t, DistroConfig().Validate())
	withWeights := DistroConfig()
	withWeights.Voting.Groups.License = &distrotypes.LicenseVoterGroup{
		Enabled: false, Threshold: math.LegacyZeroDec(),
		Weights: []distrotypes.LicenseWeight{
			{LicenseType: DistroTrustLicenseType, Weight: math.LegacyOneDec()},
			{LicenseType: DistroNanoLicenseType, Weight: math.LegacyMustNewDecFromStr("0.05")},
		},
		MaxWeightPerHolder: math.LegacyZeroDec(),
	}
	require.ErrorIs(t, withWeights.Validate(), distrotypes.ErrInvalidConfig)
	require.ErrorContains(t, withWeights.Validate(), "voting.groups.license.weights")
	withCap := DistroConfig()
	withCap.Voting.Groups.License = &distrotypes.LicenseVoterGroup{Enabled: false, Threshold: math.LegacyZeroDec(), MaxWeightPerHolder: math.LegacyNewDec(200)}
	require.ErrorContains(t, withCap.Validate(), "voting.groups.license.max_weight_per_holder")
	undefined := DistroConfig()
	undefined.Voting.Groups.Stakeholder = nil
	require.ErrorIs(t, undefined.Validate(), distrotypes.ErrInvalidConfig)

	// The app builds its keeper from distroConfig: built with the weights,
	// the node does not start.
	build := func() {
		NewChainApp(log.NewNopLogger(), dbm.NewMemDB(), nil, false,
			simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir(), flags.FlagChainID: "chain-test"})
	}
	require.NotPanics(t, build)
	prev := distroConfig
	t.Cleanup(func() { distroConfig = prev })
	distroConfig = func() distrotypes.Config { return withWeights }
	require.Contains(t, panicText(t, build), "voting.groups.license.weights")
}

// panicText runs f, which must panic, and returns what it panicked with as
// text.
func panicText(t *testing.T, f func()) (text string) {
	t.Helper()
	defer func() {
		r := recover()
		require.NotNil(t, r, "no panic")
		text = fmt.Sprint(r)
	}()
	f()
	return ""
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
		"Approval.Lockstep":                        "lockstep is deferred in the module and must be false",
		"Limits.AllowLongRewardTypeIds":            "reward type ids longer than 32 bytes are refused (the module's FB-4 and its default); every TSC id fits",
		"Pruning.Votes":                            "votes are kept (the module's default; the TSC design's Technical reference, section 3)",
		"Pruning.VoteCounters":                     "vote counters are kept (the module's default; the TSC design's Technical reference, section 3)",
		"Pruning.ClaimChunks":                      "claim chunks are kept (the module's default, D-188; the TSC design's Technical reference, section 3)",
		"Voting.Groups.License.Enabled":            "disabled at launch (TSC design decision D-10)",
		"Voting.Groups.License.Threshold":          "a disabled group's threshold is 0 (the module's D-156)",
		"Voting.Groups.License.Weights":            "a disabled license group has no weights (the module's D-202); D-6 holds them for when an upgrade enables it",
		"Voting.Groups.License.MaxWeightPerHolder": "a disabled license group has no cap (the module's D-202); D-7 holds it for when an upgrade enables it",
		"FeeExemptions.SelfClaims":                 "claims pay the normal fee (the TSC design's Technical reference, section 3)",
		"FeeExemptions.VotingAgentMessages":        "authorizing and revoking voting agents pay the normal fee (the TSC design's Technical reference, section 3)",
		"Voting.Groups.Stakeholder.Enabled":        "disabled at launch (TSC design decision D-10)",
		"Voting.Groups.Stakeholder.Threshold":      "a disabled group's threshold is 0 (the module's D-156)",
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
	case reflect.Ptr:
		if v.IsNil() {
			add()
			return
		}
		zeroLeaves(t, v.Elem(), path, out)
	case reflect.Map, reflect.Interface:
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
