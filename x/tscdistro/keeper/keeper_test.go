package keeper_test

import (
	"context"
	"crypto/sha256"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/log"
	sdkmath "cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil/integration"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	"github.com/cosmos/cosmos-sdk/types/query"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	module "github.com/TrustedSmartChain/tsc/v4/x/tscdistro"
	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/keeper"
	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// fakeLicenses is the x/license read a release makes: each holder's
// licenses, active or revoked, of any type.
type fakeLicenses struct {
	byHolder map[string][]licensetypes.License
}

func (f *fakeLicenses) IterateActiveLicenses(_ context.Context, holder, licenseType string, fn func(licensetypes.License) bool) error {
	for _, l := range f.byHolder[holder] {
		if l.Type != licenseType || l.Status != licensetypes.StatusActive {
			continue
		}
		if fn(l) {
			return nil
		}
	}
	return nil
}

func (f *fakeLicenses) add(holder sdk.AccAddress, licenseType, start string, status licensetypes.LicenseStatus) {
	h := holder.String()
	f.byHolder[h] = append(f.byHolder[h], licensetypes.License{
		Id: uint64(len(f.byHolder[h]) + 1), Type: licenseType, Holder: h, StartDate: start, Status: status,
	})
}

// fakeActions is the distro keeper's action check: who holds which of
// TSC's three actions.
type fakeActions struct{ granted map[string]map[string]bool }

func (f *fakeActions) RequireAction(_ context.Context, address, action string) error {
	if f.granted[address][action] {
		return nil
	}
	return distrotypes.ErrUnauthorized.Wrapf("%s does not hold %q", address, action)
}

func (f *fakeActions) grant(address sdk.AccAddress, action string) {
	if f.granted[address.String()] == nil {
		f.granted[address.String()] = map[string]bool{}
	}
	f.granted[address.String()][action] = true
}

type fixture struct {
	ctx      sdk.Context
	key      *storetypes.KVStoreKey
	k        keeper.Keeper
	ms       types.MsgServer
	licenses *fakeLicenses
	actions  *fakeActions
	signer   sdk.AccAddress
}

// fixtureTime is 2026-12-06 12:00 UTC: 2026-09-07 plus 90 days.
var fixtureTime = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func addr(label string) sdk.AccAddress {
	h := sha256.Sum256([]byte("tscdistro test/" + label))
	return sdk.AccAddress(h[:20])
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	encCfg := moduletestutil.MakeTestEncodingConfig(module.AppModuleBasic{})
	key := storetypes.NewKVStoreKey(types.StoreKey)
	logger := log.NewNopLogger()
	ctx := sdk.NewContext(integration.CreateMultiStore(map[string]*storetypes.KVStoreKey{types.StoreKey: key}, logger),
		cmtproto.Header{Height: 7, Time: fixtureTime}, false, logger)
	f := &fixture{
		ctx: ctx, key: key,
		licenses: &fakeLicenses{byHolder: map[string][]licensetypes.License{}},
		actions:  &fakeActions{granted: map[string]map[string]bool{}},
		signer:   addr("releaser"),
	}
	f.k = keeper.NewKeeper(encCfg.Codec, runtime.NewKVStoreService(key),
		addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix()), f.licenses)
	f.k.SetActionKeeper(f.actions)
	f.ms = keeper.NewMsgServerImpl(f.k)
	f.actions.grant(f.signer, types.ActionRelease)
	return f
}

func (f *fixture) release(signer sdk.AccAddress, items ...types.NanoRewardReleaseItem) (*types.MsgReleaseNanoRewardsResponse, error) {
	return f.ms.ReleaseNanoRewards(f.ctx, &types.MsgReleaseNanoRewards{Signer: signer.String(), Releases: items})
}

func item(op sdk.AccAddress, date string) types.NanoRewardReleaseItem {
	return types.NanoRewardReleaseItem{Operator: op.String(), HoldStartDate: date}
}

func day(t *testing.T, date string) uint32 {
	t.Helper()
	d, err := distrotypes.DayFromDate(date)
	require.NoError(t, err)
	return d
}

// releaseRecord is a stored release of op's date, released by signer at
// height 1 and fixtureTime.
func releaseRecord(op sdk.AccAddress, date string, signer sdk.AccAddress) types.NanoRewardRelease {
	return types.NanoRewardRelease{Operator: op.String(), HoldStartDate: date, ReleasedHeight: 1, ReleasedTime: fixtureTime, ReleasedBy: signer.String()}
}

// storeDump is every key and value of the module's store.
func (f *fixture) storeDump() map[string]string {
	out := map[string]string{}
	it := f.ctx.KVStore(f.key).Iterator(nil, nil)
	defer it.Close()
	for ; it.Valid(); it.Next() {
		out[string(it.Key())] = string(it.Value())
	}
	return out
}

