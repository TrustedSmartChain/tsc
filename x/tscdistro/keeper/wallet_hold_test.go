package keeper_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdkmath "cosmossdk.io/math"

	abci "github.com/cometbft/cometbft/abci/types"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/keeper"
	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// holdFixture is a fixture whose holder holds tsc.rewards.wallet.hold and
// whose releaser holds tsc.rewards.wallet.release, and nothing else.
func holdFixture(t *testing.T) (*fixture, sdk.AccAddress, sdk.AccAddress) {
	t.Helper()
	f := newFixture(t)
	holder, releaser := addr("wallet holder"), addr("wallet releaser")
	f.actions.grant(holder, types.ActionWalletHold)
	f.actions.grant(releaser, types.ActionWalletRelease)
	return f, holder, releaser
}

func (f *fixture) hold(signer sdk.AccAddress, reason string, wallets ...sdk.AccAddress) error {
	_, err := f.ms.HoldWallets(f.ctx, &types.MsgHoldWallets{Signer: signer.String(), Wallets: texts(wallets), Reason: reason})
	return err
}

func (f *fixture) releaseHolds(signer sdk.AccAddress, reason string, wallets ...sdk.AccAddress) error {
	_, err := f.ms.ReleaseWallets(f.ctx, &types.MsgReleaseWallets{Signer: signer.String(), Wallets: texts(wallets), Reason: reason})
	return err
}

func texts(as []sdk.AccAddress) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.String()
	}
	return out
}

func wallets(n int) []sdk.AccAddress {
	out := make([]sdk.AccAddress, n)
	for i := range out {
		out[i] = addr("wallet " + string(rune('a'+i%26)) + strings.Repeat("x", i/26))
	}
	return out
}

// walletEvents is the wallet, reason and signer of each event of the type
// given, in order.
func walletEvents(t *testing.T, ctx sdk.Context, typ string) [][3]string {
	t.Helper()
	var out [][3]string
	for _, e := range ctx.EventManager().Events() {
		if e.Type != typ {
			continue
		}
		msg, err := sdk.ParseTypedEvent(abci.Event(e))
		require.NoError(t, err)
		switch ev := msg.(type) {
		case *types.EventWalletHeld:
			out = append(out, [3]string{ev.Wallet, ev.Reason, ev.Signer})
		case *types.EventWalletReleased:
			out = append(out, [3]string{ev.Wallet, ev.Reason, ev.Signer})
		default:
			t.Fatalf("unexpected event %T", msg)
		}
	}
	return out
}

// Section 10, the count: 1 to 100 wallets, else ErrNoWallets or
// ErrTooManyWallets, for a hold and a release alike.
func TestWalletHoldCount(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	require.ErrorIs(t, f.hold(holder, "r"), types.ErrNoWallets)
	require.ErrorIs(t, f.releaseHolds(releaser, "r"), types.ErrNoWallets)
	ws := wallets(101)
	require.ErrorIs(t, f.hold(holder, "r", ws...), types.ErrTooManyWallets)
	require.ErrorIs(t, f.releaseHolds(releaser, "r", ws...), types.ErrTooManyWallets)
	require.Empty(t, f.storeDump())
	require.NoError(t, f.hold(holder, "r", ws[:100]...), "100 wallets")
	require.Len(t, walletEvents(t, f.ctx, "tscdistro.v1.EventWalletHeld"), 100)
	require.NoError(t, f.releaseHolds(releaser, "r", ws[:100]...), "100 wallets")
	require.Len(t, walletEvents(t, f.ctx, "tscdistro.v1.EventWalletReleased"), 100)
	require.Empty(t, f.storeDump())
}