func releasedEvents(ctx sdk.Context) int {
	n := 0
	for _, e := range ctx.EventManager().Events() {
		if e.Type == "tscdistro.v1.EventNanoRewardsReleased" {
			n++
		}
	}
	return n
}

// Section 8.2, the number of pairs: 1 to 100, else ErrTooManyNanoReleases.
func TestReleaseCount(t *testing.T) {
	f := newFixture(t)
	_, err := f.release(f.signer)
	require.ErrorIs(t, err, types.ErrTooManyNanoReleases, "no pair")

	var items []types.NanoRewardReleaseItem
	for i := 0; i < 101; i++ {
		op := addr(string(rune('a'+i%26)) + strings.Repeat("x", i/26))
		f.licenses.add(op, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
		items = append(items, item(op, "2026-09-07"))
	}
	_, err = f.release(f.signer, items...)
	require.ErrorIs(t, err, types.ErrTooManyNanoReleases, "101 pairs")
	require.Empty(t, f.storeDump())

	res, err := f.release(f.signer, items[:100]...)
	require.NoError(t, err, "100 pairs")
	require.Len(t, res.Released, 100)
	require.Equal(t, 100, releasedEvents(f.ctx))
}

// Section 8.2, the item's fields: a valid address, else ErrInvalidAddress;
// a YYYY-MM-DD date, else ErrInvalidDate. Either fails the whole message.
func TestReleaseItemValidation(t *testing.T) {
	f := newFixture(t)
	op := addr("operator")
	f.licenses.add(op, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	good := item(op, "2026-09-07")
	for _, tc := range []struct {
		name string
		it   types.NanoRewardReleaseItem
		want error
	}{
		{"empty operator", types.NanoRewardReleaseItem{HoldStartDate: "2026-09-07"}, types.ErrInvalidAddress},
		{"not an address", types.NanoRewardReleaseItem{Operator: "tsc1nope", HoldStartDate: "2026-09-07"}, types.ErrInvalidAddress},
		{"another prefix", types.NanoRewardReleaseItem{Operator: sdk.MustBech32ifyAddressBytes("other", op), HoldStartDate: "2026-09-07"}, types.ErrInvalidAddress},
		{"empty date", item(op, ""), types.ErrInvalidDate},
		{"not canonical", item(op, "2026-9-07"), types.ErrInvalidDate},
		{"not a day", item(op, "2026-02-30"), types.ErrInvalidDate},
		{"a time", item(op, "2026-09-07T00:00:00Z"), types.ErrInvalidDate},
		{"before 1970", item(op, "1969-12-31"), types.ErrInvalidDate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.release(f.signer, good, tc.it)
			require.ErrorIs(t, err, tc.want)
			require.Empty(t, f.storeDump(), "nothing is released")
		})
	}
}

// Section 8.2, the signer: it must hold tsc.rewards.nano.release in the
// distro module's access control.
func TestReleaseNeedsTheAction(t *testing.T) {
	f := newFixture(t)
	op := addr("operator")
	f.licenses.add(op, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	other := addr("not granted")
	_, err := f.release(other, item(op, "2026-09-07"))
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized)
	require.Empty(t, f.storeDump())
	_, err = f.ms.ReleaseNanoRewards(f.ctx, &types.MsgReleaseNanoRewards{Signer: "nope", Releases: []types.NanoRewardReleaseItem{item(op, "2026-09-07")}})
	require.ErrorIs(t, err, types.ErrInvalidAddress)

	_, err = f.release(f.signer, item(op, "2026-09-07"))
	require.NoError(t, err)

	// A keeper whose distro keeper was never set refuses every release.
	encCfg := moduletestutil.MakeTestEncodingConfig(module.AppModuleBasic{})
	unset := keeper.NewKeeper(encCfg.Codec, runtime.NewKVStoreService(f.key), addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix()), f.licenses)
	_, err = keeper.NewMsgServerImpl(unset).ReleaseNanoRewards(f.ctx, &types.MsgReleaseNanoRewards{Signer: f.signer.String(), Releases: []types.NanoRewardReleaseItem{item(op, "2026-09-08")}})
	require.ErrorContains(t, err, "the distro keeper is not set")
	require.Panics(t, func() { f.k.SetActionKeeper(f.actions) }, "set twice")
}

// Section 8.2, the 90 days: hold_start_date plus 90 days on or before the
// block's UTC date, else ErrNanoHoldPeriodNotOver. The block's time zone
// does not matter, and a start date at the top of the date range does not
// overflow.
func TestReleaseHoldPeriod(t *testing.T) {
	f := newFixture(t)
	op := addr("operator")
	for _, d := range []string{"2026-09-07", "2026-09-08", "9999-12-31"} {
		f.licenses.add(op, types.NanoLicenseType, d, licensetypes.StatusActive)
	}
	// 2026-09-08 plus 90 is 2026-12-07, after the block's date.
	_, err := f.release(f.signer, item(op, "2026-09-08"))
	require.ErrorIs(t, err, types.ErrNanoHoldPeriodNotOver)
	_, err = f.release(f.signer, item(op, "9999-12-31"))
	require.ErrorIs(t, err, types.ErrNanoHoldPeriodNotOver)
	// The last second of 2026-12-06 UTC, given in another zone, is still
	// 2026-12-06: 2026-09-08 is not over yet; 2026-09-07 is.
	zone := time.FixedZone("UTC+10", 10*3600)
	f.ctx = f.ctx.WithBlockTime(time.Date(2026, 12, 7, 9, 59, 59, 0, zone))
	_, err = f.release(f.signer, item(op, "2026-09-08"))
	require.ErrorIs(t, err, types.ErrNanoHoldPeriodNotOver)
	_, err = f.release(f.signer, item(op, "2026-09-07"))
	require.NoError(t, err, "start + 90 is the block's date")
	// The next second is 2026-12-07 UTC.
	f.ctx = f.ctx.WithBlockTime(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC))
	_, err = f.release(f.signer, item(op, "2026-09-08"))
	require.NoError(t, err)

	require.True(t, types.HoldOver(math.MaxUint32, math.MaxInt64), "no overflow at the top of uint32")
	require.True(t, types.HoldOver(math.MaxUint32, int64(math.MaxUint32)+90))
	require.False(t, types.HoldOver(math.MaxUint32, int64(math.MaxUint32)+89))
}

// Section 8.2, the active license: the operator has at least one active
// tsc.node.nano license whose start_date is hold_start_date, else
// ErrNoActiveNanoLicense.
func TestReleaseNeedsAnActiveNanoLicense(t *testing.T) {
	op, someone := addr("operator"), addr("someone else")
	for _, tc := range []struct {
		name  string
		setup func(l *fakeLicenses)
		ok    bool
	}{
		{"none", func(*fakeLicenses) {}, false},
		{"another start date", func(l *fakeLicenses) { l.add(op, types.NanoLicenseType, "2026-09-06", licensetypes.StatusActive) }, false},
		{"revoked", func(l *fakeLicenses) { l.add(op, types.NanoLicenseType, "2026-09-07", licensetypes.StatusRevoked) }, false},
		{"a trust license", func(l *fakeLicenses) { l.add(op, "tsc.node.trust", "2026-09-07", licensetypes.StatusActive) }, false},
		{"another holder's", func(l *fakeLicenses) { l.add(someone, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive) }, false},
		{"a non-canonical start date", func(l *fakeLicenses) { l.add(op, types.NanoLicenseType, "2026-9-07", licensetypes.StatusActive) }, false},
		{"one revoked and one active", func(l *fakeLicenses) {
			l.add(op, types.NanoLicenseType, "2026-09-07", licensetypes.StatusRevoked)
			l.add(op, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f.licenses)
			_, err := f.release(f.signer, item(op, "2026-09-07"))
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, types.ErrNoActiveNanoLicense)
			require.Empty(t, f.storeDump())
		})
	}
}