// Section 10, the fields: each wallet and the signer a canonical address
// (and each wallet one a reward can be paid to, 20 or 32 bytes), no wallet
// twice, a reason with a visible character and at most 512 bytes. Any
// failure fails the whole message and holds nothing.
func TestWalletHoldValidation(t *testing.T) {
	good := addr("good wallet")
	zeros := make([]byte, 32)
	zeros[31] = 1
	long := make([]byte, 33)
	long[0] = 1
	for _, tc := range []struct {
		name   string
		signer string
		ws     []string
		reason string
		want   error
	}{
		{"an empty wallet", "", []string{good.String(), ""}, "r", types.ErrInvalidAddress},
		{"not an address", "", []string{good.String(), "tsc1nope"}, "r", types.ErrInvalidAddress},
		{"upper case", "", []string{good.String(), strings.ToUpper(addr("x").String())}, "r", types.ErrInvalidAddress},
		{"another prefix", "", []string{good.String(), sdk.MustBech32ifyAddressBytes("other", addr("x"))}, "r", types.ErrInvalidAddress},
		{"32 bytes starting with twelve zeros", "", []string{good.String(), sdk.AccAddress(zeros).String()}, "r", types.ErrInvalidAddress},
		{"33 bytes", "", []string{good.String(), sdk.AccAddress(long).String()}, "r", types.ErrInvalidAddress},
		{"a bad signer", "nope", []string{good.String()}, "r", types.ErrInvalidAddress},
		{"a wallet twice", "", []string{good.String(), addr("x").String(), good.String()}, "r", types.ErrDuplicateWallet},
		{"no reason", "", []string{good.String()}, "", types.ErrInvalidReason},
		{"a blank reason", "", []string{good.String()}, " \n ", types.ErrInvalidReason},
		{"a reason of 513 bytes", "", []string{good.String()}, strings.Repeat("a", 513), types.ErrInvalidReason},
		{"a control character", "", []string{good.String()}, "a\x00b", types.ErrInvalidReason},
		{"a bidirectional override", "", []string{good.String()}, "a‮b", types.ErrInvalidReason},
		{"not UTF-8", "", []string{good.String()}, "a\xffb", types.ErrInvalidReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, holder, releaser := holdFixture(t)
			for _, s := range []struct {
				signer sdk.AccAddress
				send   func(signer string) error
			}{
				{holder, func(signer string) error {
					_, err := f.ms.HoldWallets(f.ctx, &types.MsgHoldWallets{Signer: signer, Wallets: tc.ws, Reason: tc.reason})
					return err
				}},
				{releaser, func(signer string) error {
					_, err := f.ms.ReleaseWallets(f.ctx, &types.MsgReleaseWallets{Signer: signer, Wallets: tc.ws, Reason: tc.reason})
					return err
				}},
			} {
				signer := s.signer.String()
				switch tc.signer {
				case "nope":
					signer = "nope"
				}
				require.ErrorIs(t, s.send(signer), tc.want)
				require.Empty(t, f.storeDump(), "nothing is held")
				require.Empty(t, f.ctx.EventManager().Events())
			}
		})
	}
	// The limits themselves: 512 bytes and a line feed are fine.
	f, holder, _ := holdFixture(t)
	require.NoError(t, f.hold(holder, strings.Repeat("é", 256), good))
	require.NoError(t, f.hold(holder, "line one\nline two", addr("other good")))
	b32 := make([]byte, 32)
	b32[0] = 1
	require.NoError(t, f.hold(holder, "a 32-byte wallet", sdk.AccAddress(b32)))
}

// Section 10, the actions: a hold needs tsc.rewards.wallet.hold and a
// release tsc.rewards.wallet.release, each unscoped; neither allows the
// other, and tsc.rewards.nano.release allows neither.
func TestWalletHoldActionsAreSeparate(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	w := addr("held")
	require.ErrorIs(t, f.hold(releaser, "r", w), distrotypes.ErrUnauthorized)
	require.ErrorIs(t, f.hold(f.signer, "r", w), distrotypes.ErrUnauthorized, "the Nano release action")
	require.ErrorIs(t, f.hold(addr("nobody"), "r", w), distrotypes.ErrUnauthorized)
	require.Empty(t, f.storeDump())
	require.NoError(t, f.hold(holder, "r", w))
	before := f.storeDump()
	require.ErrorIs(t, f.releaseHolds(holder, "r", w), distrotypes.ErrUnauthorized)
	require.ErrorIs(t, f.releaseHolds(f.signer, "r", w), distrotypes.ErrUnauthorized)
	require.Equal(t, before, f.storeDump())
	require.NoError(t, f.releaseHolds(releaser, "r", w))
	// A Nano release needs its own action: the wallet actions do not
	// allow it.
	f.licenses.add(w, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	_, err := f.release(holder, item(w, "2026-09-07"))
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized)
	_, err = f.release(releaser, item(w, "2026-09-07"))
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized)
}