// Section 8.2, the effects: if any pair fails, nothing is released;
// otherwise a record for each new pair and one event each. A pair already
// released, or repeated in the message, changes nothing, gets no further
// check and emits nothing. One operator has one record for a date however
// its address is spelled.
func TestReleaseEffects(t *testing.T) {
	f := newFixture(t)
	a, b := addr("operator a"), addr("operator b")
	f.licenses.add(a, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	f.licenses.add(a, types.NanoLicenseType, "2026-08-02", licensetypes.StatusActive)
	f.licenses.add(b, types.NanoLicenseType, "2026-08-02", licensetypes.StatusActive)

	// One good pair and one without a license: nothing.
	_, err := f.release(f.signer, item(a, "2026-09-07"), item(b, "2026-09-07"))
	require.ErrorIs(t, err, types.ErrNoActiveNanoLicense)
	require.Empty(t, f.storeDump())
	require.Zero(t, releasedEvents(f.ctx))

	// Two new pairs, one repeated, one spelled in upper case.
	upper := strings.ToUpper(a.String())
	f.ctx = f.ctx.WithEventManager(sdk.NewEventManager())
	res, err := f.release(f.signer, item(a, "2026-09-07"), item(b, "2026-08-02"), item(a, "2026-09-07"),
		types.NanoRewardReleaseItem{Operator: upper, HoldStartDate: "2026-09-07"})
	require.NoError(t, err)
	require.Equal(t, []types.NanoRewardReleaseItem{item(a, "2026-09-07"), item(b, "2026-08-02")}, res.Released)
	require.Equal(t, 2, releasedEvents(f.ctx))
	for _, e := range f.ctx.EventManager().Events() {
		if e.Type != "tscdistro.v1.EventNanoRewardsReleased" {
			continue
		}
		attrs := map[string]string{}
		for _, at := range e.Attributes {
			attrs[at.Key] = at.Value
		}
		require.Equal(t, `"`+f.signer.String()+`"`, attrs["signer"])
		require.Contains(t, []string{`"` + a.String() + `"`, `"` + b.String() + `"`}, attrs["operator"])
	}
	r, err := f.k.Releases.Get(f.ctx, collectionsKey(a, "2026-09-07"))
	require.NoError(t, err)
	require.Equal(t, types.NanoRewardRelease{Operator: a.String(), HoldStartDate: "2026-09-07",
		ReleasedHeight: 7, ReleasedTime: fixtureTime, ReleasedBy: f.signer.String()}, r)
	require.Len(t, f.storeDump(), 2)
	for k := range f.storeDump() {
		require.Equal(t, byte(104), k[0], "stored at the module store's prefix 104")
		require.True(t, strings.HasSuffix(k, "2026-09-07") || strings.HasSuffix(k, "2026-08-02"),
			"the key ends with the date's text: %x", k)
	}

	// Already released: nothing changes and no further check, even with
	// the licenses since revoked and at a later height.
	f.licenses.byHolder = map[string][]licensetypes.License{}
	before := f.storeDump()
	f.ctx = f.ctx.WithEventManager(sdk.NewEventManager()).WithBlockHeight(9)
	res, err = f.release(f.signer, types.NanoRewardReleaseItem{Operator: upper, HoldStartDate: "2026-09-07"}, item(b, "2026-08-02"))
	require.NoError(t, err)
	require.Empty(t, res.Released)
	require.Zero(t, releasedEvents(f.ctx))
	require.Equal(t, before, f.storeDump())
	// A new pair with them still needs its license.
	_, err = f.release(f.signer, item(a, "2026-09-07"), item(a, "2026-08-02"))
	require.ErrorIs(t, err, types.ErrNoActiveNanoLicense)
	require.Equal(t, before, f.storeDump())
}

// Section 8.4, the claim check, row by row.
func TestCheckClaim(t *testing.T) {
	f := newFixture(t)
	op, other := addr("operator"), addr("someone else")
	require.NoError(t, f.k.Releases.Set(f.ctx, collectionsKey(op, "2026-08-02"), releaseRecord(op, "2026-08-02", f.signer)))
	// A release whose hold period is not over, as a longer hold period
	// would leave one.
	require.NoError(t, f.k.Releases.Set(f.ctx, collectionsKey(op, "2026-11-01"), releaseRecord(op, "2026-11-01", f.signer)))
	reward := func(rewardType string, recipient sdk.AccAddress, attrs map[string]string) distrotypes.ClaimReward {
		return distrotypes.ClaimReward{DistributionType: "network", Day: day(t, "2026-12-01"), Algorithm: 2,
			RewardType: rewardType, Recipient: recipient, Amount: sdkmath.NewInt(5), Attributes: attrs}
	}
	date := func(d string) map[string]string { return map[string]string{types.HoldStartDateField: d} }
	tooEarly, notReleased := types.ReasonTooEarly, types.ReasonNotReleased
	for _, tc := range []struct {
		name string
		r    distrotypes.ClaimReward
		want []string
	}{
		{"a trust reward", reward("network.node.trust", op, nil), nil},
		{"a trust reward with the field anyway", reward("network.node.trust", op, date("2026-12-01")), nil},
		{"a staking reward", reward("staking.validator", op, nil), nil},
		{"a nano reward with no date", reward(types.NanoRewardType, op, nil), nil},
		{"a nano reward with no date, empty map", reward(types.NanoRewardType, op, map[string]string{}), nil},
		{"too early and not released", reward(types.NanoRewardType, op, date("2026-09-08")), []string{tooEarly, notReleased}},
		{"over, not released", reward(types.NanoRewardType, op, date("2026-09-07")), []string{notReleased}},
		{"over and released", reward(types.NanoRewardType, op, date("2026-08-02")), nil},
		{"released for another operator", reward(types.NanoRewardType, other, date("2026-08-02")), []string{notReleased}},
		{"released but too early", reward(types.NanoRewardType, op, date("2026-11-01")), []string{tooEarly}},
		{"far in the future", reward(types.NanoRewardType, op, date("9999-12-31")), []string{tooEarly, notReleased}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := f.storeDump()
			got, err := f.k.CheckClaim(f.ctx, tc.r)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Subset(t, f.k.Reasons(), got, "every reason given is listed in Reasons")
			require.Equal(t, before, f.storeDump(), "the check writes nothing")
		})
	}
	for _, bad := range []string{"", "2026-9-07", "2026-02-30", "soon"} {
		_, err := f.k.CheckClaim(f.ctx, reward(types.NanoRewardType, op, date(bad)))
		require.ErrorIs(t, err, types.ErrInvalidDate, "%q is an error, not a pass", bad)
	}
}

// Sections 8.4 and 10: the claim check lists exactly its three reasons, in
// the form the distro keeper accepts (at least two parts, not in the claim
// category), so a claim can name them in skip.
func TestClaimCheckReasons(t *testing.T) {
	f := newFixture(t)
	require.Equal(t, []string{"tsc.claim.too_early", "tsc.claim.not_released", "tsc.claim.wallet_hold"}, f.k.Reasons())
	require.NoError(t, distrotypes.ValidateClaimReasons(f.k.Reasons()))
}

// Section 8.3: every release or one operator's, ordered by operator and
// then date, a page at a time; the answer does not depend on the block time.
func TestQueryReleases(t *testing.T) {
	f := newFixture(t)
	q := keeper.NewQuerier(f.k)
	ops := []sdk.AccAddress{addr("q1"), addr("q2"), addr("q3")}
	dates := []string{"2026-08-02", "2026-07-04", "2026-09-07"}
	for _, op := range ops {
		for _, d := range dates {
			f.licenses.add(op, types.NanoLicenseType, d, licensetypes.StatusActive)
		}
	}
	var items []types.NanoRewardReleaseItem
	for _, op := range ops {
		for _, d := range dates {
			items = append(items, item(op, d))
		}
	}
	_, err := f.release(f.signer, items...)
	require.NoError(t, err)

	all, err := q.NanoRewardReleases(f.ctx, &types.QueryNanoRewardReleasesRequest{})
	require.NoError(t, err)
	require.Len(t, all.Releases, 9)
	for i := 1; i < len(all.Releases); i++ {
		a, b := all.Releases[i-1], all.Releases[i]
		ab, bb := sdk.MustAccAddressFromBech32(a.Operator), sdk.MustAccAddressFromBech32(b.Operator)
		require.True(t, string(ab) < string(bb) || (string(ab) == string(bb) && a.HoldStartDate < b.HoldStartDate), "ordered by operator, then date")
	}

	one, err := q.NanoRewardReleases(f.ctx, &types.QueryNanoRewardReleasesRequest{Operator: strings.ToUpper(ops[1].String())})
	require.NoError(t, err)
	require.Len(t, one.Releases, 3)
	for i, r := range one.Releases {
		require.Equal(t, ops[1].String(), r.Operator)
		require.Equal(t, []string{"2026-07-04", "2026-08-02", "2026-09-07"}[i], r.HoldStartDate)
	}

	// Pages of two, with the next key, then the rest.
	var paged []types.NanoRewardRelease
	var next []byte
	for {
		res, err := q.NanoRewardReleases(f.ctx, &types.QueryNanoRewardReleasesRequest{Pagination: pageReq(next, 2)})
		require.NoError(t, err)
		paged = append(paged, res.Releases...)
		if res.Pagination == nil || len(res.Pagination.NextKey) == 0 {
			break
		}
		next = res.Pagination.NextKey
	}
	require.Equal(t, all.Releases, paged)

	// Another block time, as at a past height: the same answer.
	f.ctx = f.ctx.WithBlockTime(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	again, err := q.NanoRewardReleases(f.ctx, &types.QueryNanoRewardReleasesRequest{})
	require.NoError(t, err)
	require.Equal(t, all.Releases, again.Releases)

	none, err := q.NanoRewardReleases(f.ctx, &types.QueryNanoRewardReleasesRequest{Operator: addr("nobody").String()})
	require.NoError(t, err)
	require.Empty(t, none.Releases)
	_, err = q.NanoRewardReleases(f.ctx, &types.QueryNanoRewardReleasesRequest{Operator: "nope"})
	require.ErrorContains(t, err, "InvalidArgument")
	_, err = q.NanoRewardReleases(f.ctx, nil)
	require.ErrorContains(t, err, "InvalidArgument")
}

// Genesis: export and import carry every release; validation refuses an
// invalid or non-canonical address, an invalid date, a negative height and
// a duplicate; import refuses a release already stored.
func TestGenesis(t *testing.T) {
	f := newFixture(t)
	a, b := addr("g1"), addr("g2")
	f.licenses.add(a, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	f.licenses.add(b, types.NanoLicenseType, "2026-08-02", licensetypes.StatusActive)
	_, err := f.release(f.signer, item(a, "2026-09-07"), item(b, "2026-08-02"))
	require.NoError(t, err)
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Len(t, gs.Releases, 2)
	require.NoError(t, gs.Validate())

	g := newFixture(t)
	require.NoError(t, g.k.InitGenesis(g.ctx, gs))
	require.Equal(t, f.storeDump(), g.storeDump())
	again, err := g.k.ExportGenesis(g.ctx)
	require.NoError(t, err)
	require.Equal(t, gs, again)
	require.ErrorIs(t, g.k.InitGenesis(g.ctx, gs), types.ErrInvalidGenesis, "already stored")

	fresh := newFixture(t)
	empty, err := fresh.k.ExportGenesis(fresh.ctx)
	require.NoError(t, err)
	require.Equal(t, types.DefaultGenesis(), empty)

	r := gs.Releases[0]
	for _, tc := range []struct {
		name   string
		change func(*types.NanoRewardRelease)
		want   error
	}{
		{"operator", func(r *types.NanoRewardRelease) { r.Operator = "nope" }, types.ErrInvalidAddress},
		{"operator in upper case", func(r *types.NanoRewardRelease) { r.Operator = strings.ToUpper(r.Operator) }, types.ErrInvalidAddress},
		{"released_by", func(r *types.NanoRewardRelease) { r.ReleasedBy = "" }, types.ErrInvalidAddress},
		{"empty date", func(r *types.NanoRewardRelease) { r.HoldStartDate = "" }, types.ErrInvalidDate},
		{"a day number", func(r *types.NanoRewardRelease) { r.HoldStartDate = "20703" }, types.ErrInvalidDate},
		{"not canonical", func(r *types.NanoRewardRelease) { r.HoldStartDate = "2026-9-07" }, types.ErrInvalidDate},
		{"not a day", func(r *types.NanoRewardRelease) { r.HoldStartDate = "2026-02-30" }, types.ErrInvalidDate},
		{"a time", func(r *types.NanoRewardRelease) { r.HoldStartDate = "2026-09-07T00:00:00Z" }, types.ErrInvalidDate},
		{"surrounding space", func(r *types.NanoRewardRelease) { r.HoldStartDate = " 2026-09-07" }, types.ErrInvalidDate},
		{"before 1970", func(r *types.NanoRewardRelease) { r.HoldStartDate = "1969-12-31" }, types.ErrInvalidDate},
		{"height", func(r *types.NanoRewardRelease) { r.ReleasedHeight = -1 }, types.ErrInvalidGenesis},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := r
			tc.change(&bad)
			err := (&types.GenesisState{Releases: []types.NanoRewardRelease{bad}}).Validate()
			require.ErrorIs(t, err, types.ErrInvalidGenesis)
			require.ErrorIs(t, err, tc.want)
			h := newFixture(t)
			require.Error(t, h.k.InitGenesis(h.ctx, &types.GenesisState{Releases: []types.NanoRewardRelease{bad}}))
			require.Empty(t, h.storeDump())
		})
	}
	dup := &types.GenesisState{Releases: []types.NanoRewardRelease{r, r}}
	require.ErrorContains(t, dup.Validate(), "released twice")
	for _, d := range []string{"1970-01-01", "2026-09-07", "9999-12-31"} {
		got, err := types.ParseDate(d)
		require.NoError(t, err, d)
		require.Equal(t, day(t, d), got)
	}
	for _, d := range []string{"", "10000-01-01", "2026-9-7", "2026-09-07 "} {
		_, err := types.ParseDate(d)
		require.ErrorIs(t, err, types.ErrInvalidDate, "%q", d)
	}
}