// Section 10, the effects: a hold stores the wallet, the reason, the
// signer, the block and its time, one EventWalletHeld per wallet in the
// message's order; a wallet already on hold fails the whole message (no
// wallet changes); a release deletes the holds, one EventWalletReleased
// per wallet with the release's reason; a wallet not on hold fails the
// whole release.
func TestWalletHoldEffects(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	a, b, c := addr("a"), addr("b"), addr("c")
	require.NoError(t, f.hold(holder, "fraud review", b, a))
	require.Equal(t, [][3]string{{b.String(), "fraud review", holder.String()}, {a.String(), "fraud review", holder.String()}},
		walletEvents(t, f.ctx, "tscdistro.v1.EventWalletHeld"))
	got, err := f.k.WalletHolds.Get(f.ctx, a)
	require.NoError(t, err)
	require.Equal(t, types.WalletHold{Wallet: a.String(), Reason: "fraud review", HeldBy: holder.String(), HeldHeight: 7, HeldTime: fixtureTime}, got)
	for _, w := range []sdk.AccAddress{a, b} {
		held, err := f.k.IsWalletHeld(f.ctx, w)
		require.NoError(t, err)
		require.True(t, held)
	}

	// All or nothing: c is new, a is on hold already.
	before := f.storeDump()
	f.ctx = f.ctx.WithEventManager(sdk.NewEventManager())
	require.ErrorIs(t, f.hold(holder, "again", c, a), types.ErrWalletAlreadyOnHold)
	require.Equal(t, before, f.storeDump())
	held, err := f.k.IsWalletHeld(f.ctx, c)
	require.NoError(t, err)
	require.False(t, held, "c is not held: the whole message failed")
	require.ErrorIs(t, f.releaseHolds(releaser, "done", a, c), types.ErrWalletHoldNotFound)
	require.Equal(t, before, f.storeDump())

	require.NoError(t, f.releaseHolds(releaser, "cleared", a))
	require.Equal(t, [][3]string{{a.String(), "cleared", releaser.String()}}, walletEvents(t, f.ctx, "tscdistro.v1.EventWalletReleased"))
	held, err = f.k.IsWalletHeld(f.ctx, a)
	require.NoError(t, err)
	require.False(t, held)
	require.ErrorIs(t, f.releaseHolds(releaser, "cleared", a), types.ErrWalletHoldNotFound, "released already")
	// Held again after a release: a new hold, with the new block.
	f.ctx = f.ctx.WithBlockHeight(9).WithBlockTime(fixtureTime.Add(time.Hour))
	require.NoError(t, f.hold(holder, "again", a))
	got, err = f.k.WalletHolds.Get(f.ctx, a)
	require.NoError(t, err)
	require.Equal(t, int64(9), got.HeldHeight)
	require.Equal(t, "again", got.Reason)
}

// Section 10, the claim check: a held wallet's every reward is refused with
// tsc.claim.wallet_hold, whatever its distribution type, date or reward
// type; a held Nano reward of a held wallet gets every reason that applies,
// the Nano reasons first; other wallets are not affected; after a release
// the reason is gone.
func TestCheckClaimWalletHold(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	w, other := addr("held wallet"), addr("free wallet")
	require.NoError(t, f.hold(holder, "r", w))
	reward := func(typ, rewardType string, recipient sdk.AccAddress, date string, attrs map[string]string) distrotypes.ClaimReward {
		return distrotypes.ClaimReward{DistributionType: typ, Day: day(t, date), Algorithm: 2,
			RewardType: rewardType, Recipient: recipient, Amount: sdkmath.NewInt(5), Attributes: attrs}
	}
	hold := map[string]string{types.HoldStartDateField: "2026-09-08"}
	for _, tc := range []struct {
		name string
		r    distrotypes.ClaimReward
		want []string
	}{
		{"network trust", reward("network", "network.node.trust", w, "2026-12-01", nil), []string{types.ReasonWalletHold}},
		{"staking", reward("staking", "staking.validator", w, "2026-11-30", nil), []string{types.ReasonWalletHold}},
		{"another date", reward("network", "network.node.trust", w, "2027-03-04", nil), []string{types.ReasonWalletHold}},
		{"a released nano reward", reward("network", types.NanoRewardType, w, "2026-12-01", nil), []string{types.ReasonWalletHold}},
		{"a held nano reward", reward("network", types.NanoRewardType, w, "2026-12-01", hold),
			[]string{types.ReasonTooEarly, types.ReasonNotReleased, types.ReasonWalletHold}},
		{"another wallet", reward("network", "network.node.trust", other, "2026-12-01", nil), nil},
		{"another wallet's held nano reward", reward("network", types.NanoRewardType, other, "2026-12-01", hold),
			[]string{types.ReasonTooEarly, types.ReasonNotReleased}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := f.storeDump()
			got, err := f.k.CheckClaim(f.ctx, tc.r)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Subset(t, f.k.Reasons(), got)
			require.Equal(t, before, f.storeDump(), "the check writes nothing")
		})
	}
	require.NoError(t, f.releaseHolds(releaser, "r", w))
	got, err := f.k.CheckClaim(f.ctx, reward("network", "network.node.trust", w, "2026-12-01", nil))
	require.NoError(t, err)
	require.Empty(t, got, "released: paid again")
}