// Task T-26: a release's hold_start_date is stored as YYYY-MM-DD text, in
// the record and in its key (operator, then the date's text). A release of
// several dates, made in any order, comes back in date order from the
// store, the query and the export, and a genesis file with releases
// exports and imports unchanged, the stored bytes included.
func TestReleaseDatesStoredAsText(t *testing.T) {
	f := newFixture(t)
	op := addr("text dates")
	// Released out of order, across a year, a month and a day boundary.
	dates := []string{"2026-09-07", "2025-12-31", "2026-01-01", "2026-08-31", "2026-09-01", "2026-08-02"}
	for _, d := range dates {
		f.licenses.add(op, types.NanoLicenseType, d, licensetypes.StatusActive)
	}
	for _, d := range dates {
		_, err := f.release(f.signer, item(op, d))
		require.NoError(t, err, d)
	}
	sorted := []string{"2025-12-31", "2026-01-01", "2026-08-02", "2026-08-31", "2026-09-01", "2026-09-07"}

	// The store: each key ends with the date's text, in date order.
	var keys []string
	require.NoError(t, f.k.Releases.Walk(f.ctx, nil, func(k collections.Pair[sdk.AccAddress, string], r types.NanoRewardRelease) (bool, error) {
		require.Equal(t, k.K2(), r.HoldStartDate, "the key's date is the record's")
		keys = append(keys, k.K2())
		return false, nil
	}))
	require.Equal(t, sorted, keys)
	raw := make([]string, 0, len(sorted))
	it := f.ctx.KVStore(f.key).Iterator(nil, nil)
	for ; it.Valid(); it.Next() {
		raw = append(raw, string(it.Key()[len(it.Key())-len("YYYY-MM-DD"):]))
	}
	require.NoError(t, it.Close())
	require.Equal(t, sorted, raw, "the raw keys end with the date's text and sort in date order")

	// The query and the export give the same order.
	res, err := keeper.NewQuerier(f.k).NanoRewardReleases(f.ctx, &types.QueryNanoRewardReleasesRequest{Operator: op.String()})
	require.NoError(t, err)
	var got []string
	for _, r := range res.Releases {
		got = append(got, r.HoldStartDate)
	}
	require.Equal(t, sorted, got)
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	got = got[:0]
	for _, r := range gs.Releases {
		got = append(got, r.HoldStartDate)
	}
	require.Equal(t, sorted, got)

	// Export, JSON and back, import: the same genesis and the same bytes.
	cdc := moduletestutil.MakeTestEncodingConfig(module.AppModuleBasic{}).Codec
	bz, err := cdc.MarshalJSON(gs)
	require.NoError(t, err)
	require.Contains(t, string(bz), `"hold_start_date":"2025-12-31"`, "the genesis file holds the date as text")
	var imported types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(bz, &imported))
	g := newFixture(t)
	require.NoError(t, g.k.InitGenesis(g.ctx, &imported))
	require.Equal(t, f.storeDump(), g.storeDump())
	again, err := g.k.ExportGenesis(g.ctx)
	require.NoError(t, err)
	bz2, err := cdc.MarshalJSON(again)
	require.NoError(t, err)
	require.Equal(t, string(bz), string(bz2))

	// The claim check matches the stored text: released, and over.
	got2, err := f.k.CheckClaim(f.ctx, distrotypes.ClaimReward{DistributionType: "network", Day: day(t, "2026-12-01"), Algorithm: 2,
		RewardType: types.NanoRewardType, Recipient: op, Amount: sdkmath.NewInt(5),
		Attributes: map[string]string{types.HoldStartDateField: "2025-12-31"}})
	require.NoError(t, err)
	require.Empty(t, got2)
}