// Section 10, the queries: one wallet's hold (NotFound when it has none,
// InvalidArgument for a bad address) and every hold a page at a time, in
// address order; the answer does not depend on the block time.
func TestQueryWalletHolds(t *testing.T) {
	f, holder, _ := holdFixture(t)
	q := keeper.NewQuerier(f.k)
	ws := wallets(5)
	require.NoError(t, f.hold(holder, "q", ws...))

	one, err := q.WalletHold(f.ctx, &types.QueryWalletHoldRequest{Wallet: ws[2].String()})
	require.NoError(t, err)
	require.Equal(t, ws[2].String(), one.Hold.Wallet)
	require.Equal(t, holder.String(), one.Hold.HeldBy)
	_, err = q.WalletHold(f.ctx, &types.QueryWalletHoldRequest{Wallet: addr("nobody").String()})
	require.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	for _, bad := range []string{"", "nope", strings.ToUpper(ws[0].String())} {
		_, err = q.WalletHold(f.ctx, &types.QueryWalletHoldRequest{Wallet: bad})
		require.Equal(t, codes.InvalidArgument, status.Code(err), "%q: %v", bad, err)
	}
	_, err = q.WalletHold(f.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = q.WalletHolds(f.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	all, err := q.WalletHolds(f.ctx, &types.QueryWalletHoldsRequest{})
	require.NoError(t, err)
	require.Len(t, all.Holds, 5)
	for i := 1; i < len(all.Holds); i++ {
		a := sdk.MustAccAddressFromBech32(all.Holds[i-1].Wallet)
		b := sdk.MustAccAddressFromBech32(all.Holds[i].Wallet)
		require.Less(t, string(a), string(b), "in address order")
	}
	var paged []types.WalletHold
	var next []byte
	for {
		res, err := q.WalletHolds(f.ctx, &types.QueryWalletHoldsRequest{Pagination: pageReq(next, 2)})
		require.NoError(t, err)
		require.LessOrEqual(t, len(res.Holds), 2)
		paged = append(paged, res.Holds...)
		if res.Pagination == nil || len(res.Pagination.NextKey) == 0 {
			break
		}
		next = res.Pagination.NextKey
	}
	require.Equal(t, all.Holds, paged)

	f.ctx = f.ctx.WithBlockTime(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)).WithBlockHeight(2)
	again, err := q.WalletHolds(f.ctx, &types.QueryWalletHoldsRequest{})
	require.NoError(t, err)
	require.Equal(t, all.Holds, again.Holds)
}

// Section 10, genesis: export and import carry every hold with the
// releases; validation refuses a bad wallet, held_by or reason, a missing
// height or time, and a wallet held twice; import refuses a hold already
// stored.
func TestWalletHoldGenesis(t *testing.T) {
	f, holder, _ := holdFixture(t)
	a, b := addr("g1"), addr("g2")
	require.NoError(t, f.hold(holder, "first", a))
	f.ctx = f.ctx.WithBlockHeight(8).WithBlockTime(fixtureTime.Add(time.Minute))
	require.NoError(t, f.hold(holder, "second", b))
	f.licenses.add(a, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	_, err := f.release(f.signer, item(a, "2026-09-07"))
	require.NoError(t, err)
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Len(t, gs.WalletHolds, 2)
	require.Len(t, gs.Releases, 1)
	require.NoError(t, gs.Validate())

	g := newFixture(t)
	require.NoError(t, g.k.InitGenesis(g.ctx, gs))
	require.Equal(t, f.storeDump(), g.storeDump())
	again, err := g.k.ExportGenesis(g.ctx)
	require.NoError(t, err)
	require.Equal(t, gs, again)
	h := newFixture(t)
	require.NoError(t, h.k.InitGenesis(h.ctx, &types.GenesisState{WalletHolds: gs.WalletHolds}))
	require.ErrorIs(t, h.k.InitGenesis(h.ctx, &types.GenesisState{WalletHolds: gs.WalletHolds[:1]}), types.ErrInvalidGenesis, "already stored")

	zeros := make([]byte, 32)
	zeros[31] = 1
	hold := gs.WalletHolds[0]
	for _, tc := range []struct {
		name   string
		change func(*types.WalletHold)
		want   error
	}{
		{"wallet", func(h *types.WalletHold) { h.Wallet = "nope" }, types.ErrInvalidAddress},
		{"wallet in upper case", func(h *types.WalletHold) { h.Wallet = strings.ToUpper(h.Wallet) }, types.ErrInvalidAddress},
		{"wallet no reward can be paid to", func(h *types.WalletHold) { h.Wallet = sdk.AccAddress(zeros).String() }, types.ErrInvalidAddress},
		{"held_by", func(h *types.WalletHold) { h.HeldBy = "" }, types.ErrInvalidAddress},
		{"reason", func(h *types.WalletHold) { h.Reason = "" }, types.ErrInvalidReason},
		{"long reason", func(h *types.WalletHold) { h.Reason = strings.Repeat("a", 513) }, types.ErrInvalidReason},
		{"height", func(h *types.WalletHold) { h.HeldHeight = 0 }, types.ErrInvalidGenesis},
		{"time", func(h *types.WalletHold) { h.HeldTime = time.Time{} }, types.ErrInvalidGenesis},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := hold
			tc.change(&bad)
			err := (&types.GenesisState{WalletHolds: []types.WalletHold{bad}}).Validate()
			require.ErrorIs(t, err, types.ErrInvalidGenesis)
			require.ErrorIs(t, err, tc.want)
			h := newFixture(t)
			require.Error(t, h.k.InitGenesis(h.ctx, &types.GenesisState{WalletHolds: []types.WalletHold{bad}}))
			require.Empty(t, h.storeDump())
		})
	}
	dup := &types.GenesisState{WalletHolds: []types.WalletHold{hold, hold}}
	require.ErrorContains(t, dup.Validate(), "held twice")
	require.NotNil(t, types.DefaultGenesis().WalletHolds)
	require.Empty(t, types.DefaultGenesis().WalletHolds)
}