// Task T-26: a record whose key holds another date than the record, or a
// date in another form, is not exported as if it were sound.
func TestExportRefusesAKeyOfAnotherDate(t *testing.T) {
	f := newFixture(t)
	op := addr("mismatch")
	require.NoError(t, f.k.Releases.Set(f.ctx, collectionsKey(op, "2026-09-07"), releaseRecord(op, "2026-09-08", f.signer)))
	_, err := f.k.ExportGenesis(f.ctx)
	require.ErrorContains(t, err, "is for")
}

// Task T-26, the 90 days: the check still counts whole UTC days, so a
// start date's 90th day after it is the first a release is allowed and the
// claim check passes, and the day before it is not, across a month and a
// year boundary.
func TestHoldPeriodLastDayAndDayAfter(t *testing.T) {
	for _, tc := range []struct{ start, lastHeld, firstFree string }{
		{"2026-09-07", "2026-12-05", "2026-12-06"},
		{"2026-10-03", "2026-12-31", "2027-01-01"},
		{"2027-12-01", "2028-02-28", "2028-02-29"},
	} {
		t.Run(tc.start, func(t *testing.T) {
			f := newFixture(t)
			op := addr("ninety " + tc.start)
			f.licenses.add(op, types.NanoLicenseType, tc.start, licensetypes.StatusActive)
			reward := distrotypes.ClaimReward{DistributionType: "network", Day: day(t, tc.start), Algorithm: 2,
				RewardType: types.NanoRewardType, Recipient: op, Amount: sdkmath.NewInt(5),
				Attributes: map[string]string{types.HoldStartDateField: tc.start}}

			// The last day still held: 89 days after the start.
			last, err := time.Parse("2006-01-02", tc.lastHeld)
			require.NoError(t, err)
			f.ctx = f.ctx.WithBlockTime(last.Add(23*time.Hour + 59*time.Minute + 59*time.Second))
			require.Equal(t, int64(day(t, tc.start))+types.HoldPeriodDays-1, distrotypes.DayOf(f.ctx.BlockTime()))
			_, err = f.release(f.signer, item(op, tc.start))
			require.ErrorIs(t, err, types.ErrNanoHoldPeriodNotOver)
			reasons, err := f.k.CheckClaim(f.ctx, reward)
			require.NoError(t, err)
			require.Equal(t, []string{types.ReasonTooEarly, types.ReasonNotReleased}, reasons)

			// The day after: 90 days after the start.
			free, err := time.Parse("2006-01-02", tc.firstFree)
			require.NoError(t, err)
			f.ctx = f.ctx.WithBlockTime(free)
			_, err = f.release(f.signer, item(op, tc.start))
			require.NoError(t, err)
			reasons, err = f.k.CheckClaim(f.ctx, reward)
			require.NoError(t, err)
			require.Empty(t, reasons)
		})
	}
}

func collectionsKey(addr sdk.AccAddress, date string) collections.Pair[sdk.AccAddress, string] {
	return collections.Join(addr, date)
}

func pageReq(next []byte, limit uint64) *query.PageRequest {
	return &query.PageRequest{Key: next, Limit: limit}
}

// The module's names and its store layout (Technical reference, sections
// 8.1 and 10): its own store, tscdistro, with the wallet holds at prefix
// 101 and the releases at prefix 104. 102 and 103 are reserved for later
// collections, so nothing may be stored under them, and the errors are
// registered under the module's name.
func TestModuleNamesAndPrefixes(t *testing.T) {
	require.Equal(t, "tscdistro", types.ModuleName)
	require.Equal(t, "tscdistro", types.StoreKey)
	require.Equal(t, "tscdistro", types.RouterKey)
	require.Equal(t, "tscdistro", types.QuerierRoute)
	require.Equal(t, collections.NewPrefix(104), types.ReleasesPrefix)
	require.Equal(t, []byte{104}, types.ReleasesPrefix.Bytes())

	f := newFixture(t)
	require.Equal(t, []byte{104}, f.k.Releases.GetPrefix())
	require.Equal(t, collections.NewPrefix(101), types.WalletHoldsPrefix)
	require.Equal(t, []byte{101}, f.k.WalletHolds.GetPrefix())
	require.Len(t, f.k.Schema.ListCollections(), 2)
	for _, c := range f.k.Schema.ListCollections() {
		p := c.GetPrefix()
		require.NotEmpty(t, p)
		require.GreaterOrEqual(t, p[0], byte(101), "collection %s below TSC's range", c.GetName())
		require.NotContains(t, []byte{102, 103}, p[0], "collection %s at a reserved prefix", c.GetName())
	}

	require.Equal(t, "tscdistro", types.ErrTooManyNanoReleases.Codespace())
	require.Equal(t, uint32(1100), types.ErrTooManyNanoReleases.ABCICode())
	require.Equal(t, "tscdistro", types.ErrInvalidGenesis.Codespace())
	require.Equal(t, "/tscdistro.v1.MsgReleaseNanoRewards", sdk.MsgTypeURL(&types.MsgReleaseNanoRewards{}))
	require.Equal(t, "/tscdistro.v1.MsgHoldWallets", sdk.MsgTypeURL(&types.MsgHoldWallets{}))
	require.Equal(t, "/tscdistro.v1.MsgReleaseWallets", sdk.MsgTypeURL(&types.MsgReleaseWallets{}))
	for _, tc := range []struct {
		err  error
		code uint32
	}{
		{types.ErrNoWallets, 1106}, {types.ErrTooManyWallets, 1107}, {types.ErrDuplicateWallet, 1108},
		{types.ErrWalletAlreadyOnHold, 1109}, {types.ErrWalletHoldNotFound, 1110},
	} {
		require.Equal(t, tc.code, tc.err.(interface{ ABCICode() uint32 }).ABCICode())
		require.Equal(t, "tscdistro", tc.err.(interface{ Codespace() string }).Codespace())
	}
	// 1111 was the wallet hold's invalid reason; it is retired, so nothing
	// is registered under it.
	require.ErrorIs(t, errorsmod.ABCIError(types.ModuleName, 1110, ""), types.ErrWalletHoldNotFound)
	require.EqualError(t, errorsmod.ABCIError(types.ModuleName, 1111, "retired"), "retired: unknown")
}
